package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"pear/internal/daemon"
)

func TestDuplicateEntryRendersWithSuffix(t *testing.T) {
	// AE1 visual: marked entry renders with the `↪ dup of #N` suffix.
	// View output is the easiest place to assert this contractually.
	m := New()
	m.connected = true
	m.width = 100
	m.height = 24

	seq := 17
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "hello world",
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &seq,
	})
	dupOf := 12
	m.handleEvent(daemon.Event{
		Event:               "dedup",
		SessionID:           "sess-1",
		SequenceNumber:      &seq,
		DuplicateOfSequence: &dupOf,
		Method:              "fuzzy",
	})

	view := m.View()
	if !strings.Contains(view, "↪ dup of #12") {
		t.Errorf("rendered view missing dup suffix:\n%s", view)
	}
	if !strings.Contains(view, "hello world") {
		t.Error("entry text should still appear (dim+strike, not hidden)")
	}
}

func TestUnmarkedEntryRendersWithoutSuffix(t *testing.T) {
	m := New()
	m.connected = true
	m.width = 100
	m.height = 24

	seq := 1
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "hello world",
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &seq,
	})

	view := m.View()
	if strings.Contains(view, "↪ dup of") {
		t.Errorf("unmarked entry should not render dup suffix:\n%s", view)
	}
}

func TestToggleDuplicatesKeyHidesAndRestoresMarkedEntries(t *testing.T) {
	// AE3: with marked entries visible, pressing `D` hides them; pressing
	// again restores them in dim+strike.
	m := New()
	m.connected = true
	m.width = 100
	m.height = 24

	for i, seq := range []int{1, 2, 3} {
		s := seq
		ts := float64(1700000000 + i)
		m.handleEvent(daemon.Event{
			Event:          "segment",
			Text:           "marked entry",
			Source:         "microphone",
			SessionID:      "sess-1",
			SequenceNumber: &s,
			StartedAt:      &ts,
		})
		dupOf := 100 + s
		m.handleEvent(daemon.Event{
			Event:               "dedup",
			SessionID:           "sess-1",
			SequenceNumber:      &s,
			DuplicateOfSequence: &dupOf,
			Method:              "exact",
		})
	}

	visibleBefore := m.View()
	if !strings.Contains(visibleBefore, "marked entry") {
		t.Fatal("marked entries should be visible by default")
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}})
	m2 := updated.(Model)
	hidden := m2.View()
	if strings.Contains(hidden, "marked entry") {
		t.Errorf("entries should be hidden after `d`:\n%s", hidden)
	}
	if !m2.hideDuplicates || strings.Contains(hidden, "Show dups") {
		t.Errorf("duplicate visibility must stay out of the footer:\n%s", hidden)
	}

	updated2, _ := m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}})
	m3 := updated2.(Model)
	restored := m3.View()
	if !strings.Contains(restored, "marked entry") {
		t.Errorf("entries should be visible after second `d`:\n%s", restored)
	}
	if m3.hideDuplicates || strings.Contains(restored, "Hide dups") {
		t.Errorf("duplicate visibility must stay out of the footer:\n%s", restored)
	}
}

func TestToggleDuplicatesPreservesUnmarkedEntries(t *testing.T) {
	// Hide mode must not affect unmarked entries.
	m := New()
	m.connected = true
	m.width = 100
	m.height = 24

	markedSeq := 1
	m.handleEvent(daemon.Event{
		Event: "segment", Text: "this is marked", Source: "microphone",
		SessionID: "sess-1", SequenceNumber: &markedSeq,
	})
	dupOf := 50
	m.handleEvent(daemon.Event{
		Event: "dedup", SessionID: "sess-1",
		SequenceNumber: &markedSeq, DuplicateOfSequence: &dupOf, Method: "exact",
	})
	unmarkedSeq := 2
	m.handleEvent(daemon.Event{
		Event: "segment", Text: "this is fresh", Source: "microphone",
		SessionID: "sess-1", SequenceNumber: &unmarkedSeq,
	})

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}})
	hidden := updated.(Model).View()
	if strings.Contains(hidden, "this is marked") {
		t.Errorf("marked entry should be hidden:\n%s", hidden)
	}
	if !strings.Contains(hidden, "this is fresh") {
		t.Errorf("unmarked entry should remain visible:\n%s", hidden)
	}
}

