package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jwulff/steno/internal/daemon"
	"github.com/jwulff/steno/internal/db"
	"github.com/jwulff/steno/internal/ui"
)

const archivePageSize = 50

type archiveView struct {
	reader                          *transcriptReader
	open, editing, recordings, more bool
	query, input, confirm, notice   string
	deleteTarget                    string
	rows                            []db.Passage
	selected, offset, detailOffset  int
	job                             *archiveJob
}
type archiveJob struct{ cancel context.CancelFunc }
type archiveResult struct {
	reader  *transcriptReader
	job     *archiveJob
	rows    []db.Passage
	message string
	deleted string
	reload  bool
	err     error
}

func archiveTime(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("use YYYY-MM-DD or YYYY-MM-DDTHH:MM for %q", value)
}

func archiveFilter(query string) (db.ArchiveFilter, error) {
	var f db.ArchiveFilter
	var words []string
	for _, word := range strings.Fields(query) {
		name, value, found := strings.Cut(word, ":")
		if !found {
			words = append(words, word)
			continue
		}
		switch name {
		case "session":
			f.Session = value
		case "speaker":
			f.Speaker = value
		case "source":
			switch value {
			case "sys":
				f.Source = "systemAudio"
			case "mic":
				f.Source = "microphone"
			default:
				f.Source = value
			}
		case "from", "until":
			when, err := archiveTime(value)
			if err != nil {
				return f, err
			}
			if name == "from" {
				f.From = when
			} else {
				f.Until = when
			}
		default:
			words = append(words, word)
		}
	}
	f.Query = strings.Join(words, " ")
	return f, nil
}

func (m Model) loadArchive(offset int) (tea.Model, tea.Cmd) {
	a := &m.archive
	filter, err := archiveFilter(a.query)
	if err != nil {
		a.notice = err.Error()
		return m, nil
	}
	if m.store == nil {
		a.notice = "Waiting for archive. Press g to refresh."
		return m, openStoreCmd()
	}
	filter.Recordings = a.recordings
	a.offset, a.selected, a.detailOffset, a.rows, a.more = offset, 0, 0, nil, false
	job := &archiveJob{}
	a.job = job
	return m, func() tea.Msg {
		rows, err := m.store.Archive(filter, archivePageSize+1, offset)
		return archiveResult{job: job, rows: rows, err: err}
	}
}

func (m Model) archiveResult(r archiveResult) (tea.Model, tea.Cmd) {
	a := &m.archive
	if !a.open || a.job != r.job {
		return m, nil
	}
	a.job = nil
	a.notice = r.message
	if r.err != nil {
		a.notice = r.err.Error()
		return m, nil
	}
	if r.reader != nil {
		r.reader.layout(m.width, m.height)
		a.reader = r.reader
	}
	if r.deleted != "" {
		a.reader = nil
		a.rows, a.selected = nil, 0
		m.entries = slices.DeleteFunc(m.entries, func(e TranscriptEntry) bool { return e.SessionID == r.deleted })
	}
	if r.reload {
		return m.loadArchive(0)
	}
	if r.rows != nil {
		a.more = len(r.rows) > archivePageSize
		a.rows = r.rows[:min(len(r.rows), archivePageSize)]
		a.selected = 0
	}
	return m, nil
}

func (m Model) showRecording() (tea.Model, tea.Cmd) {
	a := &m.archive
	if len(a.rows) == 0 {
		return m, nil
	}
	p := a.rows[a.selected]
	if p.Info != nil && !p.Info.Audio && p.Info.Status != "active" {
		a.notice = "No saved audio for this session."
		return m, nil
	}
	return m.archiveCommand("reveal", p.SessionID)
}

func (m Model) archiveCommand(action string, args ...string) (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	job := &archiveJob{cancel: cancel}
	m.archive.job = job
	m.archive.notice = action + " in progress · Esc cancels"
	if action == "delete" {
		m.archive.notice = "Deleting session…"
	}
	if action == "reveal" {
		m.archive.notice = "Preparing recording for Finder…   Esc cancels"
	}
	return m, func() tea.Msg {
		defer cancel()
		binary, err := daemon.FindBinary()
		if err != nil {
			return archiveResult{job: job, err: err}
		}
		argv := append([]string{"archive", action}, args...)
		if path := os.Getenv("PEAR_DB"); path != "" {
			argv = append(argv, "--db-path", path)
		}
		cmd := exec.CommandContext(ctx, binary, argv...)
		if action == "reveal" {
			// Esc can kill the helper before its Swift defer runs. Keep the
			// intermediate audio in a directory also owned by this caller.
			temp, err := os.MkdirTemp("", "pear-export-")
			if err != nil {
				return archiveResult{job: job, err: err}
			}
			defer os.RemoveAll(temp)
			cmd.Env = append(os.Environ(), "TMPDIR="+temp)
		}
		out, err := cmd.CombinedOutput()
		message := strings.TrimSpace(string(out))
		if ctx.Err() != nil {
			return archiveResult{job: job, message: "Cancelled"}
		}
		if err != nil && message != "" {
			err = fmt.Errorf("%s", message)
		}
		result := archiveResult{job: job, message: message, reload: action != "reveal", err: err}
		if action == "delete" && err == nil {
			result.deleted = args[0]
		}
		return result
	}
}

