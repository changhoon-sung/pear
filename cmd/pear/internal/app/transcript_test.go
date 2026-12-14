package app

import (
	"strings"
	"testing"

	"pear/internal/daemon"
)

func TestSegmentEvent(t *testing.T) {
	m := New()
	m.connected = true
	m.width = 80
	m.height = 24

	seq := 1
	ev := daemon.Event{
		Event:          "segment",
		Text:           "Hello world",
		Source:         "microphone",
		SequenceNumber: &seq,
	}

	m.handleEvent(ev)

	if len(m.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(m.entries))
	}
	if m.entries[0].Text != "Hello world" {
		t.Errorf("text = %q", m.entries[0].Text)
	}
	if m.entries[0].Source != "microphone" {
		t.Errorf("source = %q", m.entries[0].Source)
	}
}

func TestSegmentStampsSessionID(t *testing.T) {
	// SessionID is required to disambiguate dedup events across
	// session boundaries — m.entries is not cleared on demarcate.
	m := New()
	seq := 1
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "Hello",
		Source:         "microphone",
		SessionID:      "session-A",
		SequenceNumber: &seq,
	})

	if m.entries[0].SessionID != "session-A" {
		t.Errorf("SessionID = %q, want session-A", m.entries[0].SessionID)
	}
}

func TestDedupEventMarksMatchingEntry(t *testing.T) {
	// AE1: dedup event arrives → matching entry becomes Duplicate=true
	// with DuplicateOfSeq set.
	m := New()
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

	if !m.entries[0].Duplicate {
		t.Error("entry should be marked Duplicate")
	}
	if m.entries[0].DuplicateOfSeq != 12 {
		t.Errorf("DuplicateOfSeq = %d, want 12", m.entries[0].DuplicateOfSeq)
	}
}

func TestDedupEventSilentlyDropsOnUnknownSeq(t *testing.T) {
	// AE2: dedup event for a seqNum not in m.entries is a no-op.
	m := New()
	knownSeq := 1
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "hello",
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &knownSeq,
	})

	unknownSeq := 99
	dupOf := 50
	m.handleEvent(daemon.Event{
		Event:               "dedup",
		SessionID:           "sess-1",
		SequenceNumber:      &unknownSeq,
		DuplicateOfSequence: &dupOf,
		Method:              "exact",
	})

	if m.entries[0].Duplicate {
		t.Error("existing entry should not be marked when seq doesn't match")
	}
}

func TestDedupEventDropsOnWrongSession(t *testing.T) {
	// Composite-key correctness: a dedup event for sess-2 must not
	// mark an entry from sess-1 even if SeqNum happens to collide.
	// SeqNum is only unique per session (UNIQUE(sessionId,seqNum)),
	// so cross-session collision is the failure mode the composite
	// key exists to prevent.
	m := New()
	seq := 17
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "old session",
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &seq,
	})

	dupOf := 12
	m.handleEvent(daemon.Event{
		Event:               "dedup",
		SessionID:           "sess-2",
		SequenceNumber:      &seq,
		DuplicateOfSequence: &dupOf,
		Method:              "exact",
	})

	if m.entries[0].Duplicate {
		t.Error("sess-1 entry must not be marked by sess-2 dedup event")
	}
}

func TestDedupEventNoopWhenSequenceNumbersMissing(t *testing.T) {
	// Defensive: a malformed dedup event with missing SequenceNumber
	// or DuplicateOfSequence should not panic or scan entries.
	m := New()
	seq := 1
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "hello",
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &seq,
	})

	m.handleEvent(daemon.Event{Event: "dedup", SessionID: "sess-1"})

	if m.entries[0].Duplicate {
		t.Error("entry must not be marked when seq fields are nil")
	}
}

func TestPartialEvent(t *testing.T) {
	m := New()
	m.connected = true

	ev := daemon.Event{
		Event:  "partial",
		Text:   "testing partial",
		Source: "microphone",
	}

	m.handleEvent(ev)

	if m.partials["microphone"] != "testing partial" {
		t.Errorf("partials[microphone] = %q", m.partials["microphone"])
	}
}

func TestDualSourcePartialsTrackedIndependently(t *testing.T) {
	m := New()
	m.connected = true

	// Send mic partial
	m.handleEvent(daemon.Event{Event: "partial", Text: "hello from mic", Source: "microphone"})
	// Send sys partial
	m.handleEvent(daemon.Event{Event: "partial", Text: "hello from sys", Source: "systemAudio"})

	if m.partials["microphone"] != "hello from mic" {
		t.Errorf("partials[microphone] = %q, want %q", m.partials["microphone"], "hello from mic")
	}
	if m.partials["systemAudio"] != "hello from sys" {
		t.Errorf("partials[systemAudio] = %q, want %q", m.partials["systemAudio"], "hello from sys")
	}
}

