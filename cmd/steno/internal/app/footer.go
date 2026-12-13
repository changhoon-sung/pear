package app

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/jwulff/steno/internal/ui"
)

type shortcut struct {
	key, label string
}

func (m Model) primaryShortcuts() []shortcut {
	hints := []shortcut{{"/", "Archive"}}
	if m.connected {
		pause := "Pause"
		if m.engineStatus == StatusPaused {
			pause = "Resume"
		}
		input := "Mic"
		if m.systemAudio {
			input = "Mic+Sys"
		}
		hints = append(hints, shortcut{KeyPause, pause}, shortcut{KeyEngine, "Engine"}, shortcut{KeyAudio, input})
	}
	return append(hints, shortcut{KeyDiscard, "Discard"}, shortcut{KeyQuit, "Quit"}, shortcut{KeyHelp, "Help"})
}

// Keep every key visible on one line. Drop spacing and then less important
// descriptions on narrow terminals, with the full list always available on ?.
func (m Model) renderFooter() string {
	hints := m.primaryShortcuts()
	columns := 0
	for _, h := range hints {
		columns += lipgloss.Width(h.key + " " + h.label)
	}
	gap := "  "
	if m.width > 0 && columns+2*(len(hints)-1) > m.width {
		gap = " "
		columns += len(hints) - 1
		for _, key := range []string{"/", KeyEngine, KeyQuit, KeyPause, KeyDiscard, KeyAudio} {
			if columns <= m.width {
				break
			}
			for i, h := range hints {
				if h.key == key {
					columns -= lipgloss.Width(" " + h.label)
					hints[i].label = ""
					break
				}
			}
		}
		if columns > m.width {
			return truncateToWidth(renderShortcuts(" ", shortcut{"?", "Help"}), m.width)
		}
	}
	return renderShortcuts(gap, hints...)
}

func renderShortcuts(gap string, hints ...shortcut) string {
	parts := make([]string, 0, len(hints))
	for _, h := range hints {
		text := ui.FooterKeyStyle.Render(h.key)
		if h.label != "" {
			text += ui.FooterDescStyle.Render(" " + h.label)
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, gap)
}

func (m Model) helpLines() []string {
	dups := "Hide dups"
	if m.hideDuplicates {
		dups = "Show dups"
	}
	pause := "Pause recording"
	if m.engineStatus == StatusPaused {
		pause = "Resume recording"
	}
	hints := []shortcut{
		{"/", "Archive"},
		{KeyPause, pause},
		{KeyEngine, "Engine, mode, language and input"},
		{KeyAudio, "Toggle Mic / Mic+Sys (starts a new session)"},
		{KeyDiscard, "Discard this session and quit"},
		{KeyQuit, "Quit and keep this session"},
		{"Shift+N", "New session"},
		{KeyErrorHistory, "Errors"},
		{KeyHealthPulse, "Health check (plays a test phrase)"},
		{KeyToggleDuplicates, dups},
		{"j/k  ↑↓", "Scroll transcript"},
	}
	var lines []string
	for _, h := range hints {
		key := padRight(ui.FooterKeyStyle.Render(h.key), 9)
		for _, row := range strings.Split(ansi.Wrap(h.label, max(1, m.width-9), ""), "\n") {
			lines = append(lines, truncateToWidth(key+row, m.width))
			key = "         "
		}
	}
	return lines
}

func (m Model) helpKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case KeyHelp, KeyEsc:
		m.showHelp = false
	case KeyUp, KeyK:
		m.helpScroll = max(0, m.helpScroll-1)
	case KeyDown, KeyJ:
		m.helpScroll = min(m.helpScroll+1, max(0, len(m.helpLines())-max(1, m.height-3)))
	case KeyQuit, KeyQuitUpper, KeyCtrlC:
		m.showHelp = false
		return m.quit()
	}
	return m, nil
}

func (m Model) renderHelp() string {
	lines := m.helpLines()
	height := max(1, m.height-3)
	start := min(m.helpScroll, max(0, len(lines)-height))
	view := []string{truncateToWidth(ui.TitleStyle.Render("Shortcuts"), m.width), m.renderStatusBar()}
	view = append(view, lines[start:min(start+height, len(lines))]...)
	hint := ui.FooterKeyStyle.Render("? / Esc") + ui.FooterDescStyle.Render("  Close")
	if len(lines) > height {
		hint = renderShortcuts("   ", shortcut{"↑↓", "Scroll"}, shortcut{"Esc", "Close"})
	}
	view = append(view, truncateToWidth(hint, m.width))
	return strings.Join(view, "\n")
}
