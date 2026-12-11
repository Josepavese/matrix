//go:build linux

package containersandbox

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestSmokeRealApprovedSocketIsReachableWithPeerCredentials is issue #49's
// acceptance: a named binding's one approved Unix stream socket is projected
// at its own path for the run, the guest's connection reaches the host
// listener, and the listener observes the connecting worker's UID. A run
// without that binding gets no socket, and a missing or non-socket path
// refuses the launch.
func TestSmokeRealApprovedSocketIsReachableWithPeerCredentials(t *testing.T) {
	engine := os.Getenv("MATRIX_REAL_CONTAINER_ENGINE")
	if engine == "" {
		t.Skip("set MATRIX_REAL_CONTAINER_ENGINE for a real approved socket proof")
	}

	// The connector is the repository's own fixture binary.
	buildDir := t.TempDir()
	connector := filepath.Join(buildDir, "mock-agent")
	build := exec.Command("go", "build", "-o", connector, "./cmd/mock-agent")
	build.Dir = filepath.Join("..", "..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("connector build failed: %v %s", err, out)
	}

	// The host listener is the private service: it verifies the connecting
	// worker with SO_PEERCRED and records what it saw.
	socketPath := filepath.Join(t.TempDir(), "private.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	type seen struct {
		uid  int
		line string
	}
	observed := make(chan seen, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			observed <- seen{uid: -1}
			return
		}
		defer func() { _ = conn.Close() }()
		uid := peerUID(conn)
		buffer := make([]byte, 32)
		n, _ := conn.Read(buffer)
		_, _ = conn.Write([]byte("SOCKET_REPLY\n"))
		observed <- seen{uid: uid, line: string(buffer[:n])}
	}()

	workspace, state := t.TempDir(), t.TempDir()
	transport, err := Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: "socket-proof",
		Command: "/bin/sh", Args: []string{"-c", connector + " __unix_connect__ " + socketPath + "; sleep 2"},
		FileMounts: []string{connector}, SocketMounts: []string{socketPath},
	})
	if err != nil {
		t.Fatalf("the admitted socket run must start: %v", err)
	}
	defer transport.Close()
	select {
	case got := <-observed:
		if got.uid != 1000 {
			t.Fatalf("the listener must observe the worker uid 1000, got %d", got.uid)
		}
		if got.line != "WORKER_HELLO\n" {
			t.Fatalf("the listener must receive the worker's line, got %q", got.line)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the guest never reached the approved socket")
	}

	// A run without the binding's socket gets no socket at that path: the
	// guest itself records what it saw in the persistent session state.
	workspace, state = t.TempDir(), t.TempDir()
	identity, command := "socket-proof", "/bin/sh"
	transport, err = Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: identity,
		Command: command, Args: []string{"-c", "(test -S " + socketPath + " && printf PRESENT > /home/matrix/verdict || printf ABSENT > /home/matrix/verdict); sleep 2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	verdict := filepath.Join(StateDirectory(state, workspace, identity, command), "verdict")
	deadline := time.Now().Add(15 * time.Second)
	for {
		if data, err := os.ReadFile(verdict); err == nil {
			if string(data) != "ABSENT" {
				t.Fatalf("a run without the binding must see no socket, got %q", data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the guest did not record its verdict")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Refusal for missing and for non-socket paths.
	workspace, state = t.TempDir(), t.TempDir()
	if _, err := Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: "socket-proof",
		Command: "/bin/sh", Args: []string{"-c", "true"},
		SocketMounts: []string{filepath.Join(t.TempDir(), "absent.sock")},
	}); err == nil {
		t.Fatal("a missing socket path must refuse the launch")
	}
	regular := filepath.Join(t.TempDir(), "regular")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace, state = t.TempDir(), t.TempDir()
	if _, err := Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: "socket-proof",
		Command: "/bin/sh", Args: []string{"-c", "true"},
		SocketMounts: []string{regular},
	}); err == nil {
		t.Fatal("a non-socket path must refuse the launch")
	}
}

// peerUID reads the connecting worker's credentials from the accepted socket,
// exactly as the listener's own SO_PEERCRED check does on the host.
func peerUID(conn net.Conn) int {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return -1
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return -1
	}
	uid := -1
	_ = raw.Control(func(fd uintptr) {
		cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if err != nil {
			return
		}
		uid = int(cred.Uid)
	})
	return uid
}