func TestHealMarkerRendersInTimeline(t *testing.T) {
	m := New()
	m.connected = true
	m.width = 120
	m.height = 30

	// Two segments, second one carries a heal marker.
	seq1, seq2 := 1, 2
	m.handleEvent(daemon.Event{Event: "segment", Text: "before recovery", Source: "microphone", SequenceNumber: &seq1})
	m.handleEvent(daemon.Event{Event: "segment", Text: "after recovery", Source: "microphone", SequenceNumber: &seq2})

	m.healMarkers[seq2] = "after_gap:12s"

	view := m.View()
	if !strings.Contains(view, "healed after 12s gap") {
		t.Errorf("heal marker not rendered in segment timeline; view=\n%s", view)
	}
}

// TestTranscriptRendersSpeakerPrefix exercises the renderer: when a
// TranscriptEntry has a known SpeakerID, the segment text is prefixed
// with "Speaker N: " in the rendered transcript panel.
func TestTranscriptRendersSpeakerPrefix(t *testing.T) {
	m := New()
	m.connected = true
	m.width = 120
	m.height = 30

	m.noteSpeaker("alice-uuid")
	m.noteSpeaker("bob-uuid")
	m.entries = []TranscriptEntry{
		{Text: "Hello there", Source: "microphone", Timestamp: time.Now(), SeqNum: 1, SpeakerID: "alice-uuid"},
		{Text: "Hi yourself", Source: "microphone", Timestamp: time.Now(), SeqNum: 2, SpeakerID: "bob-uuid"},
		{Text: "Anonymous line", Source: "microphone", Timestamp: time.Now(), SeqNum: 3},
	}

	view := m.View()
	if !strings.Contains(view, "Speaker 1: Hello there") {
		t.Errorf("view missing 'Speaker 1: Hello there'; got:\n%s", view)
	}
	if !strings.Contains(view, "Speaker 2: Hi yourself") {
		t.Errorf("view missing 'Speaker 2: Hi yourself'; got:\n%s", view)
	}
	// Anonymous (empty SpeakerID) entry must NOT get a "Speaker " prefix.
	if strings.Contains(view, "Speaker : Anonymous line") || strings.Contains(view, "Speaker 0") {
		t.Errorf("view added spurious speaker prefix to unassigned segment; got:\n%s", view)
	}
	if !strings.Contains(view, "Anonymous line") {
		t.Errorf("view missing the unassigned segment text; got:\n%s", view)
	}
}

func TestHidingDuplicatesWhileScrolledKeepsTranscriptVisible(t *testing.T) {
	m := New()
	m.connected = true
	m.width = 100
	m.height = 24

	dupOf := 999
	for i := 0; i < 100; i++ {
		seq := i + 1
		ts := float64(1700000000 + i)
		text := fmt.Sprintf("keep-%d", i)
		if i%2 == 0 {
			text = fmt.Sprintf("dupe-%d", i)
		}
		m.handleEvent(daemon.Event{
			Event:          "segment",
			Text:           text,
			Source:         "microphone",
			SessionID:      "sess-1",
			SequenceNumber: &seq,
			StartedAt:      &ts,
		})
		if i%2 == 0 {
			m.handleEvent(daemon.Event{
				Event:               "dedup",
				SessionID:           "sess-1",
				SequenceNumber:      &seq,
				DuplicateOfSequence: &dupOf,
			})
		}
	}

	// Scroll up from LIVE, then hide duplicates.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = updated.(Model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}})
	m = updated.(Model)

	if m.transcriptScroll > m.maxTranscriptScroll() {
		t.Fatalf("transcriptScroll = %d exceeds max %d after hiding", m.transcriptScroll, m.maxTranscriptScroll())
	}
	view := m.View()
	if !strings.Contains(view, "keep-") {
		t.Fatalf("transcript went blank after hiding duplicates while scrolled:\n%s", view)
	}
	if strings.Contains(view, "dupe-") {
		t.Fatal("hidden duplicates still rendered")
	}
}

func TestLongDuplicateKeepsSuffixWithinPanelWidth(t *testing.T) {
	m := New()
	m.connected = true
	m.width = 100
	m.height = 24

	seq := 17
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           strings.TrimSpace(strings.Repeat("a ", 44)),
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &seq,
	})
	dupOf := 12
	m.handleEvent(daemon.Event{
		Event:               "dedup",
		SessionID:           "sess-1",
		SequenceNumber:      &seq,
		DuplicateOfSequence: &dupOf,
	})

	panelWidth := m.transcriptPanelWidth()
	found := false
	for _, line := range strings.Split(m.renderTranscriptPanel(panelWidth, 20), "\n") {
		if w := lipgloss.Width(line); w > panelWidth {
			t.Errorf("line width %d exceeds panel width %d: %q", w, panelWidth, line)
		}
		if strings.Contains(line, "dup of #12") {
			found = true
		}
	}
	if !found {
		t.Fatal("dup suffix missing from rendered transcript panel")
	}
}
