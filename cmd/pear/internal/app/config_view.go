package app

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"pear/internal/ui"
)

func durationLabel(seconds float64) string {
	if seconds == 0 {
		return "Off"
	}
	return strconv.FormatFloat(seconds, 'f', -1, 64) + "s"
}

func configField(label string, focused bool) string {
	if focused {
		return ui.ConfigFocusStyle.Render(label)
	}
	return ui.ConfigFieldStyle.Render(label)
}

// Reserve the same two cells for the marker in every state. Changing the
// focus never shifts a label, even in a terminal with colors disabled.
func configOption(label string, selected, focused bool) string {
	switch {
	case !selected:
		return "  " + ui.ConfigOptionStyle.Render(label)
	case focused:
		return ui.ConfigFocusStyle.Render("▸ " + label)
	default:
		return ui.ConfigMarkStyle.Render("✓ ") + ui.ConfigValueStyle.Render(label)
	}
}

func (m Model) lengthRow(compact bool) string {
	p := m.configPicker
	label := "Min length"
	if compact {
		label = "Min"
	}
	focused := p.column == lengthField
	row := ui.FooterKeyStyle.Render("m") + " " + configField(label, focused) + "  "
	current := durationLabel(p.minimum)
	if p.digits != "" {
		current = p.digits + "s"
	}
	selected := configOption(current, true, focused)
	if compact || m.width < 54 {
		return row + selected
	}

	var options []string
	preset := false
	for _, v := range durationPresets {
		if p.minimum == v {
			options = append(options, selected)
			preset = true
		} else {
			options = append(options, configOption(durationLabel(v), false, false))
		}
	}
	if !preset {
		options = append(options, selected)
	}
	full := row + strings.Join(options, "  ")
	if lipgloss.Width(full) > m.width {
		return row + selected
	}
	return full
}

func (m Model) configNote() string {
	p := m.configPicker
	if m.engineStatus == StatusPaused {
		if m.minimumDuration != nil {
			if m.width >= 45 {
				return "Paused · Type seconds or ↑↓ · 0 = Off"
			}
			return "Paused · Min length only"
		}
		return "Paused · Esc, p resumes"
	}
	if m.minimumDuration == nil {
		return "Restart Pear to set the minimum length"
	}
	if p.column == lengthField {
		if m.width < 50 {
			return "Type seconds · 0 off"
		}
		return "Type seconds or use ↑↓ for presets · 0 = Off"
	}
	if p.draft.cloud {
		if m.width < 50 {
			return "Nova-3 · API key needed"
		}
		return "Deepgram Nova-3 · Requires DEEPGRAM_API_KEY"
	}
	if p.draft.fast {
		if m.width < 50 {
			return "Fast + Accurate"
		}
		return "Fast preview · Accurate finals only"
	}
	return "Accurate only"
}

func (m Model) configConfirmation() string {
	p := m.configPicker
	req := p.pending
	heading := "Confirm minimum length"
	yes, back := "y", "Back"
	var body []string
	if req.RecognitionModel == "nova-3" {
		heading = "Deepgram Nova-3"
		yes = "Y"
		source := "microphone audio"
		if req.SystemAudio != nil && *req.SystemAudio {
			source = "microphone and system audio"
		}
		if m.width < 36 {
			source = strings.Replace(source, "microphone", "mic", 1)
		}
		body = append(body, "Send "+source+" to Deepgram? Charges may apply.")
	}
	if seconds := req.EmptySessionMinDurationSeconds; seconds != nil && m.minimumDuration != nil && *seconds > *m.minimumDuration {
		scope := "for future sessions"
		if m.recording && m.engineStatus != StatusPaused {
			scope = "starting now"
		}
		body = append(body, "Delete text and audio under "+durationLabel(*seconds)+" "+scope+"?")
	}
	if p.fromAudioKey {
		back = "Cancel"
	}
	width := max(1, m.width)
	keys := renderShortcuts("   ", shortcut{yes, "Apply"}, shortcut{"Esc", back})
	if lipgloss.Width(keys) > width {
		keys = ui.FooterKeyStyle.Render(yes + " / Esc")
	}
	return strings.Join([]string{truncateToWidth(ui.TitleStyle.Render(heading), width), ansi.Wrap(strings.Join(body, " "), width, ""), keys}, "\n")
}

func (m Model) renderConfig() string {
	if m.configPicker.confirming {
		return m.configConfirmation()
	}
	width := max(1, m.width)
	height := m.height
	if height == 0 {
		height = 12
	}
	rows := m.engineRows(width)
	heading := ui.TitleStyle.Render("Config")
	showMinimum := m.minimumDuration != nil
	inline := showMinimum && height < len(rows)+3
	if inline {
		heading += "  " + m.lengthRow(true)
	} else if width >= 36 {
		heading += "  " + ui.DimStyle.Render("· Engine")
	}
	lines := []string{heading}
	if height >= 15 {
		lines = append(lines, m.renderStatusBar(), "")
	}
	lines = append(lines, rows...)
	if showMinimum && !inline {
		if height >= 14 {
			lines = append(lines, "")
		}
		lines = append(lines, m.lengthRow(false))
	}
	if height >= 14 {
		lines = append(lines, "")
	}
	navigate := renderShortcuts("   ", shortcut{"←→", "Field"}, shortcut{"↑↓", "Choose"})
	apply := renderShortcuts("   ", shortcut{"Enter", "Apply"}, shortcut{"Esc", "Cancel"})
	keys := []string{navigate + "   " + apply}
	if lipgloss.Width(keys[0]) > width {
		if width >= 24 && height >= len(lines)+3 {
			keys = []string{navigate, apply}
		} else {
			keys = []string{ui.FooterKeyStyle.Render("←→ ↑↓   Enter   Esc")}
		}
	}
	if len(lines)+len(keys) < height {
		lines = append(lines, ui.DimStyle.Render(m.configNote()))
	}
	lines = append(lines, keys...)
	for i, line := range lines {
		lines[i] = truncateToWidth(line, width)
	}
	return strings.Join(lines, "\n")
}
