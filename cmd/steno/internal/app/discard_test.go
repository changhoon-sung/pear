package app

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jwulff/steno/internal/daemon"
)

func TestDiscardConfirmsExactSessionAndWaitsForReply(t *testing.T) {
	m, received, cleanup := modelWithCommandCapture(t, `{"ok":true,"sessionId":"live","recording":false}`+"\n")
	defer cleanup()
	m.width, m.height, m.engineStatus, m.recording, m.sessionID = 60, 12, StatusRecording, true, "live"
	m, cmd := pickerKey(m, engineKey("d"))
	if cmd != nil || !strings.Contains(m.View(), "Discard") || !strings.Contains(m.View(), "live") {
		t.Fatal("missing confirmation")
	}
	m, cmd = pickerKey(m, engineKey("y"))
	if cmd == nil || !strings.Contains(m.View(), "Discarding") {
		t.Fatal("must wait for the daemon")
	}
	reply := cmd()
	var request map[string]any
	if err := json.Unmarshal(<-received, &request); err != nil {
		t.Fatal(err)
	}
	if request["cmd"] != "discard" || request["sessionId"] != "live" {
		t.Fatalf("wrong target: %v", request)
	}
	_, cmd = applyUpdate(m, reply)
	if cmd == nil {
		t.Fatal("missing quit command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("did not quit after successful discard")
	}
}

func TestDiscardCancellationAndSessionChange(t *testing.T) {
	m := pickerModel()
	m.sessionID = "one"
	confirm, _ := pickerKey(m, engineKey("d"))
	cancel, cmd := pickerKey(confirm, tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || m.View() != cancel.View() {
		t.Fatal("cancel must leave recording intact")
	}
	confirm.sessionID = "two"
	if _, cmd = pickerKey(confirm, engineKey("Y")); cmd != nil {
		t.Fatal("discarded another session")
	}
}

func TestDiscardWhilePausedAndQuitWithoutSession(t *testing.T) {
	m := pickerModel()
	m.sessionID = "paused-id"
	m.engineStatus, m.recording = StatusPaused, false
	confirm, cmd := pickerKey(m, engineKey("d"))
	if cmd != nil || confirm.discard.target != m.sessionID {
		t.Fatal("paused discard must use this session")
	}
	data := captureCommand(t, confirm, engineKey("y"))
	if !strings.Contains(string(data), `"cmd":"discard"`) || !strings.Contains(string(data), "paused-id") {
		t.Fatalf("bad discard %s", data)
	}
	for _, status := range []EngineStatus{StatusIdle, StatusPaused, StatusUnknown, StatusError} {
		m.sessionID = ""
		m.engineStatus = status
		_, cmd := pickerKey(m, engineKey("d"))
		if cmd == nil {
			t.Fatalf("d stuck in %s", status)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("must exit without deleting a stale recording")
		}
	}
}

func TestRemovedLiveKeysDoNothing(t *testing.T) {
	m := pickerModel()
	m.lowLatencySupported = true
	for _, key := range []string{"P", "f", "F", "l", "a", "c"} {
		got, cmd := pickerKey(m, engineKey(key))
		if cmd != nil || got.View() != m.View() {
			t.Errorf("%q still active", key)
		}
	}
}

func TestDiscardRequiresMatchingSuccess(t *testing.T) {
	m := pickerModel()
	m.sessionID = "target"
	m.discard = discardState{target: "target", pending: true}
	for _, r := range []daemon.Response{
		{OK: false, Error: "Rejected"},
		{OK: true, SessionID: "other", Recording: daemon.BoolPtr(false)},
		{OK: true, SessionID: "target", Recording: daemon.BoolPtr(true)},
	} {
		got, _ := applyUpdate(m, discardResponseMsg{response: r})
		if !got.connected || got.discard.pending || got.errorMessage == "" {
			t.Fatal("unconfirmed discard must keep the UI open and show an error")
		}
	}
}

func TestResumeUpdatesDiscardTarget(t *testing.T) {
	m := pickerModel()
	m.sessionID = "before"
	m, _ = applyUpdate(m, PauseResponseMsg{Response: daemon.Response{OK: true, Recording: daemon.BoolPtr(true), SessionID: "after"}})
	m, _ = pickerKey(m, engineKey("d"))
	if m.discard.target != "after" {
		t.Fatal("discard target is stale after resume")
	}
}
