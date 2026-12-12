package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jwulff/steno/internal/daemon"
	"github.com/jwulff/steno/internal/db"
)

func TestArchiveQuery(t *testing.T) {
	f, err := archiveFilter("회의 abc from:2026-12-11 until:2026-12-12T09:00 session:123 speaker:abc source:sys")
	if err != nil || f.Query != "회의 abc" || f.Source != "systemAudio" || f.Speaker != "abc" || f.Session != "123" || f.From.Day() != 11 || f.Until.Hour() != 9 {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := archiveFilter("from:whenever"); err == nil {
		t.Fatal("invalid time accepted")
	}
}
func TestArchiveRequiresExplicitCloudAndDeletion(t *testing.T) {
	m := New()
	m.width, m.height = 110, 26
	m.showFirstLaunchBanner = false
	m.archive = archiveView{open: true, rows: []db.Passage{{ID: "passage", SessionID: "session", Text: "안녕하세요"}}}
	for _, key := range []string{"C", "D"} {
		next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		if cmd != nil {
			t.Fatal("performed action before confirmation")
		}
		confirm := next.(Model)
		if confirm.archive.confirm == "" || !strings.Contains(confirm.View(), "session") {
			t.Fatal("selection not identified")
		}
		next, cmd = confirm.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
		if cmd != nil || next.(Model).archive.confirm != "" {
			t.Fatal("cancel did not clear confirmation")
		}
	}
	m.handleEvent(daemon.Event{Event: "partial", Source: "microphone", Text: "한"})
	m.handleEvent(daemon.Event{Event: "segment", Source: "microphone", Text: "한국어"})
	if len(m.partials) != 0 || len(m.entries) != 1 {
		t.Fatal("live transcript didn't advance behind archive")
	}
}

func TestLiveRenderingOnlyFormatsVisibleTail(t *testing.T) {
	m := New()
	m.transcriptLive = true
	m.hideDuplicates = true
	m.entries = []TranscriptEntry{{Text: "earlier"}, {Text: "visible"}, {Text: "echo", Duplicate: true}, {Text: "latest"}}
	if got := m.entriesForDisplay(2); len(got) != 3 || got[0].Text != "visible" {
		t.Fatalf("bad tail: %v", got)
	}
	m.transcriptLive = false
	if got := m.entriesForDisplay(2); len(got) != 4 {
		t.Fatal("lost scrollback")
	}
}

func TestArchiveCanReadLongPassagesAndRemoveDeletedText(t *testing.T) {
	m := New()
	m.width, m.height = 80, 25
	m.showFirstLaunchBanner = false
	m.archive = archiveView{open: true, rows: []db.Passage{{SessionID: "old", Text: strings.Repeat("long passage ", 40) + "ending"}}}
	m.entries = []TranscriptEntry{{SessionID: "old", Text: "deleted"}, {SessionID: "current", Text: "keep"}}
	for i := 0; i < 10; i++ {
		next, _ := m.archiveKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
		m = next.(Model)
	}
	if !strings.Contains(m.renderArchive(), "ending") {
		t.Fatal("cannot read end of long passage")
	}
	next, _ := m.archiveResult(archiveResult{deleted: "old"})
	if entries := next.(Model).entries; len(entries) != 1 || entries[0].Text != "keep" {
		t.Fatalf("after deletion: %v", entries)
	}
}
