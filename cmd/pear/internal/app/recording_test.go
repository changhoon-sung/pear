package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

func TestStatusResponse(t *testing.T) {
	m := New()
	m.connected = true

	recording := true
	resp := StatusResponseMsg{Response: daemon.Response{
		OK:        true,
		SessionID: "sess-1",
		Recording: &recording,
		Device:    "MacBook Pro Microphone",
		Status:    "recording",
	}}

	updated, _ := m.Update(resp)
	model := updated.(Model)

	if !model.recording {
		t.Error("should be recording")
	}
	if model.sessionID != "sess-1" {
		t.Errorf("sessionID = %q, want %q", model.sessionID, "sess-1")
	}
	if model.deviceName != "MacBook Pro Microphone" {
		t.Errorf("deviceName = %q", model.deviceName)
	}
}

func TestStartResponseUpdatesSystemAudioFromResponse(t *testing.T) {
	// The engine picker should start from the daemon's confirmed input.
	m := New()
	m.systemAudio = false

	updated, _ := m.Update(StartResponseMsg{Response: daemon.Response{
		OK:          true,
		Recording:   daemon.BoolPtr(true),
		SystemAudio: daemon.BoolPtr(true),
		SessionID:   "abc-123",
	}})
	got := updated.(Model)

	if !got.systemAudio {
		t.Error("expected m.systemAudio to be true after StartResponseMsg{systemAudio:true}")
	}
	if got.sessionID != "abc-123" {
		t.Errorf("expected sessionID to update; got %q", got.sessionID)
	}
}

func TestEngineCanToggleEitherAudioMode(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		m := pickerModel()
		m.systemAudio = enabled
		m, _ = pickerKey(m, engineKey("c"))
		m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyShiftTab})
		key := tea.KeyDown
		if enabled {
			key = tea.KeyUp
		}
		m, _ = pickerKey(m, tea.KeyMsg{Type: key})
		data := captureCommand(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		if !strings.Contains(string(data), fmt.Sprintf(`"systemAudio":%t`, !enabled)) {
			t.Fatalf("unexpected audio command %s", data)
		}
	}
}

func TestDemarcateResponseUpdatesSessionID(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "old-session"

	resp := DemarcateResponseMsg{Response: daemon.Response{
		OK:        true,
		SessionID: "new-session",
	}}

	updated, _ := m.Update(resp)
	got := updated.(Model)

	if got.sessionID != "new-session" {
		t.Errorf("sessionID = %q, want new-session", got.sessionID)
	}
}

// TestDemarcateResponseFailureLeavesSessionID confirms a failed demarcate
// does NOT clobber the current session ID.
func TestDemarcateResponseFailureLeavesSessionID(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "current-session"

	resp := DemarcateResponseMsg{Response: daemon.Response{
		OK:    false,
		Error: "demarcate failed",
	}}

	updated, _ := m.Update(resp)
	got := updated.(Model)

	if got.sessionID != "current-session" {
		t.Errorf("sessionID = %q, want current-session unchanged", got.sessionID)
	}
}

// TestDemarcateResponseInsertsBoundaryMarker exercises Bug 2: a
// successful DemarcateResponseMsg must insert a synthetic session-
// boundary marker into the transcript so the user sees visible feedback
// (a horizontal rule with timestamp) when they press Shift+N.
func TestDemarcateResponseInsertsBoundaryMarker(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "old-session"
	m.width, m.height = 80, 24
	// Seed a prior real segment so we can assert the marker is
	// appended AFTER it, not prepended.
	m.entries = []TranscriptEntry{
		{Text: "earlier segment", Source: "microphone", Timestamp: time.Now().Add(-1 * time.Minute), SeqNum: 1},
	}

	resp := DemarcateResponseMsg{Response: daemon.Response{
		OK:        true,
		SessionID: "new-session",
	}}

	updated, _ := m.Update(resp)
	got := updated.(Model)

	if len(got.entries) != 2 {
		t.Fatalf("expected 2 entries (1 segment + 1 boundary); got %d", len(got.entries))
	}
	if !got.entries[1].IsBoundary {
		t.Errorf("entries[1].IsBoundary = false; want true (boundary marker should be appended)")
	}
	if got.entries[0].IsBoundary {
		t.Errorf("entries[0].IsBoundary = true; want false (real segment must not be marked as boundary)")
	}

	// View() should render the boundary rule with the "session boundary"
	// label visible to the user.
	view := got.View()
	if !strings.Contains(view, "session boundary") {
		t.Errorf("View() missing 'session boundary' marker; got:\n%s", view)
	}
}

// TestDemarcateResponseFailureNoMarker confirms that a failed demarcate
// response does NOT insert a boundary marker — the Shift+N shortcut
// effectively didn't happen, so there's nothing to mark.
func TestDemarcateResponseFailureNoMarker(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "current-session"
	m.width, m.height = 80, 24
	m.entries = []TranscriptEntry{
		{Text: "earlier segment", Source: "microphone", Timestamp: time.Now().Add(-1 * time.Minute), SeqNum: 1},
	}

	resp := DemarcateResponseMsg{Response: daemon.Response{
		OK:    false,
		Error: "press p to resume first",
	}}

	updated, _ := m.Update(resp)
	got := updated.(Model)

	if len(got.entries) != 1 {
		t.Fatalf("expected entries unchanged on failure; got %d entries", len(got.entries))
	}
	for i, e := range got.entries {
		if e.IsBoundary {
			t.Errorf("entries[%d].IsBoundary = true; no marker should be inserted on failure", i)
		}
	}
	if strings.Contains(got.View(), "session boundary") {
		t.Errorf("View() contains 'session boundary' after failed demarcate; should be absent")
	}
}

