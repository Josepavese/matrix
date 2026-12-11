package containersandbox

import "testing"

func TestQualifiedRootlessProfilePreservesTheLaunchUID(t *testing.T) {
	rootlessPodman := engineProfile{rootless: true, podman: true}
	if !rootlessPodman.keepIDUserNamespace() || usernsMode(rootlessPodman) != "keep-id" {
		t.Fatal("the qualified rootless profile must map the launch UID to itself")
	}
	for _, other := range []engineProfile{{}, {rootless: true}, {podman: true}} {
		if other.keepIDUserNamespace() || usernsMode(other) != "host" {
			t.Fatalf("every other engine keeps its own namespace policy: %+v", other)
		}
	}
}
