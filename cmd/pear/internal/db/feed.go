package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// FeedPage uses one caller-owned commit cursor across all sessions, including
// late arrivals routed back into an already closed session.
type FeedPage struct {
	Entries    []FeedEntry `json:"entries"`
	NextCursor int         `json:"next_cursor"`
	HasMore    bool        `json:"has_more"`
}

type FeedEntry struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}

// -1 attaches at the current tail. Never keep a read transaction open while
// waiting: it would pin the WAL and hide newly committed finals.
func (s *Store) FollowTranscript(ctx context.Context, after, limit int, wait time.Duration) (FeedPage, error) {
	if after < -1 || limit < 1 || limit > 500 || wait < 0 || wait > 30*time.Second {
		return FeedPage{}, fmt.Errorf("invalid cursor, limit or wait")
	}
	deadline := time.Now().Add(wait)
	for {
		page, err := s.feedPage(ctx, after, limit)
		remaining := time.Until(deadline)
		if err != nil || len(page.Entries) != 0 || remaining <= 0 {
			return page, err
		}
		after = page.NextCursor
		select {
		case <-ctx.Done():
			return FeedPage{}, ctx.Err()
		case <-time.After(min(remaining, 75*time.Millisecond)):
		}
	}
}

func (s *Store) feedPage(ctx context.Context, after, limit int) (FeedPage, error) {
	page := FeedPage{Entries: []FeedEntry{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	// sqlite_sequence retains the last issued cursor even after the newest
	// session is explicitly deleted. MAX(cursor) could regress in that case.
	var tail int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name='transcript_feed'),0)`).Scan(&tail); err != nil {
		return page, fmt.Errorf("transcript feed unavailable, start the independent daemon first: %w", err)
	}
	if after > tail {
		return page, fmt.Errorf("cursor is ahead of this archive")
	}
	page.NextCursor = tail
	if after < 0 {
		return page, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT f.cursor,s.sessionId,s.text FROM transcript_feed f
      JOIN segments s ON s.id=f.segment_id
      WHERE f.cursor>? AND s.duplicate_of IS NULL ORDER BY f.cursor LIMIT ?`, after, limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var previous int
	for rows.Next() {
		if len(page.Entries) == limit {
			page.HasMore = true
			page.NextCursor = previous
			break
		}
		var entry FeedEntry
		if err := rows.Scan(&previous, &entry.SessionID, &entry.Text); err != nil {
			return page, err
		}
		page.Entries = append(page.Entries, entry)
	}
	return page, rows.Err()
}
