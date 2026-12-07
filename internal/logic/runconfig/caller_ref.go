package runconfig

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CallerRefEnv is the per-execution environment entry the runtime owns. Matrix
// writes it on every governed local command it launches and never lets a peer
// set it, so a launcher that needs a run-bound caller reference fails closed
// when the entry is absent or empty.
const CallerRefEnv = "MATRIX_RUN_CALLER_REF"

// MaxCallerRefBytes bounds an opaque caller reference.
const MaxCallerRefBytes = 256

// NormalizeCallerRef validates the bounded opaque reference a run submitter
// supplies. Matrix never interprets it: it binds the exact bytes to the run and
// hands them to the governed launcher. An empty reference means the run
// carries none.
func NormalizeCallerRef(value string) (string, error) {
	switch {
	case value == "":
		return "", nil
	case len(value) > MaxCallerRefBytes:
		return "", fmt.Errorf("caller_ref exceeds %d bytes", MaxCallerRefBytes)
	case !utf8.ValidString(value):
		return "", errors.New("caller_ref must be valid UTF-8")
	case strings.TrimSpace(value) != value:
		return "", errors.New("caller_ref must not start or end with whitespace")
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", errors.New("caller_ref must not contain control characters")
		}
	}
	return value, nil
}

// CallerRefDigest identifies a reference in a trace without re-exporting its
// value, so an operator can correlate a run with the reference it carried.
func CallerRefDigest(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}
