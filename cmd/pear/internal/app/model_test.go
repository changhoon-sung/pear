package app

import (
	"fmt"
	"os"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

// TestMain suppresses the first-launch banner globally for the test
// suite; individual banner tests opt back in via `m.showFirstLaunchBanner = true`.
func TestMain(m *testing.M) {
	os.Setenv("PEAR_SUPPRESS_FIRST_LAUNCH_BANNER", "1")
	os.Exit(m.Run())
}

func TestNewModel(t *testing.T) {
	m := New()
	if m.connected {
		t.Error("new model should not be connected")
	}
	if m.recording {
		t.Error("new model should not be recording")
	}
	if !m.transcriptLive {
		t.Error("new model should be in live mode")
	}
}

func TestDaemonConnectError(t *testing.T) {
	m := New()
	m.width = 80
	m.height = 24

	updated, _ := m.Update(DaemonConnectErrorMsg{Err: fmt.Errorf("connection refused")})
	model := updated.(Model)

	if model.connected {
		t.Error("should not be connected after error")
	}
	if !model.reconnecting {
		t.Error("should be reconnecting after connect error")
	}
}

func TestDevicesResponse(t *testing.T) {
	m := New()
	m.connected = true

	resp := DevicesResponseMsg{Response: daemon.Response{
		OK:      true,
		Devices: []string{"Mic A", "Mic B"},
	}}

	updated, _ := m.Update(resp)
	model := updated.(Model)

	if len(model.devices) != 2 {
		t.Fatalf("devices = %d, want 2", len(model.devices))
	}
	if model.devices[0] != "Mic A" {
		t.Errorf("devices[0] = %q", model.devices[0])
	}
}

func TestViewRendersWithSize(t *testing.T) {
	m := New()
	m.width = 80
	m.height = 24

	view := m.View()
	if view == "" {
		t.Error("view should not be empty")
	}
	if view == "Initializing..." {
		t.Error("view should not show initializing with size set")
	}
}

func TestViewWithoutSize(t *testing.T) {
	m := New()
	view := m.View()
	if view != "Initializing..." {
		t.Errorf("view without size = %q, want 'Initializing...'", view)
	}
}

func TestErrorModalToggle(t *testing.T) {
	m := New()
	m.connected = true
	m.width, m.height = 80, 24
	m.client = &daemon.Client{}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'E'}})
	got := updated.(Model)
	if !got.showErrorModal {
		t.Error("error modal should open on first 'E' press")
	}

	updated, _ = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'E'}})
	got = updated.(Model)
	if got.showErrorModal {
		t.Error("error modal should close on second 'E' press")
	}
}
