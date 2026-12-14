package app

import "strings"

const (
	backendColumn = iota
	modeColumn
	languageColumn
	inputColumn
	engineColumns
)

// Changes stay local to the picker until Enter. The daemon confirms the new
// configuration in one response for the same live session.
type engineSettings struct {
	cloud, fast, system bool
	language            int
}

func (m Model) currentEngine() engineSettings {
	return engineSettings{cloud: m.recognitionModel == "nova-3", fast: m.lowLatencyTranscription,
		language: languageIndex(m.locale), system: m.systemAudio}
}

type engineColumn struct {
	title    string
	options  []string
	selected int
}

func (m Model) engineChoices(short bool) [engineColumns]engineColumn {
	d := m.configPicker.draft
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

// Rendering and keyboard navigation must agree on where a row wraps.
func engineColumnsPerRow(width int) int {
	if width < 60 {
		return 2
	}
	return engineColumns
}

func (m Model) engineRows(width int) []string {
	p := m.configPicker
	var lines []string
	// Keep all four columns together when their longest labels fit.
	perRow := engineColumnsPerRow(width)
	widths := [engineColumns]int{18, 15, 12, 15}
	if perRow < engineColumns {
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
	for start := 0; start < engineColumns; start += perRow {
		if start > 0 && m.height >= 15 {
			lines = append(lines, "")
		}
		for row := -1; row < 2; row++ {
			var line strings.Builder
			for i := start; i < start+perRow; i++ {
				cell := widths[i]
				col := cols[i]
				var text string
				if row < 0 {
					text = "  " + configField(col.title, p.column == i)
				} else if row < len(col.options) {
					text = configOption(col.options[row], col.selected == row, p.column == i)
				}
				line.WriteString(padRight(truncateToWidth(text, cell-1), cell))
			}
			lines = append(lines, strings.TrimRight(line.String(), " "))
		}
	}
	return lines
}
