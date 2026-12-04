package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const scriptSchema = `
CREATE TABLE IF NOT EXISTS scripts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  source TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  last_run_at TEXT,
  last_result TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS schedules (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,              -- at | every
  run_at TEXT,                     -- for at
  interval_s INTEGER NOT NULL DEFAULT 0,  -- for every
  at_time TEXT NOT NULL DEFAULT '',       -- "HH:MM" for daily every
  script_id INTEGER REFERENCES scripts(id) ON DELETE CASCADE,
  source TEXT NOT NULL DEFAULT '',
  label TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  next_run TEXT NOT NULL,
  last_run TEXT,
  last_result TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
`

type Script struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Source      string     `json:"source"`
	Description string     `json:"description,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastRunAt   *time.Time `json:"last_run_at,omitempty"`
	LastResult  string     `json:"last_result,omitempty"`
}

type Schedule struct {
	ID         int64      `json:"id"`
	Kind       string     `json:"kind"`
	RunAt      *time.Time `json:"run_at,omitempty"`
	IntervalS  int        `json:"interval_s,omitempty"`
	AtTime     string     `json:"at_time,omitempty"`
	ScriptID   *int64     `json:"script_id,omitempty"`
	Source     string     `json:"source,omitempty"`
	Label      string     `json:"label,omitempty"`
	Enabled    bool       `json:"enabled"`
	NextRun    time.Time  `json:"next_run"`
	LastRun    *time.Time `json:"last_run,omitempty"`
	LastResult string     `json:"last_result,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

const scriptCols = `id,name,source,description,created_at,updated_at,last_run_at,last_result`

func scanScript(sc interface{ Scan(...any) error }) (*Script, error) {
	var s Script
	var c, u string
	var lr sql.NullString
	if err := sc.Scan(&s.ID, &s.Name, &s.Source, &s.Description, &c, &u, &lr, &s.LastResult); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.CreatedAt, s.UpdatedAt = mustTime(c), mustTime(u)
	s.LastRunAt = parseTime(lr)
	return &s, nil
}

func (s *Store) Scripts(ctx context.Context) ([]Script, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+scriptCols+` FROM scripts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Script{}
	for rows.Next() {
		sc, err := scanScript(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sc)
	}
	return out, rows.Err()
}

func (s *Store) GetScript(ctx context.Context, id int64) (*Script, error) {
	return scanScript(s.db.QueryRowContext(ctx, `SELECT `+scriptCols+` FROM scripts WHERE id=?`, id))
}

func (s *Store) GetScriptByName(ctx context.Context, name string) (*Script, error) {
	return scanScript(s.db.QueryRowContext(ctx, `SELECT `+scriptCols+` FROM scripts WHERE name=?`, strings.TrimSpace(name)))
}

// SaveScript creates or updates (by name) a saved script.
func (s *Store) SaveScript(ctx context.Context, name, source, description string) (*Script, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.TrimSpace(source) == "" {
		return nil, fmt.Errorf("name and source are required")
	}
	ts := now()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO scripts(name,source,description,created_at,updated_at) VALUES(?,?,?,?,?)
ON CONFLICT(name) DO UPDATE SET source=excluded.source, description=excluded.description, updated_at=excluded.updated_at`, name, source, description, ts, ts); err != nil {
		return nil, err
	}
	return s.GetScriptByName(ctx, name)
}

func (s *Store) UpdateScript(ctx context.Context, id int64, name, source, description *string) (*Script, error) {
	cur, err := s.GetScript(ctx, id)
	if err != nil {
		return nil, err
	}
	if name != nil && strings.TrimSpace(*name) != "" {
		cur.Name = strings.TrimSpace(*name)
	}
	if source != nil {
		cur.Source = *source
	}
	if description != nil {
		cur.Description = *description
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE scripts SET name=?, source=?, description=?, updated_at=? WHERE id=?`, cur.Name, cur.Source, cur.Description, now(), id); err != nil {
		return nil, err
	}
	return s.GetScript(ctx, id)
}

func (s *Store) DeleteScript(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM scripts WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) RecordScriptRun(ctx context.Context, id int64, result string) {
	if len(result) > 2000 {
		result = result[:2000]
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE scripts SET last_run_at=?, last_result=? WHERE id=?`, now(), result, id)
}

// ---- schedules ----

const schedCols = `id,kind,run_at,interval_s,at_time,script_id,source,label,enabled,next_run,last_run,last_result,created_at`

