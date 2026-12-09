package middleware

import "testing"

func TestSandboxPolicyAdmitsMCPBinding(t *testing.T) {
	var nilPolicy *SandboxPolicy
	if nilPolicy.AdmitsMCPBinding("tools") {
		t.Fatal("no boundary admits anything")
	}
	policy := &SandboxPolicy{MCPBindings: []string{"fixture-tools", " other-tools "}}
	for name, want := range map[string]bool{
		"fixture-tools": true,
		"other-tools":   true,
		"unknown-tools": false,
		"":              false,
		"   ":           false,
	} {
		if got := policy.AdmitsMCPBinding(name); got != want {
			t.Fatalf("AdmitsMCPBinding(%q)=%v want %v", name, got, want)
		}
	}
	if (&SandboxPolicy{}).AdmitsMCPBinding("fixture-tools") {
		t.Fatal("a boundary with no configuration admits nothing")
	}
}
