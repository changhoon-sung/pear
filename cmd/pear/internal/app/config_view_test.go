package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestConfigFocusFollowsSelection(t *testing.T) {
	original := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(original)
	for _, profile := range []termenv.Profile{termenv.TrueColor, termenv.Ascii} {
		lipgloss.SetColorProfile(profile)
		m := openConfig(t, pickerModel(), `{"ok":true,"recording":true,"lowLatencyTranscription":true,"emptySessionMinDurationSeconds":0}`)
		check := func(focus string) {
			t.Helper()
			view := m.View()
			plain := ansi.Strip(view)
			if strings.Count(plain, "▸ ") != 1 || !strings.Contains(plain, "▸ "+focus) || strings.Count(plain, "✓ ") != 4 {
				t.Fatalf("expected only %q to have focus:\n%s", focus, plain)
			}
			if strings.Contains(view, "48;2;") || strings.Contains(plain, "[Backend]") {
				t.Fatal("config should not use filled backgrounds or bracketed headings")
			}
			if profile == termenv.TrueColor && (!strings.Contains(view, "38;2;197;224;99") || !strings.Contains(view, "38;2;255;255;0")) {
				t.Fatal("missing Pear accent or shortcut color")
			}
		}
		check("Apple Speech")
		m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyRight})
		check("Fast preview")
		m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyDown})
		check("Accurate")
		m, _ = pickerKey(m, engineKey("m"))
		check("Off")
		m, _ = pickerKey(m, engineKey("10"))
		check("10s")
		if strings.Count(ansi.Strip(m.View()), "10s") != 1 {
			t.Fatal("typing a preset should not duplicate it")
		}
		m, _ = pickerKey(m, engineKey("m"))
		m, _ = pickerKey(m, engineKey("17"))
		check("17s")
		m.width, m.height = 24, 8
		check("17s")
	}
}
