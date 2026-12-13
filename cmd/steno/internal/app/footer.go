package app

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/jwulff/steno/internal/ui"
)

type shortcut struct {
	key, label, compact string
}

func (m Model) renderFooter() string {
	hints := []shortcut{{"/", "Archive", "Archive"}}
	if m.connected {
		pause := "Pause"
		if m.engineStatus == StatusPaused {
			pause = "Resume"
		}
		hints = append(hints, shortcut{KeyPause, pause, pause}, shortcut{KeyEngine, "Engine", "Engine"})
		dups := "Hide dups"
		if m.hideDuplicates {
			dups = "Show dups"
		}
		hints = append(hints,
			shortcut{"Shift+N", "New session", "New"},
			shortcut{KeyErrorHistory, "Errors", "Errors"}, shortcut{KeyHealthPulse, "Health", "Health"},
			shortcut{KeyToggleDuplicates, dups, "Dups"}, shortcut{"j/k", "Nav", "Nav"},
			shortcut{"↑↓", "Scroll", "Scroll"})
		if m.engineStatus == StatusRecording {
			hints = append(hints, shortcut{KeyDiscard, "Discard & quit", "Discard"})
		}
	}
	hints = append(hints, shortcut{KeyQuit, "Quit", "Quit"})
	footer := wrapShortcuts(hints, m.width, false)
	// Leave room for the header, status, and at least one line of live speech.
	if m.height > 0 && lipgloss.Height(footer)+4 > m.height {
		footer = wrapShortcuts(hints, m.width, true)
	}
	return footer
}

// Measure terminal cells and only wrap between key/description pairs.
func wrapShortcuts(hints []shortcut, width int, compact bool) string {
	var out strings.Builder
	used := 0
	gap := "  "
	if compact {
		gap = " "
	}
	for _, hint := range hints {
		label := hint.label
		if compact || (width > 0 && lipgloss.Width(hint.key+" "+label) > width) {
			label = hint.compact
		}
		part := ui.FooterKeyStyle.Render(hint.key) + ui.FooterDescStyle.Render(" "+label)
		if width > 0 {
			part = truncateToWidth(part, width)
		}
		cells := lipgloss.Width(part)
		if used > 0 {
			if width > 0 && used+len(gap)+cells > width {
				out.WriteByte('\n')
				used = 0
			} else {
				out.WriteString(gap)
				used += len(gap)
			}
		}
		out.WriteString(part)
		used += cells
	}
	return out.String()
}