func TestSegmentClearsOnlyItsSourcePartial(t *testing.T) {
	m := New()
	m.connected = true

	// Set both partials
	m.handleEvent(daemon.Event{Event: "partial", Text: "mic partial", Source: "microphone"})
	m.handleEvent(daemon.Event{Event: "partial", Text: "sys partial", Source: "systemAudio"})

	// Finalize mic segment — should clear only mic partial
	seq := 1
	m.handleEvent(daemon.Event{Event: "segment", Text: "mic final", Source: "microphone", SequenceNumber: &seq})

	if _, ok := m.partials["microphone"]; ok {
		t.Error("mic partial should be cleared after mic segment")
	}
	if m.partials["systemAudio"] != "sys partial" {
		t.Errorf("sys partial should remain, got %q", m.partials["systemAudio"])
	}
}

func TestSegmentUsesStartedAtTimestamp(t *testing.T) {
	m := New()
	m.connected = true

	startedAt := float64(1700000000.5)
	seq := 1
	ev := daemon.Event{
		Event:          "segment",
		Text:           "timestamped segment",
		Source:         "microphone",
		SequenceNumber: &seq,
		StartedAt:      &startedAt,
	}

	m.handleEvent(ev)

	if len(m.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(m.entries))
	}
	// Should use the startedAt timestamp, not time.Now()
	expected := float64(1700000000.5)
	got := float64(m.entries[0].Timestamp.Unix()) + float64(m.entries[0].Timestamp.Nanosecond())/1e9
	diff := got - expected
	if diff < -1 || diff > 1 {
		t.Errorf("timestamp = %v, want ~%v (diff=%v)", got, expected, diff)
	}
}

func TestSegmentsInsertedInChronologicalOrder(t *testing.T) {
	m := New()
	m.connected = true

	// Simulate dual-source: sys finishes first but mic started earlier
	sysStarted := float64(1700000001) // T+1
	micStarted := float64(1700000000) // T+0

	seq1 := 1
	m.handleEvent(daemon.Event{Event: "segment", Text: "sys first", Source: "systemAudio", SequenceNumber: &seq1, StartedAt: &sysStarted})
	seq2 := 2
	m.handleEvent(daemon.Event{Event: "segment", Text: "mic first", Source: "microphone", SequenceNumber: &seq2, StartedAt: &micStarted})

	if len(m.entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(m.entries))
	}
	// mic should be first (earlier startedAt) despite arriving second
	if m.entries[0].Text != "mic first" {
		t.Errorf("entries[0].Text = %q, want %q", m.entries[0].Text, "mic first")
	}
	if m.entries[1].Text != "sys first" {
		t.Errorf("entries[1].Text = %q, want %q", m.entries[1].Text, "sys first")
	}
}

// timeFromUnix is exercised by the pause-state test; sanity-check it.
func TestTimeFromUnix(t *testing.T) {
	got := timeFromUnix(1700000000.5)
	if got.Unix() != 1700000000 {
		t.Errorf("timeFromUnix unix = %d, want 1700000000", got.Unix())
	}
}

// TestSpeakerLabelAssignsFirstSeenOrdinal exercises the core mapping:
// the first distinct UUID noted gets "Speaker 1", the second gets
// "Speaker 2", and repeats of the first stay at "Speaker 1".
func TestSpeakerLabelAssignsFirstSeenOrdinal(t *testing.T) {
	m := New()

	// First UUID -> Speaker 1.
	m.noteSpeaker("uuid1")
	if got := m.speakerLabel("uuid1"); got != "Speaker 1" {
		t.Errorf("first uuid label = %q, want %q", got, "Speaker 1")
	}

	// Second distinct UUID -> Speaker 2.
	m.noteSpeaker("uuid2")
	if got := m.speakerLabel("uuid2"); got != "Speaker 2" {
		t.Errorf("second uuid label = %q, want %q", got, "Speaker 2")
	}

	// Repeat of uuid1 -> still Speaker 1 (idempotent ordering).
	m.noteSpeaker("uuid1")
	if got := m.speakerLabel("uuid1"); got != "Speaker 1" {
		t.Errorf("repeat uuid1 label = %q, want stable %q", got, "Speaker 1")
	}
	if got := m.speakerLabel("uuid2"); got != "Speaker 2" {
		t.Errorf("uuid2 label after repeat = %q, want stable %q", got, "Speaker 2")
	}

	// Sanity: order list should still contain exactly two entries.
	if len(m.speakerOrder) != 2 {
		t.Errorf("speakerOrder len = %d, want 2 (no duplicate inserts)", len(m.speakerOrder))
	}
}

// TestSpeakerLabelEmptyIDReturnsEmpty confirms the unassigned-segment
// path: an empty UUID has no label, and the renderer treats this as
// "render without a speaker prefix".
func TestSpeakerLabelEmptyIDReturnsEmpty(t *testing.T) {
	m := New()
	if got := m.speakerLabel(""); got != "" {
		t.Errorf("empty id label = %q, want empty string", got)
	}
	// noteSpeaker with "" must not pollute the order list.
	m.noteSpeaker("")
	if len(m.speakerOrder) != 0 {
		t.Errorf("noteSpeaker(\"\") inserted into order: len=%d, want 0", len(m.speakerOrder))
	}
}

