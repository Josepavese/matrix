// Package runnotifier projects live agent thought updates into run traces.
package runnotifier

import (
	"log/slog"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/frontendevents"
	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/middleware"
)

type Notifier struct {
	store            *runtrace.Store
	runID            string
	agentID          string
	protocol         string
	activeToolCallID string
	activeTool       toolContext
	toolCalls        map[string]toolContext
	sawExplicitFinal bool
}

type toolContext struct {
	EventID                  string
	ToolID                   string
	Name                     string
	Kind                     string
	KindFromIdentity         bool
	SemanticKind             string
	Effect                   string
	SubjectKind              string
	ClassificationSource     string
	ClassificationConfidence string
	Path                     string
	Operation                string
}

func New(store *runtrace.Store, runID, agentID, protocol string) *Notifier {
	return &Notifier{store: store, runID: runID, agentID: agentID, protocol: protocol, toolCalls: map[string]toolContext{}}
}

func (n *Notifier) OnThought(update middleware.ThoughtUpdate) {
	if n == nil || n.store == nil {
		return
	}
	switch update.Type {
	case middleware.ThoughtTypeToolCall:
		n.appendToolRequested(update)
	case middleware.ThoughtTypeToolResult:
		n.appendToolResult(update)
	case middleware.ThoughtTypePermission:
		n.appendPermission(update)
	case middleware.ThoughtTypeNotice:
		n.appendStructuredProgress("agent.notice", update, "observed")
	case middleware.ThoughtTypeCompaction:
		n.appendStructuredProgress("agent.context.compaction", update, "observed")
	case middleware.ThoughtTypeSessionState:
		n.appendStructuredProgress("agent.session.state", update, "observed")
	case middleware.ThoughtTypeSubagent:
		n.appendSubagentStructured("agent.subagent.update", update, subagentUpdateKeys)
	case middleware.ThoughtTypeSessionMessage:
		n.appendSubagentStructured("agent.subagent.message", update, sessionMessageKeys)
	default:
		n.appendAgentProgress(update)
	}
}

func (n *Notifier) SetHeader(agentID, remoteSessionID string) {
	if n == nil || n.store == nil {
		return
	}
	if strings.TrimSpace(agentID) != "" {
		n.agentID = agentID
	}
	err := n.store.UpdateRun(n.runID, func(run *runtrace.Run) {
		if strings.TrimSpace(agentID) != "" {
			run.AgentID = agentID
		}
		if strings.TrimSpace(remoteSessionID) != "" {
			run.RemoteSessionID = remoteSessionID
		}
		if strings.TrimSpace(n.protocol) != "" {
			run.Protocol = n.protocol
		}
	})
	if err != nil {
		slog.Warn("failed to update run trace header metadata", "error", err, "run_id", n.runID)
	}
}

// OnTurnStopReason records what the provider said ended the turn, as the turn
// reported it. The value is never interpreted here: "end_turn" and a reason this
// build has never seen are stored the same way, and a turn that reported nothing
// appends nothing, so the terminal transition says "unreported" rather than
// inheriting an assumption.
func (n *Notifier) OnTurnStopReason(stopReason string) {
	if n == nil || n.store == nil {
		return
	}
	stopReason = strings.TrimSpace(stopReason)
	if stopReason == "" {
		return
	}
	event := n.baseEvent(runtrace.KindTurnStopReason, n.agentID, runtrace.StatusCompleted, "")
	event.Metadata[runtrace.StopReasonMetadataKey] = stopReason
	_, _ = n.store.AppendEvent(event)
}

func (n *Notifier) SetLogicalSession(logicalSessionID, workspaceID string) {
	if n == nil || n.store == nil {
		return
	}
	err := n.store.UpdateRun(n.runID, func(run *runtrace.Run) {
		if strings.TrimSpace(logicalSessionID) != "" {
			run.LogicalSessionID = strings.TrimSpace(logicalSessionID)
		}
		if strings.TrimSpace(workspaceID) != "" {
			run.WorkspaceID = strings.TrimSpace(workspaceID)
		}
	})
	if err != nil {
		slog.Warn("failed to update run logical session metadata", "error", err, "run_id", n.runID)
	}
}

func (n *Notifier) FormattedHeader() string {
	return ""
}

