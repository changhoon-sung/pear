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

func TestSessionArchiveAndTranscript(t *testing.T) {
	d := createTestDB(t)
	defer d.Close()
	seedTestData(t, d)
	_, err := d.Exec(`
	    CREATE TABLE audio_chunks(id INTEGER PRIMARY KEY,session_id TEXT,source TEXT,captured_at REAL);
	    CREATE TABLE archive_passages(id TEXT,chunk_id INTEGER,model TEXT,text TEXT,offset REAL,created_at REAL);
	    INSERT INTO audio_chunks VALUES(1,'sess-2','systemAudio',100);
	    INSERT INTO archive_passages VALUES ('r1',1,'local','revised',0,1001),('r2',1,'local','revision two',0,1002);
	    UPDATE sessions SET location_name='Union Station' WHERE id='sess-2';
	    UPDATE segments SET captured_at=1 WHERE id='seg-2-3';
	    UPDATE segments SET duplicate_of='seg-2-3' WHERE id='seg-2-2';`)
	if err != nil {
		t.Fatal(err)
	}
	s := NewStore(d)
	rows, err := s.Archive(ArchiveFilter{Recordings: true}, 50, 0)
	if err != nil || len(rows) != 3 || rows[0].SessionID != "sess-2" || !rows[0].Info.Audio || rows[1].Info.Audio || rows[0].Info.Count != 2 || rows[1].Info.Count != 10 {
		t.Fatalf("sessions: %+v %v", rows, err)
	}
	for _, q := range []string{"active", "Active session segment 3.", "station"} {
		matches, err := s.Archive(ArchiveFilter{Recordings: true, Query: q}, 50, 0)
		if err != nil || len(matches) != 1 || matches[0].SessionID != "sess-2" {
			t.Fatalf("session search %q: %v %v", q, matches, err)
		}
	}
	versions, err := s.SessionTranscript("sess-2")
	if err != nil || len(versions) != 3 || len(versions[0].Rows) != 2 || versions[0].Rows[0].ID != "seg-2-3" || versions[1].Rows[0].ID != "r2" || versions[2].Rows[0].ID != "r1" {
		t.Fatalf("versions: %+v %v", versions, err)
	}
}