func editArchiveText(s string, key tea.KeyMsg) string {
	switch key.Type {
	case tea.KeyBackspace:
		r := []rune(s)
		if len(r) > 0 {
			return string(r[:len(r)-1])
		}
	case tea.KeySpace:
		return s + " "
	case tea.KeyCtrlU:
		return ""
	case tea.KeyRunes:
		return s + strings.Map(func(r rune) rune {
			if r < 32 {
				return ' '
			}
			return r
		}, string(key.Runes))
	}
	return s
}

func (m Model) archiveKey(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	a := &m.archive
	k := key.String()
	if k == KeyEsc {
		switch {
		case a.editing || a.confirm != "":
			a.editing, a.confirm, a.input, a.deleteTarget = false, "", "", ""
		case a.job != nil && a.job.cancel != nil:
			a.job.cancel()
		case a.reader != nil:
			a.reader = nil
			a.job = nil
			a.notice = ""
		default:
			m.archive = archiveView{}
		}
		return m, nil
	}
	if a.job != nil {
		return m, nil
	}
	if a.editing {
		if k == KeyEnter {
			if _, err := archiveFilter(a.input); err != nil {
				a.notice = err.Error()
				return m, nil
			}
			a.query, a.editing, a.notice = a.input, false, ""
			return m.loadArchive(0)
		}
		a.input = editArchiveText(a.input, key)
		return m, nil
	}
	if a.confirm == "D" {
		target := a.deleteTarget
		a.confirm, a.deleteTarget = "", ""
		if (k == "y" || k == "Y") && target != "" && a.selected < len(a.rows) && a.rows[a.selected].SessionID == target {
			return m.archiveCommand("delete", target, "--confirm-delete")
		}
		return m, nil
	}
	if a.confirm == "C" {
		if k != KeyEnter {
			a.input = editArchiveText(a.input, key)
			return m, nil
		}
		input := a.input
		a.confirm, a.input = "", ""
		if input == "SEND" {
			return m.archiveCommand("transcribe", a.rows[a.selected].SessionID, "--model", "nova-3")
		}
		a.notice = "Cancelled"
		return m, nil
	}
	if k == "D" && len(a.rows) > 0 {
		selected := a.rows[a.selected]
		if (selected.Info != nil && selected.Info.Status == "active") || (m.recording && m.sessionID == selected.SessionID) {
			a.notice = "Active session. Use d on the live screen to discard it."
			return m, nil
		}
		a.confirm, a.deleteTarget, a.notice = "D", selected.SessionID, ""
		return m, nil
	}
	if a.reader != nil {
		return m.transcriptKey(k)
	}
	switch k {
	case "/":
		a.editing, a.input, a.notice = true, a.query, ""
	case "f":
		return m.showRecording()
	case "g":
		return m.loadArchive(0)
	case KeyTab:
		a.recordings = !a.recordings
		a.query = ""
		return m.loadArchive(0)
	case "[":
		a.detailOffset = max(0, a.detailOffset-3)
	case "]":
		if len(a.rows) > 0 {
			a.detailOffset = min(max(0, len(m.passageLines())-3), a.detailOffset+3)
		}
	case KeyUp, KeyK:
		a.notice = ""
		a.detailOffset = 0
		a.selected = max(0, a.selected-1)
	case KeyDown, KeyJ:
		a.notice = ""
		a.detailOffset = 0
		if a.selected+1 < len(a.rows) {
			a.selected++
		}
	case "pgdown", "right":
		if a.more {
			return m.loadArchive(a.offset + archivePageSize)
		}
	case "pgup", "left":
		if a.offset > 0 {
			return m.loadArchive(a.offset - archivePageSize)
		}
	case KeyEnter, "r", "C":
		if len(a.rows) == 0 {
			return m, nil
		}
		p := a.rows[a.selected]
		switch k {
		case KeyEnter:
			return m.openTranscript()
		case "r":
			return m.archiveCommand("transcribe", p.SessionID)
		default:
			a.confirm, a.input = k, ""
		}
	}
	return m, nil
}

func shortID(id string) string { return id[:min(len(id), 8)] }

func (m Model) passageLines() []string {
	p := m.archive.rows[m.archive.selected]
	return wrapText(strings.Join(strings.Fields(p.Text), " "), max(10, m.width-2))
}

