package runconfig

import (
	"strings"
	"testing"
)

func TestNormalizeCallerRefKeepsAnOpaqueBoundedValue(t *testing.T) {
	got, err := NormalizeCallerRef("ext-7f3a.correlation")
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got != "ext-7f3a.correlation" {
		t.Fatalf("reference = %q, want the submitted value unchanged", got)
	}
}

func TestNormalizeCallerRefRejectsValuesOutsideTheBound(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{"over the byte bound", strings.Repeat("x", MaxCallerRefBytes+1)},
		{"control character", "ref\x00value"},
		{"newline", "ref\nvalue"},
		{"leading whitespace", " ref"},
		{"trailing whitespace", "ref "},
		{"invalid utf-8", "ref\xff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeCallerRef(tc.value)
			if err == nil {
				t.Fatalf("reference %q must be refused, got %q", tc.value, got)
			}
			if !strings.Contains(err.Error(), "caller_ref") {
				t.Fatalf("refusal must name caller_ref, got %v", err)
			}
		})
	}
}

func TestNormalizeCallerRefKeepsAnEmptySubmissionEmpty(t *testing.T) {
	got, err := NormalizeCallerRef("")
	if err != nil || got != "" {
		t.Fatalf("empty submission = (%q, %v), want no reference", got, err)
	}
}

func TestCallerRefDigestIdentifiesWithoutExporting(t *testing.T) {
	digest := CallerRefDigest("ext-7f3a.correlation")
	if len(digest) != 64 || digest == "ext-7f3a.correlation" {
		t.Fatalf("digest = %q, want an opaque sha256 hex", digest)
	}
	if digest != CallerRefDigest("ext-7f3a.correlation") {
		t.Fatal("the digest must be stable for the same reference")
	}
	if digest == CallerRefDigest("ext-7f3b.correlation") {
		t.Fatal("different references must not share a digest")
	}
}
