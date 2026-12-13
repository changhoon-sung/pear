package app

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/jwulff/steno/internal/ui"
)

type shortcut struct {
	key, label, compact string
}

// Keep the audio toggle first. Its label describes what pressing a will do.
func (m Model) renderFooter() string {
	var hints []shortcut
	if m.connected {
		audio := "On"
		if m.systemAudio {
			audio = "Off"
		}
		hints = append(hints, shortcut{KeySystemAudio, "Sys Audio " + audio, "Sys " + audio})
	}
	hints = append(hints, shortcut{"/", "Archive", "Archive"})
	if m.connected {
		if m.engineStatus == StatusPaused {
			hints = append(hints, shortcut{"p/P", "Resume", "Resume"})
		} else {
			hints = append(hints, shortcut{KeyPause, "Pause 30m", "30m"}, shortcut{KeyPauseIndefinite, "Pause", "Pause"})
		}
		model := "Cloud"
		if m.recognitionModel == "nova-3" {
			model = "Use local"
		}
		mode := "Low latency"
		if m.lowLatencySupported {
			mode = "Low latency:off"
			if m.lowLatencyTranscription {
				mode = "Low latency:on"
			}
		}
		dups := "Hide dups"
		if m.hideDuplicates {
			dups = "Show dups"
		}
		hints = append(hints,
			shortcut{"c", model, model}, shortcut{"f", mode, "Latency"},
			shortcut{KeyLanguage, "Language", "Lang"}, shortcut{"Shift+N", "New session", "New"},
			shortcut{KeyErrorHistory, "Errors", "Errors"}, shortcut{KeyHealthPulse, "Health", "Health"},
			shortcut{KeyToggleDuplicates, dups, "Dups"}, shortcut{"j/k", "Nav", "Nav"},
			shortcut{"↑↓", "Scroll", "Scroll"})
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
