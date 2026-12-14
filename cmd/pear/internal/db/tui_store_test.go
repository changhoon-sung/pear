package db

import (
	"fmt"
	"testing"
	"time"
)

func TestActiveSessionNone(t *testing.T) {
	rawDB := createTestDB(t)
	defer rawDB.Close()

	now := float64(time.Now().Unix())
	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, endedAt, status, createdAt)
		VALUES ('sess-1', 'en_US', ?, ?, 'completed', ?)`, now-100, now-50, now-100)

	store := &Store{db: rawDB}

	sess, err := store.ActiveSession()
	if err != nil {
		t.Fatalf("ActiveSession: %v", err)
	}
	if sess != nil {
		t.Errorf("expected nil, got session %q", sess.ID)
	}
}

// TestSegmentsForSessionExcludesDuplicates verifies the U9 default-filter:
// 5 mic segments marked as duplicates of 5 sys segments → default query
// returns 5 rows (the canonical sys segments), not 10.
func TestSegmentsForSessionExcludesDuplicates(t *testing.T) {
	rawDB := createTestDB(t)
	defer rawDB.Close()

	now := float64(time.Now().Unix())

	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, status, createdAt)
		VALUES ('sess-1', 'en_US', ?, 'active', ?)`, now, now)

	// 5 sys segments at seq 1..5
	for i := 1; i <= 5; i++ {
		rawDB.Exec(`INSERT INTO segments (id, sessionId, text, startedAt, endedAt, sequenceNumber, createdAt, source)
			VALUES (?, 'sess-1', ?, ?, ?, ?, ?, 'systemAudio')`,
			fmt.Sprintf("sys-%d", i),
			fmt.Sprintf("sys text %d", i),
			now+float64(i), now+float64(i)+1, i, now)
	}
	// 5 mic segments at seq 6..10, each duplicate_of the matching sys segment
	for i := 1; i <= 5; i++ {
		seq := i + 5
		rawDB.Exec(`INSERT INTO segments (id, sessionId, text, startedAt, endedAt, sequenceNumber, createdAt, source, duplicate_of, dedup_method)
			VALUES (?, 'sess-1', ?, ?, ?, ?, ?, 'microphone', ?, 'exact')`,
			fmt.Sprintf("mic-%d", i),
			fmt.Sprintf("sys text %d", i),
			now+float64(i), now+float64(i)+1, seq, now,
			fmt.Sprintf("sys-%d", i))
	}

	store := &Store{db: rawDB}

	segments, err := store.SegmentsForSession("sess-1", 100, 0)
	if err != nil {
		t.Fatalf("SegmentsForSession: %v", err)
	}
	if len(segments) != 5 {
		t.Fatalf("default-filter: got %d segments, want 5", len(segments))
	}
	for _, seg := range segments {
		if seg.Source != "systemAudio" {
			t.Errorf("expected only systemAudio canonical rows, got source=%q id=%q",
				seg.Source, seg.ID)
		}
	}

	// SessionCounts also respects the filter
	counts, err := store.SessionCounts("sess-1")
	if err != nil {
		t.Fatalf("SessionCounts: %v", err)
	}
	if counts.Segments != 5 {
		t.Errorf("counts.Segments = %d, want 5 (default-filter)", counts.Segments)
	}
}

// TestSegmentSpeakerIDRoundTrip confirms the Go reader pulls speaker_id
// values out of the segments table (the column the daemon's
// `updateSpeaker` repository writer fills in). A NULL speaker_id maps
// to an empty Go string, matching the "unassigned segment" semantics
// the TUI relies on to skip the "Speaker N: " prefix.
func TestSegmentSpeakerIDRoundTrip(t *testing.T) {
	rawDB := createTestDB(t)
	defer rawDB.Close()

	now := float64(time.Now().Unix())

	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, status, createdAt)
		VALUES ('sess-1', 'en_US', ?, 'active', ?)`, now, now)

	// seg-1: speaker assigned.
	rawDB.Exec(`INSERT INTO segments
		(id, sessionId, text, startedAt, endedAt, sequenceNumber, createdAt, source, speaker_id)
		VALUES ('seg-1', 'sess-1', 'hello from alice', ?, ?, 1, ?, 'microphone', 'speaker-alice-uuid')`,
		now, now+1, now)
	// seg-2: speaker NOT assigned (NULL); must round-trip to empty string.
	rawDB.Exec(`INSERT INTO segments
		(id, sessionId, text, startedAt, endedAt, sequenceNumber, createdAt, source)
		VALUES ('seg-2', 'sess-1', 'unassigned', ?, ?, 2, ?, 'microphone')`,
		now, now+1, now)
	// seg-3: a second distinct speaker.
	rawDB.Exec(`INSERT INTO segments
		(id, sessionId, text, startedAt, endedAt, sequenceNumber, createdAt, source, speaker_id)
		VALUES ('seg-3', 'sess-1', 'hello from bob', ?, ?, 3, ?, 'microphone', 'speaker-bob-uuid')`,
		now, now+1, now)

	store := &Store{db: rawDB}

	segments, err := store.SegmentsForSession("sess-1", 100, 0)
	if err != nil {
		t.Fatalf("SegmentsForSession: %v", err)
	}
	if len(segments) != 3 {
		t.Fatalf("got %d segments, want 3", len(segments))
	}

	if segments[0].SpeakerID != "speaker-alice-uuid" {
		t.Errorf("segments[0].SpeakerID = %q, want %q",
			segments[0].SpeakerID, "speaker-alice-uuid")
	}
	if segments[1].SpeakerID != "" {
		t.Errorf("segments[1].SpeakerID = %q, want empty (NULL row)",
			segments[1].SpeakerID)
	}
	if segments[2].SpeakerID != "speaker-bob-uuid" {
		t.Errorf("segments[2].SpeakerID = %q, want %q",
			segments[2].SpeakerID, "speaker-bob-uuid")
	}
}

func TestLatestSession(t *testing.T) {
	rawDB := createTestDB(t)
	defer rawDB.Close()

	now := float64(time.Now().Unix())

	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, endedAt, status, createdAt)
		VALUES ('sess-old', 'en_US', ?, ?, 'completed', ?)`, now-200, now-150, now-200)
	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, endedAt, status, createdAt)
		VALUES ('sess-new', 'en_US', ?, ?, 'completed', ?)`, now-50, now-10, now-50)

	store := &Store{db: rawDB}

	sess, err := store.LatestSession()
	if err != nil {
		t.Fatalf("LatestSession: %v", err)
	}
	if sess == nil {
		t.Fatal("expected session, got nil")
	}
	if sess.ID != "sess-new" {
		t.Errorf("session ID = %q, want %q", sess.ID, "sess-new")
	}
}
