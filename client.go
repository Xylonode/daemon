package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

const heartbeatInterval = 15 * time.Second

// runSession dials the panel, performs the hello handshake, then pumps
// heartbeats and reads commands until the connection drops or ctx is cancelled.
// It returns when the session ends so the caller can reconnect with backoff.
func runSession(ctx context.Context, cfg config) error {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+cfg.Token)

	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 15 * time.Second

	conn, resp, err := dialer.DialContext(ctx, cfg.WSURL, header)
	if err != nil {
		if resp != nil {
			return &dialError{status: resp.StatusCode, err: err}
		}
		return err
	}
	defer conn.Close()
	log.Printf("connected to panel at %s", cfg.WSURL)

	// Hello.
	hello, err := newEnvelope("hello", helloPayload{
		DaemonVersion:   version,
		ProtocolVersion: protocolVersion,
		Docker:          dockerAvailable(),
	})
	if err != nil {
		return err
	}
	if err := conn.WriteJSON(hello); err != nil {
		return err
	}

	// Heartbeat loop (separate goroutine; signals errors back via writeErr).
	writeErr := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()
		// Send one immediately so the panel gets specs without waiting a cycle.
		if err := sendHeartbeat(conn); err != nil {
			writeErr <- err
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := sendHeartbeat(conn); err != nil {
					writeErr <- err
					return
				}
			}
		}
	}()

	// Read loop (Phase 3 will act on server.* commands; for now we log them).
	for {
		select {
		case err := <-writeErr:
			return err
		default:
		}

		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		log.Printf("received command: %s", env.Type)
	}
}

func sendHeartbeat(conn *websocket.Conn) error {
	env, err := newEnvelope("heartbeat", heartbeatPayload{Resources: gatherResources()})
	if err != nil {
		return err
	}
	return conn.WriteJSON(env)
}

type dialError struct {
	status int
	err    error
}

func (e *dialError) Error() string { return e.err.Error() }
