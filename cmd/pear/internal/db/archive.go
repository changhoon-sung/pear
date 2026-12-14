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

type SessionInfo struct {
	LocationName string
	Title        string
	Status       string
	EndedAt      *time.Time
	Count        int
	Audio        bool
}

type Passage struct {
	Info       *SessionInfo `json:"-"`
	ID         string       `json:"id"`
	SessionID  string       `json:"session_id"`
	CapturedAt time.Time    `json:"captured_at"`
	Text       string       `json:"text"`
	Source     string       `json:"source"`
	Speaker    string       `json:"speaker_id,omitempty"`
	Model      string       `json:"model"`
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
		query = `SELECT '' AS id,s.id AS sessionId,s.startedAt AS captured_at,COALESCE(NULLIF(s.title,''),
                (SELECT substr(text,1,160) FROM segments WHERE sessionId=s.id AND duplicate_of IS NULL
                 ORDER BY captured_at,sequenceNumber LIMIT 1),s.status) AS text,
                '' AS source,NULL AS speaker_id,'session' AS model,s.status,s.endedAt,
                (SELECT count(*) FROM segments WHERE sessionId=s.id AND duplicate_of IS NULL),
                EXISTS(SELECT 1 FROM audio_chunks WHERE session_id=s.id),
                COALESCE(s.location_name,''),COALESCE(s.title,'')
                FROM sessions s WHERE 1`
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
		if f.Recordings {
			query += " AND (instr(lower(text),lower(?))>0 OR instr(lower(s.status),lower(?))>0 OR instr(lower(s.location_name),lower(?))>0)"
			args = append(args, q, q, q)
		} else {
			add("instr(lower(text),lower(?))>0", q)
		}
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
		fields := []any{&p.ID, &p.SessionID, &at, &p.Text, &p.Source, &speaker, &p.Model}
		var end *float64
		if f.Recordings {
			p.Info = &SessionInfo{}
			fields = append(fields, &p.Info.Status, &end, &p.Info.Count, &p.Info.Audio, &p.Info.LocationName, &p.Info.Title)
		}
		if err := rows.Scan(fields...); err != nil {
			return nil, err
		}
		p.CapturedAt = timeFromUnix(at)
		if end != nil {
			t := timeFromUnix(*end)
			p.Info.EndedAt = &t
		}
		if speaker != nil {
			p.Speaker = *speaker
		}
		hits = append(hits, p)
	}
	return hits, rows.Err()
}

// Keep the original and each later transcription separate. A re-transcription
// writes every passage from a single run with one shared creation timestamp.
type TranscriptVersion struct {
	Model     string
	CreatedAt time.Time
	Rows      []Passage
}

func (s *Store) SessionTranscript(sessionID string) ([]TranscriptVersion, error) {
	rows, err := s.db.Query(`
	    SELECT id,text,source,speaker_id,captured_at,model,revision FROM (
	        SELECT id,text,source,COALESCE(speaker_id,'') AS speaker_id,captured_at,
	               'live' AS model,NULL AS revision,sequenceNumber AS ordinal
	        FROM segments WHERE sessionId=? AND duplicate_of IS NULL
	        UNION ALL
	        SELECT p.id,p.text,c.source,'',c.captured_at+p.offset,p.model,p.created_at,p.rowid
	        FROM audio_chunks c JOIN archive_passages p ON p.chunk_id=c.id
	        WHERE c.session_id=?
	    ) ORDER BY revision IS NOT NULL,revision DESC,captured_at,ordinal`, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var versions []TranscriptVersion
	for rows.Next() {
		p := Passage{SessionID: sessionID}
		var at float64
		var revision *float64
		if err := rows.Scan(&p.ID, &p.Text, &p.Source, &p.Speaker, &at, &p.Model, &revision); err != nil {
			return nil, err
		}
		p.CapturedAt = timeFromUnix(at)
		var created time.Time
		if revision != nil {
			created = timeFromUnix(*revision)
		}
		if len(versions) == 0 || versions[len(versions)-1].CreatedAt != created {
			versions = append(versions, TranscriptVersion{Model: p.Model, CreatedAt: created})
		}
		v := &versions[len(versions)-1]
		v.Rows = append(v.Rows, p)
	}
	return versions, rows.Err()
}
