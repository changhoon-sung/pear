package app

import (
	"fmt"
	"strings"
	"testing"

	"pear/internal/daemon"
)

func TestLevelEvent(t *testing.T) {
	m := New()
	mic := float32(0.8)
	sys := float32(0.3)
	ev := daemon.Event{
		Event: "level",
		Mic:   &mic,
		Sys:   &sys,
	}

	m.handleEvent(ev)

	if m.micLevel != 0.8 {
		t.Errorf("micLevel = %v, want 0.8", m.micLevel)
	}
	if m.sysLevel != 0.3 {
		t.Errorf("sysLevel = %v, want 0.3", m.sysLevel)
	}
}

func TestStatusEvent(t *testing.T) {
	m := New()
	recording := true
	ev := daemon.Event{
		Event:     "status",
		Recording: &recording,
	}

	m.handleEvent(ev)

	if !m.recording {
		t.Error("should be recording after status event")
	}
}

func TestErrorEvent(t *testing.T) {
	m := New()
	tr := true
	ev := daemon.Event{
		Event:     "error",
		Message:   "test error",
		Transient: &tr,
	}

	cmd := m.handleEvent(ev)

	if m.errorMessage != "test error" {
		t.Errorf("errorMessage = %q", m.errorMessage)
	}
	if cmd == nil {
		t.Error("transient error should return a clear command")
	}
}

func TestPauseStateEventTransitionsToPaused(t *testing.T) {
	m := New()
	m.engineStatus = StatusRecording
	m.connected = true

	pausedTrue := true
	ev := daemon.Event{
		Event:  "pause_state",
		Paused: &pausedTrue,
	}
	m.handleEvent(ev)

	if m.engineStatus != StatusPaused {
		t.Errorf("engineStatus = %q, want paused", m.engineStatus)
	}
}

func TestPauseStateEventResumeClearsPauseFields(t *testing.T) {
	m := New()
	m.engineStatus = StatusPaused

	pausedFalse := false
	ev := daemon.Event{
		Event:  "pause_state",
		Paused: &pausedFalse,
	}
	m.handleEvent(ev)

	if m.engineStatus != StatusRecording {
		t.Errorf("engineStatus = %q, want recording", m.engineStatus)
	}
}

func TestRecoveryExhaustedSetsPermissionRevoked(t *testing.T) {
	m := New()
	transient := false
	ev := daemon.Event{
		Event:     "error",
		Message:   "recovery_exhausted: " + MicOrScreenPermissionRevoked,
		Transient: &transient,
	}
	m.handleEvent(ev)

	if m.engineStatus != StatusError {
		t.Errorf("engineStatus = %q, want error", m.engineStatus)
	}
	if !m.permissionRevoked {
		t.Error("permissionRevoked should be true after MIC_OR_SCREEN_PERMISSION_REVOKED message")
	}
	if len(m.errorHistory) != 1 {
		t.Errorf("errorHistory len = %d, want 1", len(m.errorHistory))
	}
}

func TestRecoveringEventSetsState(t *testing.T) {
	m := New()
	transient := true
	ev := daemon.Event{
		Event:     "error",
		Message:   "recovering: pipeline rebuild after AirPods disconnect",
		Transient: &transient,
	}
	m.handleEvent(ev)

	if m.engineStatus != StatusRecovering {
		t.Errorf("engineStatus = %q, want recovering", m.engineStatus)
	}
	if m.recoveringStartedAt.IsZero() {
		t.Error("recoveringStartedAt should be set")
	}
}

func TestHealedEventClearsRecovering(t *testing.T) {
	m := New()
	m.engineStatus = StatusRecovering

	transient := true
	ev := daemon.Event{
		Event:     "error",
		Message:   "healed: gap=3s",
		Transient: &transient,
	}
	m.handleEvent(ev)

	if m.engineStatus != StatusRecording {
		t.Errorf("engineStatus = %q, want recording (healed transitions out of recovering)", m.engineStatus)
	}
}

// #112 review fix: `healed:` is per-source. A system-audio heal can land
// while the microphone is still surrendered, so it is not evidence that
// the engine left `error`. Only the daemon's own status event is.
func TestHealedEventDoesNotClearError(t *testing.T) {
	m := New()
	transient := false
	m.handleEvent(daemon.Event{
		Event:     "error",
		Message:   "recovery_exhausted: " + MicOrScreenPermissionRevoked,
		Transient: &transient,
	})

	healedTransient := true
	m.handleEvent(daemon.Event{
		Event:     "error",
		Message:   "healed: gap=3s",
		Transient: &healedTransient,
	})

	if m.engineStatus != StatusError {
		t.Errorf("engineStatus = %q, want error (a per-source heal is not a status change)", m.engineStatus)
	}
	if m.errorMessage == "" {
		t.Error("errorMessage cleared by healed; the surrender is not over")
	}
}

