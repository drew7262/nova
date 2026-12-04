package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const alertSchema = `
CREATE TABLE IF NOT EXISTS notifications (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,            -- alert | notification
  title TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  level TEXT NOT NULL,           -- info | warn | urgent
  color TEXT NOT NULL DEFAULT '',
  icon TEXT NOT NULL DEFAULT '',
  duration_s INTEGER NOT NULL DEFAULT 10,
  sound INTEGER NOT NULL DEFAULT 0,
  interrupt INTEGER NOT NULL DEFAULT 0,
  fullscreen INTEGER NOT NULL DEFAULT 0,
  source TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  read_at TEXT,
  dismissed_at TEXT
);
CREATE INDEX IF NOT EXISTS notif_created ON notifications(created_at);
CREATE TABLE IF NOT EXISTS sidecard_entries (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  accent TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
`

type Notification struct {
	ID          int64      `json:"id"`
	Kind        string     `json:"kind"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	Level       string     `json:"level"`
	Color       string     `json:"color,omitempty"`
	Icon        string     `json:"icon,omitempty"`
	DurationS   int        `json:"duration_s"`
	Sound       bool       `json:"sound"`
	Interrupt   bool       `json:"interrupt"`
	Fullscreen  bool       `json:"fullscreen"`
	Source      string     `json:"source,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ReadAt      *time.Time `json:"read_at,omitempty"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
}

type NotificationInput struct {
	Kind       string `json:"-"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Level      string `json:"level"`    // info|warn|urgent (notifications)
	Priority   string `json:"priority"` // low|normal|high|urgent (alerts); mapped to level
	Color      string `json:"color"`
	Icon       string `json:"icon"`
	DurationS  int    `json:"duration_s"`
	Duration   int    `json:"duration"` // alias
	Sound      bool   `json:"sound"`
	Interrupt  bool   `json:"interrupt"`
	Fullscreen *bool  `json:"fullscreen"`
	Source     string `json:"-"`
}

func ValidLevel(l string) bool { return l == "info" || l == "warn" || l == "urgent" }

func (in *NotificationInput) normalize() error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" && strings.TrimSpace(in.Body) == "" {
		return fmt.Errorf("title or body is required")
	}
	if in.Level == "" {
		switch strings.ToLower(in.Priority) {
		case "high":
			in.Level = "warn"
		case "urgent", "critical":
			in.Level = "urgent"
		default:
			in.Level = "info"
		}
	}
	in.Level = strings.ToLower(in.Level)
	if !ValidLevel(in.Level) {
		return fmt.Errorf("level must be info, warn or urgent")
	}
	if in.DurationS == 0 {
		in.DurationS = in.Duration
	}
	if in.DurationS <= 0 {
		if in.Kind == "alert" {
			in.DurationS = 20
		} else {
			in.DurationS = 10
		}
	}
	if in.DurationS > 3600 {
		in.DurationS = 3600
	}
	if in.Level == "urgent" {
		in.Interrupt = true
	}
	return nil
}

func (s *Store) CreateNotification(ctx context.Context, in NotificationInput) (*Notification, error) {
	if in.Kind == "" {
		in.Kind = "notification"
	}
	if err := in.normalize(); err != nil {
		return nil, err
	}
	full := in.Kind == "alert" || in.Level == "urgent"
	if in.Fullscreen != nil {
		full = *in.Fullscreen
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO notifications(kind,title,body,level,color,icon,duration_s,sound,interrupt,fullscreen,source,created_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, in.Kind, in.Title, in.Body, in.Level, in.Color, in.Icon, in.DurationS, b2i(in.Sound), b2i(in.Interrupt), b2i(full), in.Source, now())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM notifications WHERE id NOT IN (SELECT id FROM notifications ORDER BY id DESC LIMIT 500)`)
	return s.GetNotification(ctx, id)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

const notifCols = `id,kind,title,body,level,color,icon,duration_s,sound,interrupt,fullscreen,source,created_at,read_at,dismissed_at`

func scanNotif(sc interface{ Scan(...any) error }) (*Notification, error) {
	var n Notification
	var snd, intr, full int
	var c string
	var ra, da sql.NullString
	if err := sc.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Level, &n.Color, &n.Icon, &n.DurationS, &snd, &intr, &full, &n.Source, &c, &ra, &da); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	n.Sound, n.Interrupt, n.Fullscreen = snd == 1, intr == 1, full == 1
	n.CreatedAt = mustTime(c)
	n.ReadAt, n.DismissedAt = parseTime(ra), parseTime(da)
	return &n, nil
}

func (s *Store) GetNotification(ctx context.Context, id int64) (*Notification, error) {
	return scanNotif(s.db.QueryRowContext(ctx, `SELECT `+notifCols+` FROM notifications WHERE id=?`, id))
}

type NotifFilter struct {
	Unread  bool
	Kind    string
	SinceID int64
	Limit   int
}

