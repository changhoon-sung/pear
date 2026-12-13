package app

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jwulff/steno/internal/daemon"
)

func pickerModel() Model {
	m := New()
	m.connected, m.recording = true, true
	m.client = &daemon.Client{}
	m.engineStatus = StatusRecording
	m.locale = "en-US"
	m.width, m.height = 100, 30
	return m
}

func pickerKey(m Model, key tea.KeyMsg) (Model, tea.Cmd) {
	next, cmd := m.Update(key)
	return next.(Model), cmd
}

func TestLanguageSelectionFromEngineKeepsInput(t *testing.T) {
	m := pickerModel()
	m.systemAudio = true
	m, _ = pickerKey(m, engineKey("e"))
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyRight})
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyDown})
	data := captureCommand(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	var command daemon.Command
	if err := json.Unmarshal(data, &command); err != nil {
		t.Fatal(err)
	}
	if command.Cmd != "reconfigure" || command.Locale != "ko-KR" || command.SystemAudio == nil || !*command.SystemAudio {
		t.Fatalf("wrong language command: %+v", command)
	}
}

func TestEngineFailureKeepsConfirmedLanguage(t *testing.T) {
	m := pickerModel()
	m.modePending = true
	got, _ := applyUpdate(m, EngineResponseMsg{Response: daemon.Response{OK: false, Error: "model download failed"}})
	if got.locale != "en-US" || got.modePending || got.errorMessage != "model download failed" {
		t.Fatal("failure must preserve language and report error")
	}
}

func TestLanguageAndAudioRestoreInEnginePicker(t *testing.T) {
	m := pickerModel()
	m, _ = applyUpdate(m, StatusResponseMsg{Response: daemon.Response{OK: true, Locale: "ko-KR", SystemAudio: daemon.BoolPtr(true)}})
	m, _ = pickerKey(m, engineKey("e"))
	if m.enginePicker.draft.language != 1 || !m.enginePicker.draft.system || !strings.Contains(m.renderHeader(), "한국어") {
		t.Fatal("picker did not restore daemon settings")
	}
	m, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || m.enginePicker.open || m.locale != "ko-KR" {
		t.Fatal("cancel changed locale")
	}
}

func TestEnginePickerQuitStillExits(t *testing.T) {
	m := pickerModel()
	m, _ = pickerKey(m, engineKey("e"))
	_, cmd := pickerKey(m, engineKey("q"))
	if cmd == nil {
		t.Fatal("quit blocked by picker")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("expected quit")
	}
}
