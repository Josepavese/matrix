package zedacp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionSurfaceResolvesOptionsAndTitle(t *testing.T) {
	object := map[string]interface{}{}
	v1 := &InitializeResponse{
		ProtocolVersion: ProtocolVersionV1,
		Capabilities: map[string]interface{}{
			"sessionCapabilities": map[string]interface{}{"options": object, "title": object},
		},
	}
	if got := v1.SessionSurface(); !got.Options || !got.Title || got.Fork {
		t.Fatalf("v1 options/title surface = %+v", got)
	}
	v2 := &InitializeResponse{
		ProtocolVersion: ProtocolVersionV2,
		Capabilities: map[string]interface{}{
			"session": map[string]interface{}{"options": object, "title": object},
		},
	}
	got := v2.SessionSurface()
	if !got.Options || !got.Title || !got.List || !got.Resume || !got.Close {
		t.Fatalf("v2 options/title surface = %+v", got)
	}
}

func TestClientSessionOptionsAndSetTitleUseStableMethods(t *testing.T) {
	transport := newMethodRecordingTransport(t, map[string]json.RawMessage{
		"session/options": json.RawMessage(`{
			"modes": {"currentModeId": "code", "availableModes": [{"id":"code","name":"Code"}]},
			"configOptions": [{"id":"model","name":"Model","type":"select","currentValue":"mock-model",
				"options":[{"value":"mock-model","name":"Mock Model"}]}]
		}`),
		"session/set_title": json.RawMessage(`{"title":"Focused work"}`),
	})
	client := NewClient(context.Background(), transport)
	defer client.Close()

	options, err := client.SessionOptions(context.Background(), SessionOptionsRequest{
		Cwd:                   "/workspace/main",
		AdditionalDirectories: []string{"/workspace/lib"},
		SessionID:             "sess-1",
	})
	if err != nil {
		t.Fatalf("session/options: %v", err)
	}
	if options.Modes == nil || options.Modes.CurrentModeID != "code" ||
		len(options.ConfigOptions) != 1 || options.ConfigOptions[0].Current != "mock-model" {
		t.Fatalf("unexpected options response: %#v", options)
	}
	title, err := client.SetSessionTitle(context.Background(), SetSessionTitleRequest{
		SessionID: "sess-1",
		Title:     "  Focused work  ",
	})
	if err != nil {
		t.Fatalf("session/set_title: %v", err)
	}
	if title.Title != "Focused work" {
		t.Fatalf("unexpected stored title: %#v", title)
	}

	sentOptions := transport.sentForMethod("session/options")
	for _, want := range [][]byte{
		[]byte(`"cwd":"/workspace/main"`),
		[]byte(`"additionalDirectories":["/workspace/lib"]`),
		[]byte(`"sessionId":"sess-1"`),
	} {
		if !bytes.Contains(sentOptions, want) {
			t.Fatalf("session/options params missing %s: %s", want, sentOptions)
		}
	}
	sentTitle := transport.sentForMethod("session/set_title")
	var request struct {
		Method string `json:"method"`
		Params struct {
			SessionID string `json:"sessionId"`
			Title     string `json:"title"`
		} `json:"params"`
	}
	if err := json.Unmarshal(sentTitle, &request); err != nil {
		t.Fatalf("decode set_title request: %v", err)
	}
	if request.Method != "session/set_title" || request.Params.SessionID != "sess-1" ||
		request.Params.Title != "  Focused work  " {
		t.Fatalf("unexpected set_title request: %#v", request)
	}
}

func TestClientSessionOptionsAndTitleRejectInvalidInputs(t *testing.T) {
	client := NewClient(context.Background(), newMethodRecordingTransport(t, nil))
	defer client.Close()
	if _, err := client.SessionOptions(context.Background(), SessionOptionsRequest{}); err == nil ||
		!strings.Contains(err.Error(), "cwd") {
		t.Fatalf("expected missing cwd error, got %v", err)
	}
	if _, err := client.SetSessionTitle(context.Background(), SetSessionTitleRequest{SessionID: "s", Title: "  "}); err == nil {
		t.Fatalf("expected empty title error")
	}
	if _, err := client.SetSessionTitle(context.Background(), SetSessionTitleRequest{Title: "Title"}); err == nil {
		t.Fatalf("expected missing session id error")
	}
}

func TestInitialConfigOptionsShapeAndValidation(t *testing.T) {
	transport := newMethodRecordingTransport(t, map[string]json.RawMessage{
		"session/new": json.RawMessage(`{"sessionId":"sess-new"}`),
	})
	client := NewClient(context.Background(), transport)
	defer client.Close()
	req := NewSessionRequest{
		Cwd:        "/workspace/main",
		McpServers: []McpServerConfig{},
		ConfigOptions: []InitialSessionConfigOption{
			{ConfigID: "mode", Value: "build"},
			{ConfigID: "fast", Type: "boolean", Value: true},
		},
	}
	if _, err := client.NewSession(context.Background(), req); err != nil {
		t.Fatalf("new session with configOptions: %v", err)
	}
	sent := transport.sentForMethod("session/new")
	for _, want := range []string{
		`"configOptions":[{"configId":"mode","value":"build"},{"configId":"fast","type":"boolean","value":true}]`,
	} {
		if !bytes.Contains(sent, []byte(want)) {
			t.Fatalf("session/new params missing %s: %s", want, sent)
		}
	}
	for name, request := range map[string]NewSessionRequest{
		"duplicate": {Cwd: "/w", ConfigOptions: []InitialSessionConfigOption{
			{ConfigID: "mode", Value: "a"}, {ConfigID: "mode", Value: "b"},
		}},
		"empty id": {Cwd: "/w", ConfigOptions: []InitialSessionConfigOption{{Value: "a"}}},
		"bad boolean": {Cwd: "/w", ConfigOptions: []InitialSessionConfigOption{
			{ConfigID: "fast", Type: "boolean", Value: "true"},
		}},
	} {
		if _, err := client.NewSession(context.Background(), request); err == nil {
			t.Fatalf("%s initial config options must fail validation", name)
		}
	}
}
