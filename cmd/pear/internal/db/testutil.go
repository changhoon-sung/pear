package db

import (
	"database/sql"
	"fmt"
	"testing"

	_ "modernc.org/sqlite"
)

// createTestDB creates an in-memory SQLite database with the pear schema.
func createTestDB(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Ensure single connection so all operations share the same in-memory DB.
	db.SetMaxOpenConns(1)

	schema := `
		CREATE TABLE sessions (
			id TEXT PRIMARY KEY,
			locale TEXT NOT NULL,
			startedAt REAL NOT NULL,
			endedAt REAL,
			title TEXT,
			location_name TEXT,
			status TEXT NOT NULL DEFAULT 'active',
			createdAt REAL NOT NULL
		);

		CREATE TABLE segments (
			id TEXT PRIMARY KEY,
			sessionId TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
			text TEXT NOT NULL,
			startedAt REAL NOT NULL,
			endedAt REAL NOT NULL,
			captured_at REAL,
			confidence REAL,
			sequenceNumber INTEGER NOT NULL,
			createdAt REAL NOT NULL,
			source TEXT NOT NULL DEFAULT 'microphone',
			duplicate_of TEXT,
			dedup_method TEXT,
			heal_marker TEXT,
			mic_peak_db REAL,
			speaker_id TEXT,
			UNIQUE(sessionId, sequenceNumber)
		);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	return db
}

// seedTestData populates the test database with a realistic dataset.
func seedTestData(t *testing.T, rawDB *sql.DB) {
	t.Helper()

	// Session 1: completed, 1 hour ago, with segments
	s1Start := 1710000000.0 // fixed timestamps for deterministic tests
	s1End := s1Start + 3600
	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, endedAt, title, status, createdAt)
		VALUES ('sess-1', 'en_US', ?, ?, 'Team Standup', 'completed', ?)`, s1Start, s1End, s1Start)

	for i := 1; i <= 10; i++ {
		conf := 0.9 + float64(i)*0.01
		rawDB.Exec(`INSERT INTO segments (id, sessionId, text, startedAt, endedAt, captured_at, confidence, sequenceNumber, createdAt, source)
			VALUES (?, 'sess-1', ?, ?, ?, ?, ?, ?, ?, 'microphone')`,
			fmt.Sprintf("seg-1-%d", i),
			fmt.Sprintf("Segment %d from session one.", i),
			s1Start+float64(i)*10,
			s1Start+float64(i)*10+9,
			s1Start+float64(i)*10,
			conf, i,
			s1Start+float64(i)*10)
	}

	// Session 2: active, started recently
	s2Start := s1Start + 7200
	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, status, createdAt)
		VALUES ('sess-2', 'en_US', ?, 'active', ?)`, s2Start, s2Start)

	for i := 1; i <= 3; i++ {
		rawDB.Exec(`INSERT INTO segments (id, sessionId, text, startedAt, endedAt, captured_at, sequenceNumber, createdAt, source)
			VALUES (?, 'sess-2', ?, ?, ?, ?, ?, ?, 'systemAudio')`,
			fmt.Sprintf("seg-2-%d", i),
			fmt.Sprintf("Active session segment %d.", i),
			s2Start+float64(i)*10,
			s2Start+float64(i)*10+9,
			s2Start+float64(i)*10,
			i, s2Start+float64(i)*10)
	}

	// Session 3: interrupted, oldest
	s3Start := s1Start - 86400
	s3End := s3Start + 600
	rawDB.Exec(`INSERT INTO sessions (id, locale, startedAt, endedAt, status, createdAt)
		VALUES ('sess-3', 'en_US', ?, ?, 'interrupted', ?)`, s3Start, s3End, s3Start)
}
