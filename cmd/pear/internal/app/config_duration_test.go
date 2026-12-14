package app

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"pear/internal/daemon"
)

func openConfig(t *testing.T, m Model, status string) Model {
	t.Helper()
	var r daemon.Response
	if err := json.Unmarshal([]byte(status), &r); err != nil {
		t.Fatal(err)
	}
	m, _ = applyUpdate(m, StatusResponseMsg{Response: r})
	m.width, m.height = 80, 16
	m, _ = pickerKey(m, engineKey("c"))
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "Config") || !strings.Contains(view, "Min length") {
		t.Fatal(view)
	}
	return m
}

func TestConfigLengthOnlyKeepsCloudAndWaitsForReply(t *testing.T) {
	before := `{"ok":true,"status":"recording","sessionId":"same","recording":true,"systemAudio":true,"recognitionModel":"nova-3","lowLatencyTranscription":true,"emptySessionMinDurationSeconds":0}`
	after := strings.Replace(before, `"emptySessionMinDurationSeconds":0`, `"emptySessionMinDurationSeconds":17`, 1)
	m, received, cleanup := modelWithCommandCapture(t, after+"\n")
	defer cleanup()
	m = openConfig(t, m, before)
	for _, k := range []tea.KeyMsg{engineKey("m"), engineKey("1"), engineKey("7"), {Type: tea.KeyEnter}} {
		var cmd tea.Cmd
		m, cmd = pickerKey(m, k)
		if cmd != nil {
			t.Fatal("unexpected command before confirmation")
		}
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "17s") || !strings.Contains(v, "Delete") || strings.Contains(v, "Deepgram") {
		t.Fatal(v)
	}
	confirmed, cmd := pickerKey(m, engineKey("y"))
	if cmd == nil || !confirmed.modePending {
		t.Fatal("missing pending change")
	}
	result, _ := applyUpdate(confirmed, cmd())
	var req map[string]any
	if err := json.Unmarshal(<-received, &req); err != nil {
		t.Fatal(err)
	}
	if len(req) != 2 || req["emptySessionMinDurationSeconds"] != float64(17) {
		t.Fatalf("unexpected engine change: %v", req)
	}
	if result.modePending || result.sessionID != "same" || result.recognitionModel != "nova-3" {
		t.Fatal("engine changed")
	}
	result, _ = pickerKey(result, engineKey("c"))
	if !strings.Contains(ansi.Strip(result.View()), "17s") {
		t.Fatal(result.View())
	}
}

func TestConfigPausedDisableAndCancel(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"paused":true,"status":"paused","recording":false,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":30}`)
	m, _ = pickerKey(m, engineKey("m"))
	m, _ = pickerKey(m, engineKey("0"))
	cancelled, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || cancelled.engineStatus != StatusPaused {
		t.Fatal("cancel resumed capture")
	}
	cancelled, _ = pickerKey(cancelled, engineKey("c"))
	if !strings.Contains(ansi.Strip(cancelled.View()), "30s") {
		t.Fatal("cancel lost the saved minimum")
	}
	var req map[string]any
	if err := json.Unmarshal(captureCommand(t, m, tea.KeyMsg{Type: tea.KeyEnter}), &req); err != nil {
		t.Fatal(err)
	}
	if len(req) != 2 || req["emptySessionMinDurationSeconds"] != float64(0) {
		t.Fatalf("must explicitly disable, without resuming: %v", req)
	}
}

func TestConfigLengthLayout(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"recording":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":17}`)
	for _, size := range [][2]int{{24, 8}, {32, 10}, {50, 10}, {60, 8}, {80, 14}, {120, 24}} {
		m.width, m.height = size[0], size[1]
		view := ansi.Strip(m.View())
		if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "17s") || !strings.Contains(view, "Enter") || !strings.Contains(view, "Esc") {
			t.Errorf("%v\n%s", size, view)
		}
	}
}

func TestConfigCombinedChangeRequiresCloudConsent(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"sessionId":"one","status":"recording","recording":true,"systemAudio":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":0}`)
	for _, key := range []tea.KeyMsg{{Type: tea.KeyDown}, engineKey("m"), {Type: tea.KeyRight}, {Type: tea.KeyEnter}, engineKey("y")} {
		var cmd tea.Cmd
		m, cmd = pickerKey(m, key)
		if cmd != nil {
			t.Fatal("cloud request without Y")
		}
	}
	for _, size := range [][2]int{{80, 12}, {36, 10}, {24, 8}} {
		m.width, m.height = size[0], size[1]
		v := ansi.Strip(m.View())
		if lipgloss.Width(v) > m.width || lipgloss.Height(v) > m.height || !strings.Contains(v, "Deepgram") || !strings.Contains(v, "Delete") || !strings.Contains(v, "10s") || !strings.Contains(v, "Esc") {
			t.Fatalf("%v\n%s", size, v)
		}
	}
	back, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || !back.configPicker.open || back.configPicker.confirming {
		t.Fatal("Esc should return to draft")
	}
	var req daemon.Command
	if err := json.Unmarshal(captureCommand(t, m, engineKey("Y")), &req); err != nil {
		t.Fatal(err)
	}
	if req.RecognitionModel != "nova-3" || req.SystemAudio == nil || !*req.SystemAudio || req.EmptySessionMinDurationSeconds == nil || *req.EmptySessionMinDurationSeconds != 10 {
		t.Fatalf("unexpected config: %+v", req)
	}
}