// TestDemarcateResponseMultipleMarkers confirms that rapid successive
// demarcate responses each produce their own boundary marker (no
// dedupe) — each Shift+N shortcut is a distinct event the user wants
// confirmation of.
func TestDemarcateResponseMultipleMarkers(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "s0"
	m.width, m.height = 80, 24

	r1 := DemarcateResponseMsg{Response: daemon.Response{OK: true, SessionID: "s1"}}
	r2 := DemarcateResponseMsg{Response: daemon.Response{OK: true, SessionID: "s2"}}
	r3 := DemarcateResponseMsg{Response: daemon.Response{OK: true, SessionID: "s3"}}

	u1, _ := m.Update(r1)
	u2, _ := u1.(Model).Update(r2)
	u3, _ := u2.(Model).Update(r3)
	got := u3.(Model)

	boundaries := 0
	for _, e := range got.entries {
		if e.IsBoundary {
			boundaries++
		}
	}
	if boundaries != 3 {
		t.Errorf("expected 3 boundary markers from 3 demarcates; got %d", boundaries)
	}
}

// TestSpeakerOrderResetOnSessionChangeViaStartResponse confirms that a
// StartResponseMsg carrying a new sessionID clears the per-session
// speaker order. This is the "new session = new Speaker 1" guarantee.
func TestSpeakerOrderResetOnSessionChangeViaStartResponse(t *testing.T) {
	m := New()
	m.sessionID = "session-a"
	m.noteSpeaker("uuid1")
	m.noteSpeaker("uuid2")
	if len(m.speakerOrder) != 2 {
		t.Fatalf("setup: speakerOrder len = %d, want 2", len(m.speakerOrder))
	}

	// New session arrives via StartResponseMsg.
	updated, _ := m.Update(StartResponseMsg{Response: daemon.Response{
		OK:        true,
		SessionID: "session-b",
		Recording: daemon.BoolPtr(true),
	}})
	got := updated.(Model)

	if len(got.speakerOrder) != 0 {
		t.Errorf("speakerOrder len = %d after session switch, want 0", len(got.speakerOrder))
	}
	// And a fresh noteSpeaker starts back at Speaker 1.
	got.noteSpeaker("uuid3")
	if label := got.speakerLabel("uuid3"); label != "Speaker 1" {
		t.Errorf("post-reset label = %q, want Speaker 1", label)
	}
	// The previous-session UUID should no longer resolve.
	if label := got.speakerLabel("uuid1"); label != "" {
		t.Errorf("stale-session uuid1 label = %q, want empty (cleared)", label)
	}
}

// TestSpeakerOrderResetOnSessionChangeViaDemarcate confirms the demarcate
// handler (Shift+N -> new session) also resets the speaker order.
func TestSpeakerOrderResetOnSessionChangeViaDemarcate(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "session-a"
	m.noteSpeaker("uuid1")
	if len(m.speakerOrder) != 1 {
		t.Fatalf("setup: speakerOrder len = %d, want 1", len(m.speakerOrder))
	}

	resp := DemarcateResponseMsg{Response: daemon.Response{
		OK:        true,
		SessionID: "session-b",
	}}
	updated, _ := m.Update(resp)
	got := updated.(Model)

	if len(got.speakerOrder) != 0 {
		t.Errorf("speakerOrder len = %d after demarcate, want 0", len(got.speakerOrder))
	}
}

// TestSpeakerOrderResetOnSessionChangeViaStatus confirms a status response
// reporting a new sessionID also resets the order.
func TestSpeakerOrderResetOnSessionChangeViaStatus(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "session-a"
	m.noteSpeaker("uuid1")

	recording := true
	updated, _ := m.Update(StatusResponseMsg{Response: daemon.Response{
		OK:        true,
		SessionID: "session-b",
		Recording: &recording,
	}})
	got := updated.(Model)

	if len(got.speakerOrder) != 0 {
		t.Errorf("speakerOrder len = %d after status switch, want 0", len(got.speakerOrder))
	}
}

// TestSpeakerOrderPersistsAcrossSameSession confirms repeated status
// responses for the SAME sessionID do not nuke an established order
// — would defeat the cross-update label stability.
func TestSpeakerOrderPersistsAcrossSameSession(t *testing.T) {
	m := New()
	m.connected = true
	m.sessionID = "session-a"
	m.noteSpeaker("uuid1")
	m.noteSpeaker("uuid2")

	recording := true
	updated, _ := m.Update(StatusResponseMsg{Response: daemon.Response{
		OK:        true,
		SessionID: "session-a", // same session
		Recording: &recording,
	}})
	got := updated.(Model)

	if len(got.speakerOrder) != 2 {
		t.Errorf("speakerOrder len = %d after same-session status, want 2 (no reset)", len(got.speakerOrder))
	}
	if got.speakerLabel("uuid1") != "Speaker 1" || got.speakerLabel("uuid2") != "Speaker 2" {
		t.Errorf("labels unstable across same-session status update: %q / %q",
			got.speakerLabel("uuid1"), got.speakerLabel("uuid2"))
	}
}
