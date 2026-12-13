package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/jwulff/steno/internal/ui"
	"github.com/muesli/termenv"
)

func TestLiveColorsSeparateKeysFromProvisionalSpeech(t *testing.T) {
	original := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(original)

	m := pickerModel()
	m.partials["microphone"] = "draft"
	m.partials["systemAudio"] = "preview"
	panel := m.renderTranscriptPanel(80, 8)
	if !strings.Contains(panel, ui.MicLabelStyle.Render("[MIC] ")) ||
		!strings.Contains(panel, ui.SysLabelStyle.Render("[SYS] ")) {
		t.Error("provisional speech should keep the source colors")
	}
	if !ui.PartialTextStyle.GetItalic() || !strings.Contains(panel, ui.PartialTextStyle.Render("draft▌")) {
		t.Error("provisional text should be italic")
	}
	for label, style := range map[string]lipgloss.Style{"MIC": ui.MicLabelStyle, "SYS": ui.SysLabelStyle} {
		if !strings.Contains(renderMeterCells(label, 1), style.Render("█")) {
			t.Errorf("%s meter does not match its label", label)
		}
	}
	const yellow = "38;2;255;255;0m"
	if !strings.Contains(m.renderFooter(), yellow) || strings.Contains(panel, yellow) ||
		strings.Contains(renderMeterCells("MIC", 8), yellow) {
		t.Error("reserve bright yellow for shortcuts")
	}
}
