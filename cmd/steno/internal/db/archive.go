package db

import (
	"fmt"
	"strings"
	"time"
)

type ArchiveFilter struct {
	Query, Session, Source, Speaker string
	From, Until                     time.Time
	Recordings                      bool
}

type Passage struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"session_id"`
	CapturedAt time.Time `json:"captured_at"`
	Text       string    `json:"text"`
	Source     string    `json:"source"`
	Speaker    string    `json:"speaker_id,omitempty"`
	Model      string    `json:"model"`
}

// Filter on capture time. Recognition, diarization and re-transcription can
// all finish much later, and in a different order.
func (s *Store) Archive(f ArchiveFilter, limit, offset int) ([]Passage, error) {
	if limit < 1 || limit > 500 || offset < 0 {
		return nil, fmt.Errorf("invalid page")
	}
	if f.Source != "" && f.Source != "microphone" && f.Source != "systemAudio" {
		return nil, fmt.Errorf("choose microphone or systemAudio")
	}
	if !f.From.IsZero() && !f.Until.IsZero() && !f.From.Before(f.Until) {
		return nil, fmt.Errorf("start must precede end")
	}
	query := `SELECT id,sessionId,captured_at,text,source,speaker_id,model FROM (
        SELECT id,sessionId,captured_at,text,source,speaker_id,'live' AS model FROM segments
        UNION ALL
        SELECT p.id,c.session_id,c.captured_at+p.offset,p.text,c.source,NULL,p.model
        FROM archive_passages p JOIN audio_chunks c ON c.id=p.chunk_id
    ) WHERE 1`
	if f.Recordings {
		if f.Source != "" || f.Speaker != "" {
			return nil, fmt.Errorf("use Tab to search passages by speaker or input")
		}
		// Audio-only sessions must be reachable even when no final exists.
		query = `SELECT '' AS id,id AS sessionId,startedAt AS captured_at,COALESCE(title,status) AS text,
                '' AS source,NULL AS speaker_id,'session' AS model FROM sessions WHERE 1`
	}
	var args []any
	add := func(condition string, value any) {
		query += " AND " + condition
		args = append(args, value)
	}
	if f.Session != "" {
		add("instr(lower(sessionId),lower(?))=1", f.Session)
	}
	if f.Speaker != "" {
		add("instr(lower(speaker_id),lower(?))=1", f.Speaker)
	}
	if f.Source != "" {
		add("source=?", f.Source)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		add("instr(lower(text),lower(?))>0", q)
	}
	if !f.From.IsZero() {
		add("captured_at>=?", float64(f.From.UnixMicro())/1e6)
	}
	if !f.Until.IsZero() {
		add("captured_at<?", float64(f.Until.UnixMicro())/1e6)
	}
	rows, err := s.db.Query(query+" ORDER BY captured_at DESC,sessionId,id LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := []Passage{}
	for rows.Next() {
		var p Passage
		var at float64
		var speaker *string
		if err := rows.Scan(&p.ID, &p.SessionID, &at, &p.Text, &p.Source, &speaker, &p.Model); err != nil {
			return nil, err
		}
		p.CapturedAt = timeFromUnix(at)
		if speaker != nil {
			p.Speaker = *speaker
		}
		hits = append(hits, p)
	}
	return hits, rows.Err()
}
