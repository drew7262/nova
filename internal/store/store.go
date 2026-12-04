// Package store is the SQLite-backed todo and notes store.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type Store struct{ db *sql.DB }

type List struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Color     string    `json:"color,omitempty"`
	Position  int       `json:"position"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Open      int       `json:"open_count"`
	Done      int       `json:"done_count"`
}

type Item struct {
	ID        int64      `json:"id"`
	ListID    int64      `json:"list_id"`
	Title     string     `json:"title"`
	Notes     string     `json:"notes,omitempty"`
	Done      bool       `json:"done"`
	DoneAt    *time.Time `json:"done_at,omitempty"`
	DueAt     *time.Time `json:"due_at,omitempty"`
	Priority  int        `json:"priority"` // 0 none, 1 low, 2 med, 3 high
	Tags      []string   `json:"tags"`
	Position  int        `json:"position"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type Note struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Pinned    bool      `json:"pinned"`
	Color     string    `json:"color,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const schema = `
PRAGMA journal_mode=WAL;
PRAGMA foreign_keys=ON;
CREATE TABLE IF NOT EXISTS lists (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  color TEXT NOT NULL DEFAULT '',
  position INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS items (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  list_id INTEGER NOT NULL REFERENCES lists(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  notes TEXT NOT NULL DEFAULT '',
  done INTEGER NOT NULL DEFAULT 0,
  done_at TEXT,
  due_at TEXT,
  priority INTEGER NOT NULL DEFAULT 0,
  tags TEXT NOT NULL DEFAULT '',
  position INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS items_list ON items(list_id, done, position);
CREATE TABLE IF NOT EXISTS notes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  pinned INTEGER NOT NULL DEFAULT 0,
  color TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS kv (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, sch := range []string{schema, authSchema, alertSchema, scriptSchema} {
		if _, err := db.Exec(sch); err != nil {
			db.Close()
			return nil, err
		}
	}
	s := &Store{db: db}
	s.migrateAuth()
	// Seed a default list so the TV has something to show.
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM lists`).Scan(&n); err == nil && n == 0 {
		if _, err := s.CreateList(context.Background(), "Today", ""); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func parseTime(s sql.NullString) *time.Time {
	if !s.Valid || s.String == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s.String)
	if err != nil {
		return nil
	}
	return &t
}

func mustTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func joinTags(tags []string) string {
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(strings.TrimPrefix(t, "#"))
		if t != "" {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	return "," + strings.Join(clean, ",") + ","
}

func splitTags(s string) []string {
	s = strings.Trim(s, ",")
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

// ---- lists ----

func (s *Store) Lists(ctx context.Context) ([]List, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT l.id, l.name, l.color, l.position, l.created_at, l.updated_at,
  (SELECT COUNT(*) FROM items i WHERE i.list_id=l.id AND i.done=0),
  (SELECT COUNT(*) FROM items i WHERE i.list_id=l.id AND i.done=1)
FROM lists l ORDER BY l.position, l.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []List{}
	for rows.Next() {
		var l List
		var c, u string
		if err := rows.Scan(&l.ID, &l.Name, &l.Color, &l.Position, &c, &u, &l.Open, &l.Done); err != nil {
			return nil, err
		}
		l.CreatedAt, l.UpdatedAt = mustTime(c), mustTime(u)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) GetList(ctx context.Context, id int64) (*List, error) {
	var l List
	var c, u string
	err := s.db.QueryRowContext(ctx, `
SELECT l.id, l.name, l.color, l.position, l.created_at, l.updated_at,
  (SELECT COUNT(*) FROM items i WHERE i.list_id=l.id AND i.done=0),
  (SELECT COUNT(*) FROM items i WHERE i.list_id=l.id AND i.done=1)
FROM lists l WHERE l.id=?`, id).Scan(&l.ID, &l.Name, &l.Color, &l.Position, &c, &u, &l.Open, &l.Done)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	l.CreatedAt, l.UpdatedAt = mustTime(c), mustTime(u)
	return &l, nil
}

func (s *Store) CreateList(ctx context.Context, name, color string) (*List, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	ts := now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO lists(name,color,position,created_at,updated_at)
VALUES(?,?,(SELECT COALESCE(MAX(position),0)+1 FROM lists),?,?)`, name, color, ts, ts)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetList(ctx, id)
}

func (s *Store) UpdateList(ctx context.Context, id int64, name, color *string) (*List, error) {
	if _, err := s.GetList(ctx, id); err != nil {
		return nil, err
	}
	if name != nil {
		n := strings.TrimSpace(*name)
		if n == "" {
			return nil, fmt.Errorf("name is required")
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE lists SET name=?, updated_at=? WHERE id=?`, n, now(), id); err != nil {
			return nil, err
		}
	}
	if color != nil {
		if _, err := s.db.ExecContext(ctx, `UPDATE lists SET color=?, updated_at=? WHERE id=?`, *color, now(), id); err != nil {
			return nil, err
		}
	}
	return s.GetList(ctx, id)
}

func (s *Store) DeleteList(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM lists WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ReorderLists(ctx context.Context, ids []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE lists SET position=? WHERE id=?`, i+1, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- items ----

const itemCols = `id, list_id, title, notes, done, done_at, due_at, priority, tags, position, created_at, updated_at`

func scanItem(sc interface{ Scan(...any) error }) (*Item, error) {
	var it Item
	var done int
	var doneAt, dueAt sql.NullString
	var tags, c, u string
	if err := sc.Scan(&it.ID, &it.ListID, &it.Title, &it.Notes, &done, &doneAt, &dueAt, &it.Priority, &tags, &it.Position, &c, &u); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	it.Done = done == 1
	it.DoneAt, it.DueAt = parseTime(doneAt), parseTime(dueAt)
	it.Tags = splitTags(tags)
	it.CreatedAt, it.UpdatedAt = mustTime(c), mustTime(u)
	return &it, nil
}

type ItemFilter struct {
	ListID    *int64
	Done      *bool
	Tag       string
	DueBefore *time.Time
	Search    string
	Limit     int
}

func (s *Store) Items(ctx context.Context, f ItemFilter) ([]Item, error) {
	q := `SELECT ` + itemCols + ` FROM items WHERE 1=1`
	args := []any{}
	if f.ListID != nil {
		q += ` AND list_id=?`
		args = append(args, *f.ListID)
	}
	if f.Done != nil {
		q += ` AND done=?`
		if *f.Done {
			args = append(args, 1)
		} else {
			args = append(args, 0)
		}
	}
	if f.Tag != "" {
		q += ` AND tags LIKE ?`
		args = append(args, "%,"+strings.TrimPrefix(f.Tag, "#")+",%")
	}
	if f.DueBefore != nil {
		q += ` AND due_at IS NOT NULL AND due_at <= ?`
		args = append(args, f.DueBefore.UTC().Format(time.RFC3339Nano))
	}
	if f.Search != "" {
		q += ` AND (title LIKE ? OR notes LIKE ?)`
		args = append(args, "%"+f.Search+"%", "%"+f.Search+"%")
	}
	q += ` ORDER BY done, position, id`
	if f.Limit > 0 {
		q += fmt.Sprintf(` LIMIT %d`, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

func (s *Store) GetItem(ctx context.Context, id int64) (*Item, error) {
	return scanItem(s.db.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items WHERE id=?`, id))
}

type ItemInput struct {
	ListID   *int64     `json:"list_id"`
	Title    *string    `json:"title"`
	Notes    *string    `json:"notes"`
	Done     *bool      `json:"done"`
	DueAt    *time.Time `json:"due_at"`
	ClearDue bool       `json:"clear_due"`
	Priority *int       `json:"priority"`
	Tags     *[]string  `json:"tags"`
}

func (s *Store) CreateItem(ctx context.Context, in ItemInput) (*Item, error) {
	if in.Title == nil || strings.TrimSpace(*in.Title) == "" {
		return nil, fmt.Errorf("title is required")
	}
	var listID int64
	if in.ListID != nil {
		listID = *in.ListID
	} else {
		if err := s.db.QueryRowContext(ctx, `SELECT id FROM lists ORDER BY position, id LIMIT 1`).Scan(&listID); err != nil {
			return nil, fmt.Errorf("no lists exist")
		}
	}
	if _, err := s.GetList(ctx, listID); err != nil {
		return nil, fmt.Errorf("list %d: %w", listID, err)
	}
	notes, prio, tags := "", 0, ""
	if in.Notes != nil {
		notes = *in.Notes
	}
	if in.Priority != nil {
		prio = clampPrio(*in.Priority)
	}
	if in.Tags != nil {
		tags = joinTags(*in.Tags)
	}
	var due any
	if in.DueAt != nil {
		due = in.DueAt.UTC().Format(time.RFC3339Nano)
	}
	done, doneAt := 0, any(nil)
	ts := now()
	if in.Done != nil && *in.Done {
		done, doneAt = 1, ts
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO items(list_id,title,notes,done,done_at,due_at,priority,tags,position,created_at,updated_at)
VALUES(?,?,?,?,?,?,?,?,(SELECT COALESCE(MAX(position),0)+1 FROM items WHERE list_id=?),?,?)`,
		listID, strings.TrimSpace(*in.Title), notes, done, doneAt, due, prio, tags, listID, ts, ts)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetItem(ctx, id)
}

func clampPrio(p int) int {
	if p < 0 {
		return 0
	}
	if p > 3 {
		return 3
	}
	return p
}

func (s *Store) UpdateItem(ctx context.Context, id int64, in ItemInput) (*Item, error) {
	cur, err := s.GetItem(ctx, id)
	if err != nil {
		return nil, err
	}
	sets := []string{"updated_at=?"}
	args := []any{now()}
	if in.ListID != nil && *in.ListID != cur.ListID {
		if _, err := s.GetList(ctx, *in.ListID); err != nil {
			return nil, fmt.Errorf("list %d: %w", *in.ListID, err)
		}
		sets = append(sets, "list_id=?", "position=(SELECT COALESCE(MAX(position),0)+1 FROM items WHERE list_id=?)")
		args = append(args, *in.ListID, *in.ListID)
	}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" {
			return nil, fmt.Errorf("title is required")
		}
		sets = append(sets, "title=?")
		args = append(args, t)
	}
	if in.Notes != nil {
		sets = append(sets, "notes=?")
		args = append(args, *in.Notes)
	}
	if in.Done != nil {
		if *in.Done {
			sets = append(sets, "done=1", "done_at=?")
			args = append(args, now())
		} else {
			sets = append(sets, "done=0", "done_at=NULL")
		}
	}
	if in.ClearDue {
		sets = append(sets, "due_at=NULL")
	} else if in.DueAt != nil {
		sets = append(sets, "due_at=?")
		args = append(args, in.DueAt.UTC().Format(time.RFC3339Nano))
	}
	if in.Priority != nil {
		sets = append(sets, "priority=?")
		args = append(args, clampPrio(*in.Priority))
	}
	if in.Tags != nil {
		sets = append(sets, "tags=?")
		args = append(args, joinTags(*in.Tags))
	}
	args = append(args, id)
	if _, err := s.db.ExecContext(ctx, `UPDATE items SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
		return nil, err
	}
	return s.GetItem(ctx, id)
}

func (s *Store) ToggleItem(ctx context.Context, id int64) (*Item, error) {
	cur, err := s.GetItem(ctx, id)
	if err != nil {
		return nil, err
	}
	d := !cur.Done
	return s.UpdateItem(ctx, id, ItemInput{Done: &d})
}

func (s *Store) DeleteItem(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM items WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ReorderItems sets positions for the given ids in order (within a list).
func (s *Store) ReorderItems(ctx context.Context, ids []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE items SET position=?, updated_at=? WHERE id=?`, i+1, now(), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearDone deletes completed items in a list (or all lists when listID==0).
func (s *Store) ClearDone(ctx context.Context, listID int64) (int64, error) {
	var res sql.Result
	var err error
	if listID == 0 {
		res, err = s.db.ExecContext(ctx, `DELETE FROM items WHERE done=1`)
	} else {
		res, err = s.db.ExecContext(ctx, `DELETE FROM items WHERE done=1 AND list_id=?`, listID)
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) Tags(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tags FROM items WHERE tags<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	out := []string{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		for _, tag := range splitTags(t) {
			if !seen[tag] {
				seen[tag] = true
				out = append(out, tag)
			}
		}
	}
	return out, rows.Err()
}

// ---- notes ----

func scanNote(sc interface{ Scan(...any) error }) (*Note, error) {
	var n Note
	var pinned int
	var c, u string
	if err := sc.Scan(&n.ID, &n.Title, &n.Body, &pinned, &n.Color, &c, &u); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	n.Pinned = pinned == 1
	n.CreatedAt, n.UpdatedAt = mustTime(c), mustTime(u)
	return &n, nil
}

func (s *Store) Notes(ctx context.Context) ([]Note, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,title,body,pinned,color,created_at,updated_at FROM notes ORDER BY pinned DESC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *n)
	}
	return out, rows.Err()
}

func (s *Store) GetNote(ctx context.Context, id int64) (*Note, error) {
	return scanNote(s.db.QueryRowContext(ctx, `SELECT id,title,body,pinned,color,created_at,updated_at FROM notes WHERE id=?`, id))
}

type NoteInput struct {
	Title  *string `json:"title"`
	Body   *string `json:"body"`
	Pinned *bool   `json:"pinned"`
	Color  *string `json:"color"`
}

func (s *Store) CreateNote(ctx context.Context, in NoteInput) (*Note, error) {
	title, body, color, pinned := "", "", "", 0
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Body != nil {
		body = *in.Body
	}
	if in.Color != nil {
		color = *in.Color
	}
	if in.Pinned != nil && *in.Pinned {
		pinned = 1
	}
	if title == "" && strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("title or body is required")
	}
	ts := now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO notes(title,body,pinned,color,created_at,updated_at) VALUES(?,?,?,?,?,?)`, title, body, pinned, color, ts, ts)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetNote(ctx, id)
}

func (s *Store) UpdateNote(ctx context.Context, id int64, in NoteInput) (*Note, error) {
	if _, err := s.GetNote(ctx, id); err != nil {
		return nil, err
	}
	sets := []string{"updated_at=?"}
	args := []any{now()}
	if in.Title != nil {
		sets = append(sets, "title=?")
		args = append(args, strings.TrimSpace(*in.Title))
	}
	if in.Body != nil {
		sets = append(sets, "body=?")
		args = append(args, *in.Body)
	}
	if in.Pinned != nil {
		p := 0
		if *in.Pinned {
			p = 1
		}
		sets = append(sets, "pinned=?")
		args = append(args, p)
	}
	if in.Color != nil {
		sets = append(sets, "color=?")
		args = append(args, *in.Color)
	}
	args = append(args, id)
	if _, err := s.db.ExecContext(ctx, `UPDATE notes SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
		return nil, err
	}
	return s.GetNote(ctx, id)
}

func (s *Store) DeleteNote(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM notes WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- quick text (kv) ----

func (s *Store) GetKV(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetKV(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO kv(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
