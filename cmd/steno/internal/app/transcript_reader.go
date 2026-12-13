package app

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/jwulff/steno/internal/db"
	"github.com/jwulff/steno/internal/ui"
)

// The list stays intact behind the reader. Wrap once when opening a version
// or resizing, so live level events never reformat a multi-hour transcript.
type transcriptReader struct {
	versions   []db.TranscriptVersion
	index, top int
	lines      []string
	plainText  string
	anchor     string
}

func (m Model) openTranscript() (tea.Model, tea.Cmd) {
	a := &m.archive
	if m.store == nil || len(a.rows) == 0 {
		return m, nil
	}
	p := a.rows[a.selected]
	job := &archiveJob{}
	a.job = job
	a.notice = "Opening transcript…"
	return m, func() tea.Msg {
		versions, err := m.store.SessionTranscript(p.SessionID)
		r := &transcriptReader{versions: versions, anchor: p.ID}
		if p.ID != "" {
			for i, v := range versions {
				for _, row := range v.Rows {
					if row.ID == p.ID {
						r.index = i
						break
					}
				}
			}
		}
		return archiveResult{job: job, reader: r, err: err}
	}
}

func readerHeight(height int) int { return max(1, height-7) }

func (r *transcriptReader) layout(width, height int) {
	oldLength := len(r.lines)
	r.lines = nil
	r.plainText = ""
	if len(r.versions) == 0 {
		r.top = 0
		return
	}
	rows := r.versions[r.index].Rows
	labels := map[string]int{}
	var plain strings.Builder
	bodyWidth := max(2, min(100, width-4))
	for i := 0; i < len(rows); {
		p := rows[i]
		end := i + 1
		words := []string{p.Text}
		size := len(p.Text)
		for end < len(rows) {
			next := rows[end]
			if next.Source != p.Source || next.Speaker != p.Speaker || next.CapturedAt.Sub(rows[end-1].CapturedAt) > 12*time.Second || size+len(next.Text) > 520 {
				break
			}
			size += len(next.Text)
			words = append(words, next.Text)
			end++
		}
		if len(r.lines) > 0 {
			r.lines = append(r.lines, "")
		}
		if r.anchor != "" {
			for _, row := range rows[i:end] {
				if row.ID == r.anchor {
					r.top = len(r.lines)
				}
			}
		}
		label, style := "Mic", ui.MicLabelStyle
		if p.Source == "systemAudio" {
			label, style = "System", ui.SysLabelStyle
		}
		if p.Speaker != "" {
			if labels[p.Speaker] == 0 {
				labels[p.Speaker] = len(labels) + 1
			}
			label = fmt.Sprintf("Speaker %d · %s", labels[p.Speaker], label)
		}
		stamp := p.CapturedAt.Local().Format("15:04:05")
		r.lines = append(r.lines, "  "+ui.TimestampStyle.Render(stamp)+"  "+style.Render(label))
		text := strings.Join(strings.Fields(strings.Join(words, " ")), " ")
		// Keep the whole paragraph before terminal wrapping or styling.
		if text != "" {
			if plain.Len() > 0 {
				plain.WriteString("\n\n")
			}
			fmt.Fprintf(&plain, "[%s] %s\n%s", stamp, label, text)
		}
		for _, line := range strings.Split(ansi.Wrap(text, bodyWidth, ""), "\n") {
			r.lines = append(r.lines, "  "+line)
		}
		i = end
	}
	r.plainText = plain.String()
	if oldLength > 0 && r.anchor == "" {
		r.top = r.top * len(r.lines) / oldLength
	}
	r.anchor = ""
	r.scroll(0, height)
}

func (r *transcriptReader) scroll(delta, height int) {
	r.top = max(0, min(r.top+delta, len(r.lines)-readerHeight(height)))
}

func writeClipboard(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/pbcopy")
	cmd.Env = append(cmd.Environ(), "LC_ALL=en_US.UTF-8")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func (m Model) copyTranscript(write func(string) error) (tea.Model, tea.Cmd) {
	text := m.archive.reader.plainText
	if text == "" {
		m.archive.notice = "No transcript to copy."
		return m, nil
	}
	job := &archiveJob{}
	m.archive.job = job
	m.archive.notice = "Copying transcript…"
	return m, func() tea.Msg {
		if err := write(text); err != nil {
			return archiveResult{job: job, err: fmt.Errorf("Could not copy transcript: %w", err)}
		}
		return archiveResult{job: job, message: "Full transcript copied to clipboard."}
	}
}

func (m Model) transcriptKey(k string) (tea.Model, tea.Cmd) {
	r := m.archive.reader
	page := max(1, readerHeight(m.height)-1)
	switch k {
	case KeyUp, KeyK:
		r.scroll(-1, m.height)
	case KeyDown, KeyJ:
		r.scroll(1, m.height)
	case "pgdown", "right", " ":
		r.scroll(page, m.height)
	case "pgup", "left":
		r.scroll(-page, m.height)
	case "home":
		r.top = 0
	case "end":
		r.scroll(len(r.lines), m.height)
	case "c":
		return m.copyTranscript(writeClipboard)
	case "f":
		return m.showRecording()
	case "g":
		return m.openTranscript()
	case "v":
		if len(r.versions) > 1 {
			m.archive.notice = ""
			r.index = (r.index + 1) % len(r.versions)
			r.top = 0
			r.layout(m.width, m.height)
		}
	}
	return m, nil
}

func (m Model) renderTranscriptReader() string {
	a := m.archive
	r := a.reader
	p := a.rows[a.selected]
	title := "TRANSCRIPT  ·  " + p.CapturedAt.Local().Format("Mon 02 Jan 2006  15:04") + "  ·  " + shortID(p.SessionID)
	if p.Info != nil && (p.Info.Title != "" || p.Info.LocationName != "") {
		title = "TRANSCRIPT"
		if p.Info.Title != "" {
			title += "  ·  " + p.Info.Title
		}
		if p.Info.LocationName != "" {
			title += "  ·  " + p.Info.LocationName
		}
		title += "  ·  " + p.CapturedAt.Local().Format("Jan 2 15:04")
	}
	version := "Original"
	if len(r.versions) > 0 && r.versions[r.index].Model != "live" {
		v := r.versions[r.index]
		version = v.Model + "  " + v.CreatedAt.Local().Format("Jan 2 15:04")
	}
	if len(r.versions) > 1 {
		version += fmt.Sprintf("   v version %d/%d", r.index+1, len(r.versions))
	}
	n := readerHeight(m.height)
	end := min(r.top+n, len(r.lines))
	lines := []string{m.renderHeader(), m.renderStatusBar(), ui.PanelTitleActiveStyle.Render(title),
		ui.DimStyle.Render(fmt.Sprintf("%s    %d%%", version, 100*end/max(1, len(r.lines))))}
	if len(r.lines) == 0 {
		lines = append(lines, "  No transcript saved for this session.")
	} else {
		lines = append(lines, r.lines[r.top:end]...)
	}
	for len(lines) < 4+n {
		lines = append(lines, "")
	}
	lines = append(lines, a.notice,
		renderShortcuts("   ", shortcut{"↑↓", "scroll"}, shortcut{"←→", "page"}, shortcut{"Home/End", ""}, shortcut{"g", "refresh"}),
		renderShortcuts("   ", shortcut{"c", "Copy all"}, shortcut{"D", "Delete"}, shortcut{"f", "Show in Finder"}, shortcut{"Esc", "back"}))
	for i, line := range lines {
		lines[i] = truncateToWidth(line, m.width)
	}
	return strings.Join(lines, "\n")
}