// #109: a wake rebuild out of `error` reaches `.recording` and the daemon
// says so with a status event. That event must also drop the stale
// surrender text, or the error bar outlives the error.
func TestStatusRecordingClearsSurrenderError(t *testing.T) {
	m := New()
	transient := false
	m.handleEvent(daemon.Event{
		Event:     "error",
		Message:   "recovery_exhausted: bring-up failed",
		Transient: &transient,
	})

	// The wake rebuild's own sequence: `recovering:` first, then the
	// status transition to recording.
	recoveringTransient := true
	m.handleEvent(daemon.Event{
		Event:     "error",
		Message:   "recovering: wake:gap=120s",
		Transient: &recoveringTransient,
	})
	recording := true
	m.handleEvent(daemon.Event{Event: "status", Recording: &recording})

	if m.engineStatus != StatusRecording {
		t.Errorf("engineStatus = %q, want recording", m.engineStatus)
	}
	if m.errorMessage != "" {
		t.Errorf("errorMessage = %q, want cleared once the daemon reports recording", m.errorMessage)
	}
}

func TestErrorRingBufferOverflow(t *testing.T) {
	m := New()
	for i := 0; i < 15; i++ {
		m.appendErrorHistory(fmt.Sprintf("err %d", i))
	}
	if len(m.errorHistory) != errorRingCapacity {
		t.Fatalf("errorHistory len = %d, want %d", len(m.errorHistory), errorRingCapacity)
	}
	// Oldest 5 dropped — the buffer should hold "err 5"..."err 14".
	if m.errorHistory[0].Message != "err 5" {
		t.Errorf("oldest = %q, want 'err 5'", m.errorHistory[0].Message)
	}
	if m.errorHistory[errorRingCapacity-1].Message != "err 14" {
		t.Errorf("newest = %q, want 'err 14'", m.errorHistory[errorRingCapacity-1].Message)
	}
}

// TestPauseStateResumeKeepsErrorEngineStatus exercises the fix for the
// Codex P1 finding: a failed-resume sequence
// (pause_state(true) → error event → pause_state(false)) must NOT mask
// the error by forcing engineStatus back to `recording`.
func TestPauseStateResumeKeepsErrorEngineStatus(t *testing.T) {
	m := New()
	m.engineStatus = StatusRecording

	// (a) Pause.
	pausedTrue := true
	m.handleEvent(daemon.Event{
		Event:  "pause_state",
		Paused: &pausedTrue,
	})
	if m.engineStatus != StatusPaused {
		t.Fatalf("setup: engineStatus = %q, want paused", m.engineStatus)
	}

	// (b) Recovery_exhausted-prefixed error → daemon surrendered.
	tr := false
	m.handleEvent(daemon.Event{
		Event:     "error",
		Message:   "recovery_exhausted: bring-up failed",
		Transient: &tr,
	})
	if m.engineStatus != StatusError {
		t.Fatalf("after error: engineStatus = %q, want error", m.engineStatus)
	}

	// (c) Resume event arrives anyway. Pause fields must clear, but
	// engineStatus must STAY error — the prior fix forced
	// StatusRecording here, which masked the failure.
	pausedFalse := false
	m.handleEvent(daemon.Event{
		Event:  "pause_state",
		Paused: &pausedFalse,
	})

	if m.engineStatus != StatusError {
		t.Errorf("after resume event: engineStatus = %q, want error (mask-prevention)", m.engineStatus)
	}
}

// TestPauseStateResumeKeepsPermissionRevokedSurface ensures the
// permission-revoked surface is not cleared by a stray
// `pause_state(false)` while the underlying TCC failure is still active.
func TestPauseStateResumeKeepsPermissionRevokedSurface(t *testing.T) {
	m := New()
	m.engineStatus = StatusPaused
	m.permissionRevoked = true

	pausedFalse := false
	m.handleEvent(daemon.Event{
		Event:  "pause_state",
		Paused: &pausedFalse,
	})

	if !m.permissionRevoked {
		t.Error("permissionRevoked should NOT be cleared while a permission failure is active")
	}
	// Engine status should remain StatusPaused (mask-prevention path).
	if m.engineStatus != StatusPaused {
		t.Errorf("engineStatus = %q, want paused (no flip while permissionRevoked)", m.engineStatus)
	}
}

