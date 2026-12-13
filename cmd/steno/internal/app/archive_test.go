package app

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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

func TestArchiveStartsWithSessions(t *testing.T) {
	m := New()
	m.width, m.height = 90, 24
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m = next.(Model)
	if !m.archive.recordings || !strings.Contains(m.View(), "Sessions") {
		t.Fatal("archive must open on sessions")
	}
}

func TestEnterReadsWholeSessionAndReturnsToSelection(t *testing.T) {
	raw, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	_, err = raw.Exec(`
		CREATE TABLE segments(id TEXT,text TEXT,source TEXT,speaker_id TEXT,captured_at REAL,sequenceNumber INTEGER,sessionId TEXT,duplicate_of TEXT);
		CREATE TABLE audio_chunks(id INTEGER PRIMARY KEY,source TEXT,captured_at REAL,session_id TEXT);
		CREATE TABLE archive_passages(id TEXT,chunk_id INTEGER,offset REAL,model TEXT,created_at REAL,text TEXT);
		WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<80)
		INSERT INTO segments SELECT 'seg-'||i, 'word-'||i, 'microphone', 'a', i, i, 'target', NULL FROM seq;
		INSERT INTO segments VALUES('last','last sentence','systemAudio','b',90,81,'target',NULL);
		INSERT INTO segments VALUES('x','outside','systemAudio','b',90,81,'other',NULL);
		INSERT INTO archive_passages VALUES('alt',1,0,'local',130,'different version');
		INSERT INTO audio_chunks VALUES(1,'systemAudio',2,'target');`)
	if err != nil {
		t.Fatal(err)
	}
	m := New()
	m.store = db.NewStore(raw)
	m.width, m.height = 65, 15
	m.archive = archiveView{open: true, recordings: true, selected: 1, offset: 50, query: "from:2020-01-01", rows: []db.Passage{{SessionID: "other"}, {SessionID: "target", Info: &db.SessionInfo{Status: "completed"}}}}
	press := func(key tea.KeyMsg) {
		t.Helper()
		next, cmd := m.Update(key)
		m = next.(Model)
		if cmd != nil {
			next, _ = m.Update(cmd())
			m = next.(Model)
		}
	}
	press(tea.KeyMsg{Type: tea.KeyEnter})
	view := m.View()
	if !strings.Contains(view, "word-1 word-2") || !strings.Contains(view, "Speaker 1") || strings.Contains(view, "different version") {
		t.Fatalf("first screen: %s", view)
	}
	if m.archive.reader == nil || len(m.archive.reader.versions[0].Rows) != 81 {
		t.Fatal("session truncated or another session included")
	}
	press(tea.KeyMsg{Type: tea.KeyEnd})
	if !strings.Contains(m.View(), "last sentence") || !strings.Contains(m.View(), "Speaker 2") {
		t.Fatal("last screen missing")
	}
	press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
	if !strings.Contains(m.View(), "different version") || strings.Contains(m.View(), "word-1") {
		t.Fatal("transcription revisions mixed")
	}
	press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if !strings.Contains(m.View(), "No saved audio") {
		t.Fatal("missing audio not explained")
	}
	press(tea.KeyMsg{Type: tea.KeyEsc})
	if !m.archive.open || m.archive.reader != nil || m.archive.selected != 1 || m.archive.offset != 50 || m.archive.query != "from:2020-01-01" {
		t.Fatal("lost original list or selection")
	}
}

func TestTranscriptReaderReflowAndAnchor(t *testing.T) {
	version := db.TranscriptVersion{Model: "live"}
	for i := 0; i < 85; i++ {
		version.Rows = append(version.Rows, db.Passage{ID: fmt.Sprint(i), CapturedAt: time.Unix(int64(i)*20, 0), Text: fmt.Sprintf("word-%d %s", i, strings.Repeat("회의자료", 15))})
	}
	r := &transcriptReader{versions: []db.TranscriptVersion{version}, anchor: "67"}
	r.layout(60, 22)
	if !strings.Contains(r.lines[r.top+1], "word-67") {
		t.Fatal("search match was not visible")
	}
	r.layout(36, 20)
	for _, line := range r.lines {
		if lipgloss.Width(line) > 36 {
			t.Fatalf("line overflows: %q", line)
		}
	}
	if !strings.Contains(strings.Join(r.lines, ""), "word-84") {
		t.Fatal("missing tail after resize")
	}
}

