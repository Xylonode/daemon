package main

import "encoding/json"

// Wire protocol shared with the panel. Keep field names in sync with
// packages/protocol/src/index.ts in the panel monorepo.

const protocolVersion = 1

// Envelope wraps every control-channel frame. Requests carry an id for
// request/response correlation; events omit it.
type Envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// --- daemon -> panel payloads ---

type helloPayload struct {
	DaemonVersion   string `json:"daemonVersion"`
	ProtocolVersion int    `json:"protocolVersion"`
	Docker          bool   `json:"docker"`
}

type hostResources struct {
	CPUCores       int     `json:"cpuCores"`
	MemoryTotalMiB float64 `json:"memoryTotalMiB"`
	MemoryUsedMiB  float64 `json:"memoryUsedMiB"`
	DiskTotalMiB   float64 `json:"diskTotalMiB"`
	DiskUsedMiB    float64 `json:"diskUsedMiB"`
}

type heartbeatPayload struct {
	Resources hostResources `json:"resources"`
}

type serverStatePayload struct {
	ServerID string `json:"serverId"`
	State    string `json:"state"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

type serverStats struct {
	CPUPercent     float64 `json:"cpuPercent"`
	MemoryMiB      float64 `json:"memoryMiB"`
	DiskMiB        float64 `json:"diskMiB"`
	NetworkRxBytes uint64  `json:"networkRxBytes"`
	NetworkTxBytes uint64  `json:"networkTxBytes"`
}

type serverStatsPayload struct {
	ServerID string      `json:"serverId"`
	Stats    serverStats `json:"stats"`
}

type consoleLinePayload struct {
	ServerID string `json:"serverId"`
	Line     string `json:"line"`
	Stream   string `json:"stream"` // "stdout" | "stderr"
}

// --- panel -> daemon command payloads ---

type resourceLimits struct {
	MemoryMiB  int `json:"memoryMiB"`
	CPUPercent int `json:"cpuPercent"`
	DiskMiB    int `json:"diskMiB"`
}

type portBinding struct {
	IP            string `json:"ip"`
	HostPort      int    `json:"hostPort"`
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol"`
}

type serverSpec struct {
	Image   string            `json:"image"`
	Startup string            `json:"startup"`
	Env     map[string]string `json:"env"`
	Limits  resourceLimits    `json:"limits"`
	Ports   []portBinding     `json:"ports"`
}

type createPayload struct {
	ServerID string     `json:"serverId"`
	Spec     serverSpec `json:"spec"`
}

type serverRefPayload struct {
	ServerID string `json:"serverId"`
}

type commandPayload struct {
	ServerID string `json:"serverId"`
	Command  string `json:"command"`
}

type filesPathPayload struct {
	ServerID string `json:"serverId"`
	Path     string `json:"path"`
}

type filesWritePayload struct {
	ServerID string `json:"serverId"`
	Path     string `json:"path"`
	Content  string `json:"content"`
}

type filesRenamePayload struct {
	ServerID string `json:"serverId"`
	From     string `json:"from"`
	To       string `json:"to"`
}

// --- daemon -> panel file results (correlated by Envelope.ID) ---

type fileEntry struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // "file" | "dir"
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

type filesResult struct {
	OK      bool        `json:"ok"`
	Error   string      `json:"error,omitempty"`
	Entries []fileEntry `json:"entries,omitempty"`
	Content string      `json:"content,omitempty"`
}

// newEnvelope marshals a typed payload into an Envelope of the given type.
func newEnvelope(typ string, payload any) (Envelope, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{Type: typ, Payload: raw}, nil
}