func TestConfigPresetStepsAndCancellation(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"recording":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":0}`)
	for i := 0; i < 4; i++ {
		m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyTab})
	}
	if m.configPicker.column != lengthField {
		t.Fatal("Tab must reach the minimum length")
	}
	for _, seconds := range []float64{10, 30, 60} {
		m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyRight})
		if m.configPicker.minimum != seconds {
			t.Fatal("preset missing")
		}
	}
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyLeft})
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, cmd := pickerKey(m, engineKey("n"))
	if cmd != nil || m.configPicker.open || *m.minimumDuration != 0 {
		t.Fatal("cancel must keep minimum disabled")
	}
}

func TestConfigFailedSaveRetainsPreviousLength(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"recording":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":30}`)
	m, _ = pickerKey(m, engineKey("12.5"))
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyBackspace})
	m, _ = pickerKey(m, engineKey("7"))
	if m.configPicker.minimum != 12.7 {
		t.Fatal("could not edit fractional seconds")
	}
	m, cmd := pickerKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.modePending || *m.minimumDuration != 30 {
		t.Fatal("changed before confirmation")
	}
	m, _ = applyUpdate(m, EngineResponseMsg{Response: daemon.Response{Error: "save failed"}})
	if m.modePending || *m.minimumDuration != 30 || m.errorMessage != "save failed" {
		t.Fatal("failed save changed the minimum")
	}
}

func TestConfigArrowsFollowVisibleRows(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"recording":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":17}`)
	m.width, m.height = 40, 12
	press := func(key tea.KeyType, field int, seconds float64) {
		t.Helper()
		next, cmd := pickerKey(m, tea.KeyMsg{Type: key})
		m = next
		if cmd != nil || m.configPicker.column != field || m.configPicker.minimum != seconds {
			t.Fatalf("after %v, expected field %d, %.1fs\n%s", key, field, seconds, ansi.Strip(m.View()))
		}
	}
	press(tea.KeyLeft, backendColumn, 17)
	press(tea.KeyRight, modeColumn, 17)
	press(tea.KeyRight, modeColumn, 17)
	press(tea.KeyDown, modeColumn, 17)
	press(tea.KeyDown, inputColumn, 17)
	press(tea.KeyUp, modeColumn, 17)
	press(tea.KeyTab, languageColumn, 17)
	press(tea.KeyRight, inputColumn, 17)
	press(tea.KeyDown, inputColumn, 17)
	press(tea.KeyDown, lengthField, 17)
	press(tea.KeyRight, lengthField, 30)
	press(tea.KeyLeft, lengthField, 17)
	press(tea.KeyLeft, lengthField, 10)
	press(tea.KeyUp, inputColumn, 10)
	press(tea.KeyTab, lengthField, 10)
	press(tea.KeyTab, backendColumn, 10)
	press(tea.KeyShiftTab, lengthField, 10)
}

func TestConfigCustomLengthStaysInVisualOrder(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"recording":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":0}`)
	m, _ = pickerKey(m, engineKey("17"))
	for _, w := range []int{80, 40, 24} {
		m.width, m.height = w, 8
		v := ansi.Strip(m.View())
		if !strings.Contains(v, "▸ 17s") || strings.Index(v, "10s") < strings.Index(v, "Input") || strings.Index(v, "30s") < strings.Index(v, "17s") || strings.Index(v, "10s") > strings.Index(v, "17s") {
			t.Fatalf("%d\n%s", w, v)
		}
	}
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyRight})
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyLeft})
	if m.configPicker.minimum != 17 {
		t.Fatal("custom length was lost")
	}
}

func TestConfigPausedUsesHorizontalLengthOnly(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"status":"paused","paused":true,"emptySessionMinDurationSeconds":10}`)
	for _, k := range []tea.KeyType{tea.KeyRight, tea.KeyUp, tea.KeyTab} {
		next, cmd := pickerKey(m, tea.KeyMsg{Type: k})
		if cmd != nil || next.configPicker.column != lengthField || next.configPicker.minimum != 30 {
			t.Fatal("paused navigation left length field or changed capture")
		}
		m = next
	}
}

func TestConfigTypingPresetDoesNotKeepPartialDigits(t *testing.T) {
	m := openConfig(t, pickerModel(), `{"ok":true,"recording":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":0}`)
	m, _ = pickerKey(m, engineKey("1"))
	m, _ = pickerKey(m, engineKey("0"))
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyLeft})
	if m.configPicker.minimum != 0 {
		t.Fatal("1s was only an intermediate keystroke")
	}
}