func (m Model) renderArchive() string {
	a := m.archive
	if a.confirm == "D" {
		p := a.rows[a.selected]
		question := "Delete this session?"
		if m.width < 26 {
			question = "Delete session?"
		}
		lines := []string{ui.TitleStyle.Render("Archive · Delete"), m.renderStatusBar(),
			"Session " + shortID(a.deleteTarget) + " · " + p.CapturedAt.Local().Format("Jan 02 15:04"),
			strings.Join(strings.Fields(p.Text), " "), "", "Includes text and audio.", question + " " + ui.FooterKeyStyle.Render("[y/N]")}
		for i, line := range lines {
			lines[i] = truncateToWidth(line, m.width)
		}
		return strings.Join(lines, "\n")
	}
	if a.reader != nil {
		return m.renderTranscriptReader()
	}
	mode, help := "Passages", "from:YYYY-MM-DD  until:YYYY-MM-DD  session:ID  speaker:ID  source:mic|sys"
	if a.recordings {
		mode, help = "Sessions", "  Date & time       Duration   Audio  Location        Title / first words"
	}
	query := a.query
	if a.editing {
		query = a.input + "▌"
	}
	lines := []string{
		m.renderHeader(), m.renderStatusBar(),
		ui.PanelTitleActiveStyle.Render(fmt.Sprintf("ARCHIVE · %s · page %d", mode, 1+a.offset/archivePageSize)),
		"/ " + query,
		ui.DimStyle.Render(help),
	}
	if len(a.rows) > 0 {
		n := max(1, m.height-15)
		if a.recordings {
			n = max(1, m.height-11)
		}
		start := min(max(0, a.selected-n/2), max(0, len(a.rows)-n))
		for i := start; i < min(start+n, len(a.rows)); i++ {
			p := a.rows[i]
			line := fmt.Sprintf("%s  %-8s  %-8s  %-7s  %s", p.CapturedAt.Local().Format("01-02 15:04:05"), shortID(p.SessionID), shortID(p.Speaker), p.Model, strings.Join(strings.Fields(p.Source+" "+p.Text), " "))
			if info := p.Info; info != nil {
				duration := "—"
				if info.EndedAt != nil {
					seconds := max(0, int(info.EndedAt.Sub(p.CapturedAt).Seconds()))
					duration = fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
				} else if info.Status == "active" {
					duration = "Live"
				}
				audio := "—"
				if info.Audio {
					audio = "M4A"
				}
				place := strings.Join(strings.Fields(info.LocationName), " ")
				if place == "" {
					place = "—"
				}
				line = fmt.Sprintf("%s  %-9s  %-5s  %s  %s", p.CapturedAt.Local().Format("2006-01-02 15:04"), duration, audio, padRight(truncateToWidth(place, 14), 14), strings.Join(strings.Fields(p.Text), " "))
			}
			line = truncateToWidth(line, max(1, m.width-3))
			if i == a.selected {
				line = ui.SelectedStyle.Render("> " + line)
			} else {
				line = "  " + line
			}
			lines = append(lines, line)
		}
		p := a.rows[a.selected]
		label := "Session " + p.SessionID
		if p.Info != nil {
			label = fmt.Sprintf("%s · %d segments · Session %s", p.Info.Status, p.Info.Count, p.SessionID)
			if p.Info.LocationName != "" {
				label = p.Info.LocationName + " · " + label
			}
		} else {
			label += " · " + p.CapturedAt.Local().Format(time.RFC3339)
		}
		lines = append(lines, ui.DimStyle.Render(label))
		if p.Speaker != "" {
			lines = append(lines, "Speaker "+p.Speaker)
		}
		if !a.recordings {
			detail := m.passageLines()
			first := min(a.detailOffset, max(0, len(detail)-3))
			lines = append(lines, detail[first:min(first+3, len(detail))]...)
			if len(detail) > 3 {
				lines = append(lines, "[ ] scroll passage")
			}
		}
	} else if a.job == nil {
		lines = append(lines, "No matches. Press / to edit the search.")
	}
	if a.notice != "" {
		lines = append(lines, truncateToWidth(strings.Join(strings.Fields(a.notice), " "), m.width))
	}
	switch a.confirm {
	case "C":
		lines = append(lines, "Send this entire session's audio to Deepgram Nova-3? Type SEND and Enter.", a.input+"▌")
	default:
		for len(lines) < m.height-3 {
			lines = append(lines, "")
		}
		lines = append(lines,
			renderShortcuts("   ", shortcut{"Enter", "Full transcript"}, shortcut{"f", "Show in Finder"}, shortcut{"Esc", "back"}),
			renderShortcuts("   ", shortcut{"/", "search"}, shortcut{"Tab", "sessions/passages"}, shortcut{"↑↓", "select"}, shortcut{"←→", "page"}, shortcut{"g", "refresh"}),
			renderShortcuts("   ", shortcut{"D", "Delete"}, shortcut{"r", "Transcribe locally"}, shortcut{"C", "Nova-3"}))
	}
	for i, line := range lines {
		lines[i] = truncateToWidth(line, m.width)
	}
	return strings.Join(lines, "\n")
}
