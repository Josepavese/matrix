package middleware

// SessionActionError is the typed failure carried by a session action result.
type SessionActionError struct {
	Code    string            `json:"code,omitempty"`
	Message string            `json:"message,omitempty"`
	Target  string            `json:"target,omitempty"`
	Details map[string]string `json:"details,omitempty"`
}
