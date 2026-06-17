# Xylonode Daemon

The node agent for [Xylonode](https://github.com/Xylonode/panel) — a hosted game-server
control panel. One daemon runs per node. It **dials out** to the panel over a persistent
WebSocket (so the node needs no inbound ports), authenticates with a node token, reports
host resources via heartbeats, and (Phase 3+) manages game-server Docker containers on
behalf of the panel.

## Install

Create a node in the panel UI to get a token, then on the node run:

```bash
curl -fsSL <PANEL_URL>/install.sh | sudo PANEL_URL=<PANEL_URL> DAEMON_TOKEN=<token> bash
```

This installs `/usr/local/bin/xylonode-daemon` and a `xylonode-daemon` systemd service.

## Configuration

The daemon reads two environment variables (set in `/etc/xylonode-daemon.env`):

| Variable       | Description                              |
|----------------|------------------------------------------|
| `PANEL_URL`    | Panel base URL, e.g. `https://panel.example.com` |
| `DAEMON_TOKEN` | The node token issued by the panel       |

## Build from source

```bash
go build -o xylonode-daemon .
```

Requires Go 1.24+. The daemon connects to `${PANEL_URL}` (http→ws, https→wss) at
`/api/daemon`.
