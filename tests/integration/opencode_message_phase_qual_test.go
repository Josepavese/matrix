package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/onboarding"
	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/logic/session"
	"github.com/Josepavese/matrix/internal/providers/agents"
	execprov "github.com/Josepavese/matrix/internal/providers/exec"
	"github.com/Josepavese/matrix/internal/providers/matrixapi"
	"github.com/Josepavese/matrix/internal/providers/osfs"
)

// TestSmoke_OpenCodeMessagePhaseQualification is issue #35's acceptance on a
// real OpenCode ACP run: one read-only synthetic tool call followed by one
// short answer, with the message kind, phase and classification captured
// before and after the tool call, and the provider's own evidence inventoried
// verbatim from the projected events. The run-trace contract classifies only
// from explicit phase markers; this qualification records what OpenCode
// actually supplies instead of guessing.
func TestSmoke_OpenCodeMessagePhaseQualification(t *testing.T) {
	requireSmokeTest(t)
	if os.Getenv("MATRIX_OPENCODE_ACP_STDIO") != "1" {
		t.Skip("Set MATRIX_OPENCODE_ACP_STDIO=1 to run the real OpenCode ACP message-phase qualification.")
	}
	opencodePath := lookPath(t, "opencode")
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "qual-marker.txt"), []byte("qualification marker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// OpenCode selects its model from project configuration; without one its
	// built-in default may be unauthenticated or region-blocked and no turn
	// completes at all.
	model := os.Getenv("MATRIX_OPENCODE_MODEL")
	if model == "" {
		model = "deepseek/deepseek-v4-pro"
	}
	agentConfig := `{"$schema":"https://opencode.ai/config.json","model":"` + model + `","agents":{"build":{"model":"` + model + `"}}}`
	if err := os.WriteFile(filepath.Join(workspace, "opencode.json"), []byte(agentConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	// The raw ACP stream is the evidence of record: a shim records the exact
	// stdio bytes the provider exchanges, so the qualification answers what
	// OpenCode supplies instead of what our projection preserves.
	rawLog := filepath.Join(workspace, "raw-acp")
	shim := "#!/bin/sh\nexec sh -c 'tee \"$RAW_LOG.in\" | \"$OPENCODE_BIN\" acp 2>\"$RAW_LOG.err\" | tee \"$RAW_LOG.out\"'\n"
	shimPath := filepath.Join(workspace, "acp-shim")
	if err := os.WriteFile(shimPath, []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}

	store := memstore.New()
	if err := store.Set("system.configured", []byte("true")); err != nil {
		t.Fatal(err)
	}
	router := agents.NewRouter(&realAgentResolver{protocol: "stdio", bin: shimPath, env: []string{
		"OPENCODE_BIN=" + opencodePath,
		"RAW_LOG=" + rawLog,
	}})
	router.SetTrustMode(func() bool { return true })
	router.SetProcess(execprov.NewProvider())
	router.SetFS(osfs.NewFSProvider(), workspace)
	defer router.Close()
	mgr := session.NewManager(store, router, onboarding.NewWizard(onboarding.WizardDependencies{
		Storage:   store,
		Localizer: staticLocalizer{},
	}), nil)
	mux := http.NewServeMux()
	matrixapi.NewServer(mgr).WithTraceStorage(store).RegisterRoutes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	result := httpRun(t, server.URL, map[string]interface{}{
		"channel_id":     "qual.phase.channel",
		"agent_id":       "opencode",
		"workspace_path": workspace,
		"input":          "First say one short sentence about what you are about to do, then list the files in the current directory with your read-only file tool, then reply with exactly one short final sentence.",
	})
	runID, _ := result["run_id"].(string)
	output, _ := result["output"].(string)
	if runID == "" || output == "" {
		t.Fatalf("run must complete with an output, got run_id=%q output=%q", runID, output)
	}

	trace := runtrace.NewStore(store)
	events, err := trace.LoadEvents(runID, 500)
	if err != nil {
		t.Fatal(err)
	}

	// Inventory: every event in order, with the message kind, the extracted
	// phase, the classification and the provider's own evidence verbatim.
	var rows []map[string]interface{}
	finalMessages := make([]string, 0, 1)
	sawToolCall := false
	for _, event := range events {
		isTool := strings.Contains(event.Kind, "tool")
		isMessage := strings.HasPrefix(event.Kind, "agent.message")
		if !isTool && !isMessage {
			continue
		}
		if isTool {
			sawToolCall = true
		}
		raw, _ := event.ProtocolMeta["acp"].(map[string]interface{})
		var meta interface{}
		if raw != nil {
			meta = raw["_meta"]
		}
		row := map[string]interface{}{
			"sequence":       event.Sequence,
			"kind":           event.Kind,
			"phase":          metadataString(event.Metadata, "message_phase"),
			"classification": metadataString(event.Metadata, "message_classification"),
			"updateType":     metadataString(event.Metadata, "source_update_type"),
			"messageID":      metadataString(event.Metadata, "message_id"),
			"rawMeta":        meta,
		}
		if isMessage {
			row["message"] = event.Message
		}
		rows = append(rows, row)
		if event.Kind == "agent.message.final" {
			finalMessages = append(finalMessages, event.Message)
		}
	}
	encoded, _ := json.MarshalIndent(rows, "", "  ")
	t.Logf("tool_call_seen=%v events:\n%s", sawToolCall, string(encoded))

	// The raw stream: exactly what OpenCode put on the wire, chunk by chunk.
	rawEvidence := readRawMessageChunks(t, rawLog+".out")
	rawEncoded, _ := json.MarshalIndent(rawEvidence, "", "  ")
	t.Logf("raw agent_message_chunk updates:\n%s", string(rawEncoded))

	if len(rows) == 0 {
		t.Fatal("the run must project message events")
	}
	if len(finalMessages) != 1 {
		t.Fatalf("expected exactly one agent.message.final, got %d", len(finalMessages))
	}
	// The final reply is preserved byte-for-byte on its channel.
	if finalMessages[0] != output {
		t.Fatalf("final message must equal the run output byte-for-byte:\nfinal=%q\noutput=%q", finalMessages[0], output)
	}
	// Fidelity: the final message is the byte-exact accumulation of the raw
	// chunk texts. Nothing is trimmed, joined or guessed.
	var rawTexts []string
	for _, chunk := range rawEvidence {
		rawTexts = append(rawTexts, chunk.Text)
	}
	if accumulated := strings.Join(rawTexts, ""); accumulated != finalMessages[0] {
		t.Fatalf("the final message must be the byte-exact accumulation of the raw chunks:\nraw=%q\nfinal=%q", accumulated, finalMessages[0])
	}
	// No guessing: when the wire carries no phase marker, nothing may be
	// classified as progress or final. If OpenCode starts supplying one, this
	// test fails and the classification is to be taught the real marker.
	anyPhase := false
	for _, chunk := range rawEvidence {
		if chunk.MetaPhase != "" || len(chunk.MetaKeys) > 0 {
			anyPhase = true
		}
	}
	if !anyPhase {
		for _, r := range rows {
			kind, _ := r["kind"].(string)
			classification, _ := r["classification"].(string)
			if strings.HasPrefix(kind, "agent.message") && kind != "agent.message.final" && classification != "unclassified" {
				t.Fatalf("no phase marker on the wire means no classification, got %q on %+v", classification, r)
			}
		}
	}
	// The contract: classification comes only from explicit phases. Either the
	// provider supplies them and the channels separate, or every delta stays
	// unclassified - nothing is guessed from wording.
	for _, r := range rows {
		kind, _ := r["kind"].(string)
		phase, _ := r["phase"].(string)
		classification, _ := r["classification"].(string)
		if kind != "agent.message.final" && kind != "agent.message.delta" && kind != "agent.message.progress" {
			continue
		}
		if kind == "agent.message.final" {
			continue
		}
		switch classification {
		case "progress", "final", "unclassified":
		default:
			t.Fatalf("unexpected classification %q on %+v", classification, r)
		}
		if phase != "" && classification == "unclassified" {
			t.Fatalf("an explicit phase must classify: %+v", r)
		}
	}
}

func metadataString(metadata map[string]interface{}, key string) string {
	value, _ := metadata[key].(string)
	return strings.TrimSpace(value)
}

// rawChunk is one provider-side agent message chunk exactly as it appeared on
// the wire.
type rawChunk struct {
	Text      string   `json:"text"`
	MessageID string   `json:"message_id"`
	MetaKeys  []string `json:"meta_keys,omitempty"`
	MetaPhase string   `json:"meta_phase,omitempty"`
}

// readRawMessageChunks parses the recorded ACP stdio stream and returns every
// agent_message_chunk update with its raw text, message id and the full _meta
// evidence the provider supplied.
func readRawMessageChunks(t *testing.T, path string) []rawChunk {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("raw stream: %v", err)
	}
	var chunks []rawChunk
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "session/update") {
			continue
		}
		var envelope struct {
			Method string `json:"method"`
			Params struct {
				Update struct {
					SessionUpdate string `json:"sessionUpdate"`
					MessageID     string `json:"messageId"`
					Content       struct {
						Text string `json:"text"`
					} `json:"content"`
					Meta map[string]interface{} `json:"_meta"`
				} `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &envelope) != nil {
			continue
		}
		if envelope.Params.Update.SessionUpdate != "agent_message_chunk" {
			continue
		}
		chunk := rawChunk{Text: envelope.Params.Update.Content.Text, MessageID: envelope.Params.Update.MessageID}
		for key, value := range envelope.Params.Update.Meta {
			chunk.MetaKeys = append(chunk.MetaKeys, key)
			switch typed := value.(type) {
			case string:
				if strings.Contains(strings.ToLower(key), "phase") {
					chunk.MetaPhase = typed
				}
			case map[string]interface{}:
				for subKey, subValue := range typed {
					if text, ok := subValue.(string); ok && strings.Contains(strings.ToLower(subKey), "phase") {
						chunk.MetaPhase = key + "." + subKey + "=" + text
					}
				}
			}
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}
