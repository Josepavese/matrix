package agents

import (
	"context"
	"fmt"

	"github.com/Josepavese/matrix/internal/middleware"
)

func (r *Router) SetAgentSessionTitle(ctx context.Context, agentID, remoteSessionID, title string) (string, error) {
	client, err := r.getOrCreateSessionControlClient(ctx, agentID)
	if err != nil {
		return "", err
	}
	titler, ok := client.(middleware.ConversationSessionTitler)
	if !ok {
		return "", fmt.Errorf("agent %s does not expose remote session titles", agentID)
	}
	return titler.SetRemoteSessionTitle(ctx, remoteSessionID, title)
}

func (r *Router) AgentSessionOptions(ctx context.Context, agentID, workspacePath string, req middleware.SessionOptionsRequest) (*middleware.SessionOptionsSnapshot, error) {
	client, err := r.getOrCreateSessionControlClientForWorkspace(ctx, agentID, workspacePath)
	if err != nil {
		return nil, err
	}
	reader, ok := client.(middleware.ConversationSessionOptionReader)
	if !ok {
		return nil, fmt.Errorf("agent %s does not expose remote session options", agentID)
	}
	return reader.SessionOptions(ctx, req)
}