func scanSched(sc interface{ Scan(...any) error }) (*Schedule, error) {
	var sh Schedule
	var runAt, lastRun sql.NullString
	var scriptID sql.NullInt64
	var enabled int
	var next, c string
	if err := sc.Scan(&sh.ID, &sh.Kind, &runAt, &sh.IntervalS, &sh.AtTime, &scriptID, &sh.Source, &sh.Label, &enabled, &next, &lastRun, &sh.LastResult, &c); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	sh.RunAt, sh.LastRun = parseTime(runAt), parseTime(lastRun)
	if scriptID.Valid {
		sh.ScriptID = &scriptID.Int64
	}
	sh.Enabled = enabled == 1
	sh.NextRun, sh.CreatedAt = mustTime(next), mustTime(c)
	return &sh, nil
}

func (s *Store) Schedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+schedCols+` FROM schedules ORDER BY next_run`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Schedule{}
	for rows.Next() {
		sh, err := scanSched(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sh)
	}
	return out, rows.Err()
}

func (s *Store) GetSchedule(ctx context.Context, id int64) (*Schedule, error) {
	return scanSched(s.db.QueryRowContext(ctx, `SELECT `+schedCols+` FROM schedules WHERE id=?`, id))
}

// DueSchedules returns enabled schedules whose next_run has passed.
func (s *Store) DueSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+schedCols+` FROM schedules WHERE enabled=1 AND next_run<=? ORDER BY next_run`, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Schedule{}
	for rows.Next() {
		sh, err := scanSched(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sh)
	}
	return out, rows.Err()
}

type ScheduleInput struct {
	Kind      string
	RunAt     time.Time
	IntervalS int
	AtTime    string
	ScriptID  *int64
	Source    string
	Label     string
}

func (s *Store) CreateSchedule(ctx context.Context, in ScheduleInput) (*Schedule, error) {
	if in.ScriptID == nil && strings.TrimSpace(in.Source) == "" {
		return nil, fmt.Errorf("script_id or source is required")
	}
	if in.ScriptID != nil {
		if _, err := s.GetScript(ctx, *in.ScriptID); err != nil {
			return nil, fmt.Errorf("script %d: %w", *in.ScriptID, err)
		}
	}
	var next time.Time
	var runAt any
	switch in.Kind {
	case "at":
		if in.RunAt.IsZero() {
			return nil, fmt.Errorf("run_at is required")
		}
		next = in.RunAt.UTC()
		runAt = next.Format(time.RFC3339Nano)
	case "every":
		if in.AtTime != "" {
			t, err := NextDaily(in.AtTime, time.Now())
			if err != nil {
				return nil, err
			}
			next = t.UTC()
			in.IntervalS = 86400
		} else {
			if in.IntervalS < 10 {
				return nil, fmt.Errorf("interval must be at least 10 seconds")
			}
			next = time.Now().Add(time.Duration(in.IntervalS) * time.Second).UTC()
		}
	default:
		return nil, fmt.Errorf("kind must be at or every")
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO schedules(kind,run_at,interval_s,at_time,script_id,source,label,enabled,next_run,created_at)
VALUES(?,?,?,?,?,?,?,1,?,?)`, in.Kind, runAt, in.IntervalS, in.AtTime, in.ScriptID, in.Source, in.Label, next.Format(time.RFC3339Nano), now())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetSchedule(ctx, id)
}

// NextDaily returns the next occurrence of local "HH:MM" after from.
func NextDaily(hhmm string, from time.Time) (time.Time, error) {
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return time.Time{}, fmt.Errorf("at_time must be HH:MM")
	}
	loc := from.Location()
	t := time.Date(from.Year(), from.Month(), from.Day(), h, m, 0, 0, loc)
	if !t.After(from) {
		t = t.Add(24 * time.Hour)
	}
	return t, nil
}

// CompleteScheduleRun records a run and advances or disables the schedule.
func (s *Store) CompleteScheduleRun(ctx context.Context, sh Schedule, result string) error {
	if len(result) > 2000 {
		result = result[:2000]
	}
	if sh.Kind == "at" {
		_, err := s.db.ExecContext(ctx, `UPDATE schedules SET enabled=0, last_run=?, last_result=? WHERE id=?`, now(), result, sh.ID)
		return err
	}
	var next time.Time
	if sh.AtTime != "" {
		next, _ = NextDaily(sh.AtTime, time.Now())
	} else {
		next = time.Now().Add(time.Duration(sh.IntervalS) * time.Second)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE schedules SET next_run=?, last_run=?, last_result=? WHERE id=?`, next.UTC().Format(time.RFC3339Nano), now(), result, sh.ID)
	return err
}

func (s *Store) SetScheduleEnabled(ctx context.Context, id int64, enabled bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE schedules SET enabled=? WHERE id=?`, b2i(enabled), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteSchedule(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM schedules WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
