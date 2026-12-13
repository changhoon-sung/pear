package app

import (
	"net"
	"testing"

	"github.com/jwulff/steno/internal/daemon"
)

func TestLateEventWhileRestartingCannotScheduleRead(t *testing.T) {
	m := pickerModel()
	m.evClient = &daemon.Client{}
	m, _ = applyUpdate(m, HealthPulseResponseMsg{Response: daemon.Response{HealthPulseOK: daemon.BoolPtr(false)}, AllowDaemonRestart: true})
	if m.connected || m.evClient != nil || !m.healthPulseRetryPending {
		t.Fatal("restart state not reached")
	}
	_, cmd := applyUpdate(m, DaemonEventMsg{Event: daemon.Event{Event: "partial", Text: "late", Source: "microphone"}})
	if cmd != nil {
		t.Fatal("stale event scheduled a read on the cleared client")
	}
}

func TestOldEventStreamCannotAffectNewConnection(t *testing.T) {
	old, _, cleanup := modelWithCommandCapture(t, `{"event":"partial","text":"late","source":"microphone"}`+"\n")
	defer cleanup()
	// A blocked read returns after its socket is closed during a restart.
	late := readEventCmd(old.client)
	old.client.Close()
	m := pickerModel()
	m.evClient = &daemon.Client{}
	next, cmd := applyUpdate(m, late())
	if !next.connected || next.evClient != m.evClient || cmd != nil {
		t.Fatal("old read error disconnected the new client")
	}
}

func TestStaleEventsAndHealthResultsCannotRestartOrReadNewSocket(t *testing.T) {
	m := pickerModel()
	m.evClient = &daemon.Client{}
	oldCommand, oldEvents := m.client, m.evClient
	// Both messages finished on the previous sockets but are still queued.
	event := connectionMsg{source: oldEvents, body: DaemonEventMsg{Event: daemon.Event{
		Event: "partial", Source: "microphone", Text: "stale",
	}}}
	restart := connectionMsg{source: oldCommand, body: HealthPulseResponseMsg{
		Response: daemon.Response{HealthPulseOK: daemon.BoolPtr(false)}, AllowDaemonRestart: true,
	}}
	m, reconnect := applyUpdate(m, connectionMsg{source: oldEvents, body: DaemonEventErrorMsg{Err: net.ErrClosed}})
	if reconnect == nil || m.connected {
		t.Fatal("current disconnect did not trigger recovery")
	}
	m, _ = applyUpdate(m, DaemonConnectedMsg{Client: &daemon.Client{}, EvClient: &daemon.Client{}})
	for _, msg := range []any{event, restart, ReconnectTickMsg{}} {
		next, cmd := applyUpdate(m, msg)
		if cmd != nil || !next.connected || next.evClient != m.evClient || next.healthPulseRetryPending || len(next.partials) != 0 {
			t.Fatalf("stale %T changed new connection", msg)
		}
	}
	// The current stream must still process and continue reading events.
	event.source = m.evClient
	next, cmd := applyUpdate(m, event)
	if cmd == nil || next.partials["microphone"] != "stale" {
		t.Fatal("current stream not rearmed")
	}
}
