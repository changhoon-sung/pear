package db

import (
	"testing"
	"time"
)

func TestArchiveSearch(t *testing.T) {
	d := createTestDB(t)
	defer d.Close()
	seedTestData(t, d)
	_, err := d.Exec(`UPDATE segments SET speaker_id='abc-123',startedAt=0 WHERE id='seg-2-1';
        CREATE TABLE audio_chunks(id INTEGER PRIMARY KEY,session_id TEXT,source TEXT,captured_at REAL,duration REAL);
        INSERT INTO audio_chunks VALUES(1,'sess-1','systemAudio',1710000000,10);
        CREATE TABLE archive_passages(id TEXT,chunk_id INTEGER,model TEXT,text TEXT,offset REAL,duration REAL);
        INSERT INTO archive_passages VALUES ('r1',1,'local','revised',2,4)`)
	if err != nil {
		t.Fatal(err)
	}
	s := NewStore(d)
	got, err := s.Archive(ArchiveFilter{Session: "sess-2", Query: "active", Speaker: "abc", Source: "systemAudio", From: time.Unix(1710007205, 0), Until: time.Unix(1710007220, 0)}, 10, 0)
	if err != nil || len(got) != 1 || got[0].ID != "seg-2-1" || got[0].Speaker != "abc-123" {
		t.Fatalf("filter: %v %v", got, err)
	}
	got, err = s.Archive(ArchiveFilter{Query: "revised"}, 10, 0)
	if err != nil || len(got) != 1 || got[0].Model != "local" || got[0].CapturedAt.Unix() != 1710000002 {
		t.Fatalf("revision: %v %v", got, err)
	}
	got, err = s.Archive(ArchiveFilter{Source: "microphone", Speaker: "abc"}, 10, 0)
	if err != nil || len(got) != 0 {
		t.Fatalf("speaker filter leaked %v %v", got, err)
	}
}
