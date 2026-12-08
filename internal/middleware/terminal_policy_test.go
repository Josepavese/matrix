package middleware

import (
	"strings"
	"testing"
)

const pinnedTasksLauncher = "/opt/matrix-launchers/tasks-broker"

func TestTerminalLauncherPolicyAllowsOnlyPinnedAbsolutePaths(t *testing.T) {
	policy, err := ParseTerminalLauncherPolicy(`["/opt/matrix-launchers/tasks-broker", "/opt/matrix-launchers/deploy-broker"]`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, allowed := range []string{pinnedTasksLauncher, "/opt/matrix-launchers/deploy-broker"} {
		if !policy.Allows(allowed) {
			t.Fatalf("pinned launcher %q must be allowed", allowed)
		}
	}
	for _, denied := range []string{
		"",
		pinnedTasksLauncher + "/.",
		"/opt/matrix-launchers/./tasks-broker",
		"/opt/matrix-launchers/sub/../tasks-broker",
		"/opt/matrix-launchers//tasks-broker",
		" tasks-broker-path-with-space " + pinnedTasksLauncher,
		"tasks-broker",
		"./tasks-broker",
		"/usr/bin/sh",
		"/bin/sh",
		"/opt/matrix-launchers/tasks-broker-evil",
		"/opt/matrix-launchers/tasks-broker/../tasks-broker-evil",
		"/opt/matrix-launchers/link-to-tasks-broker",
	} {
		if policy.Allows(denied) {
			t.Fatalf("unpinned command %q must be denied", denied)
		}
	}
}

// overThePinBound builds one more distinct pin than the policy accepts.
func overThePinBound() string {
	entries := make([]string, 0, MaxTerminalLaunchers+1)
	for i := 0; i <= MaxTerminalLaunchers; i++ {
		entries = append(entries, `"/opt/launchers/`+strings.Repeat("x", i+1)+`"`)
	}
	return "[" + strings.Join(entries, ",") + "]"
}

func TestTerminalLauncherPolicyRejectsValuesThatAreNotExactPins(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{"not json", "tasks-broker"},
		{"object instead of array", `{"path": "/opt/tasks-broker"}`},
		{"bare name", `["tasks-broker"]`},
		{"relative path", `["./tasks-broker"]`},
		{"traversal spelling", `["/opt/../etc/passwd"]`},
		{"non-canonical spelling", `["/opt//tasks-broker"]`},
		{"empty entry", `[""]`},
		{"nul byte", `["/opt/tasks\u0000broker"]`},
		{"over the pin bound", overThePinBound()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := ParseTerminalLauncherPolicy(tc.value)
			if err == nil {
				t.Fatalf("configuration %s must be refused, got %+v", tc.value, policy)
			}
		})
	}
}

func TestTerminalLauncherPolicyWithNoConfigurationDeniesEverything(t *testing.T) {
	for _, raw := range []string{"", "   ", `[]`} {
		policy, err := ParseTerminalLauncherPolicy(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if !policy.Empty() || policy.Allows(pinnedTasksLauncher) {
			t.Fatalf("configuration %q pins nothing and must deny every command", raw)
		}
	}
}

func TestTerminalLauncherPolicyDeduplicatesPins(t *testing.T) {
	policy, err := ParseTerminalLauncherPolicy(`["/opt/tasks-broker", "/opt/tasks-broker"]`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if policy.Empty() || !policy.Allows("/opt/tasks-broker") {
		t.Fatal("a duplicated pin must deduplicate to one allowed launcher")
	}
}

func TestTerminalLauncherPolicyMatchesStructuredCommandLines(t *testing.T) {
	policy, err := ParseTerminalLauncherPolicy(`["/opt/matrix-launchers/tasks-broker"]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []string{
		pinnedTasksLauncher,
		pinnedTasksLauncher + " --run-broker-call",
		pinnedTasksLauncher + " tasks list --json",
		pinnedTasksLauncher + "\t--flag",
		"  " + pinnedTasksLauncher + " --flag  ",
	} {
		if !policy.AllowsCommandLine(allowed) {
			t.Fatalf("command line %q must match the pin", allowed)
		}
	}
	for _, denied := range []string{
		"",
		"   ",
		"/bin/sh -c 'tasks list'",
		pinnedTasksLauncher + "2",
		pinnedTasksLauncher + "-evil --flag",
		pinnedTasksLauncher + "/../tasks-broker-evil",
		`"` + pinnedTasksLauncher + `" --flag`,
		"/opt/matrix-launchers/./tasks-broker --flag",
	} {
		if policy.AllowsCommandLine(denied) {
			t.Fatalf("command line %q must not match the pin", denied)
		}
	}
	empty, err := ParseTerminalLauncherPolicy("")
	if err != nil {
		t.Fatal(err)
	}
	if empty.AllowsCommandLine(pinnedTasksLauncher + " --flag") {
		t.Fatal("a worker with no pins matches no command line")
	}
}
