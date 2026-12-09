package runtrace

import (
	"encoding/json"
	"strings"
	"time"
)

// The bounded projection of an event feed: identity, cursor and typed
// attribution survive; large diagnostic payloads are replaced by their byte
// accounting. The documented content reference and digest preserve access to
// the full content, and the default feed remains the diagnostic surface.

const (
	// MaxBoundedTextBytes caps one retained text field in the projection.
	MaxBoundedTextBytes = 4096
	// MaxBoundedScalarBytes caps one retained metadata value in the projection.
	MaxBoundedScalarBytes = 256
	// MaxBoundedEventBytes is the documented ceiling of one projected event.
	MaxBoundedEventBytes = 16384
)

// BoundedEvent is the byte-bounded projection of one event.
type BoundedEvent struct {
	ID       string `json:"id"`
	RunID    string `json:"run_id"`
	Sequence int    `json:"sequence,omitempty"`
	Kind     string `json:"kind"`
	Actor    string `json:"actor"`
	Status   string `json:"status,omitempty"`
	// StopReason is retained so a consumer reading only the bounded feed can
	// still see how the turn ended.
	StopReason                   string            `json:"stop_reason,omitempty"`
	Timestamp                    time.Time         `json:"timestamp"`
	Protocol                     string            `json:"protocol,omitempty"`
	ProtocolMethod               string            `json:"protocol_method,omitempty"`
	ToolCallID                   string            `json:"tool_call_id,omitempty"`
	ToolName                     string            `json:"tool_name,omitempty"`
	ToolKind                     string            `json:"tool_kind,omitempty"`
	ToolSemanticKind             string            `json:"tool_semantic_kind,omitempty"`
	ToolEffect                   string            `json:"tool_effect,omitempty"`
	ToolSubjectKind              string            `json:"tool_subject_kind,omitempty"`
	ToolClassificationSource     string            `json:"tool_classification_source,omitempty"`
	ToolClassificationConfidence string            `json:"tool_classification_confidence,omitempty"`
	PermissionID                 string            `json:"permission_id,omitempty"`
	DecisionID                   string            `json:"decision_id,omitempty"`
	SidecarProvider              string            `json:"sidecar_provider,omitempty"`
	SidecarID                    string            `json:"sidecar_id,omitempty"`
	SidecarVisibility            string            `json:"sidecar_visibility,omitempty"`
	Summary                      string            `json:"summary,omitempty"`
	Message                      string            `json:"message,omitempty"`
	ContentRef                   string            `json:"content_ref,omitempty"`
	ContentDigest                string            `json:"content_digest,omitempty"`
	ArtifactRefs                 []string          `json:"artifact_refs,omitempty"`
	Attribution                  map[string]string `json:"attribution,omitempty"`
	// OmittedBytes accounts for everything the projection dropped: the
	// diagnostic payloads and the parts of retained texts beyond the cap.
	OmittedBytes int `json:"omitted_bytes"`
}

// Bounded projects one event into the byte-bounded representation. The
// projection is deterministic: the same event always yields the same bytes.
func (e Event) Bounded() BoundedEvent {
	out := BoundedEvent{
		ID: e.ID, RunID: e.RunID, Sequence: e.Sequence, Kind: e.Kind, Actor: e.Actor,
		Status: e.Status, StopReason: e.StopReason, Timestamp: e.Timestamp,
		Protocol: e.Protocol, ProtocolMethod: e.ProtocolMethod,
		ToolCallID: e.ToolCallID, ToolName: e.ToolName, ToolKind: e.ToolKind,
		ToolSemanticKind: e.ToolSemanticKind, ToolEffect: e.ToolEffect,
		ToolSubjectKind:              e.ToolSubjectKind,
		ToolClassificationSource:     e.ToolClassificationSource,
		ToolClassificationConfidence: e.ToolClassificationConfidence,
		PermissionID:                 e.PermissionID,
		DecisionID:                   e.DecisionID,
		SidecarProvider:              e.SidecarProvider, SidecarID: e.SidecarID,
		SidecarVisibility: e.SidecarVisibility,
		ContentRef:        e.ContentRef, ContentDigest: e.ContentDigest,
		ArtifactRefs: e.ArtifactRefs,
	}
	out.OmittedBytes += payloadBytes(e.ProtocolMeta) + payloadBytes(e.Inputs) + payloadBytes(e.Outputs)
	out.Summary, out.OmittedBytes = boundedText(e.Summary, out.OmittedBytes)
	out.Message, out.OmittedBytes = boundedText(e.Message, out.OmittedBytes)
	out.Attribution, out.OmittedBytes = boundedMetadata(e.Metadata, out.OmittedBytes)
	return out
}

// boundedText caps one retained text field, accounting the dropped tail.
func boundedText(text string, omitted int) (string, int) {
	if len(text) <= MaxBoundedTextBytes {
		return text, omitted
	}
	return text[:MaxBoundedTextBytes], omitted + len(text) - MaxBoundedTextBytes
}

// boundedMetadata retains the small scalar values - the typed attribution -
// and accounts for everything else.
func boundedMetadata(meta map[string]interface{}, omitted int) (map[string]string, int) {
	if len(meta) == 0 {
		return nil, omitted
	}
	out := make(map[string]string, len(meta))
	for key, value := range meta {
		encoded, err := json.Marshal(value)
		if err != nil || len(encoded) > MaxBoundedScalarBytes {
			omitted += len(encoded)
			continue
		}
		if text, ok := value.(string); ok {
			out[key] = text
			continue
		}
		out[key] = strings.TrimSpace(string(encoded))
	}
	if len(out) == 0 {
		return nil, omitted
	}
	return out, omitted
}

// payloadBytes measures what a dropped diagnostic payload would have carried.
func payloadBytes(value interface{}) int {
	if value == nil {
		return 0
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return 0
	}
	return len(encoded)
}
