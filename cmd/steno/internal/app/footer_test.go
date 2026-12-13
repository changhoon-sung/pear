package app

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestLiveFooterIsOneLineWithOnlyPrimaryShortcuts(t *testing.T) {
	m := New()
	m.connected, m.recording, m.engineStatus = true, true, StatusRecording
	m.lowLatencySupported = true
	m.deviceName = strings.Repeat("회의실 마이크 ", 6)
	m.entries = []TranscriptEntry{{Text: "latest", Source: "microphone"}}
	for _, size := range [][2]int{{200, 24}, {80, 24}, {40, 12}, {52, 10}, {96, 18}, {64, 14}, {200, 24}} {
		width, height := size[0], size[1]
		next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
		m = next.(Model)
		for _, enabled := range []bool{false, true} {
			m.systemAudio = enabled
			footer := ansi.Strip(m.renderFooter())
			if strings.Contains(footer, "\n") || !strings.Contains(footer, "? Help") {
				t.Fatalf("invalid one-line footer at %d: %q", width, footer)
			}
			input := "a Mic"
			if enabled {
				input = "a Mic+Sys"
			}
			if width >= 32 && (!strings.Contains(footer, input) || strings.Contains(footer, "Mic+Sys") != enabled) {
				t.Errorf("%d: wrong input in footer: %s", width, footer)
			}
			if width >= 64 {
				for _, item := range []string{"/ Archive", "p Pause", "e Engine", "d Discard", "q Quit", "? Help"} {
					if strings.Count(footer, item) != 1 {
						t.Errorf("%d: missing %q in %q", width, item, footer)
					}
				}
			}
			for _, item := range []string{"Shift+N", "New session", "Errors", "Health", "dups", "j/k", "↑↓", "30m", "Cloud", "Sys Audio"} {
				if strings.Contains(footer, item) {
					t.Errorf("%d: extra shortcut %q", width, item)
				}
			}
			view := ansi.Strip(m.View())
			if lipgloss.Width(view) > width || lipgloss.Height(view) > height || !strings.HasSuffix(view, footer) || !strings.Contains(view, "latest") {
				t.Fatalf("%dx%d: content or hints overflowed:\n%s", width, height, view)
			}
			if width == 200 && strings.Contains(footer, "\n") {
				t.Error("wide footer should fit one row")
			}
		}
	}
}

func TestFooterReservesRoomForLiveNotices(t *testing.T) {
	m := New()
	m.connected, m.recording, m.engineStatus = true, true, StatusRecording
	m.width, m.height = 64, 16
	m.errorMessage = "Microphone unavailable"
	m.healthPulseNotice = "Running health pulse..."
	for i := 0; i < 50; i++ {
		m.entries = append(m.entries, TranscriptEntry{Text: fmt.Sprintf("item %d", i)})
	}
	view := ansi.Strip(m.View())
	if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "item 49") || !strings.Contains(view, "e Engine") || !strings.Contains(view, "q Quit") {
		t.Fatalf("incomplete live view:\n%s", view)
	}
}

func TestShortTerminalReservesLiveSpeechAndDiscard(t *testing.T) {
	m := New()
	m.connected, m.recording, m.engineStatus = true, true, StatusRecording
	m.lowLatencySupported = true
	for _, size := range [][2]int{{80, 8}, {40, 10}, {32, 10}, {28, 10}, {24, 10}} {
		m.width, m.height = size[0], size[1]
		for _, audio := range []bool{false, true} {
			m.systemAudio = audio
			for _, entries := range [][]TranscriptEntry{nil, {{Text: "hi", Source: "microphone"}}} {
				m.entries = entries
				view := ansi.Strip(m.View())
				if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "? Help") || strings.Contains(m.renderFooter(), "\n") || (len(entries) > 0 && !strings.Contains(view, "hi")) {
					t.Errorf("%dx%d: clipped live screen:\n%s", m.width, m.height, view)
				}
			}
		}
	}
}

func TestShortcutHelpTogglesAndScrolls(t *testing.T) {
	m := pickerModel()
	m.width, m.height = 90, 24
	before := m.View()
	m, cmd := pickerKey(m, engineKey("?"))
	if cmd != nil {
		t.Fatal("help must not send commands")
	}
	help := ansi.Strip(m.View())
	for _, item := range []string{"Shortcuts", "Mic+Sys", "New session", "Errors", "Health", "dups", "j/k", "↑↓", "Esc"} {
		if !strings.Contains(help, item) {
			t.Errorf("missing %q in help: %s", item, help)
		}
	}
	m, _ = pickerKey(m, engineKey("?"))
	if m.View() != before {
		t.Fatal("help did not close")
	}
	m.width, m.height = 24, 8
	m, _ = pickerKey(m, engineKey("?"))
	first := m.View()
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.View() == first || lipgloss.Width(m.View()) > 24 || lipgloss.Height(m.View()) > 8 {
		t.Fatalf("narrow help: %s", m.View())
	}
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if strings.Contains(m.View(), "Shortcuts") {
		t.Fatal("Esc did not close help")
	}
}
