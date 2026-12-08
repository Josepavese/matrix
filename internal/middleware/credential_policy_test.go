package middleware

import "testing"

func TestCredentialEnvPolicy(t *testing.T) {
	empty, err := ParseCredentialEnvPolicy("")
	if err != nil || !empty.Empty() {
		t.Fatalf("empty input pins nothing: %v", err)
	}
	if empty.Allows("DEEPSEEK_API_KEY_FILE") {
		t.Fatal("no pin means nothing is delivered")
	}

	policy, err := ParseCredentialEnvPolicy(`["DEEPSEEK_API_KEY_FILE", "OPENAI_API_KEY_FILE", "DEEPSEEK_API_KEY_FILE"]`)
	if err != nil {
		t.Fatal(err)
	}
	if !policy.Allows("DEEPSEEK_API_KEY_FILE") || !policy.Allows("OPENAI_API_KEY_FILE") {
		t.Fatal("pinned names must be allowed")
	}
	if policy.Allows("OTHER_FILE") || policy.Allows("") {
		t.Fatal("unpinned names must be denied")
	}

	for _, invalid := range []string{
		`{}`, `"DEEPSEEK_API_KEY_FILE"`, `[1]`, `[""]`, `["WITH SPACE"]`, `["WITH=EQ"]`, `["WITH\x00NUL"]`, `["A"`,
	} {
		if _, err := ParseCredentialEnvPolicy(invalid); err == nil {
			t.Fatalf("invalid policy %s must be refused", invalid)
		}
	}
}
