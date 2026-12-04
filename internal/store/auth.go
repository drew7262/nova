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
	ID                 int64      `json:"id"`
	Username           string     `json:"username"`
	Role               string     `json:"role"`
	CreatedAt          time.Time  `json:"created_at"`
	LastLoginAt        *time.Time `json:"last_login_at,omitempty"`
	MustChangePassword bool       `json:"must_change_password"`
	TOTPEnabled        bool       `json:"totp_enabled"`
}

// MinPasswordLen applies to new passwords (the UI is internet-facing).
const MinPasswordLen = 8

// ErrNeedTOTP is returned by Login when the account has 2FA and the code is
// missing or wrong.
var ErrNeedTOTP = errors.New("two-factor code required")

// migrateAuth adds columns that older databases lack.
func (s *Store) migrateAuth() {
	for _, stmt := range []string{
		`ALTER TABLE users ADD COLUMN must_change INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN totp_secret TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN last_seen TEXT NOT NULL DEFAULT ''`,
	} {
		_, _ = s.db.Exec(stmt) // "duplicate column" on databases that already have it
	}
}

// CountUsers says whether anyone can sign in yet.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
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
	if username == "" || len(password) < MinPasswordLen {
		return nil, fmt.Errorf("username and a password of at least %d characters are required", MinPasswordLen)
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

const userCols = `id, username, role, created_at, last_login_at, must_change, totp_secret`

func scanUser(sc interface{ Scan(...any) error }) (*User, error) {
	var u User
	var c, secret string
	var ll sql.NullString
	var mc int
	if err := sc.Scan(&u.ID, &u.Username, &u.Role, &c, &ll, &mc, &secret); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.CreatedAt = mustTime(c)
	u.LastLoginAt = parseTime(ll)
	u.MustChangePassword = mc != 0
	u.TOTPEnabled = secret != ""
	return &u, nil
}

func (s *Store) GetUser(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id=?`, id))
}

func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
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

// SetPassword changes a password; mustChange forces a new one at next login.
// All of the user's sessions are ended.
func (s *Store) SetPassword(ctx context.Context, id int64, password string, mustChange bool) error {
	if len(password) < MinPasswordLen {
		return fmt.Errorf("password must be at least %d characters", MinPasswordLen)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	mc := 0
	if mustChange {
		mc = 1
	}
	if _, err = s.db.ExecContext(ctx, `UPDATE users SET pass_hash=?, must_change=? WHERE id=?`, string(h), mc, id); err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id)
	return nil
}

// CheckPassword verifies a user's current password (for password changes).
func (s *Store) CheckPassword(ctx context.Context, id int64, password string) bool {
	var hash string
	if err := s.db.QueryRowContext(ctx, `SELECT pass_hash FROM users WHERE id=?`, id).Scan(&hash); err != nil {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// SetRole changes a user's role.
func (s *Store) SetRole(ctx context.Context, id int64, role string) error {
	if !ValidRole(role) {
		return fmt.Errorf("role must be admin or agent")
	}
	_, err := s.db.ExecContext(ctx, `UPDATE users SET role=? WHERE id=?`, role, id)
	return err
}

// SetTOTP stores (or with "" clears) the TOTP secret of a user.
func (s *Store) SetTOTP(ctx context.Context, id int64, secret string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET totp_secret=? WHERE id=?`, secret, id)
	return err
}

// TOTPSecret returns the user's TOTP secret ("" when 2FA is off).
func (s *Store) TOTPSecret(ctx context.Context, id int64) (string, error) {
	var secret string
	err := s.db.QueryRowContext(ctx, `SELECT totp_secret FROM users WHERE id=?`, id).Scan(&secret)
	return secret, err
}

// Session lifetimes: a session ends after SessionIdle without use, or after
// SessionMax regardless.
const (
	SessionIdle = 7 * 24 * time.Hour
	SessionMax  = 30 * 24 * time.Hour
)

// Authenticate checks username/password and, when the account has 2FA,
// a TOTP code (verified by the caller through verifyTOTP). It opens no
// session; see OpenSession.
func (s *Store) Authenticate(ctx context.Context, username, password string) (*User, error) {
	var id int64
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT id, pass_hash FROM users WHERE username=?`, strings.TrimSpace(username)).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		// Burn the same time as a real compare so usernames cannot be probed.
		_ = bcrypt.CompareHashAndPassword([]byte("$2a$10$7EqJtq98hPqEX7fNZaFWoOhi5XIW2xcG8hbQpNfkzGX6c1yfqAdO2"), []byte(password))
		return nil, fmt.Errorf("invalid username or password")
	}
	if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return nil, fmt.Errorf("invalid username or password")
	}
	return s.GetUser(ctx, id)
}

// OpenSession creates a session for an authenticated user and returns its id
// (256 random bits, hex).
func (s *Store) OpenSession(ctx context.Context, userID int64) (string, error) {
	sid := randomHex(32)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sessions(id,user_id,created_at,expires_at,last_seen) VALUES(?,?,?,?,?)`,
		sid, userID, now(), time.Now().Add(SessionMax).UTC().Format(time.RFC3339Nano), now()); err != nil {
		return "", err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET last_login_at=? WHERE id=?`, now(), userID)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now())
	return sid, nil
}

// Login is Authenticate + OpenSession for accounts without 2FA.
func (s *Store) Login(ctx context.Context, username, password string) (*User, string, error) {
	u, err := s.Authenticate(ctx, username, password)
	if err != nil {
		return nil, "", err
	}
	if u.TOTPEnabled {
		return u, "", ErrNeedTOTP
	}
	sid, err := s.OpenSession(ctx, u.ID)
	return u, sid, err
}

func (s *Store) SessionUser(ctx context.Context, sid string) (*User, error) {
	var uid int64
	var exp, seen string
	err := s.db.QueryRowContext(ctx, `SELECT user_id, expires_at, last_seen FROM sessions WHERE id=?`, sid).Scan(&uid, &exp, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	nowT := time.Now()
	idleSince := nowT
	if seen != "" {
		idleSince = mustTime(seen)
	}
	if mustTime(exp).Before(nowT) || nowT.Sub(idleSince) > SessionIdle {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, sid)
		return nil, ErrNotFound
	}
	if nowT.Sub(idleSince) > time.Minute {
		_, _ = s.db.ExecContext(ctx, `UPDATE sessions SET last_seen=? WHERE id=?`, now(), sid)
	}
	return s.GetUser(ctx, uid)
}

func (s *Store) Logout(ctx context.Context, sid string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, sid)
	return err
}

// LogoutAll ends every session of a user.
func (s *Store) LogoutAll(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, userID)
	return err
}

// CreateBootstrapAdmin creates the first admin with a password that must be
// changed at the first login.
func (s *Store) CreateBootstrapAdmin(ctx context.Context, username, password string) (*User, error) {
	u, err := s.CreateUser(ctx, username, password, RoleAdmin)
	if err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE users SET must_change=1 WHERE id=?`, u.ID)
	u.MustChangePassword = true
	return u, err
}
