package agents

import (
	"context"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"
)

type sessionMetadataACPClient struct {
	*pagedListACPClient
	optionsReq  []acpSessionOptionsRequest
	optionsResp *acpSessionOptionsResponse
	titleReq    []acpSetSessionTitleRequest
	titleResp   string
}

func (c *sessionMetadataACPClient) SessionOptions(_ context.Context, req acpSessionOptionsRequest) (*acpSessionOptionsResponse, error) {
	c.optionsReq = append(c.optionsReq, req)
	if c.optionsResp != nil {
		return c.optionsResp, nil
	}
	return &acpSessionOptionsResponse{}, nil
}

func (c *sessionMetadataACPClient) SetSessionTitle(_ context.Context, req acpSetSessionTitleRequest) (*acpSetSessionTitleResponse, error) {
	c.titleReq = append(c.titleReq, req)
	title := c.titleResp
	if title == "" {
		title = req.Title
	}
	return &acpSetSessionTitleResponse{Title: title}, nil
}

func TestACPSessionCapabilitiesExposeOptionsTitleAndInfoUpdate(t *testing.T) {
	object := map[string]interface{}{}
	resp := &acpInitializeResponse{
		ProtocolVersion: 1,
		Capabilities: map[string]interface{}{
			"sessionCapabilities": map[string]interface{}{"options": object, "title": object},
		},
	}
	caps := acpSessionCapabilities(resp)
	if !caps.Options || !caps.Title || !caps.InfoUpdate {
		t.Fatalf("expected options, title and info_update: %#v", caps)
	}
	if !caps.Details["options"].Supported || caps.Details["options"].Stability != "stable" {
		t.Fatalf("options descriptor = %#v", caps.Details["options"])
	}
	if !caps.Details["title"].Supported || caps.Details["title"].Stability != "stable" {
		t.Fatalf("title descriptor = %#v", caps.Details["title"])
	}
	client := &acpConversationClient{sessionCapabilities: caps}
	operations := client.protocolOperations(false, acpCapabilityForGeneration(false))
	for _, name := range []string{"session/options", "session/set_title"} {
		if !operations[name].Supported || operations[name].Stability != "stable" {
			t.Fatalf("%s descriptor = %#v", name, operations[name])
		}
	}
}

func TestSetRemoteSessionTitleUsesStableSurfaceAndRequiresCapability(t *testing.T) {
	fake := &sessionMetadataACPClient{
		pagedListACPClient: &pagedListACPClient{ctx: context.Background()},
		titleResp:          "Stored title",
	}
	client := &acpConversationClient{
		client:              fake,
		sessionCapabilities: middleware.ConversationSessionCapabilities{Title: true},
	}
	stored, err := client.SetRemoteSessionTitle(context.Background(), "sess-1", "  Requested title  ")
	if err != nil {
		t.Fatalf("set title: %v", err)
	}
	if stored != "Stored title" {
		t.Fatalf("stored title = %q", stored)
	}
	if len(fake.titleReq) != 1 || fake.titleReq[0].SessionID != "sess-1" ||
		fake.titleReq[0].Title != "  Requested title  " {
		t.Fatalf("set title request = %#v", fake.titleReq)
	}
	unsupported := &acpConversationClient{client: fake}
	if _, err := unsupported.SetRemoteSessionTitle(context.Background(), "sess-1", "Title"); err == nil {
		t.Fatalf("title must be capability-gated")
	}
	if len(fake.titleReq) != 1 {
		t.Fatalf("unsupported call reached the wire")
	}
}

func TestSessionOptionsMapsSnapshotAndPassesWorkspace(t *testing.T) {
	fake := &sessionMetadataACPClient{
		pagedListACPClient: &pagedListACPClient{ctx: context.Background()},
		optionsResp: &acpSessionOptionsResponse{
			Modes: &acpSessionModeState{
				CurrentModeID:  "code",
				AvailableModes: []acpSessionMode{{ID: "code", Name: "Code"}},
			},
			ConfigOptions: []acpConfigOption{{
				ID: "model", Name: "Model", Type: "select", Current: "mock-model",
				Options: []acpConfigOptionValue{{ID: "mock-model", Name: "Mock Model"}},
			}},
		},
	}
	client := &acpConversationClient{
		client: fake,
		cwd:    "/workspace",
		sessionCapabilities: middleware.ConversationSessionCapabilities{
			Options: true, AdditionalDirectories: true,
		},
	}
	snapshot, err := client.SessionOptions(context.Background(), middleware.SessionOptionsRequest{
		WorkspacePath:         "/workspace",
		AdditionalDirectories: []string{"/workspace/lib"},
		RemoteSessionID:       "sess-1",
	})
	if err != nil {
		t.Fatalf("session/options: %v", err)
	}
	if snapshot.Modes == nil || snapshot.Modes.CurrentModeID != "code" ||
		len(snapshot.ConfigOptions) != 1 || snapshot.ConfigOptions[0].Current != "mock-model" ||
		snapshot.ConfigOptions[0].Options[0].ID != "mock-model" {
		t.Fatalf("snapshot = %#v", snapshot)
	}
	if len(fake.optionsReq) != 1 || fake.optionsReq[0].Cwd != "/workspace" ||
		len(fake.optionsReq[0].AdditionalDirectories) != 1 ||
		fake.optionsReq[0].AdditionalDirectories[0] != "/workspace/lib" ||
		fake.optionsReq[0].SessionID != "sess-1" {
		t.Fatalf("scoped request = %#v", fake.optionsReq)
	}
	unsupported := &acpConversationClient{client: fake, cwd: "/workspace"}
	if _, err := unsupported.SessionOptions(context.Background(), middleware.SessionOptionsRequest{}); err == nil {
		t.Fatalf("session/options must be capability-gated")
	}
}

func TestSessionInfoUpdateAppliesToBothGenerations(t *testing.T) {
	for _, version := range []int{1, 2} {
		observer := &simpleObserver{version: version}
		observer.applySessionInfoPatch(acpSessionUpdate{
			SessionUpdate: "session_info_update",
			TitleSet:      true,
			Title:         "Mirrored title",
		})
		if observer.metadata.Title != "Mirrored title" || observer.metadata.SessionPatch == nil ||
			observer.metadata.SessionPatch.Title == nil ||
			*observer.metadata.SessionPatch.Title != "Mirrored title" {
			t.Fatalf("v%d session_info_update was dropped: %#v", version, observer.metadata)
		}
	}
}
