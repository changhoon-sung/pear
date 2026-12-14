package app

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func padRight(s string, width int) string {
	// Get visible length (ignoring ANSI codes)
	visible := lipgloss.Width(s)
	if visible >= width {
		return s
	}
	return s + strings.Repeat(" ", width-visible)
}

// truncateToWidth shortens a (possibly ANSI-styled) string so its visible
// width is at most `width`, appending an ellipsis. Uses
// `ansi.Truncate` from `charmbracelet/x/ansi` so SGR escapes are
// preserved correctly — naive rune-slicing would chop mid-escape and
// emit orphan styling that bleeds into the rest of the line. The
// previous implementation (rune-slice + ellipsis) was the source of the
// cluster-4 review's "ANSI codes break under fallback truncation"
// finding.
func truncateToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	visible := lipgloss.Width(s)
	if visible <= width {
		return s
	}
	// `ansi.Truncate` accepts `length` as visible-cell count and an
	// optional tail string, total visible width = length + tail width.
	// We want the final visible width to equal `width`, so subtract the
	// tail's visible width. The ellipsis is one cell wide.
	const tail = "…"
	tailWidth := lipgloss.Width(tail)
	if width <= tailWidth {
		// Degenerate: the budget is too small for tail + at least one
		// content cell. Return just the tail (or empty if even the tail
		// doesn't fit).
		if width >= tailWidth {
			return tail
		}
		return ""
	}
	return ansi.Truncate(s, width-tailWidth, tail)
}

func wrapText(text string, width int) []string {
	if width <= 0 {
		return []string{text}
	}

	var lines []string
	for _, paragraph := range strings.Split(text, "\n") {
		var current string
		for _, word := range strings.Fields(paragraph) {
			if current == "" {
				current = word
			} else if len(current)+1+len(word) <= width {
				current += " " + word
			} else {
				lines = append(lines, current)
				current = word
			}
		}
		if current != "" {
			lines = append(lines, current)
		} else {
			lines = append(lines, "")
		}
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}
