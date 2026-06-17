package main

import (
	"context"
	"errors"
	"log"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// version is stamped at build time via -ldflags "-X main.version=...".
var version = "0.1.0"

type config struct {
	PanelURL string
	Token    string
	WSURL    string
}

func loadConfig() (config, error) {
	panelURL := strings.TrimRight(os.Getenv("PANEL_URL"), "/")
	token := os.Getenv("DAEMON_TOKEN")
	if panelURL == "" || token == "" {
		return config{}, errors.New("PANEL_URL and DAEMON_TOKEN must be set")
	}

	u, err := url.Parse(panelURL)
	if err != nil {
		return config{}, err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return config{}, errors.New("PANEL_URL must be http(s)")
	}
	u.Path = "/api/daemon"

	return config{PanelURL: panelURL, Token: token, WSURL: u.String()}, nil
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("xylonode-daemon: ")

	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}
	log.Printf("starting v%s, panel=%s, docker=%v", version, cfg.PanelURL, dockerAvailable())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	snd := &sender{}
	mgr, err := newManager(snd.send)
	if err != nil {
		log.Fatalf("docker init failed: %v", err)
	}

	backoff := time.Second
	const maxBackoff = 30 * time.Second
	for {
		if ctx.Err() != nil {
			log.Print("shutting down")
			return
		}

		err := runSession(ctx, cfg, snd, mgr)
		if ctx.Err() != nil {
			log.Print("shutting down")
			return
		}

		var de *dialError
		if errors.As(err, &de) && de.status == 401 {
			// Bad token won't fix itself by retrying fast; back off hard.
			log.Printf("authentication rejected (401) — check DAEMON_TOKEN; retrying in %s", maxBackoff)
			if sleep(ctx, maxBackoff) {
				return
			}
			continue
		}

		log.Printf("session ended (%v); reconnecting in %s", err, backoff)
		if sleep(ctx, backoff) {
			return
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
		// Reset backoff after a stable connection is handled inside runSession
		// returning nil-ish; keep simple here.
	}
}

// sleep waits for d or until ctx is cancelled; returns true if cancelled.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}
