package containersandbox

import (
	"strings"
	"testing"
)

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

func TestImmutableImageIdentityAcceptsBothEngineForms(t *testing.T) {
	hex := "c5ee12a2afb1e3a3f90729dd6c76863afd33a24a9e8a78d702f554198a9d9d53"
	canonical := "sha256:" + hex
	for _, form := range []string{canonical, hex, "sha256:" + hex, hex} {
		identity, err := immutableImageIdentity(form)
		if err != nil || identity != canonical {
			t.Fatalf("form %q must normalize to the canonical digest: %q %v", form, identity, err)
		}
	}
	for _, bad := range []string{"", "c5ee12a2", "sha256:short", "sha256:" + strings.Repeat("z", 64)} {
		if _, err := immutableImageIdentity(bad); err == nil {
			t.Fatalf("an ambiguous identifier must be refused: %q", bad)
		}
	}
}
