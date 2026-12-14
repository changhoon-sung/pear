package app

import (
	"strings"
	"testing"
	"time"

	"pear/internal/daemon"
)

func TestStatusBarRecording(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.width, m.height = 80, 24

	bar := m.renderStatusBar()
	if !strings.Contains(bar, "REC") {
		t.Errorf("status bar missing REC: %q", bar)
	}
}

func TestStatusBarPausedIndefinite(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusPaused
	m.width, m.height = 80, 24

	bar := m.renderStatusBar()
	if !strings.Contains(bar, "⏸ PAUSED") || strings.Contains(bar, "resume") {
		t.Errorf("expected a concise pause indicator: %q", bar)
	}
	if !strings.Contains(m.renderFooter(), "p Resume") {
		t.Error("missing resume shortcut")
	}
}

func TestStatusBarRecovering(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecovering
	m.recoveringStartedAt = time.Now().Add(-3 * time.Second)
	m.width, m.height = 80, 24

	bar := m.renderStatusBar()
	if !strings.Contains(bar, "RECOVERING") {
		t.Errorf("status bar missing RECOVERING: %q", bar)
	}
	if !strings.Contains(bar, "gap") {
		t.Errorf("status bar missing 'gap Ns': %q", bar)
	}
}

func TestStatusBarPermissionRevoked(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusError
	m.permissionRevoked = true
	m.width = 200 // wide enough for the full token
	m.height = 24

	bar := m.renderStatusBar()
	if !strings.Contains(bar, MicOrScreenPermissionRevoked) {
		t.Errorf("status bar missing %q: %q", MicOrScreenPermissionRevoked, bar)
	}
	if !strings.Contains(bar, "grant in System Settings") {
		t.Errorf("status bar missing 'grant in System Settings': %q", bar)
	}
}

func TestStatusBarOverflowDropsMetersBeforeState(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.systemAudio = true
	m.micLevel = 0.8
	m.sysLevel = 0.4
	// Very narrow — just enough for "● REC".
	m.width = 10

	bar := m.renderStatusBar()
	if !strings.Contains(bar, "REC") {
		t.Errorf("state token must be preserved under width pressure; bar=%q", bar)
	}
	// The mic/sys meter labels should have been dropped.
	if strings.Contains(bar, "MIC ") || strings.Contains(bar, "SYS ") {
		t.Errorf("level meters should have been dropped at width=10; bar=%q", bar)
	}
}

func TestLastSegmentAnnotationYellowAt65s(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.lastSegmentAt = time.Now().Add(-65 * time.Second)
	m.width = 200
	m.height = 24

	annotation, highPriority := m.lastSegmentAnnotation(true)
	if annotation == "" {
		t.Fatal("expected annotation at 65s")
	}
	if !highPriority {
		t.Error("expected high-priority (yellow) annotation at >=60s while recording")
	}
}

func TestLastSegmentAnnotationHiddenBefore5s(t *testing.T) {
	m := New()
	m.lastSegmentAt = time.Now().Add(-2 * time.Second)
	annotation, _ := m.lastSegmentAnnotation(true)
	if annotation != "" {
		t.Errorf("annotation should be hidden <5s; got %q", annotation)
	}
}

func TestLastSegmentAnnotationHiddenWhilePaused(t *testing.T) {
	m := New()
	m.engineStatus = StatusPaused
	m.lastSegmentAt = time.Now().Add(-90 * time.Second)
	annotation, _ := m.lastSegmentAnnotation(false)
	if annotation != "" {
		t.Errorf("annotation should be hidden while paused; got %q", annotation)
	}
}

func TestSegmentEventUpdatesLastSegmentAt(t *testing.T) {
	m := New()
	before := time.Now()
	seq := 1
	ev := daemon.Event{
		Event:          "segment",
		Text:           "hello",
		Source:         "microphone",
		SequenceNumber: &seq,
	}
	m.handleEvent(ev)
	if m.lastSegmentAt.Before(before) {
		t.Errorf("lastSegmentAt = %v, want >= %v", m.lastSegmentAt, before)
	}
}

func TestDisconnectedStatusBar(t *testing.T) {
	m := New()
	m.reconnecting = true
	m.connected = false
	m.connError = "connection refused"
	m.width = 200
	m.height = 24

	bar := m.renderStatusBar()
	if !strings.Contains(bar, "DISCONNECTED") {
		t.Errorf("expected DISCONNECTED; bar=%q", bar)
	}
	if !strings.Contains(bar, "reconnecting") {
		t.Errorf("expected 'reconnecting'; bar=%q", bar)
	}
}

func TestFooterReflectsEngineStatus(t *testing.T) {
	m := New()
	m.connected = true
	m.engineStatus = StatusRecording
	m.width, m.height = 200, 24

	footer := m.renderFooter()
	if !strings.Contains(footer, "p Pause") || !strings.Contains(footer, "? Help") || strings.Contains(footer, "30m") {
		t.Fatalf("incorrect live shortcuts: %q", footer)
	}

	m.engineStatus = StatusPaused
	footer = m.renderFooter()
	if !strings.Contains(footer, "p Resume") || !strings.Contains(footer, "d Discard") {
		t.Errorf("footer missing 'Resume' while paused; got %q", footer)
	}
}
