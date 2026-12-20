package zedacp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStdioServerShapeFollowsTheNegotiatedGeneration(t *testing.T) {
	server := McpServerConfig{Name: "fixture", Type: "stdio", Command: "mcp-fixture", Args: []string{"stdio"}}
	v1, err := json.Marshal(shapeMCPServers([]McpServerConfig{server}, 1)[0])
	if err != nil {
		t.Fatal(err)
	}
	v2, err := json.Marshal(shapeMCPServers([]McpServerConfig{server}, 2)[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(v1), `"type"`) {
		t.Fatalf("generation 1 omits the stdio type, got %s", v1)
	}
	if !strings.Contains(string(v2), `"type":"stdio"`) {
		t.Fatalf("generation 2 names the stdio transport, got %s", v2)
	}
}