func TestFinderUsesSessionFromListAndReader(t *testing.T) {
	mock := filepath.Join(t.TempDir(), "pear-daemon")
	if err := os.WriteFile(mock, []byte("#!/bin/sh\nprintf '%s' \"$*\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEAR_DAEMON_PATH", mock)
	t.Setenv("PEAR_DB", "")
	m := New()
	m.archive = archiveView{open: true, recordings: true, rows: []db.Passage{{SessionID: "selected", ID: "passage", Info: &db.SessionInfo{Audio: true}}}}
	for _, reader := range []*transcriptReader{nil, {}} {
		m.archive.reader = reader
		next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
		if cmd == nil {
			t.Fatal("missing Finder action")
		}
		result := cmd().(archiveResult)
		if result.err != nil || result.message != "archive reveal selected" || result.reload {
			t.Fatalf("command: %+v", result)
		}
		next, _ = next.(Model).Update(result)
		if next.(Model).archive.reader != reader {
			t.Fatal("lost current screen")
		}
	}
}

func TestTranscriptCopyShortcut(t *testing.T) {
	m := New()
	m.width, m.height = 72, 12
	m.connected, m.client, m.engineStatus = true, &daemon.Client{}, StatusRecording
	key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}}
	next, action := m.Update(key)
	if action != nil || next.(Model).modePending {
		t.Fatal("live c must not change the engine")
	}

	r := &transcriptReader{}
	m.archive = archiveView{open: true, reader: r, rows: []db.Passage{{SessionID: "test"}}}
	next, cmd := m.Update(key)
	if cmd != nil || !strings.Contains(next.(Model).View(), "No transcript to copy") {
		t.Fatal("empty session should leave clipboard alone")
	}

	r.versions = []db.TranscriptVersion{{Model: "live", Rows: []db.Passage{{Text: "Hello", Source: "microphone"}}}}
	r.layout(m.width, m.height)
	next, cmd = m.Update(key)
	got := next.(Model)
	if cmd == nil || got.archive.job == nil || !strings.Contains(got.View(), "c Copy all") {
		t.Fatal("reader c must copy instead of switching recognition")
	}
}

func TestCopyFullTranscriptUsesSelectedVersionWithoutWrapping(t *testing.T) {
	at := time.Date(2026, 12, 12, 9, 7, 30, 0, time.Local)
	first := strings.Repeat("한글과 English ", 20) + "last word."
	r := &transcriptReader{versions: []db.TranscriptVersion{
		{Model: "live", Rows: []db.Passage{{Text: "not selected"}}},
		{Model: "local", Rows: []db.Passage{
			{CapturedAt: at, Text: first, Source: "microphone", Speaker: "one"},
			{CapturedAt: at.Add(time.Second), Text: "Next sentence.", Source: "microphone", Speaker: "one"},
			{CapturedAt: at.Add(2 * time.Second), Text: "끝.", Source: "systemAudio", Speaker: "two"},
		}},
	}}
	m := New()
	m.width, m.height = 36, 12
	m.archive = archiveView{open: true, reader: r, rows: []db.Passage{{SessionID: "session"}}}
	next, _ := m.transcriptKey("v")
	m = next.(Model)
	r.scroll(len(r.lines), m.height)
	top := r.top
	if top == 0 {
		t.Fatal("test needs text above the visible area")
	}
	var copied string
	next, cmd := m.copyTranscript(func(text string) error { copied = text; return nil })
	next, _ = next.(Model).Update(cmd())
	m = next.(Model)
	want := "[09:07:30] Speaker 1 · Mic\n" + first + " Next sentence.\n\n[09:07:32] Speaker 2 · System\n끝."
	if copied != want || r.top != top || m.archive.job != nil || !strings.Contains(m.View(), "copied to clipboard") {
		t.Fatalf("copy lost text, formatting, scroll position or feedback: %q", copied)
	}
	next, cmd = m.copyTranscript(func(string) error { return fmt.Errorf("clipboard unavailable") })
	next, _ = next.(Model).Update(cmd())
	if got := next.(Model); got.archive.job != nil || !strings.Contains(got.View(), "Could not copy transcript") {
		t.Fatal("failed copy should be reported and allow retry")
	}
}

