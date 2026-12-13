package app

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/jwulff/steno/internal/daemon"
)

func engineKey(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestLiveEnginePickerHasColumnsAndNoCloudShortcut(t *testing.T) {
	m := pickerModel()
	m.lowLatencySupported, m.lowLatencyTranscription = true, true
	if footer := ansi.Strip(m.renderFooter()); !strings.Contains(footer, "e Engine") || strings.Contains(footer, "Cloud") {
		t.Fatal(footer)
	}
	next, cmd := pickerKey(m, engineKey("c"))
	if cmd != nil || next.View() != m.View() {
		t.Fatal("c opened a separate cloud screen")
	}
	next, cmd = pickerKey(m, engineKey("e"))
	if cmd != nil || next.showErrorModal {
		t.Fatal("e must open the engine picker")
	}
	view := ansi.Strip(next.View())
	for _, word := range []string{"Backend", "Mode", "Language", "Input", "Apple Speech", "Deepgram Nova-3", "Fast preview", "Accurate", "English", "한국어", "Mic only", "Mic + system"} {
		if !strings.Contains(view, word) {
			t.Errorf("missing %s in %s", word, view)
		}
	}
	for _, size := range [][2]int{{80, 14}, {60, 12}, {24, 8}, {40, 12}, {32, 10}, {24, 10}, {110, 24}} {
		resized, _ := next.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view = ansi.Strip(resized.View())
		if size[0] >= 60 && !strings.Contains(strings.Split(strings.Split(view, "Backend")[1], "\n")[0], "Input") {
			t.Errorf("expected one row of headers at width %d", size[0])
		}
		if lipgloss.Width(view) > size[0] || lipgloss.Height(view) > size[1] || !strings.Contains(view, "Nova-3") || !strings.Contains(view, "한국어") {
			t.Errorf("%v picker:\n%s", size, view)
		}
	}
	next, cmd = pickerKey(next, tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || next.View() != m.View() {
		t.Fatal("Esc must discard edits")
	}
}

func TestEngineCloudRequiresConfirmation(t *testing.T) {
	m := pickerModel()
	m.lowLatencySupported = true
	m.systemAudio = true
	for _, key := range []tea.KeyMsg{engineKey("e"), {Type: tea.KeyDown}, {Type: tea.KeyEnter}} {
		next, cmd := pickerKey(m, key)
		if cmd != nil {
			t.Fatal("sent before explicit approval")
		}
		m = next
	}
	if view := m.View(); !strings.Contains(view, "Deepgram") || !strings.Contains(view, "Y") || !strings.Contains(view, "system") {
		t.Fatalf("missing cloud consent: %s", view)
	}
	cancelled, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || cancelled.modePending {
		t.Fatal("cancel sent audio")
	}
	_, cmd = pickerKey(cancelled, engineKey("Y"))
	if cmd != nil {
		t.Fatal("stale confirmation after cancel")
	}
	var request daemon.Command
	if err := json.Unmarshal(captureCommand(t, m, engineKey("Y")), &request); err != nil {
		t.Fatal(err)
	}
	if request.RecognitionModel != "nova-3" || request.SystemAudio == nil || !*request.SystemAudio || request.LowLatencyTranscription != nil {
		t.Fatalf("unexpected selection: %+v", request)
	}
}

func TestEnginePickerAppliesOneRequestAndWaitsForAcknowledgement(t *testing.T) {
	m, received, cleanup := modelWithCommandCapture(t, `{"ok":true,"sessionId":"new","recognitionModel":"local","lowLatencyTranscription":false,"locale":"ko-KR","systemAudio":true,"status":"recording","recording":true}`+"\n")
	defer cleanup()
	m.recording, m.engineStatus, m.sessionID = true, StatusRecording, "old"
	m.lowLatencySupported, m.lowLatencyTranscription, m.locale = true, true, "en-US"
	for _, key := range []tea.KeyMsg{engineKey("e"), {Type: tea.KeyRight}, {Type: tea.KeyDown}, {Type: tea.KeyTab}, {Type: tea.KeyDown}, {Type: tea.KeyRight}, {Type: tea.KeyDown}} {
		next, cmd := pickerKey(m, key)
		if cmd != nil {
			t.Fatal("navigating changed live configuration")
		}
		m = next
	}
	updated, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !updated.modePending || updated.locale != "en-US" || updated.systemAudio || !updated.lowLatencyTranscription {
		t.Fatal("selection should await confirmation")
	}
	updated, _ = applyUpdate(updated, cmd())
	var request daemon.Command
	if err := json.Unmarshal(<-received, &request); err != nil {
		t.Fatal(err)
	}
	if request.Cmd != "reconfigure" || request.RecognitionModel != "local" || request.LowLatencyTranscription == nil || *request.LowLatencyTranscription || request.Locale != "ko-KR" || request.SystemAudio == nil || !*request.SystemAudio {
		t.Fatalf("bad request: %+v", request)
	}
	if updated.modePending || updated.locale != "ko-KR" || updated.lowLatencyTranscription || !updated.systemAudio || updated.sessionID != "new" || len(updated.entries) != 1 || !updated.entries[0].IsBoundary {
		t.Fatal("missing confirmed settings or session boundary")
	}
}

func TestEngineNoOpPauseAndReturnToLocal(t *testing.T) {
	m := pickerModel()
	m.lowLatencySupported = true
	m, _ = pickerKey(m, engineKey("e"))
	same, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || same.enginePicker.open {
		t.Fatal("unchanged settings must not split a session")
	}
	m.engineStatus = StatusPaused
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyDown})
	m, cmd = pickerKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.enginePicker.confirming || !strings.Contains(m.View(), "Paused") {
		t.Fatal("cannot resume implicitly")
	}
	m = pickerModel()
	m.lowLatencySupported = true
	m.recognitionModel = "nova-3"
	m, _ = pickerKey(m, engineKey("e"))
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyUp})
	var req daemon.Command
	if err := json.Unmarshal(captureCommand(t, m, tea.KeyMsg{Type: tea.KeyEnter}), &req); err != nil {
		t.Fatal(err)
	}
	if req.RecognitionModel != "local" {
		t.Fatal("could not return to local recognition")
	}
}

func TestEngineConsentDoesNotSurviveDisconnect(t *testing.T) {
	m := pickerModel()
	m, _ = pickerKey(m, engineKey("e"))
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, cmd := pickerKey(m, engineKey("y"))
	if cmd != nil || !m.enginePicker.confirming {
		t.Fatal("lowercase y must not authorize cloud")
	}
	m, _ = applyUpdate(m, DaemonEventErrorMsg{Err: net.ErrClosed})
	if m.enginePicker.open || m.enginePicker.confirming {
		t.Fatal("disconnect should dismiss the picker")
	}
}
