package app

import (
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

// captureCommand spins up a fake daemon listener on a Unix socket and
// returns the command bytes the TUI sent. Used to verify the wire shape
// for pause / resume / demarcate keybinds.
func captureCommand(t *testing.T, m Model, key tea.KeyMsg) []byte {
	t.Helper()

	// Use /tmp directly to keep the socket path short — macOS's
	// 104-char sun_path limit can be overrun by t.TempDir() under
	// long test names. Clean up explicitly.
	sockPath := fmt.Sprintf("/tmp/pear-u9-%d.sock", time.Now().UnixNano())
	t.Cleanup(func() { os.Remove(sockPath) })

	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	receivedCh := make(chan []byte, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		n, _ := conn.Read(buf)
		// Send back a successful response so the TUI's command goroutine
		// doesn't block forever.
		conn.Write([]byte(`{"ok":true}` + "\n"))
		receivedCh <- buf[:n]
	}()

	client, err := daemon.Connect(sockPath)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	m.client = client

	_, cmd := m.Update(key)
	if cmd == nil {
		t.Fatal("expected key handler to return a Cmd")
	}
	// Drain the cmd — its tea.Msg may be a response, doesn't matter.
	_ = cmd()

	select {
	case data := <-receivedCh:
		return data
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for command on socket")
		return nil
	}
}

func modelWithCommandCapture(t *testing.T, response string) (Model, <-chan []byte, func()) {
	t.Helper()

	sockPath := fmt.Sprintf("/tmp/pear-health-%d.sock", time.Now().UnixNano())
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	receivedCh := make(chan []byte, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		n, _ := conn.Read(buf)
		conn.Write([]byte(response))
		receivedCh <- buf[:n]
	}()

	client, err := daemon.Connect(sockPath)
	if err != nil {
		listener.Close()
		os.Remove(sockPath)
		t.Fatalf("connect: %v", err)
	}

	m := New()
	m.connected = true
	m.client = client

	cleanup := func() {
		client.Close()
		listener.Close()
		os.Remove(sockPath)
	}
	return m, receivedCh, cleanup
}
