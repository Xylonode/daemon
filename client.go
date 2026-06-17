package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const heartbeatInterval = 15 * time.Second

// sender serializes all writes to the active panel connection. gorilla forbids
// concurrent writers, and heartbeats + Docker event streams all write, so every
// outbound frame funnels through here.
type sender struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

func (s *sender) set(c *websocket.Conn) {
	s.mu.Lock()
	s.conn = c
	s.mu.Unlock()
}

func (s *sender) send(typ string, payload any) {
	env, err := newEnvelope(typ, payload)
	if err != nil {
		return
	}
	s.sendRaw(env)
}

// sendRaw writes a fully-formed envelope (used for responses that must carry a
// correlation id).
func (s *sender) sendRaw(env Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return
	}
	_ = s.conn.WriteJSON(env)
}

// runSession dials the panel, performs the hello handshake, pumps heartbeats,
// and dispatches incoming commands to the Docker manager until the connection
// drops. Returns so the caller can reconnect.
func runSession(ctx context.Context, cfg config, snd *sender, mgr *manager) error {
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
	snd.set(conn)
	defer snd.set(nil)
	log.Printf("connected to panel at %s", cfg.WSURL)

	snd.send("hello", helloPayload{
		DaemonVersion:   version,
		ProtocolVersion: protocolVersion,
		Docker:          dockerAvailable(),
	})

	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	go func() {
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()
		snd.send("heartbeat", heartbeatPayload{Resources: gatherResources()})
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				snd.send("heartbeat", heartbeatPayload{Resources: gatherResources()})
			}
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		dispatch(snd, mgr, env)
	}
}

// dispatch routes a panel command to the Docker manager. Long operations run in
// their own goroutine (using a background context so a WS blip doesn't abort an
// in-flight container action) to keep the read loop responsive.
func dispatch(snd *sender, mgr *manager, env Envelope) {
	switch env.Type {
	case "files.list", "files.read", "files.write", "files.delete", "files.rename", "files.mkdir":
		go handleFiles(snd, env)
		return
	case "server.create":
		var p createPayload
		if json.Unmarshal(env.Payload, &p) == nil {
			go logErr("create", mgr.create(context.Background(), p))
		}
	case "server.start":
		if id := refID(env); id != "" {
			go logErr("start", mgr.start(context.Background(), id))
		}
	case "server.stop":
		if id := refID(env); id != "" {
			go logErr("stop", mgr.stop(context.Background(), id))
		}
	case "server.restart":
		if id := refID(env); id != "" {
			go logErr("restart", mgr.restart(context.Background(), id))
		}
	case "server.kill":
		if id := refID(env); id != "" {
			go logErr("kill", mgr.kill(context.Background(), id))
		}
	case "server.delete":
		if id := refID(env); id != "" {
			go logErr("delete", mgr.remove(context.Background(), id))
		}
	case "server.command":
		var p commandPayload
		if json.Unmarshal(env.Payload, &p) == nil {
			mgr.command(p.ServerID, p.Command)
		}
	case "console.subscribe", "console.unsubscribe":
		// The daemon streams console live while a container runs; the panel
		// fans frames out to subscribed browsers, so nothing to do here.
	default:
		log.Printf("ignoring unknown command: %s", env.Type)
	}
}

// handleFiles runs a file operation and replies with a files.result carrying the
// request's correlation id.
func handleFiles(snd *sender, env Envelope) {
	var res filesResult
	switch env.Type {
	case "files.list":
		var p filesPathPayload
		json.Unmarshal(env.Payload, &p)
		res = fileList(p.ServerID, p.Path)
	case "files.read":
		var p filesPathPayload
		json.Unmarshal(env.Payload, &p)
		res = fileRead(p.ServerID, p.Path)
	case "files.write":
		var p filesWritePayload
		json.Unmarshal(env.Payload, &p)
		res = fileWrite(p.ServerID, p.Path, p.Content)
	case "files.delete":
		var p filesPathPayload
		json.Unmarshal(env.Payload, &p)
		res = fileDelete(p.ServerID, p.Path)
	case "files.rename":
		var p filesRenamePayload
		json.Unmarshal(env.Payload, &p)
		res = fileRename(p.ServerID, p.From, p.To)
	case "files.mkdir":
		var p filesPathPayload
		json.Unmarshal(env.Payload, &p)
		res = fileMkdir(p.ServerID, p.Path)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return
	}
	snd.sendRaw(Envelope{Type: "files.result", ID: env.ID, Payload: raw})
}

func refID(env Envelope) string {
	var p serverRefPayload
	if json.Unmarshal(env.Payload, &p) != nil {
		return ""
	}
	return p.ServerID
}

func logErr(op string, err error) {
	if err != nil {
		log.Printf("%s failed: %v", op, err)
	}
}

type dialError struct {
	status int
	err    error
}

func (e *dialError) Error() string { return e.err.Error() }
