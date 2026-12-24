package agents

import (
	"context"
	"fmt"
	"strings"

	"github.com/Josepavese/matrix/internal/middleware"
)

// SetRemoteSessionTitle stores a remote title through the stable
// session/set_title surface. The provider owns normalization and the returned
// title is what Matrix mirrors locally.
func (c *acpConversationClient) SetRemoteSessionTitle(ctx context.Context, remoteSessionID, title string) (string, error) {
	if !c.sessionCapabilities.Title {
		return "", fmt.Errorf("ACP agent does not advertise sessionCapabilities.title")
	}
	remoteSessionID = strings.TrimSpace(remoteSessionID)
	if remoteSessionID == "" {
		return "", fmt.Errorf("remote session ID is required")
	}
	if strings.TrimSpace(title) == "" {
		return "", fmt.Errorf("session title must not be empty")
	}
	var stored string
	err := c.withAuthenticationRetry(ctx, func() error {
		resp, err := c.currentACPClient().SetSessionTitle(ctx, acpSetSessionTitleRequest{
			SessionID: remoteSessionID,
			Title:     title,
		})
		if err != nil {
			return err
		}
		if resp == nil || strings.TrimSpace(resp.Title) == "" {
			return fmt.Errorf("ACP session/set_title response omitted the stored title")
		}
		stored = resp.Title
		return nil
	})
	return stored, err
}

// SessionOptions returns the option snapshot a session would start with. It is
// read-only and never creates or resumes a session.
func (c *acpConversationClient) SessionOptions(ctx context.Context, req middleware.SessionOptionsRequest) (*middleware.SessionOptionsSnapshot, error) {
	if !c.sessionCapabilities.Options {
		return nil, fmt.Errorf("ACP agent does not advertise sessionCapabilities.options")
	}
	workspace := strings.TrimSpace(req.WorkspacePath)
	if workspace == "" {
		workspace = c.cwd
	}
	if workspace == "" {
		return nil, fmt.Errorf("workspace path is required for session/options")
	}
	cwd, err := c.sandboxWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	directories, err := c.additionalDirectories(req.AdditionalDirectories)
	if err != nil {
		return nil, err
	}
	var snapshot *middleware.SessionOptionsSnapshot
	err = c.withAuthenticationRetry(ctx, func() error {
		resp, err := c.currentACPClient().SessionOptions(ctx, acpSessionOptionsRequest{
			Cwd:                   cwd,
			AdditionalDirectories: directories,
			SessionID:             strings.TrimSpace(req.RemoteSessionID),
		})
		if err != nil {
			return err
		}
		if resp == nil {
			return fmt.Errorf("ACP session/options returned an empty response")
		}
		state := &middleware.NewSessionResponse{}
		applyZedACPSessionState(state, resp.Modes, resp.ConfigOptions)
		snapshot = &middleware.SessionOptionsSnapshot{Modes: state.Modes, ConfigOptions: state.ConfigOptions}
		return nil
	})
	return snapshot, err
}

var _ middleware.ConversationSessionTitler = (*acpConversationClient)(nil)
var _ middleware.ConversationSessionOptionReader = (*acpConversationClient)(nil)
