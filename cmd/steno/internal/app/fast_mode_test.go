package app

import (
	"encoding/json"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/jwulff/steno/internal/daemon"
	"strings"
	"testing"
)

func TestEngineFastModeSendsExplicitPreference(t *testing.T) {
	for _, fast := range []bool{true, false} {
		m := pickerModel()
		m.lowLatencySupported, m.lowLatencyTranscription = true, !fast
		m, _ = pickerKey(m, engineKey("e"))
		m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyTab})
		key := tea.KeyDown
		if fast {
			key = tea.KeyUp
		}
		m, _ = pickerKey(m, tea.KeyMsg{Type: key})
		data := captureCommand(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		var cmd daemon.Command
		if err := json.Unmarshal(data, &cmd); err != nil {
			t.Fatal(err)
		}
		if cmd.LowLatencyTranscription == nil || *cmd.LowLatencyTranscription != fast {
			t.Fatalf("missing latency choice: %s", data)
		}
	}
}

func TestEngineModeWaitsForConfirmation(t *testing.T) {
	m := pickerModel()
	m.lowLatencySupported = true
	m, _ = pickerKey(m, engineKey("e"))
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyRight})
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyUp})
	m, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.modePending || m.lowLatencyTranscription {
		t.Fatal("must wait for confirmation")
	}
	m, _ = applyUpdate(m, EngineResponseMsg{Response: daemon.Response{OK: true, LowLatencyTranscription: daemon.BoolPtr(true)}})
	if !m.lowLatencyTranscription || m.modePending || !strings.Contains(m.renderHeader(), "FAST + ACCURATE") {
		t.Fatal("confirmed mode is missing")
	}
}

func TestOldDaemonSkipsUnsupportedMode(t *testing.T) {
	m := pickerModel()
	m, _ = pickerKey(m, engineKey("e"))
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyRight})
	if m.enginePicker.column != languageColumn {
		t.Fatal("unsupported mode must not be selectable")
	}
}

func TestFastModeRestoresDisabledState(t *testing.T) {
	m := New()
	m.lowLatencyTranscription = true
	updated, _ := m.Update(StatusResponseMsg{Response: daemon.Response{OK: true, LowLatencyTranscription: daemon.BoolPtr(false)}})
	m = updated.(Model)
	if m.lowLatencyTranscription || !m.lowLatencySupported {
		t.Fatal("explicit false status must restore accurate mode")
	}
}
