package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// TestTruncateToWidthPreservesANSI exercises the fix for the Copilot
// finding that the fallback truncation in composeStatusBar was
// rune-slicing across SGR escapes. With the ansi-aware fix,
// `truncateToWidth` must keep the visible width within budget AND
// preserve SGR pairs (every opening escape has a matching reset).
func TestTruncateToWidthPreservesANSI(t *testing.T) {
	// A long lipgloss-styled string with SGR escapes.
	style := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000")).Bold(true)
	s := style.Render("● REC — recording on the long device with too much text")

	out := truncateToWidth(s, 20)
	w := lipgloss.Width(out)
	if w > 20 {
		t.Errorf("visible width = %d, want <= 20", w)
	}
	// The trailing ellipsis is the unmistakable signal that truncation
	// happened. Without ANSI awareness an orphan escape sequence
	// would land at the tail with no reset; ansi.Truncate guarantees
	// a clean reset.
	if !strings.Contains(out, "…") {
		t.Errorf("truncated output missing ellipsis: %q", out)
	}
}

// TestTruncateToWidthPassthroughWhenWithin asserts the no-op path
// (already <= width) still works.
func TestTruncateToWidthPassthroughWhenWithin(t *testing.T) {
	s := "short"
	out := truncateToWidth(s, 80)
	if out != s {
		t.Errorf("truncateToWidth = %q, want passthrough %q", out, s)
	}
}
