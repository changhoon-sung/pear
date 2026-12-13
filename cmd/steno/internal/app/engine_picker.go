package app

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/jwulff/steno/internal/daemon"
	"github.com/jwulff/steno/internal/ui"
)

const (
	backendColumn = iota
	modeColumn
	languageColumn
	inputColumn
	engineColumns
)

// Changes stay local to the picker until Enter. The daemon confirms the new
// configuration in one response, so changing four fields creates one boundary.
type engineSettings struct {
	cloud, fast, system bool
	language            int
}

type enginePicker struct {
	open, confirming bool
	fromAudioKey     bool
	column           int
	draft            engineSettings
}

func (m Model) currentEngine() engineSettings {
	return engineSettings{cloud: m.recognitionModel == "nova-3", fast: m.lowLatencyTranscription,
		language: languageIndex(m.locale), system: m.systemAudio}
}

func (m Model) handleEngineKey(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &m.enginePicker
	k := key.String()
	if k == KeyEsc || k == KeyEngine {
		if p.confirming && k == KeyEsc && !p.fromAudioKey {
			p.confirming = false
		} else {
			*p = enginePicker{}
		}
		return m, nil
	}
	if !m.connected || m.client == nil || m.modePending || m.engineStatus == StatusPaused {
		p.confirming = false
		return m, nil
	}
	if p.confirming {
		if k != "Y" {
			return m, nil
		}
		return m.applyEngine()
	}
	switch k {
	case "left", "shift+tab", "right", KeyTab:
		step := 1
		if k == "left" || k == "shift+tab" {
			step = -1
		}
		p.column = (p.column + engineColumns + step) % engineColumns
		if p.column == modeColumn && (p.draft.cloud || !m.lowLatencySupported) {
			p.column += step
		}
	case KeyUp, KeyK, KeyDown, KeyJ:
		down := k == KeyDown || k == KeyJ
		switch p.column {
		case backendColumn:
			p.draft.cloud = down
		case modeColumn:
			p.draft.fast = !down
		case languageColumn:
			if down {
				p.draft.language = min(len(transcriptionLanguages)-1, p.draft.language+1)
			} else {
				p.draft.language = max(0, p.draft.language-1)
			}
		case inputColumn:
			p.draft.system = down
		}
	case KeyEnter:
		current := m.currentEngine()
		if p.draft.cloud {
			p.draft.fast = current.fast
		}
		if p.draft == current && m.recording {
			*p = enginePicker{}
		} else {
			return m.applyEngine()
		}
	}
	return m, nil
}

func (m Model) applyEngine() (tea.Model, tea.Cmd) {
	draft := m.enginePicker.draft
	// Both the picker and the audio shortcut must confirm cloud inputs.
	if draft.cloud && !m.enginePicker.confirming {
		m.enginePicker.confirming = true
		return m, nil
	}
	req := daemon.Command{Cmd: "reconfigure", SystemAudio: daemon.BoolPtr(draft.system), RecognitionModel: "local"}
	if draft.cloud {
		req.RecognitionModel = "nova-3"
	} else if m.lowLatencySupported {
		req.LowLatencyTranscription = daemon.BoolPtr(draft.fast)
	}
	if draft.language != languageIndex(m.locale) {
		req.Locale = transcriptionLanguages[draft.language].locale
	}
	m.enginePicker = enginePicker{}
	m.modePending = true
	return m, engineCmd(m.client, req)
}

type engineColumn struct {
	title    string
	options  []string
	selected int
}

func (m Model) engineChoices(short bool) [engineColumns]engineColumn {
	d := m.enginePicker.draft
	cols := [engineColumns]engineColumn{
		{title: "Backend", options: []string{"Apple Speech", "Deepgram Nova-3"}},
		{title: "Mode", options: []string{"Fast preview", "Accurate"}},
		{title: "Language", selected: d.language},
		{title: "Input", options: []string{"Mic only", "Mic + system"}},
	}
	for _, lang := range transcriptionLanguages {
		cols[languageColumn].options = append(cols[languageColumn].options, lang.label)
	}
	if short {
		cols[backendColumn].options = []string{"Apple", "Nova-3"}
		cols[modeColumn].options[0] = "Fast"
		cols[inputColumn].options = []string{"Mic", "Mic + sys"}
	}
	if d.cloud {
		cols[backendColumn].selected = 1
		cols[modeColumn].options = []string{"Streaming"}
	} else if !m.lowLatencySupported {
		cols[modeColumn].options = []string{"Default"}
	} else if !d.fast {
		cols[modeColumn].selected = 1
	}
	if d.system {
		cols[inputColumn].selected = 1
	}
	return cols
}