func (n *Notifier) append(kind, actor, status, content string) {
	content = strings.TrimSpace(content)
	event := n.baseEvent(kind, actor, status, content)
	switch kind {
	case "tool.call.requested":
		event.ToolName = inferToolName(content)
		event.ProtocolMethod = "session/update"
	case "tool.result.received":
		event.ToolName = inferToolName(content)
		event.ProtocolMethod = "session/update"
		event.ArtifactRefs = []string{"matrix://runs/" + n.runID + "/tools/" + event.Kind}
	default:
		event.ContentRef = "matrix://runs/" + n.runID + "/messages/delta"
		event.ProtocolMethod = "session/update"
	}
	_, _ = n.store.AppendEvent(event)
}

func (n *Notifier) appendAgentProgress(update middleware.ThoughtUpdate) {
	source := frontendevents.SourceUpdateType(update.Metadata, "")
	switch source {
	case "agent_thought_chunk":
		n.appendStructuredProgress("agent.thought.delta", update, "streaming")
	case "plan":
		n.appendPlan(update)
	case "usage_update":
		n.appendUsage(update)
	case "available_commands_update":
		n.appendStructuredProgress("agent.commands.updated", update, runtrace.StatusCompleted)
	case "current_mode_update", "config_option_update":
		n.appendStructuredProgress("agent.session.config.updated", update, runtrace.StatusCompleted)
	case "session_info_update":
		n.appendStructuredProgress("agent.session.info.updated", update, runtrace.StatusCompleted)
	case "agent_message_chunk", "user_message_chunk":
		n.appendMessageUpdate(update)
	default:
		n.append("agent.message.delta", n.agentID, "streaming", update.Content)
	}
}

func (n *Notifier) appendStructuredProgress(kind string, update middleware.ThoughtUpdate, status string) {
	content := strings.TrimSpace(frontendevents.FirstNonEmpty(update.Content, update.Title))
	event := n.baseEvent(kind, n.agentID, status, content)
	event.ProtocolMethod = "session/update"
	event.Summary = progressSummary(kind, update)
	event.Metadata = frontendevents.Merge(event.Metadata, map[string]interface{}{
		"source_update_type": frontendevents.SourceUpdateType(update.Metadata, ""),
		"frontend_visible":   progressFrontendVisible(kind),
	})
	event.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	_, _ = n.store.AppendEvent(event)
}

// The attribution keys each subagent-surface event carries at the top level:
// which session's transcript it belongs to, which parent owns it, and the
// structured facts the peer reported. The provider's full evidence stays in
// protocol_meta.
var (
	subagentUpdateKeys = []string{
		"session_id", "parent_session_id", "subagent_session_id", "update_kind",
		"subagent_title", "subagent_description", "subagent_state",
		"subagent_stop_reason", "subagent_error", "subagent_capabilities",
		"subagent_cwd", "subagent_additional_directories",
	}
	sessionMessageKeys = []string{
		"session_id", "parent_session_id", "message_id",
		"sender_session_id", "recipient_session_id",
		"sender_message_id", "recipient_message_id",
	}
)

// appendSubagentStructured records a subagent-surface event. The attribution
// is copied verbatim from the projection; nothing here derives meaning from
// it, and an unrecognized state or stop reason is kept as reported.
func (n *Notifier) appendSubagentStructured(kind string, update middleware.ThoughtUpdate, keys []string) {
	content := strings.TrimSpace(frontendevents.FirstNonEmpty(update.Content, update.Title))
	event := n.baseEvent(kind, n.agentID, runtrace.StatusCompleted, content)
	event.ProtocolMethod = "session/update"
	event.Metadata = frontendevents.Merge(event.Metadata, map[string]interface{}{
		"source_update_type": frontendevents.SourceUpdateType(update.Metadata, ""),
		"frontend_visible":   true,
	})
	for _, key := range keys {
		if value := update.Metadata[key]; value != nil {
			event.Metadata[key] = value
		}
	}
	event.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	_, _ = n.store.AppendEvent(event)
}

func (n *Notifier) appendPlan(update middleware.ThoughtUpdate) {
	event := n.baseEvent("agent.plan.updated", n.agentID, runtrace.StatusCompleted, update.Content)
	event.ProtocolMethod = "session/update"
	event.Summary = "Agent plan updated"
	if entries, ok := update.Metadata["plan_entries"]; ok {
		event.Outputs = map[string]interface{}{"entries": entries}
	}
	event.Metadata = frontendevents.Merge(event.Metadata, map[string]interface{}{
		"source_update_type": "plan",
		"frontend_visible":   true,
	})
	event.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	_, _ = n.store.AppendEvent(event)
}

