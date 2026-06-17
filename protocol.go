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

// newEnvelope marshals a typed payload into an Envelope of the given type.
func newEnvelope(typ string, payload any) (Envelope, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{Type: typ, Payload: raw}, nil
}
