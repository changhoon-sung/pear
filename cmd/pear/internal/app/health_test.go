package app

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

func TestHSendsHealthPulse(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.width, m.height = 80, 24

	data := captureCommand(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if !strings.Contains(string(data), `"cmd":"health_pulse"`) {
		t.Fatalf("sent command = %s, want health_pulse", string(data))
	}
}

func TestHStartsFreshHealthPulseRetryBudget(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.width, m.height = 80, 24
	m.client = &daemon.Client{}
	m.healthPulseRetryPending = true
	m.healthPulseRestartAttempts = 1

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if cmd == nil {
		t.Fatal("expected h to send health pulse command")
	}
	got := updated.(Model)
	if got.healthPulseRetryPending {
		t.Fatal("manual health pulse should clear pending retry state")
	}
	if got.healthPulseRestartAttempts != 0 {
		t.Fatalf("manual health pulse restart attempts = %d, want 0", got.healthPulseRestartAttempts)
	}
}

func TestHWhilePausedFlashesHint(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusPaused
	m.width, m.height = 80, 24
	m.client = &daemon.Client{}

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if cmd == nil {
		t.Fatal("expected h while paused to flash pause hint")
	}
	if _, ok := cmd().(PauseHintMsg); !ok {
		t.Fatalf("expected PauseHintMsg, got %T", cmd())
	}
}

func TestStatusResponseAutoTriggersHealthPulseForRunningSession(t *testing.T) {
	m, receivedCh, cleanup := modelWithCommandCapture(t, `{"ok":true,"healthPulseOk":true}`+"\n")
	defer cleanup()

	updated, cmd := m.Update(StatusResponseMsg{Response: daemon.Response{
		OK:                   true,
		SessionID:            "session-a",
		Recording:            daemon.BoolPtr(true),
		Status:               "recording",
		HealthPulseAutomatic: daemon.BoolPtr(true),
	}})
	if cmd == nil {
		t.Fatal("expected status response to trigger health pulse command")
	}
	_ = cmd()

	got := updated.(Model)
	if !got.healthPulseTriggered {
		t.Fatal("healthPulseTriggered = false, want true")
	}
	if got.healthPulseNotice != "Running health pulse..." || got.errorMessage != "" {
		t.Fatalf("expected progress notice, got %q and error %q", got.healthPulseNotice, got.errorMessage)
	}

	select {
	case data := <-receivedCh:
		if !strings.Contains(string(data), `"cmd":"health_pulse"`) {
			t.Fatalf("sent command = %s, want health_pulse", string(data))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for health pulse command")
	}
}

func TestStatusResponseHealthPulseAutoTriggerIsOneShot(t *testing.T) {
	m, _, cleanup := modelWithCommandCapture(t, `{"ok":true,"healthPulseOk":true}`+"\n")
	defer cleanup()

	updated, cmd := m.Update(StatusResponseMsg{Response: daemon.Response{
		OK:                   true,
		SessionID:            "session-a",
		Recording:            daemon.BoolPtr(true),
		Status:               "recording",
		HealthPulseAutomatic: daemon.BoolPtr(true),
	}})
	if cmd == nil {
		t.Fatal("expected first status response to trigger health pulse command")
	}
	got := updated.(Model)

	_, cmd = got.Update(StatusResponseMsg{Response: daemon.Response{
		OK:                   true,
		SessionID:            "session-a",
		Recording:            daemon.BoolPtr(true),
		Status:               "recording",
		HealthPulseAutomatic: daemon.BoolPtr(true),
	}})
	if cmd != nil {
		t.Fatal("second status response triggered another health pulse command")
	}
}

func TestStatusResponseSkipsHealthPulseWithoutAutomaticOptIn(t *testing.T) {
	m, _, cleanup := modelWithCommandCapture(t, `{"ok":true,"healthPulseOk":true}`+"\n")
	defer cleanup()

	// The daemon's automatic-pulse setting is off by default because a pulse
	// speaks out loud. A status response without the opt-in (or with it
	// false) must not start one on attach.
	for _, automatic := range []*bool{nil, daemon.BoolPtr(false)} {
		updated, cmd := m.Update(StatusResponseMsg{Response: daemon.Response{
			OK:                   true,
			SessionID:            "session-a",
			Recording:            daemon.BoolPtr(true),
			Status:               "recording",
			HealthPulseAutomatic: automatic,
		}})
		if cmd != nil {
			t.Fatalf("automatic=%v: status response triggered a health pulse", automatic)
		}
		if updated.(Model).healthPulseTriggered {
			t.Fatalf("automatic=%v: healthPulseTriggered = true, want false", automatic)
		}
	}
}

func TestHealthPulseCannotRunDoesNotRestartDaemon(t *testing.T) {
	ok := false
	resp := daemon.Response{OK: false, HealthPulseOK: &ok, HealthPulseState: "cannotRun"}

	if shouldRestartForHealthPulse(resp, true, 0) {
		t.Fatal("a pulse that could not run must not restart the daemon")
	}
}

func TestHealthPulseRestartPredicateIsCappedAtOne(t *testing.T) {
	ok := false
	resp := daemon.Response{OK: false, HealthPulseOK: &ok}

	if !shouldRestartForHealthPulse(resp, true, 0) {
		t.Fatal("first failed health pulse should restart daemon")
	}
	if shouldRestartForHealthPulse(resp, true, 1) {
		t.Fatal("second failed health pulse must not restart daemon")
	}
	if shouldRestartForHealthPulse(resp, false, 0) {
		t.Fatal("health pulse retry should not restart daemon when restart is disallowed")
	}
}

func TestHealthPulseProgressAndPassAreNotErrors(t *testing.T) {
	m := New()
	m.connected, m.client, m.engineStatus = true, &daemon.Client{}, StatusRecording
	m.width, m.height = 110, 28
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	m = next.(Model)
	if view := m.View(); !strings.Contains(view, "Running health pulse") || strings.Contains(view, "Error:") {
		t.Fatal("running a diagnostic must not show an error")
	}
	next, _ = m.Update(HealthPulseResponseMsg{Response: daemon.Response{OK: true, HealthPulseOK: daemon.BoolPtr(true)}})
	m = next.(Model)
	if view := m.View(); !strings.Contains(view, "Health pulse passed") || strings.Contains(view, "Error:") {
		t.Fatal("successful diagnostic rendered as an error")
	}
	next, _ = m.Update(HealthPulseResponseMsg{Response: daemon.Response{HealthPulseState: "cannotRun", HealthPulseOK: daemon.BoolPtr(false), Error: "Missing microphone permission"}})
	if view := next.(Model).View(); !strings.Contains(view, "Error:") || !strings.Contains(view, "Missing microphone permission") || strings.Contains(view, "Health pulse passed") {
		t.Fatal("a real failure must replace the progress or success notice")
	}
}

func TestPulseDoesNotHideOtherErrorsOrClearNewProgress(t *testing.T) {
	m := New()
	m.errorMessage = "Audio device disconnected"
	m.setHealthPulseNotice("Retrying health pulse...")
	next, _ := m.Update(clearPulsePassedMsg{})
	m = next.(Model)
	if m.healthPulseNotice == "" {
		t.Fatal("stale timer cleared the retry")
	}
	m.applyHealthPulseResult(true, "")
	if m.errorMessage != "Audio device disconnected" {
		t.Fatal("diagnostic hid another error")
	}
}
