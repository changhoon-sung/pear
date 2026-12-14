package app

import (
	"fmt"
	"math"
	"sort"
	"time"

	"pear/internal/daemon"
)

// TranscriptEntry is a final segment or a local separator for a session boundary.
// Separators have no database row, sequence number or audio source.
type TranscriptEntry struct {
	Text       string
	Source     string
	Timestamp  time.Time
	SeqNum     int
	IsBoundary bool

	// SpeakerID is the diarization UUID assigned by the daemon. Empty
	// when the segment is unassigned (too short to cluster, written by a
	// pre-diarization daemon, or not yet backfilled). When set, the
	// renderer prefixes the segment text with "Speaker N: " where N is
	// the per-session first-seen ordinal kept in Model.speakerOrder.
	SpeakerID string

	// Sequence numbers repeat across sessions in the same scrollback.
	SessionID string

	// Duplicate is set when a `dedup` event marks this entry as a
	// duplicate of a sys segment. DuplicateOfSeq carries the canonical
	// sys segment's sequence number for the inline `↪ dup of #N` hint.
	Duplicate      bool
	DuplicateOfSeq int
}

// Live history spans manual session boundaries. Speaker numbering resets
// per session and late duplicate notifications carry the session ID.
type liveTranscript struct {
	entries          []TranscriptEntry
	partials         map[string]string
	speakerOrder     []string
	healMarkers      map[int]string
	pendingDedup     map[dedupKey]int
	hideDuplicates   bool
	transcriptScroll int
	transcriptLive   bool
}

func newLiveTranscript() liveTranscript {
	return liveTranscript{
		partials:       make(map[string]string),
		healMarkers:    make(map[int]string),
		transcriptLive: true,
	}
}

// timeFromUnix converts a Unix-seconds float (with sub-second fraction)
// to a time.Time. Mirrors db.timeFromUnix but kept private to app to
// avoid exporting the helper.
func timeFromUnix(ts float64) time.Time {
	sec, frac := math.Modf(ts)
	return time.Unix(int64(sec), int64(frac*1e9))
}

func (m *liveTranscript) insertSegment(ev daemon.Event) {
	ts := time.Now()
	if ev.StartedAt != nil {
		ts = timeFromUnix(*ev.StartedAt)
	}
	entry := TranscriptEntry{
		Text:      ev.Text,
		Source:    ev.Source,
		Timestamp: ts,
		SpeakerID: ev.SpeakerID,
		SessionID: ev.SessionID,
	}
	if ev.SequenceNumber != nil {
		entry.SeqNum = *ev.SequenceNumber
		key := dedupKey{entry.SessionID, entry.SeqNum}
		if dupOf, ok := m.pendingDedup[key]; ok {
			entry.Duplicate = true
			entry.DuplicateOfSeq = dupOf
			delete(m.pendingDedup, key)
		}
	}
	m.noteSpeaker(entry.SpeakerID)
	// Insert in chronological order — segments may arrive out of speech order
	// when dual sources are active
	i := sort.Search(len(m.entries), func(j int) bool {
		return m.entries[j].Timestamp.After(ts)
	})
	m.entries = append(m.entries, TranscriptEntry{})
	copy(m.entries[i+1:], m.entries[i:])
	m.entries[i] = entry
	delete(m.partials, ev.Source)
}

// noteSpeaker folds a non-empty speaker UUID into the per-session
// first-seen order. Idempotent — repeat UUIDs are no-ops. Empty IDs
// are ignored.
func (m *liveTranscript) noteSpeaker(speakerID string) {
	if speakerID == "" {
		return
	}
	for _, existing := range m.speakerOrder {
		if existing == speakerID {
			return
		}
	}
	m.speakerOrder = append(m.speakerOrder, speakerID)
}

// speakerLabel returns the user-facing "Speaker N" label for a UUID,
// where N is the 1-based index of the UUID in the per-session first-seen
// order. Returns "" when the UUID is empty or hasn't been recorded —
// callers treat "" as "render without a speaker prefix".
//
// Lookup is linear over speakerOrder; in practice the list is tiny
// (handful of speakers per session) so a map index would be wasted
// allocation.
func (m *liveTranscript) speakerLabel(speakerID string) string {
	if speakerID == "" {
		return ""
	}
	for i, existing := range m.speakerOrder {
		if existing == speakerID {
			return fmt.Sprintf("Speaker %d", i+1)
		}
	}
	return ""
}

// resetSpeakerOrder clears the per-session speaker tracking. Called
// whenever the model switches to a new sessionID — labels are
// session-scoped (see liveTranscript).
func (m *liveTranscript) resetSpeakerOrder() {
	m.speakerOrder = nil
}

// markEntryDuplicate flags the entry matching (sessionID, seqNum) as a
// duplicate of dupOfSeq. Silently no-ops if no entry matches — the
// `dedup` event is late-arrival (~5s after segment) and the entry may
// have left memory or never arrived (R4 / AE2 in the brainstorm).
func (m *liveTranscript) markEntryDuplicate(sessionID string, seqNum, dupOfSeq int) bool {
	// Scan newest-first: dedup events refer to segments finalized a few
	// seconds earlier, and m.entries grows across sessions.
	for i := len(m.entries) - 1; i >= 0; i-- {
		if m.entries[i].SessionID == sessionID && m.entries[i].SeqNum == seqNum {
			m.entries[i].Duplicate = true
			m.entries[i].DuplicateOfSeq = dupOfSeq
			return true
		}
	}
	return false
}

// dedupKey identifies a transcript entry across sessions.
type dedupKey struct {
	sessionID string
	seqNum    int
}

// maxPendingDedup bounds pendingDedup. Events for segments that never
// arrive (for example from a session this TUI never saw) would otherwise
// accumulate forever.
const maxPendingDedup = 256

// rememberPendingDedup stores a dedup event whose segment has not arrived
// yet, so the segment handler can apply it on arrival.
func (m *liveTranscript) rememberPendingDedup(sessionID string, seqNum, dupOfSeq int) {
	if m.pendingDedup == nil || len(m.pendingDedup) >= maxPendingDedup {
		m.pendingDedup = make(map[dedupKey]int)
	}
	m.pendingDedup[dedupKey{sessionID, seqNum}] = dupOfSeq
}

// Each visible entry occupies at least one line. Keep all scrollback while
// avoiding a full day's worth of text layout on every live meter tick.
func (m liveTranscript) entriesForDisplay(height int) []TranscriptEntry {
	if !m.transcriptLive {
		return m.entries
	}
	start := len(m.entries)
	for start > 0 && height > 0 {
		start--
		if !m.hideDuplicates || !m.entries[start].Duplicate {
			height--
		}
	}
	return m.entries[start:]
}
