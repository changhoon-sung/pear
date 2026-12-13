package app

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestLiveFooterWrapsCompleteShortcuts(t *testing.T) {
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
			action := "a Sys Audio On"
			if enabled {
				action = "a Sys Audio Off"
			}
			footer := ansi.Strip(m.renderFooter())
			if !strings.Contains(footer, action) || !strings.HasPrefix(footer, "/ Archive") || strings.Index(footer, action) < strings.Index(footer, "h Health") {
				t.Errorf("%dx%d: missing or misplaced %q: %q", width, height, action, footer)
			}
			for _, item := range []string{"/ Archive", "p Pause 30m", "P Pause", "Shift+N New session", "l Language", "e Engine", "E Errors", "h Health", "d Hide dups", "q Quit"} {
				if strings.Count(footer, item) != 1 {
					t.Errorf("width %d: broken shortcut %q in %q", width, item, footer)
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
	if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "item 49") || !strings.Contains(view, "a Sys Audio On") || !strings.Contains(view, "q Quit") {
		t.Fatalf("incomplete live view:\n%s", view)
	}
}

func TestShortTerminalReservesLiveSpeechAndAudioToggle(t *testing.T) {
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
				if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "a Sys") || !strings.Contains(view, "q Quit") || (len(entries) > 0 && !strings.Contains(view, "hi")) {
					t.Errorf("%dx%d: clipped live screen:\n%s", m.width, m.height, view)
				}
			}
		}
	}
}
