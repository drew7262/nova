package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Roles. Admin can do everything; agent can use todos, notes, alerts, TV
// control, scripts and MCP, but not config, channel install or updates.
const (
	RoleAdmin = "admin"
	RoleAgent = "agent"
)

func ValidRole(r string) bool { return r == RoleAdmin || r == RoleAgent }

const authSchema = `
CREATE TABLE IF NOT EXISTS tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  hash TEXT NOT NULL UNIQUE,
  prefix TEXT NOT NULL,
  role TEXT NOT NULL,
  created_at TEXT NOT NULL,
  last_used_at TEXT
);
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE COLLATE NOCASE,
  pass_hash TEXT NOT NULL,
  role TEXT NOT NULL,
  created_at TEXT NOT NULL,
  last_login_at TEXT
);
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL
);
`

type Token struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Role       string     `json:"role"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type User struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	Role        string     `json:"role"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// CreateToken mints a new bearer token and returns it once (only its hash is
// stored).
func (s *Store) CreateToken(ctx context.Context, name, role string) (*Token, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", fmt.Errorf("name is required")
	}
	if !ValidRole(role) {
		return nil, "", fmt.Errorf("role must be admin or agent")
	}
	plain := "nova_" + randomHex(20)
	res, err := s.db.ExecContext(ctx, `INSERT INTO tokens(name,hash,prefix,role,created_at) VALUES(?,?,?,?,?)`,
		name, hashToken(plain), plain[:10], role, now())
	if err != nil {
		return nil, "", err
	}
	id, _ := res.LastInsertId()
	t, err := s.GetToken(ctx, id)
	return t, plain, err
}

func scanToken(sc interface{ Scan(...any) error }) (*Token, error) {
	var t Token
	var c string
	var lu sql.NullString
	if err := sc.Scan(&t.ID, &t.Name, &t.Prefix, &t.Role, &c, &lu); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	t.CreatedAt = mustTime(c)
	t.LastUsedAt = parseTime(lu)
	return &t, nil
}

func (s *Store) GetToken(ctx context.Context, id int64) (*Token, error) {
	return scanToken(s.db.QueryRowContext(ctx, `SELECT id,name,prefix,role,created_at,last_used_at FROM tokens WHERE id=?`, id))
}

func (s *Store) Tokens(ctx context.Context) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,prefix,role,created_at,last_used_at FROM tokens ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *Store) DeleteToken(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// LookupToken resolves a presented bearer token to its record, touching
// last_used_at (rate-limited to once a minute).
func (s *Store) LookupToken(ctx context.Context, plain string) (*Token, error) {
	t, err := scanToken(s.db.QueryRowContext(ctx, `SELECT id,name,prefix,role,created_at,last_used_at FROM tokens WHERE hash=?`, hashToken(plain)))
	if err != nil {
		return nil, err
	}
	if t.LastUsedAt == nil || time.Since(*t.LastUsedAt) > time.Minute {
		_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at=? WHERE id=?`, now(), t.ID)
	}
	return t, nil
}

// ---- users ----

func (s *Store) CreateUser(ctx context.Context, username, password, role string) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" || len(password) < 4 {
		return nil, fmt.Errorf("username and a password of at least 4 characters are required")
	}
	if !ValidRole(role) {
		return nil, fmt.Errorf("role must be admin or agent")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO users(username,pass_hash,role,created_at) VALUES(?,?,?,?)`, username, string(h), role, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("username already exists")
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetUser(ctx, id)
}

func scanUser(sc interface{ Scan(...any) error }) (*User, error) {
	var u User
	var c string
	var ll sql.NullString
	if err := sc.Scan(&u.ID, &u.Username, &u.Role, &c, &ll); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.CreatedAt = mustTime(c)
	u.LastLoginAt = parseTime(ll)
	return &u, nil
}

func (s *Store) GetUser(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT id,username,role,created_at,last_login_at FROM users WHERE id=?`, id))
}

func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,username,role,created_at,last_login_at FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetPassword(ctx context.Context, id int64, password string) error {
	if len(password) < 4 {
		return fmt.Errorf("password must be at least 4 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE users SET pass_hash=? WHERE id=?`, string(h), id)
	return err
}

// Login checks credentials and opens a session valid for ttl.
func (s *Store) Login(ctx context.Context, username, password string, ttl time.Duration) (*User, string, error) {
	var id int64
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT id, pass_hash FROM users WHERE username=?`, strings.TrimSpace(username)).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil) {
		return nil, "", fmt.Errorf("invalid username or password")
	}
	if err != nil {
		return nil, "", err
	}
	sid := randomHex(32)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sessions(id,user_id,created_at,expires_at) VALUES(?,?,?,?)`,
		sid, id, now(), time.Now().Add(ttl).UTC().Format(time.RFC3339Nano)); err != nil {
		return nil, "", err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET last_login_at=? WHERE id=?`, now(), id)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now())
	u, err := s.GetUser(ctx, id)
	return u, sid, err
}

func (s *Store) SessionUser(ctx context.Context, sid string) (*User, error) {
	var uid int64
	var exp string
	err := s.db.QueryRowContext(ctx, `SELECT user_id, expires_at FROM sessions WHERE id=?`, sid).Scan(&uid, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if mustTime(exp).Before(time.Now()) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, sid)
		return nil, ErrNotFound
	}
	return s.GetUser(ctx, uid)
}

func (s *Store) Logout(ctx context.Context, sid string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, sid)
	return err
}