func (n *Notifier) appendUsage(update middleware.ThoughtUpdate) {
	event := n.baseEvent("agent.usage.updated", n.agentID, runtrace.StatusCompleted, update.Content)
	event.ProtocolMethod = "session/update"
	event.Summary = "Agent usage updated"
	if usage, ok := update.Metadata["usage"]; ok {
		event.Outputs = map[string]interface{}{"usage": usage}
	}
	event.Metadata = frontendevents.Merge(event.Metadata, map[string]interface{}{
		"source_update_type": "usage_update",
		"frontend_visible":   false,
		"audit_visible":      true,
	})
	event.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	_, _ = n.store.AppendEvent(event)
}

func (n *Notifier) appendToolRequested(update middleware.ThoughtUpdate) {
	content := strings.TrimSpace(frontendevents.FirstNonEmpty(update.Content, update.Title))
	tool := frontendevents.NormalizeTool(content, update.Metadata, inferToolName(content))
	toolID := frontendevents.StableToolCallID(n.runID, tool.Name, content, update.Metadata)
	event := n.baseEvent("tool.call.requested", "agent", "pending", content)
	event.ProtocolMethod = "session/update"
	event.ToolCallID = toolID
	event.ToolName = tool.Name
	event.ToolKind = tool.Kind
	event.ToolSemanticKind = tool.SemanticKind
	event.ToolEffect = tool.Effect
	event.ToolSubjectKind = tool.SubjectKind
	event.ToolClassificationSource = tool.ClassificationSource
	event.ToolClassificationConfidence = tool.ClassificationConfidence
	event.Summary = tool.Summary
	event.Inputs = tool.Inputs
	event.Metadata = frontendevents.Merge(event.Metadata, map[string]interface{}{
		"source_update_type": frontendevents.SourceUpdateType(update.Metadata, "tool_call"),
		"frontend_visible":   true,
	})
	event.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	stored, _ := n.store.AppendEvent(event)
	n.activeToolCallID = toolID
	n.activeTool = toolContext{
		EventID:                  stored.ID,
		ToolID:                   toolID,
		Name:                     tool.Name,
		Kind:                     tool.Kind,
		KindFromIdentity:         tool.KindFromIdentity,
		SemanticKind:             tool.SemanticKind,
		Effect:                   tool.Effect,
		SubjectKind:              tool.SubjectKind,
		ClassificationSource:     tool.ClassificationSource,
		ClassificationConfidence: tool.ClassificationConfidence,
		Path:                     stringFromMap(tool.Inputs, "path"),
		Operation:                stringFromMap(tool.Inputs, "operation"),
	}
	n.toolCalls[toolID] = n.activeTool
}

func progressSummary(kind string, update middleware.ThoughtUpdate) string {
	if strings.TrimSpace(update.Title) != "" {
		return strings.TrimSpace(update.Title)
	}
	switch kind {
	case "agent.thought.delta":
		return "Agent thinking"
	case "agent.commands.updated":
		return "Agent commands updated"
	case "agent.session.config.updated":
		return "Agent session configuration updated"
	case "agent.session.info.updated":
		return "Agent session info updated"
	default:
		return "Agent progress updated"
	}
}

func progressFrontendVisible(kind string) bool {
	return kind == "agent.thought.delta" || kind == "agent.commands.updated" || kind == "agent.session.config.updated"
}

func (n *Notifier) appendToolResult(update middleware.ThoughtUpdate) {
	content := strings.TrimSpace(frontendevents.FirstNonEmpty(update.Content, update.Title))
	tool := frontendevents.NormalizeTool(content, update.Metadata, inferToolName(content))
	toolID, correlated, found := n.resultCall(tool, content, update.Metadata)
	if found {
		tool = frontendevents.InheritToolIdentity(tool, n.correlatedCall(correlated))
		tool = frontendevents.EnrichToolWithContext(tool, correlated.Path, correlated.Operation)
	}
	event := n.baseEvent("tool.result.received", "tool", tool.Status, content)
	event.ProtocolMethod = "session/update"
	event.ToolCallID = toolID
	event.ToolName = tool.Name
	event.ToolKind = tool.Kind
	event.ToolSemanticKind = tool.SemanticKind
	event.ToolEffect = tool.Effect
	event.ToolSubjectKind = tool.SubjectKind
	event.ToolClassificationSource = tool.ClassificationSource
	event.ToolClassificationConfidence = tool.ClassificationConfidence
	event.Summary = tool.Summary
	event.Inputs = tool.Inputs
	event.Outputs = tool.Outputs
	event.ArtifactRefs = tool.ArtifactRefs
	event.Metadata = frontendevents.Merge(event.Metadata, map[string]interface{}{
		"source_update_type": frontendevents.SourceUpdateType(update.Metadata, "tool_call_update"),
		"frontend_visible":   true,
	})
	event.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	if event.Status == runtrace.StatusCompleted || event.Status == runtrace.StatusFailed {
		delete(n.toolCalls, toolID)
		if n.activeTool.ToolID == toolID {
			n.activeToolCallID = ""
			n.activeTool = toolContext{}
		}
	}
	_, _ = n.store.AppendEvent(event)
}

