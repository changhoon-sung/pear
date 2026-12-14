package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

func TestTranscriptOnlyNavigation(t *testing.T) {
	m := New()
	m.width, m.height = 80, 24
	m.transcriptScroll = 3
	m.transcriptLive = false
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(Model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if updated.(Model).transcriptScroll != 2 {
		t.Fatal("k should scroll the transcript upward")
	}
}

func TestSpaceAndLowercaseNDoNotSplitSession(t *testing.T) {
	m := New()
	m.connected, m.client, m.engineStatus = true, &daemon.Client{}, StatusRecording
	for _, key := range []tea.KeyMsg{{Type: tea.KeySpace}, {Type: tea.KeyRunes, Runes: []rune{' '}}, {Type: tea.KeyRunes, Runes: []rune{'n'}}} {
		if _, cmd := m.handleKey(key); cmd != nil {
			t.Fatalf("unexpected command on %q", key.String())
		}
	}
}

func TestShiftNSendsDemarcate(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.width, m.height = 80, 24

	data := captureCommand(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}})
	if !strings.Contains(string(data), `"cmd":"demarcate"`) {
		t.Errorf("expected demarcate cmd; got %q", string(data))
	}
}

func TestPSendsPauseIndefinite(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.width, m.height = 80, 24

	data := captureCommand(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	s := string(data)
	if !strings.Contains(s, `"cmd":"pause"`) {
		t.Errorf("expected pause cmd; got %q", s)
	}
	if !strings.Contains(s, `"indefinite":true`) || strings.Contains(s, "autoResumeSeconds") {
		t.Errorf("p must pause without a timer, got %q", s)
	}
}

func TestPWhilePausedSendsResume(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusPaused
	m.width, m.height = 80, 24

	data := captureCommand(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	if !strings.Contains(string(data), `"cmd":"resume"`) {
		t.Errorf("expected resume cmd while paused; got %q", string(data))
	}
}

func TestShiftNWhilePausedFlashesHint(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusPaused
	m.width, m.height = 80, 24

	// Feed a fake client so handleKey doesn't bail on m.client == nil.
	// We can't easily exercise the full network path; instead we just
	// verify the command we get back. Shift+N while paused must NOT
	// produce a daemon command — it must produce a PauseHintMsg.
	// Install a non-nil client by reaching into the unexported field.
	m.client = &daemon.Client{} // zero-value client; won't be invoked

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}})
	got := updated.(Model)

	if cmd == nil {
		t.Fatal("expected a Cmd (the hint flash); got nil")
	}
	msg := cmd()
	if _, ok := msg.(PauseHintMsg); !ok {
		t.Errorf("expected PauseHintMsg, got %T (%v)", msg, msg)
	}
	// Status should still be paused.
	if got.engineStatus != StatusPaused {
		t.Errorf("engineStatus = %q, want paused", got.engineStatus)
	}
}

func TestPauseHintMsgSetsFlag(t *testing.T) {
	m := New()
	updated, cmd := m.Update(PauseHintMsg{})
	got := updated.(Model)
	if !got.pauseHint {
		t.Error("pauseHint should be true after PauseHintMsg")
	}
	if cmd == nil {
		t.Error("expected a clear-pause-hint Cmd")
	}
}

func TestClearPauseHintMsgClears(t *testing.T) {
	m := New()
	m.pauseHint = true
	updated, _ := m.Update(ClearPauseHintMsg{})
	got := updated.(Model)
	if got.pauseHint {
		t.Error("pauseHint should be false after ClearPauseHintMsg")
	}
}

// TestDeviceToggleKeybindRemoved confirms the i / I keypresses no
// longer mutate device state. Cluster-4 fix per Codex P2.
func TestDeviceToggleKeybindRemoved(t *testing.T) {
	m := New()
	m.connected = true
	m.devices = []string{"Mic A", "Mic B"}
	m.deviceName = "Mic A"
	m.width, m.height = 80, 24

	// Press 'i' — should be a no-op (binding removed).
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	got := updated.(Model)
	if got.deviceName != "Mic A" {
		t.Errorf("deviceName changed to %q after 'i' press; binding should be removed", got.deviceName)
	}

	// Press 'I' — also a no-op.
	updated, _ = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'I'}})
	got2 := updated.(Model)
	if got2.deviceName != "Mic A" {
		t.Errorf("deviceName changed to %q after 'I' press; binding should be removed", got2.deviceName)
	}
}

func TestAudioShortcutDoesNotResumeOrReconfigureDisconnected(t *testing.T) {
	m := pickerModel()
	m.engineStatus, m.recording = StatusPaused, false
	next, cmd := pickerKey(m, engineKey("a"))
	if cmd == nil || next.modePending {
		t.Fatal("expected a pause hint only")
	}
	if _, ok := cmd().(PauseHintMsg); !ok {
		t.Fatal("attempted to reconfigure while paused")
	}
	m.connected, m.client = false, nil
	if _, cmd := pickerKey(m, engineKey("a")); cmd != nil {
		t.Fatal("sent command while disconnected")
	}
}