func TestSessionContextVisibleInListAndReader(t *testing.T) {
	m := New()
	m.width, m.height = 90, 20
	m.archive = archiveView{open: true, recordings: true, rows: []db.Passage{{SessionID: "fixture", Text: "Design review", Info: &db.SessionInfo{Title: "Design review", LocationName: "Library"}}}}
	for _, reader := range []*transcriptReader{nil, {}} {
		m.archive.reader = reader
		view := m.View()
		if !strings.Contains(view, "Library") || !strings.Contains(view, "Design review") {
			t.Fatalf("missing session context: %s", view)
		}
	}
}

func TestArchiveDeleteDefaultsToNoInListAndReader(t *testing.T) {
	mock := filepath.Join(t.TempDir(), "pear-daemon")
	if err := os.WriteFile(mock, []byte("#!/bin/sh\nprintf '%s' \"$*\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEAR_DAEMON_PATH", mock)
	t.Setenv("PEAR_DB", "")
	for _, reader := range []*transcriptReader{nil, {}} {
		m := pickerModel()
		m.width, m.height = 32, 14
		m.archive = archiveView{open: true, recordings: true, reader: reader, selected: 1,
			rows: []db.Passage{{SessionID: "keep"}, {SessionID: "target", Info: &db.SessionInfo{Status: "completed"}}}}
		next, cmd := pickerKey(m, engineKey("d"))
		if cmd != nil || next.archive.confirm != "" || next.discard.target != "" {
			t.Fatal("lowercase d in Archive must not discard live audio")
		}
		confirm, cmd := pickerKey(m, engineKey("D"))
		if cmd != nil || !strings.Contains(confirm.View(), "[y/N]") || !strings.Contains(confirm.View(), "target") {
			t.Fatalf("missing delete prompt: %s", confirm.View())
		}
		for _, key := range []tea.KeyMsg{{Type: tea.KeyEnter}, {Type: tea.KeyEsc}, engineKey("n"), engineKey("N"), engineKey("D")} {
			got, cmd := pickerKey(confirm, key)
			if cmd != nil || got.archive.confirm != "" || got.archive.reader != reader || got.archive.selected != 1 || !got.archive.open {
				t.Fatalf("%s should cancel, keeping the current view", key.String())
			}
		}
		for _, key := range []string{"y", "Y"} {
			pending, cmd := pickerKey(confirm, engineKey(key))
			if cmd == nil {
				t.Fatalf("%s did not confirm", key)
			}
			result := cmd().(archiveResult)
			if result.err != nil || result.message != "archive delete target --confirm-delete" || result.deleted != "target" {
				t.Fatalf("wrong delete: %+v", result)
			}
			after, _ := applyUpdate(pending, result)
			if after.archive.reader != nil || !after.archive.open {
				t.Fatal("deletion should return to the archive")
			}
		}
	}
}

func TestArchiveDIsTextDuringSearchAndProtectsActiveSession(t *testing.T) {
	m := pickerModel()
	m.archive = archiveView{open: true, editing: true, rows: []db.Passage{{SessionID: "live", Info: &db.SessionInfo{Status: "active"}}}}
	m, _ = pickerKey(m, engineKey("D"))
	if m.archive.input != "D" || m.archive.confirm != "" {
		t.Fatal("D should be searchable")
	}
	m, _ = pickerKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	m, cmd := pickerKey(m, engineKey("D"))
	if cmd != nil || m.archive.confirm != "" || m.archive.notice == "" {
		t.Fatal("cannot delete the active session in archive")
	}
}