// TestSpeakerLabelUnknownIDReturnsEmpty confirms that asking for a UUID
// that was never noted returns empty — the renderer falls back to no
// prefix instead of inventing a "Speaker N".
func TestSpeakerLabelUnknownIDReturnsEmpty(t *testing.T) {
	m := New()
	m.noteSpeaker("uuid1")

	if got := m.speakerLabel("never-seen"); got != "" {
		t.Errorf("unknown id label = %q, want empty", got)
	}
}

func TestDedupEventBeforeSegmentIsAppliedOnArrival(t *testing.T) {
	// The daemon broadcasts concurrently, so a dedup event can overtake
	// its segment. Later passes never re-send it, so the TUI must hold it.
	m := New()
	seq := 17
	dupOf := 12
	m.handleEvent(daemon.Event{
		Event:               "dedup",
		SessionID:           "sess-1",
		SequenceNumber:      &seq,
		DuplicateOfSequence: &dupOf,
		Method:              "fuzzy",
	})
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "hello world",
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &seq,
	})

	if !m.entries[0].Duplicate || m.entries[0].DuplicateOfSeq != 12 {
		t.Fatalf("entry = %+v, want Duplicate of #12", m.entries[0])
	}
	if len(m.pendingDedup) != 0 {
		t.Fatalf("pendingDedup = %v, want empty after apply", m.pendingDedup)
	}

	// A pending event for another session must not mark this one.
	other := 18
	m.handleEvent(daemon.Event{
		Event:               "dedup",
		SessionID:           "sess-2",
		SequenceNumber:      &other,
		DuplicateOfSequence: &dupOf,
	})
	m.handleEvent(daemon.Event{
		Event:          "segment",
		Text:           "second",
		Source:         "microphone",
		SessionID:      "sess-1",
		SequenceNumber: &other,
	})
	for _, e := range m.entries {
		if e.SeqNum == 18 && e.Duplicate {
			t.Fatal("pending dedup for sess-2 marked a sess-1 entry")
		}
	}
}

func TestPendingDedupIsBounded(t *testing.T) {
	m := New()
	dupOf := 1
	for i := 0; i < maxPendingAnnotations*3; i++ {
		seq := i
		m.handleEvent(daemon.Event{
			Event:               "dedup",
			SessionID:           "never-seen",
			SequenceNumber:      &seq,
			DuplicateOfSequence: &dupOf,
		})
	}
	if len(m.pendingDedup) > maxPendingAnnotations {
		t.Fatalf("pendingDedup grew to %d, cap is %d", len(m.pendingDedup), maxPendingAnnotations)
	}
}

func TestSpeakerLabelsStayWithTheirSession(t *testing.T) {
	m := New()
	one, two, three := 1, 2, 3
	m.selectSession("old")
	m.handleEvent(daemon.Event{Event: "segment", SessionID: "old", SequenceNumber: &one, Text: "old line"})
	m.handleEvent(daemon.Event{Event: "segment", SessionID: "old", SequenceNumber: &two, SpeakerID: "alice", Text: "early"})
	m.selectSession("new")
	m.handleEvent(daemon.Event{Event: "segment", SessionID: "new", SequenceNumber: &one, Text: "new line"})
	m.handleEvent(daemon.Event{Event: "speaker_label", SessionID: "new", SequenceNumber: &one, SpeakerID: "bob"})
	if m.entries[0].SpeakerID != "" || m.entries[2].SpeakerID != "bob" {
		t.Fatalf("new session's label went to the wrong segment: %+v", m.entries)
	}
	m.handleEvent(daemon.Event{Event: "speaker_label", SessionID: "old", SequenceNumber: &one, SpeakerID: "carol"})
	m.handleEvent(daemon.Event{Event: "segment", SessionID: "old", SequenceNumber: &three, SpeakerID: "dave", Text: "late"})
	if m.entries[0].SpeakerID != "carol" || len(m.speakerOrder) != 1 || m.speakerLabel("bob") != "Speaker 1" {
		t.Fatalf("late event changed active speaker numbering: %+v", m.speakerOrder)
	}
	m.connected = true
	view := m.renderTranscriptPanel(100, 15)
	for _, line := range []string{"Speaker 2: old line", "Speaker 1: early", "Speaker 1: new line", "Speaker 3: late"} {
		if !strings.Contains(view, line) {
			t.Errorf("missing %q in %q", line, view)
		}
	}
}

func TestSpeakerLabelBeforeSegmentAndSessionSelection(t *testing.T) {
	m := New()
	m.selectSession("first")
	seq := 1
	m.handleEvent(daemon.Event{Event: "speaker_label", SessionID: "second", SequenceNumber: &seq, SpeakerID: "alice"})
	m.handleEvent(daemon.Event{Event: "segment", SessionID: "first", SequenceNumber: &seq, Text: "first"})
	m.handleEvent(daemon.Event{Event: "segment", SessionID: "second", SequenceNumber: &seq, Text: "second"})
	m.selectSession("second")
	if m.entries[0].SpeakerID != "" || m.entries[1].SpeakerID != "alice" || m.speakerLabel("alice") != "Speaker 1" {
		t.Fatalf("out-of-order speaker assignment lost: %+v", m.entries)
	}
}
