package agents

import (
	"context"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/runconfig"
)

// turnBinding is the runtime-owned execution context of one in-flight turn.
// callerRef is the opaque reference the run submitter supplied; it never
// reaches the model, the prompt or the command arguments.
type turnBinding struct {
	ctx       context.Context
	callerRef string
}

// BindTurnContext records the context and the run-bound caller reference of the
// turn currently running on the given remote session. Turns on different
// sessions may overlap, so the binding is per session; beginPrompt guarantees
// at most one turn per session.
func (h *defaultRequestHandler) BindTurnContext(ctx context.Context, sessionID, callerRef string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || ctx == nil {
		return
	}
	// The binding boundary is where an invalid reference fails closed: the
	// governed launcher then sees no context instead of an unvalidated one.
	callerRef, _ = runconfig.NormalizeCallerRef(callerRef)
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	if h.turns == nil {
		h.turns = map[string]turnBinding{}
	}
	h.turns[sessionID] = turnBinding{ctx: ctx, callerRef: callerRef}
}

// ClearTurnContext drops the binding once the turn finished, so requests that
// arrive between turns fall back to the connection context and carry no caller
// reference.
func (h *defaultRequestHandler) ClearTurnContext(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	delete(h.turns, sessionID)
}

// turnContextFor returns the in-flight turn context for a session, falling back
// to the connection context when no turn is bound.
func (h *defaultRequestHandler) turnContextFor(fallback context.Context, sessionID string) context.Context {
	if binding, ok := h.turnBindingFor(sessionID); ok && binding.ctx != nil {
		return binding.ctx
	}
	return fallback
}

func (h *defaultRequestHandler) turnBindingFor(sessionID string) (turnBinding, bool) {
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	binding, ok := h.turns[strings.TrimSpace(sessionID)]
	return binding, ok
}

// callerRefFor returns the caller reference of the turn in flight on a session.
// No turn, a finished turn, an unknown session and a reference that fails
// validation all yield an empty value, so the governed launcher fails closed
// instead of inheriting another run's context.
func (h *defaultRequestHandler) callerRefFor(sessionID string) string {
	binding, _ := h.turnBindingFor(sessionID)
	return binding.callerRef
}

// bindTurnContext binds the turn's execution context to its remote session and
// returns the idempotent function that drops the binding again.
func bindTurnContext(ctx context.Context, handler *defaultRequestHandler, remoteSessionID, callerRef string) func() {
	if handler == nil {
		return func() {}
	}
	handler.BindTurnContext(ctx, remoteSessionID, callerRef)
	return func() { handler.ClearTurnContext(remoteSessionID) }
}