func (s *Store) Notifications(ctx context.Context, f NotifFilter) ([]Notification, error) {
	q := `SELECT ` + notifCols + ` FROM notifications WHERE 1=1`
	args := []any{}
	if f.Unread {
		q += ` AND read_at IS NULL`
	}
	if f.Kind != "" {
		q += ` AND kind=?`
		args = append(args, f.Kind)
	}
	if f.SinceID > 0 {
		q += ` AND id>?`
		args = append(args, f.SinceID)
	}
	q += ` ORDER BY id DESC`
	if f.Limit <= 0 {
		f.Limit = 50
	}
	q += fmt.Sprintf(` LIMIT %d`, f.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		n, err := scanNotif(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *n)
	}
	return out, rows.Err()
}

func (s *Store) UnreadCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE read_at IS NULL`).Scan(&n)
	return n, err
}

// MarkRead marks one notification (id>0) or all (id==0) as read.
func (s *Store) MarkRead(ctx context.Context, id int64, read bool) error {
	val := any(now())
	if !read {
		val = nil
	}
	if id == 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE notifications SET read_at=? WHERE read_at IS NULL`, val)
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE notifications SET read_at=? WHERE id=?`, val, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Dismiss(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE notifications SET dismissed_at=?, read_at=COALESCE(read_at, ?) WHERE id=?`, now(), now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteNotification(ctx context.Context, id int64) error {
	var res sql.Result
	var err error
	if id == 0 {
		res, err = s.db.ExecContext(ctx, `DELETE FROM notifications`)
	} else {
		res, err = s.db.ExecContext(ctx, `DELETE FROM notifications WHERE id=?`, id)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 && id != 0 {
		return ErrNotFound
	}
	return nil
}

// ---- sidecard ----

type SidecardRow struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type Sidecard struct {
	Headline  string        `json:"headline"`
	Body      string        `json:"body"`
	Bullets   []string      `json:"bullets"`
	Rows      []SidecardRow `json:"rows"`
	Accent    string        `json:"accent,omitempty"`
	Timestamp string        `json:"timestamp,omitempty"`
	Source    string        `json:"source,omitempty"`
	UpdatedAt *time.Time    `json:"updated_at,omitempty"`
}

type SidecardEntry struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Accent    string    `json:"accent,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) GetSidecard(ctx context.Context) (*Sidecard, error) {
	raw, err := s.GetKV(ctx, "sidecard")
	if err != nil {
		return nil, err
	}
	sc := &Sidecard{Bullets: []string{}, Rows: []SidecardRow{}}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), sc)
		if sc.Bullets == nil {
			sc.Bullets = []string{}
		}
		if sc.Rows == nil {
			sc.Rows = []SidecardRow{}
		}
	}
	return sc, nil
}

func (s *Store) PutSidecard(ctx context.Context, sc Sidecard) (*Sidecard, error) {
	t := time.Now().UTC()
	sc.UpdatedAt = &t
	if sc.Bullets == nil {
		sc.Bullets = []string{}
	}
	if sc.Rows == nil {
		sc.Rows = []SidecardRow{}
	}
	b, _ := json.Marshal(sc)
	if err := s.SetKV(ctx, "sidecard", string(b)); err != nil {
		return nil, err
	}
	return &sc, nil
}

func (s *Store) ClearSidecard(ctx context.Context) error {
	if err := s.SetKV(ctx, "sidecard", ""); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sidecard_entries`)
	return err
}

func (s *Store) AddSidecardEntry(ctx context.Context, title, body, accent string, keep int) (*SidecardEntry, error) {
	title, body = strings.TrimSpace(title), strings.TrimSpace(body)
	if title == "" && body == "" {
		return nil, fmt.Errorf("title or body is required")
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO sidecard_entries(title,body,accent,created_at) VALUES(?,?,?,?)`, title, body, accent, now())
	if err != nil {
		return nil, err
	}
	if keep <= 0 {
		keep = 20
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sidecard_entries WHERE id NOT IN (SELECT id FROM sidecard_entries ORDER BY id DESC LIMIT ?)`, keep)
	id, _ := res.LastInsertId()
	var e SidecardEntry
	var c string
	if err := s.db.QueryRowContext(ctx, `SELECT id,title,body,accent,created_at FROM sidecard_entries WHERE id=?`, id).Scan(&e.ID, &e.Title, &e.Body, &e.Accent, &c); err != nil {
		return nil, err
	}
	e.CreatedAt = mustTime(c)
	return &e, nil
}

func (s *Store) SidecardEntries(ctx context.Context) ([]SidecardEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,title,body,accent,created_at FROM sidecard_entries ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SidecardEntry{}
	for rows.Next() {
		var e SidecardEntry
		var c string
		if err := rows.Scan(&e.ID, &e.Title, &e.Body, &e.Accent, &c); err != nil {
			return nil, err
		}
		e.CreatedAt = mustTime(c)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSidecardEntry(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sidecard_entries WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
