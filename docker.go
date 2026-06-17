package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// We talk to the Docker Engine API directly over the unix socket using only the
// stdlib — this sidesteps the docker/docker Go SDK's module-split dependency
// mess and keeps the daemon binary lean.

const (
	dockerSock      = "/var/run/docker.sock"
	containerPrefix = "xyl-"
	volumeRoot      = "/var/lib/xylonode/volumes"
	dataDir         = "/data"
	stopTimeoutSecs = 30
)

type eventSender func(typ string, payload any)

// --- Docker Engine API client over the unix socket ---

type dockerClient struct {
	http *http.Client
}

func newDockerClient() *dockerClient {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", dockerSock)
		},
	}
	return &dockerClient{http: &http.Client{Transport: tr}}
}

func (d *dockerClient) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return d.http.Do(req)
}

// call performs a request expecting no streamed body and checks for errors.
func (d *dockerClient) call(ctx context.Context, method, path string, body any) error {
	resp, err := d.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s %s -> %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (d *dockerClient) pull(ctx context.Context, ref string) error {
	name, tag := ref, "latest"
	if i := strings.LastIndex(ref, ":"); i >= 0 && !strings.Contains(ref[i:], "/") {
		name, tag = ref[:i], ref[i+1:]
	}
	q := url.Values{"fromImage": {name}, "tag": {tag}}
	resp, err := d.do(ctx, "POST", "/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("pull %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	_, _ = io.Copy(io.Discard, resp.Body) // drain until the pull completes
	return nil
}

func (d *dockerClient) logs(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+name+"/logs?follow=1&stdout=1&stderr=1&tail=200", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, fmt.Errorf("logs %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (d *dockerClient) stats(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := d.do(ctx, "GET", "/containers/"+name+"/stats?stream=1", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, fmt.Errorf("stats %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (d *dockerClient) wait(ctx context.Context, name string) (int, error) {
	resp, err := d.do(ctx, "POST", "/containers/"+name+"/wait", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var r struct {
		StatusCode int `json:"StatusCode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return 0, err
	}
	return r.StatusCode, nil
}

// attachStdin hijacks a raw connection to the container's stdin so we can feed
// it console commands. stdout/stderr come from the logs stream instead.
func (d *dockerClient) attachStdin(name string) (net.Conn, error) {
	conn, err := net.Dial("unix", dockerSock)
	if err != nil {
		return nil, err
	}
	req := "POST /containers/" + name + "/attach?stream=1&stdin=1&stdout=0&stderr=0 HTTP/1.1\r\n" +
		"Host: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, err
		}
		if line == "\r\n" {
			break
		}
	}
	return conn, nil
}

// --- container JSON shapes ---

type portMapEntry struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type hostConfig struct {
	Binds         []string                  `json:"Binds,omitempty"`
	PortBindings  map[string][]portMapEntry `json:"PortBindings,omitempty"`
	Memory        int64                     `json:"Memory,omitempty"`
	NanoCpus      int64                     `json:"NanoCpus,omitempty"`
	RestartPolicy struct {
		Name string `json:"Name"`
	} `json:"RestartPolicy"`
}

type containerConfig struct {
	Image        string              `json:"Image"`
	Env          []string            `json:"Env,omitempty"`
	Cmd          []string            `json:"Cmd,omitempty"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts,omitempty"`
	OpenStdin    bool                `json:"OpenStdin"`
	Tty          bool                `json:"Tty"`
	Labels       map[string]string   `json:"Labels,omitempty"`
	HostConfig   hostConfig          `json:"HostConfig"`
}

type statsJSON struct {
	CPUStats    cpuStats `json:"cpu_stats"`
	PreCPUStats cpuStats `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64 `json:"usage"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

type cpuStats struct {
	CPUUsage struct {
		TotalUsage  uint64   `json:"total_usage"`
		PercpuUsage []uint64 `json:"percpu_usage"`
	} `json:"cpu_usage"`
	SystemUsage uint64 `json:"system_cpu_usage"`
	OnlineCPUs  uint32 `json:"online_cpus"`
}

// --- manager: per-server lifecycle + stream goroutines ---

type managedServer struct {
	cancel context.CancelFunc
	stdin  net.Conn
}

type manager struct {
	d    *dockerClient
	send eventSender
	mu   sync.Mutex
	srv  map[string]*managedServer
}

func newManager(send eventSender) (*manager, error) {
	return &manager{d: newDockerClient(), send: send, srv: map[string]*managedServer{}}, nil
}

func (m *manager) name(serverID string) string { return containerPrefix + serverID }

func (m *manager) emitState(serverID, state string, exit *int) {
	m.send("event.server.state", serverStatePayload{ServerID: serverID, State: state, ExitCode: exit})
}

func (m *manager) emitConsole(serverID, line, stream string) {
	m.send("event.console.line", consoleLinePayload{ServerID: serverID, Line: line, Stream: stream})
}

func (m *manager) create(ctx context.Context, p createPayload) error {
	name := m.name(p.ServerID)
	m.emitState(p.ServerID, "installing", nil)

	if err := m.d.pull(ctx, p.Spec.Image); err != nil {
		m.emitState(p.ServerID, "crashed", nil)
		return err
	}

	vol := filepath.Join(volumeRoot, p.ServerID)
	if err := os.MkdirAll(vol, 0o755); err != nil {
		return err
	}

	env := make([]string, 0, len(p.Spec.Env))
	for k, v := range p.Spec.Env {
		env = append(env, k+"="+v)
	}

	cfg := containerConfig{
		Image:        p.Spec.Image,
		Env:          env,
		OpenStdin:    true,
		Tty:          false,
		Labels:       map[string]string{"managed-by": "xylonode", "xylonode.serverId": p.ServerID},
		ExposedPorts: map[string]struct{}{},
	}
	if strings.TrimSpace(p.Spec.Startup) != "" {
		cfg.Cmd = []string{"sh", "-c", p.Spec.Startup}
	}
	cfg.HostConfig.Binds = []string{vol + ":" + dataDir}
	cfg.HostConfig.Memory = int64(p.Spec.Limits.MemoryMiB) * 1024 * 1024
	cfg.HostConfig.NanoCpus = int64(float64(p.Spec.Limits.CPUPercent) / 100.0 * 1e9)
	cfg.HostConfig.RestartPolicy.Name = "no"
	cfg.HostConfig.PortBindings = map[string][]portMapEntry{}

	for _, pb := range p.Spec.Ports {
		proto := pb.Protocol
		if proto == "" {
			proto = "tcp"
		}
		key := fmt.Sprintf("%d/%s", pb.ContainerPort, proto)
		hostIP := pb.IP
		if hostIP == "" {
			hostIP = "0.0.0.0"
		}
		cfg.ExposedPorts[key] = struct{}{}
		cfg.HostConfig.PortBindings[key] = []portMapEntry{{HostIP: hostIP, HostPort: fmt.Sprint(pb.HostPort)}}
	}

	// Idempotent: remove any container already using this name.
	_ = m.d.call(ctx, "DELETE", "/containers/"+name+"?force=true", nil)

	if err := m.d.call(ctx, "POST", "/containers/create?name="+url.QueryEscape(name), cfg); err != nil {
		m.emitState(p.ServerID, "crashed", nil)
		return err
	}
	m.emitState(p.ServerID, "offline", nil)
	return nil
}

func (m *manager) start(ctx context.Context, serverID string) error {
	name := m.name(serverID)
	m.emitState(serverID, "starting", nil)
	if err := m.d.call(ctx, "POST", "/containers/"+name+"/start", nil); err != nil {
		m.emitState(serverID, "crashed", nil)
		return err
	}
	m.setupStreams(name, serverID)
	m.emitState(serverID, "running", nil)
	return nil
}

func (m *manager) restart(ctx context.Context, serverID string) error {
	name := m.name(serverID)
	m.cleanup(serverID)
	m.emitState(serverID, "starting", nil)
	if err := m.d.call(ctx, "POST", fmt.Sprintf("/containers/%s/restart?t=%d", name, stopTimeoutSecs), nil); err != nil {
		return err
	}
	m.setupStreams(name, serverID)
	m.emitState(serverID, "running", nil)
	return nil
}

func (m *manager) stop(ctx context.Context, serverID string) error {
	m.emitState(serverID, "stopping", nil)
	// watchExit emits the terminal offline/crashed state once it actually stops.
	return m.d.call(ctx, "POST", fmt.Sprintf("/containers/%s/stop?t=%d", m.name(serverID), stopTimeoutSecs), nil)
}

func (m *manager) kill(ctx context.Context, serverID string) error {
	return m.d.call(ctx, "POST", "/containers/"+m.name(serverID)+"/kill?signal=SIGKILL", nil)
}

func (m *manager) remove(ctx context.Context, serverID string) error {
	name := m.name(serverID)
	m.cleanup(serverID)
	_ = m.d.call(ctx, "DELETE", "/containers/"+name+"?force=true", nil)
	_ = os.RemoveAll(filepath.Join(volumeRoot, serverID))
	m.emitState(serverID, "offline", nil)
	return nil
}

func (m *manager) command(serverID, cmd string) {
	m.mu.Lock()
	ms := m.srv[serverID]
	m.mu.Unlock()
	if ms != nil && ms.stdin != nil {
		_, _ = io.WriteString(ms.stdin, cmd+"\n")
	}
}

func (m *manager) setupStreams(name, serverID string) {
	sctx, cancel := context.WithCancel(context.Background())
	ms := &managedServer{cancel: cancel}
	if conn, err := m.d.attachStdin(name); err == nil {
		ms.stdin = conn
	}

	m.mu.Lock()
	if old := m.srv[serverID]; old != nil {
		old.cancel()
	}
	m.srv[serverID] = ms
	m.mu.Unlock()

	go m.streamLogs(sctx, name, serverID)
	go m.streamStats(sctx, name, serverID)
	go m.watchExit(sctx, name, serverID)
}

func (m *manager) cleanup(serverID string) {
	m.mu.Lock()
	ms := m.srv[serverID]
	delete(m.srv, serverID)
	m.mu.Unlock()
	if ms != nil {
		ms.cancel()
		if ms.stdin != nil {
			ms.stdin.Close()
		}
	}
}

func (m *manager) streamLogs(ctx context.Context, name, serverID string) {
	rc, err := m.d.logs(ctx, name)
	if err != nil {
		return
	}
	defer rc.Close()
	demuxLogs(rc, func(stream, line string) { m.emitConsole(serverID, line, stream) })
}

func (m *manager) streamStats(ctx context.Context, name, serverID string) {
	rc, err := m.d.stats(ctx, name)
	if err != nil {
		return
	}
	defer rc.Close()
	dec := json.NewDecoder(rc)
	for {
		if ctx.Err() != nil {
			return
		}
		var v statsJSON
		if err := dec.Decode(&v); err != nil {
			return
		}
		var rx, tx uint64
		for _, n := range v.Networks {
			rx += n.RxBytes
			tx += n.TxBytes
		}
		m.send("event.server.stats", serverStatsPayload{
			ServerID: serverID,
			Stats: serverStats{
				CPUPercent:     calcCPU(v),
				MemoryMiB:      float64(v.MemoryStats.Usage) / (1024 * 1024),
				NetworkRxBytes: rx,
				NetworkTxBytes: tx,
			},
		})
	}
}

func (m *manager) watchExit(ctx context.Context, name, serverID string) {
	code, err := m.d.wait(ctx, name)
	if ctx.Err() != nil || err != nil {
		return
	}
	m.cleanup(serverID)
	state := "offline"
	if code != 0 {
		state = "crashed"
	}
	m.emitState(serverID, state, &code)
}

func calcCPU(s statsJSON) float64 {
	cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
	cpus := float64(s.CPUStats.OnlineCPUs)
	if cpus == 0 {
		cpus = float64(len(s.CPUStats.CPUUsage.PercpuUsage))
	}
	if sysDelta > 0 && cpuDelta > 0 && cpus > 0 {
		return (cpuDelta / sysDelta) * cpus * 100.0
	}
	return 0
}

// demuxLogs decodes Docker's multiplexed (non-TTY) log stream: each frame is an
// 8-byte header [stream, 0,0,0, size(4 BE)] followed by `size` payload bytes.
func demuxLogs(r io.Reader, onLine func(stream, line string)) {
	out := &lineWriter{fn: func(l string) { onLine("stdout", l) }}
	errw := &lineWriter{fn: func(l string) { onLine("stderr", l) }}
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, header); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(header[4:8])
		if size == 0 {
			continue
		}
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			return
		}
		if header[0] == 2 {
			_, _ = errw.Write(buf)
		} else {
			_, _ = out.Write(buf)
		}
	}
}

// lineWriter buffers bytes and invokes fn once per complete line.
type lineWriter struct {
	buf []byte
	fn  func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.fn(line)
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}
