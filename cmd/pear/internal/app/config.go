package app

import (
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
	digits             string
	confirming         bool
	pending            daemon.Command
}

func (m *Model) openConfig(audioOnly bool) {
	p := configPicker{open: true, fromAudioKey: audioOnly, draft: m.currentEngine()}
	if m.minimumDuration != nil {
		p.minimum = *m.minimumDuration
		if m.engineStatus == StatusPaused {
			p.column = lengthField
		}
	}
	m.configPicker = p
}

func (p *configPicker) stepLength(down bool) {
	p.digits = ""
	if down {
		for _, value := range durationPresets {
			if value > p.minimum {
				p.minimum = value
				return
			}
		}
	} else {
		for i := len(durationPresets) - 1; i >= 0; i-- {
			if durationPresets[i] < p.minimum {
				p.minimum = durationPresets[i]
				return
			}
		}
	}
}

func (p *configPicker) editLength(k string) {
	p.column = lengthField
	digits := p.digits
	if k == "backspace" {
		if digits != "" {
			digits = digits[:len(digits)-1]
		}
		if digits == "" {
			p.minimum = 0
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
		p.minimum = seconds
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
			p.column = lengthField
			p.digits = ""
			return m, nil
		}
		// Bubble Tea can group several digits into a single key message.
		if (k != "" && strings.Trim(k, "0123456789.") == "") || (k == "backspace" && p.column == lengthField) {
			p.editLength(k)
			return m, nil
		}
	}
	if paused && p.column != lengthField {
		return m, nil
	}
	switch k {
	case "left", "shift+tab", "right", KeyTab:
		if paused {
			return m, nil
		}
		p.digits = ""
		step := 1
		if k == "left" || k == "shift+tab" {
			step = -1
		}
		count := engineColumns
		if m.minimumDuration != nil {
			count++
		}
		p.column = (p.column + count + step) % count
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
		case lengthField:
			p.stepLength(down)
		}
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