func TestSystemAudioParkedEventSetsFlag(t *testing.T) {
	m := New()
	transient := true
	ev := daemon.Event{
		Event:     "error",
		Message:   SystemAudioParkedNoDisplay + ":scstream:com.apple.ScreenCaptureKit.SCStreamErrorDomain#-3815:Failed to find any display",
		Transient: &transient,
	}
	m.handleEvent(ev)

	if !m.systemAudioParked {
		t.Error("systemAudioParked should be true after parked-no-display event")
	}
	// The chip is the user-visible surface; the event must NOT be
	// stuffed into the error-history ring buffer (parking is recoverable).
	if len(m.errorHistory) != 0 {
		t.Errorf("errorHistory len = %d, want 0 (parking is transient)", len(m.errorHistory))
	}
	// Engine status is unaffected — mic keeps recording.
	if m.engineStatus == StatusError {
		t.Errorf("engineStatus = %q, want NOT error (mic continues)", m.engineStatus)
	}
}

func TestSystemAudioParkedRenderedInHeader(t *testing.T) {
	m := New()
	m.connected = true
	m.systemAudio = true
	m.systemAudioParked = true
	m.deviceName = "MacBook Pro Microphone"

	header := m.renderHeader()
	if !strings.Contains(header, "waiting for display") {
		t.Errorf("header missing 'waiting for display' annotation: %q", header)
	}
	if !strings.Contains(header, "MIC + SYS") {
		t.Errorf("header missing 'MIC + SYS' chip text: %q", header)
	}
}

func TestSystemAudioParkedNotRenderedWhenSysOff(t *testing.T) {
	m := New()
	m.connected = true
	m.systemAudio = false      // user disabled system audio
	m.systemAudioParked = true // stale flag (shouldn't happen, but be defensive)

	header := m.renderHeader()
	if strings.Contains(header, "waiting for display") {
		t.Errorf("header should NOT show parked annotation when systemAudio=false: %q", header)
	}
	if strings.Contains(header, "MIC + SYS") {
		t.Errorf("header should NOT show MIC + SYS chip when systemAudio=false: %q", header)
	}
}

func TestDisplayAvailableRecoveringClearsParked(t *testing.T) {
	m := New()
	m.systemAudioParked = true
	transient := true
	ev := daemon.Event{
		Event:     "error",
		Message:   "recovering:display:available",
		Transient: &transient,
	}
	m.handleEvent(ev)

	if m.systemAudioParked {
		t.Error("systemAudioParked should be cleared by 'recovering:display:available' event")
	}
	if m.engineStatus != StatusRecovering {
		t.Errorf("engineStatus = %q, want recovering", m.engineStatus)
	}
}

func TestUnrelatedRecoveringDoesNotClearParked(t *testing.T) {
	// A recovering reason like `device-change:uid:BuiltInMic` for an
	// AirPods swap must NOT clear the parked-display chip — sys-audio
	// is still waiting for a display even though mic is restarting.
	m := New()
	m.systemAudioParked = true
	transient := true
	ev := daemon.Event{
		Event:     "error",
		Message:   "recovering:device-change:uid:BuiltInMic",
		Transient: &transient,
	}
	m.handleEvent(ev)

	if !m.systemAudioParked {
		t.Error("systemAudioParked should NOT be cleared by an unrelated recovering reason")
	}
}

func TestRecoveryExhaustedClearsParked(t *testing.T) {
	// A more serious surrender supersedes the parked chip — the user
	// should see the failed-state surface, not "still waiting".
	m := New()
	m.systemAudioParked = true
	transient := false
	ev := daemon.Event{
		Event:     "error",
		Message:   "recovery_exhausted: " + MicOrScreenPermissionRevoked,
		Transient: &transient,
	}
	m.handleEvent(ev)

	if m.systemAudioParked {
		t.Error("systemAudioParked should be cleared by recovery_exhausted")
	}
	if !m.permissionRevoked {
		t.Error("permissionRevoked should be set by recovery_exhausted with token")
	}
}

func TestPauseClearsParked(t *testing.T) {
	m := New()
	m.systemAudioParked = true
	paused := true
	m.applyPause(&paused)

	if m.systemAudioParked {
		t.Error("systemAudioParked should be cleared on pause")
	}
}
