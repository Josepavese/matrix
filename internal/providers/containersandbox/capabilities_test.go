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
	if !engineIsPodmanCLI("/usr/bin/podman") || engineIsPodmanCLI("/usr/bin/docker") {
		t.Fatal("the qualified profile runs on the engine's own CLI")
	}
}

func TestApprovedSocketNeedsTheQualifiedIdentity(t *testing.T) {
	launch := Launch{SocketMounts: []string{"/run/matrix/tools.sock"}}
	// A rootless mapping that cannot preserve the launch UID refuses rather
	// than handing the listener a different peer identity.
	if err := verifySocketIdentity(launch, engineProfile{rootless: true}); err == nil {
		t.Fatal("a rootless engine without the qualified profile must refuse a socket")
	}
	for _, profile := range []engineProfile{{}, {podman: true}, {rootless: true, podman: true}} {
		if err := verifySocketIdentity(launch, profile); err != nil {
			t.Fatalf("every identity-preserving engine admits the socket: %+v %v", profile, err)
		}
	}
	if err := verifySocketIdentity(Launch{}, engineProfile{rootless: true}); err != nil {
		t.Fatalf("a run without a socket keeps its rules: %v", err)
	}
}
