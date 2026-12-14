package db

import (
	"context"
	"testing"
	"time"
)

func TestFollowAcrossSessions(t *testing.T) {
	raw := createTestDB(t)
	defer raw.Close()
	seedTestData(t, raw)
	_, err := raw.Exec(`CREATE TABLE transcript_feed(cursor INTEGER PRIMARY KEY AUTOINCREMENT, segment_id TEXT UNIQUE);
      INSERT INTO transcript_feed(segment_id) SELECT id FROM segments ORDER BY rowid;
      INSERT INTO segments(id,sessionId,text,startedAt,endedAt,captured_at,sequenceNumber,createdAt)
      VALUES ('late','sess-1','older audio after boundary',11,12,9,11,12);
      INSERT INTO transcript_feed(segment_id) VALUES ('late');
      UPDATE segments SET duplicate_of='seg-2-1' WHERE id='seg-2-3'`)
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(raw)
	read := func(after int) FeedPage {
		t.Helper()
		got, err := store.FollowTranscript(context.Background(), after, 2, 0)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	a, b := read(10), read(10)
	if a.NextCursor != 12 || !a.HasMore || len(a.Entries) != 2 || a.Entries[0].SessionID != "sess-2" || b.NextCursor != 12 {
		t.Fatalf("page: %+v %+v", a, b)
	}
	late := read(a.NextCursor)
	if late.NextCursor != 14 || late.HasMore || len(late.Entries) != 1 || late.Entries[0].SessionID != "sess-1" {
		t.Fatalf("late: %+v", late)
	}
	if live := read(-1); live.NextCursor != 14 || len(live.Entries) != 0 {
		t.Fatalf("live: %+v", live)
	}
	if _, err := store.FollowTranscript(context.Background(), 15, 5, 0); err == nil {
		t.Fatal("future cursor")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := store.FollowTranscript(ctx, 14, 5, 3*time.Second); err == nil {
		t.Fatal("wait ignored cancellation")
	}
}

func TestWaitForFinalDoesNotPinSnapshot(t *testing.T) {
	raw := createTestDB(t)
	defer raw.Close()
	seedTestData(t, raw)
	if _, err := raw.Exec("CREATE TABLE transcript_feed(cursor INTEGER PRIMARY KEY AUTOINCREMENT, segment_id TEXT UNIQUE)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	write := make(chan error, 1)
	go func() {
		time.Sleep(25 * time.Millisecond)
		_, err := raw.ExecContext(ctx, "INSERT INTO transcript_feed(segment_id) VALUES ('seg-2-1')")
		write <- err
	}()
	p, err := NewStore(raw).FollowTranscript(ctx, 0, 1, time.Second)
	if writeErr := <-write; writeErr != nil {
		t.Fatal(writeErr)
	}
	if err != nil || p.NextCursor != 1 || len(p.Entries) != 1 {
		t.Fatalf("did not see write while waiting: %v %+v", err, p)
	}
}
