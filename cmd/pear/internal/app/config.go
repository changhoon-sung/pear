package app

import (
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

const lengthField = engineColumns

var durationPresets = [...]float64{0, 10, 30, 60}

type configPicker struct {
	open, fromAudioKey bool
	column             int
	draft              engineSettings
	minimum            float64
	custom             float64
	lastColumn         int
	digits             string
	confirming         bool
	pending            daemon.Command
}

func (m *Model) openConfig(audioOnly bool) {
	p := configPicker{open: true, fromAudioKey: audioOnly, draft: m.currentEngine()}
	if m.minimumDuration != nil {
		p.setLength(*m.minimumDuration)
		if m.engineStatus == StatusPaused {
			p.column = lengthField
		}
	}
	m.configPicker = p
}

func (p *configPicker) setLength(seconds float64) {
	p.minimum = seconds
	p.custom = 0
	if !slices.Contains(durationPresets[:], seconds) {
		p.custom = seconds
	}
}

// A typed value remains a stop on the scale until Config closes.
func (p configPicker) lengths() []float64 {
	if p.custom == 0 {
		return durationPresets[:]
	}
	values := append(slices.Clone(durationPresets[:]), p.custom)
	slices.Sort(values)
	return values
}

func (p *configPicker) stepLength(step int) {
	p.digits = ""
	values := p.lengths()
	i := slices.Index(values, p.minimum)
	p.minimum = values[max(0, min(len(values)-1, i+step))]
}

func (p *configPicker) focus(field int) {
	if field == lengthField && p.column != lengthField {
		p.lastColumn = p.column
	}
	p.column = field
	p.digits = ""
}

func (m Model) selectable(field int) bool {
	switch field {
	case lengthField:
		return m.minimumDuration != nil
	case modeColumn:
		return !m.configPicker.draft.cloud && m.lowLatencySupported
	default:
		return true
	}
}

// Tab follows reading order. Arrows stay in the same row or column.
func (m *Model) moveConfig(key string) {
	p := &m.configPicker
	step := 1
	if key == "left" || key == "shift+tab" {
		step = -1
	}
	if key == KeyTab || key == "shift+tab" {
		i := p.column
		for {
			i = (i + step + engineColumns + 1) % (engineColumns + 1)
			if m.selectable(i) {
				p.focus(i)
				return
			}
		}
	}
	width := engineColumnsPerRow(m.width)
	for i := p.column + step; i >= 0 && i < engineColumns && i/width == p.column/width; i += step {
		if m.selectable(i) {
			p.focus(i)
			return
		}
	}
}

func (m *Model) moveConfigVertical(down bool) {
	p := &m.configPicker
	width := engineColumnsPerRow(m.width)
	if p.column == lengthField {
		if !down {
			field := engineColumns - width + p.lastColumn%width
			if !m.selectable(field) {
				field = backendColumn
			}
			p.focus(field)
		}
		return
	}
	col := m.engineChoices(false)[p.column]
	step := 1
	if !down {
		step = -1
	}
	choice := col.selected + step
	if choice < 0 || choice >= len(col.options) {
		field := p.column + step*width
		if field >= engineColumns && m.selectable(lengthField) {
			p.focus(lengthField)
		} else if field >= 0 && field < engineColumns && m.selectable(field) {
			p.focus(field)
		}
		return
	}
	switch p.column {
	case backendColumn:
		p.draft.cloud = choice == 1
	case modeColumn:
		p.draft.fast = choice == 0
	case languageColumn:
		p.draft.language = choice
	case inputColumn:
		p.draft.system = choice == 1
	}
}

func (p *configPicker) editLength(k string) {
	if p.column != lengthField {
		p.focus(lengthField)
	}
	digits := p.digits
	if k == "backspace" {
		if digits != "" {
			digits = digits[:len(digits)-1]
		}
		if digits == "" {
			p.setLength(0)
			p.digits = ""
			return
		}
	} else {
		if k == "." && digits == "" {
			digits = "0"
		}
		digits += k
	}
	if seconds, err := strconv.ParseFloat(digits, 64); err == nil {
		p.digits = digits
		p.setLength(seconds)
	}
}

func (m Model) handleConfigKey(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &m.configPicker
	k := key.String()
	if k == KeyEsc || k == KeyConfig {
		if p.confirming && k == KeyEsc && !p.fromAudioKey {
			p.confirming = false
		} else {
			*p = configPicker{}
		}
		return m, nil
	}
	if !m.connected || m.client == nil || m.modePending {
		return m, nil
	}
	paused := m.engineStatus == StatusPaused
	if p.confirming {
		if k == "n" || k == "N" {
			*p = configPicker{}
			return m, nil
		}
		if k == "Y" || (k == "y" && p.pending.RecognitionModel != "nova-3") {
			if paused && p.pending.SystemAudio != nil {
				p.confirming = false
				return m, nil
			}
			return m.submitConfig(p.pending)
		}
		return m, nil
	}

	if m.minimumDuration != nil {
		if k == "m" {
			p.focus(lengthField)
			return m, nil
		}
		// Bubble Tea can group several digits into a single key message.
		if (k != "" && strings.Trim(k, "0123456789.") == "") || (k == "backspace" && p.column == lengthField) {
			p.editLength(k)
			return m, nil
		}
	}
	if p.column == lengthField && (k == "left" || k == "right") {
		if k == "left" {
			p.stepLength(-1)
		} else {
			p.stepLength(1)
		}
		return m, nil
	}
	if paused && (k != KeyEnter || p.column != lengthField) {
		return m, nil
	}
	switch k {
	case "left", "shift+tab", "right", KeyTab:
		m.moveConfig(k)
	case KeyUp, KeyK, KeyDown, KeyJ:
		m.moveConfigVertical(k == KeyDown || k == KeyJ)
	case KeyEnter:
		return m.applyConfig()
	}
	return m, nil
}

func (m Model) applyConfig() (tea.Model, tea.Cmd) {
	p := &m.configPicker
	draft, current := p.draft, m.currentEngine()
	if draft.cloud {
		draft.fast = current.fast
	}
	req := daemon.Command{Cmd: "reconfigure"}
	if !p.fromAudioKey && m.minimumDuration != nil && p.minimum != *m.minimumDuration {
		minimum := p.minimum
		req.EmptySessionMinDurationSeconds = &minimum
	}
	// Leave the entire engine selection out of a length-only request. In
	// particular, it must neither resume a pause nor change cloud consent.
	if draft != current {
		if m.engineStatus == StatusPaused {
			return m, nil
		}
		req.SystemAudio = daemon.BoolPtr(draft.system)
		req.RecognitionModel = "local"
		if draft.cloud {
			req.RecognitionModel = "nova-3"
		} else if m.lowLatencySupported {
			req.LowLatencyTranscription = daemon.BoolPtr(draft.fast)
		}
		if draft.language != current.language {
			req.Locale = transcriptionLanguages[draft.language].locale
		}
	} else if req.EmptySessionMinDurationSeconds == nil {
		*p = configPicker{}
		return m, nil
	}
	// Freeze the exact request being confirmed, including both choices
	// if the user edited the engine and deletion rule together.
	raisesMinimum := m.minimumDuration != nil && req.EmptySessionMinDurationSeconds != nil && p.minimum > *m.minimumDuration
	if req.RecognitionModel == "nova-3" || raisesMinimum {
		p.pending = req
		p.confirming = true
		return m, nil
	}
	return m.submitConfig(req)
}

func (m Model) submitConfig(req daemon.Command) (tea.Model, tea.Cmd) {
	m.configPicker = configPicker{}
	m.modePending = true
	return m, engineCmd(m.client, req)
}