func (n *Notifier) appendPermission(update middleware.ThoughtUpdate) {
	content := strings.TrimSpace(update.Content)
	permission := frontendevents.NormalizePermission(n.runID, content, update.Metadata)
	n.enrichActiveToolFromPermission(permission)
	requested := n.baseEvent("permission.requested", "agent", "pending", content)
	requested.ProtocolMethod = permission.ProtocolMethod
	requested.PermissionID = permission.ID
	requested.Summary = permission.RequestSummary
	requested.Inputs = permission.RequestInputs
	requested.Metadata = frontendevents.Merge(requested.Metadata, map[string]interface{}{"frontend_visible": false, "audit_visible": true})
	requested.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	_, _ = n.store.AppendEvent(requested)

	resolved := n.baseEvent("permission.resolved", "matrix", runtrace.StatusCompleted, content)
	resolved.ProtocolMethod = permission.ProtocolMethod
	resolved.PermissionID = permission.ID
	resolved.Summary = permission.ResolutionSummary
	resolved.Outputs = permission.ResolutionOutputs
	resolved.Metadata = frontendevents.Merge(resolved.Metadata, map[string]interface{}{
		"frontend_visible": false,
		"audit_visible":    true,
		"approval_mode":    permission.ApprovalMode,
	})
	resolved.ProtocolMeta = frontendevents.ProtocolMeta(update.Metadata)
	_, _ = n.store.AppendEvent(resolved)
}

func (n *Notifier) enrichActiveToolFromPermission(permission frontendevents.PermissionEvent) {
	if n.activeTool.ToolID == "" {
		return
	}
	path := frontendevents.FirstNonEmpty(n.activeTool.Path, stringFromMap(permission.RequestInputs, "path"))
	operation := frontendevents.FirstNonEmpty(n.activeTool.Operation, stringFromMap(permission.RequestInputs, "operation"))
	if operation == "" {
		operation = stringFromMap(permission.ResolutionOutputs, "operation")
	}
	if path == "" && operation == "" {
		return
	}
	n.activeTool.Path = path
	n.activeTool.Operation = operation
	n.toolCalls[n.activeTool.ToolID] = n.activeTool
	if n.activeTool.EventID == "" {
		return
	}
	event, found, err := n.store.LoadEvent(n.runID, n.activeTool.EventID)
	if err != nil || !found {
		return
	}
	tool := frontendevents.ToolEvent{
		Name:             event.ToolName,
		Kind:             event.ToolKind,
		KindFromIdentity: n.activeTool.KindFromIdentity,
		Status:           event.Status,
		Summary:          event.Summary,
		Inputs:           event.Inputs,
		Outputs:          event.Outputs,
		ArtifactRefs:     event.ArtifactRefs,
	}
	tool = frontendevents.EnrichToolWithContext(tool, path, operation)
	event.Summary = tool.Summary
	event.Inputs = tool.Inputs
	event.Outputs = tool.Outputs
	event.ArtifactRefs = tool.ArtifactRefs
	event.Metadata = frontendevents.Merge(event.Metadata, map[string]interface{}{"enriched_from_permission": true})
	_, _ = n.store.AppendEvent(event)
}

func stringFromMap(values map[string]interface{}, key string) string {
	if values == nil {
		return ""
	}
	value, _ := values[key].(string)
	return strings.TrimSpace(value)
}

func (n *Notifier) baseEvent(kind, actor, status, content string) runtrace.Event {
	return runtrace.Event{
		RunID:         n.runID,
		Kind:          kind,
		Actor:         frontendevents.FirstNonEmpty(actor, n.agentID, "agent"),
		Status:        status,
		Protocol:      n.protocol,
		ContentDigest: runtrace.DigestString(content),
		Metadata: map[string]interface{}{
			"content_length": len(content),
		},
	}
}
