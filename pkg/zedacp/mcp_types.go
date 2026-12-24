package zedacp

import (
	"encoding/json"
	"fmt"
)

type NewSessionRequest struct {
	ClientTitle           string                       `json:"clientTitle,omitempty"`
	Cwd                   string                       `json:"cwd"`
	AdditionalDirectories []string                     `json:"additionalDirectories,omitempty"`
	McpServers            []McpServerConfig            `json:"mcpServers"`
	Tools                 []Tool                       `json:"tools,omitempty"`
	SystemPrompt          *SystemPrompt                `json:"systemPrompt,omitempty"`
	ConfigOptions         []InitialSessionConfigOption `json:"configOptions,omitempty"`
	Meta                  map[string]interface{}       `json:"_meta,omitempty"`
}

func (r NewSessionRequest) MarshalJSON() ([]byte, error) {
	type wireRequest NewSessionRequest
	out := wireRequest(r)
	out.McpServers = nonNil(r.McpServers)
	return json.Marshal(out)
}

type McpServerConfig struct {
	Name    string   `json:"name"`
	Type    string   `json:"type,omitempty"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []EnvVar `json:"env,omitempty"`
	URL     string   `json:"url,omitempty"`
	Headers []Header `json:"headers,omitempty"`
	// ProtocolVersion is the negotiated ACP generation this server is shaped
	// for, filled by the client before the request goes out. Generation 2
	// names the stdio transport in the type field - its session setup is a
	// tagged enum - while generation 1 leaves the field out, where stdio is
	// the absence of an http or sse type.
	ProtocolVersion int `json:"-"`
}

func (c McpServerConfig) MarshalJSON() ([]byte, error) {
	out := map[string]interface{}{"name": c.Name}
	switch c.Type {
	case "http", "sse":
		out["type"] = c.Type
		out["url"] = c.URL
		out["headers"] = nonNil(c.Headers)
	case "", "stdio":
		if c.ProtocolVersion >= 2 {
			out["type"] = "stdio"
		}
		out["command"] = c.Command
		out["args"] = nonNil(c.Args)
		out["env"] = nonNil(c.Env)
	default:
		return nil, fmt.Errorf("unsupported ACP MCP transport %q", c.Type)
	}
	return json.Marshal(out)
}

// shapeMCPServers stamps the negotiated generation on every server, so each
// one is serialized in the shape its protocol version defines.
func shapeMCPServers(servers []McpServerConfig, version int) []McpServerConfig {
	for i := range servers {
		servers[i].ProtocolVersion = version
	}
	return servers
}

// nonNil emits an empty slice where a nil one was supplied, because these
// fields are required on the wire in both generations: an absent array is not
// the same as an empty one to the agents that read them.
func nonNil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Tool struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}
