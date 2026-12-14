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
	entries   []TranscriptEntry
	partials  map[string]string
	sessionID string
	speakerRoster
	otherSpeakers    map[string]*speakerRoster
	pendingSpeakers  map[segmentKey]string
	healMarkers      map[int]string
	pendingDedup     map[segmentKey]int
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
	if entry.SessionID == "" {
		entry.SessionID = m.sessionID
	}
	if ev.SequenceNumber != nil {
		entry.SeqNum = *ev.SequenceNumber
		key := segmentKey{entry.SessionID, entry.SeqNum}
		if speaker, ok := m.pendingSpeakers[key]; ok {
			entry.SpeakerID = speaker
			delete(m.pendingSpeakers, key)
		}
		if dupOf, ok := m.pendingDedup[key]; ok {
			entry.Duplicate = true
			entry.DuplicateOfSeq = dupOf
			delete(m.pendingDedup, key)
		}
	}
	if entry.SpeakerID != "" {
		m.roster(entry.SessionID).noteSpeaker(entry.SpeakerID)
	}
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

type speakerRoster struct{ speakerOrder []string }

// noteSpeaker folds a non-empty speaker UUID into the per-session
// first-seen order. Idempotent — repeat UUIDs are no-ops. Empty IDs
// are ignored.
func (m *speakerRoster) noteSpeaker(speakerID string) {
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
func (m *speakerRoster) speakerLabel(speakerID string) string {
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

// An event for a newly opened session can arrive before the status reply.
// Keep its roster, and keep previous session labels stable in scrollback.
func (m *liveTranscript) selectSession(id string) {
	if id == "" || id == m.sessionID {
		return
	}
	if m.sessionID != "" && len(m.speakerOrder) > 0 {
		old := m.speakerRoster
		if m.otherSpeakers == nil {
			m.otherSpeakers = make(map[string]*speakerRoster)
		}
		m.otherSpeakers[m.sessionID] = &old
	}
	m.sessionID = id
	m.speakerRoster = speakerRoster{}
	if existing := m.otherSpeakers[id]; existing != nil {
		m.speakerRoster = *existing
		delete(m.otherSpeakers, id)
	}
}

func (m *liveTranscript) roster(id string) *speakerRoster {
	if id == "" || id == m.sessionID {
		return &m.speakerRoster
	}
	if m.otherSpeakers == nil {
		m.otherSpeakers = make(map[string]*speakerRoster)
	}
	if m.otherSpeakers[id] == nil {
		m.otherSpeakers[id] = &speakerRoster{}
	}
	return m.otherSpeakers[id]
}

// Rendering is read-only, including when a historical row has no roster yet.
func (m liveTranscript) entrySpeakerLabel(entry TranscriptEntry) string {
	if entry.SessionID == "" || entry.SessionID == m.sessionID {
		return m.speakerLabel(entry.SpeakerID)
	}
	if roster := m.otherSpeakers[entry.SessionID]; roster != nil {
		return roster.speakerLabel(entry.SpeakerID)
	}
	return ""
}

func (m *liveTranscript) labelSpeaker(ev daemon.Event) {
	if ev.SequenceNumber == nil || ev.SpeakerID == "" {
		return
	}
	id := ev.SessionID
	if id == "" {
		id = m.sessionID
	}
	seq := *ev.SequenceNumber
	for i := len(m.entries) - 1; i >= 0; i-- {
		entry := &m.entries[i]
		if entry.IsBoundary || entry.SessionID != id || entry.SeqNum != seq {
			continue
		}
		entry.SpeakerID = ev.SpeakerID
		m.roster(id).noteSpeaker(ev.SpeakerID)
		return
	}
	// Concurrent broadcasts may deliver a label before its segment.
	// Never carry an unscoped label across a session boundary.
	if id == "" {
		return
	}
	if m.pendingSpeakers == nil || len(m.pendingSpeakers) >= maxPendingAnnotations {
		m.pendingSpeakers = make(map[segmentKey]string)
	}
	m.pendingSpeakers[segmentKey{id, seq}] = ev.SpeakerID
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

// segmentKey identifies a transcript entry across sessions.
type segmentKey struct {
	sessionID string
	seqNum    int
}

// Bound the speaker and dedup queues. Events for segments that never
// arrive (for example from a session this TUI never saw) would otherwise
// accumulate forever.
const maxPendingAnnotations = 256

// rememberPendingDedup stores a dedup event whose segment has not arrived
// yet, so the segment handler can apply it on arrival.
func (m *liveTranscript) rememberPendingDedup(sessionID string, seqNum, dupOfSeq int) {
	if m.pendingDedup == nil || len(m.pendingDedup) >= maxPendingAnnotations {
		m.pendingDedup = make(map[segmentKey]int)
	}
	m.pendingDedup[segmentKey{sessionID, seqNum}] = dupOfSeq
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