func (m Model) renderEnginePicker() string {
	p := m.enginePicker
	width := max(1, m.width)
	if p.confirming {
		source := "microphone audio"
		if p.draft.system {
			source = "microphone and system audio"
		}
		body := "Send " + source + " to Deepgram Nova-3? A new session starts. Charges may apply."
		back := "Back"
		if p.fromAudioKey {
			back = "Cancel"
		}
		return strings.Join([]string{ui.TitleStyle.Render("Deepgram Nova-3"), ansi.Wrap(body, width, ""), renderShortcuts("   ", shortcut{"Y", "Send"}, shortcut{"Esc", back})}, "\n")
	}
	// Keep all four columns together when their longest labels fit.
	perRow := engineColumns
	widths := [engineColumns]int{18, 15, 12, 15}
	if width < 60 {
		perRow = 2
		for i := range widths {
			widths[i] = width / 2
		}
	} else {
		extra := min(9, (width-60)/engineColumns)
		for i := range widths {
			widths[i] += extra
		}
	}
	cols := m.engineChoices(width < 36)
	active := "Apple Speech"
	if m.recognitionModel == "nova-3" {
		active = "Deepgram Nova-3"
	}
	heading := ui.TitleStyle.Render("Live engine")
	if width >= 36 {
		heading += "  " + ui.DimStyle.Render("Active · "+active)
	}
	lines := []string{heading}
	if m.height >= 14 {
		lines = append(lines, m.renderStatusBar(), "")
	}
	for start := 0; start < engineColumns; start += perRow {
		if start > 0 && m.height >= 13 {
			lines = append(lines, "")
		}
		for row := -1; row < 2; row++ {
			var line strings.Builder
			for i := start; i < start+perRow; i++ {
				cell := widths[i]
				col := cols[i]
				var text string
				if row < 0 {
					text = ui.PanelTitleStyle.Render(" " + col.title)
					if p.column == i {
						text = ui.SelectedStyle.Render("[" + col.title + "]")
					}
				} else if row < len(col.options) {
					text = "  " + col.options[row]
					if col.selected == row {
						text = ui.SelectedStyle.Render("● " + col.options[row])
					}
				}
				line.WriteString(padRight(truncateToWidth(text, cell-1), cell))
			}
			lines = append(lines, strings.TrimRight(line.String(), " "))
		}
	}
	if m.height >= 13 {
		lines = append(lines, "")
	}
	note := "Accurate only · Changes start a new session"
	if p.draft.fast {
		note = "Fast preview · Accurate finals only · New session"
	}
	if p.draft.cloud {
		note = "Deepgram Nova-3 · Requires DEEPGRAM_API_KEY"
	}
	if m.engineStatus == StatusPaused {
		note = "Paused. Esc, then p to resume."
	}
	if width < 50 {
		note = "Accurate only"
		if p.draft.fast {
			note = "Fast + Accurate"
		}
		if p.draft.cloud {
			note = "Nova-3 · API key needed"
		}
		if m.engineStatus == StatusPaused {
			note = "Paused · Esc, p resumes"
		}
	}
	if m.height == 0 || m.height > len(lines)+1 {
		lines = append(lines, ui.DimStyle.Render(note))
	}
	navigate := renderShortcuts("   ", shortcut{"←→", "Column"}, shortcut{"↑↓", "Choose"})
	apply := renderShortcuts("   ", shortcut{"Enter", "Apply"}, shortcut{"Esc", "Cancel"})
	if width >= 54 {
		lines = append(lines, navigate+"   "+apply)
	} else if m.height > 0 && len(lines)+2 > m.height {
		lines = append(lines, ui.FooterKeyStyle.Render("←→ ↑↓   Enter   Esc"))
	} else {
		lines = append(lines, navigate, apply)
	}
	for i, line := range lines {
		lines[i] = truncateToWidth(line, width)
	}
	return strings.Join(lines, "\n")
}
