package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nova/internal/config"
	"nova/internal/ecp"
	"nova/internal/store"
	"nova/internal/watchdog"
)

type harness struct {
	t     *testing.T
	srv   *Server
	h     http.Handler
	store *store.Store
	cfg   config.Config
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Default()
	cfg.APIToken = "master-token-for-tests-0123456789abcdef"
	cfg.Security.LoginMaxFailures = 3
	cfg.Security.LoginWindowMin = 15
	cfg.Security.LoginLockoutMin = 15
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ec := ecp.New("127.0.0.1", 1) // nothing listens there
	wd := watchdog.New(ec, log, false, 1000, 1500, true)
	srv := New(Options{Config: cfg, CfgPath: filepath.Join(t.TempDir(), "nova.json"), Log: log, Store: st, ECP: ec, Watchdog: wd,
		Channel: func() ([]byte, error) { return []byte("PK"), nil }, Version: "test"})
	return &harness{t: t, srv: srv, h: srv.Handler(), store: st, cfg: cfg}
}

type reqOpt func(*http.Request)

func bearer(tok string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}
func cookie(sid string) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sid}) }
}
func header(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }
func from(ip string) reqOpt     { return func(r *http.Request) { r.RemoteAddr = ip + ":12345" } }

func (h *harness) do(method, path string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = "203.0.113.9:4444" // public address: nothing LAN-ish is implied
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	return rec
}

func (h *harness) agentToken() string {
	h.t.Helper()
	_, plain, err := h.store.CreateToken(context.Background(), "agent", store.RoleAgent)
	if err != nil {
		h.t.Fatal(err)
	}
	return plain
}

func (h *harness) user(name, pw, role string) {
	h.t.Helper()
	if _, err := h.store.CreateUser(context.Background(), name, pw, role); err != nil {
		h.t.Fatal(err)
	}
}

// login signs in through the real handler (same-origin) and returns the cookie.
func (h *harness) login(name, pw string) string {
	h.t.Helper()
	rec := h.do("POST", "/api/v1/auth/login", map[string]string{"username": name, "password": pw}, header("Sec-Fetch-Site", "same-origin"))
	if rec.Code != 200 {
		h.t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				h.t.Fatalf("cookie flags: %+v", c)
			}
			return c.Value
		}
	}
	h.t.Fatal("no session cookie")
	return ""
}

func TestUnauthenticatedIsDenied(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"/api/v1/lists", "/api/v1/status", "/api/v1/notifications", "/api/v1/sidecard", "/api/v1/events", "/mcp", "/channel.zip", "/api/v1/tv/tiles"} {
		if rec := h.do("GET", p, nil); rec.Code != 401 {
			t.Errorf("%s without auth: got %d want 401", p, rec.Code)
		}
	}
	if rec := h.do("POST", "/api/v1/notifications", map[string]string{"title": "x"}); rec.Code != 401 {
		t.Errorf("POST without auth: %d", rec.Code)
	}
	if rec := h.do("GET", "/api/v1/lists", nil, bearer("nope")); rec.Code != 401 {
		t.Errorf("bad token: %d", rec.Code)
	}
	// LAN clients get nothing either unless the operator opts in.
	if rec := h.do("GET", "/api/v1/lists", nil, from("192.168.0.50")); rec.Code != 401 {
		t.Errorf("LAN without token: %d", rec.Code)
	}
	// Public probes.
	if rec := h.do("GET", "/healthz", nil); rec.Code != 200 {
		t.Errorf("healthz: %d", rec.Code)
	}
	if rec := h.do("GET", "/login.html", nil); rec.Code != 200 {
		t.Errorf("login page: %d", rec.Code)
	}
}

func TestQueryTokenOnlyForGET(t *testing.T) {
	h := newHarness(t)
	tok := h.agentToken()
	if rec := h.do("GET", "/api/v1/lists?token="+tok, nil); rec.Code != 200 {
		t.Errorf("GET with query token: %d", rec.Code)
	}
	if rec := h.do("POST", "/api/v1/notifications?token="+tok, map[string]string{"title": "x"}); rec.Code != 401 {
		t.Errorf("POST with query token should be refused: %d", rec.Code)
	}
}

func TestRoleEnforcement(t *testing.T) {
	h := newHarness(t)
	agent := h.agentToken()
	allowed := []struct{ m, p string }{{"GET", "/api/v1/lists"}, {"GET", "/api/v1/notifications"}, {"GET", "/api/v1/sidecard"}, {"GET", "/api/v1/scripts"}, {"GET", "/api/v1/schedules"}}
	for _, a := range allowed {
		if rec := h.do(a.m, a.p, nil, bearer(agent)); rec.Code != 200 {
			t.Errorf("agent %s %s: %d %s", a.m, a.p, rec.Code, rec.Body)
		}
	}
	denied := []struct{ m, p string }{
		{"PATCH", "/api/v1/config"}, {"GET", "/api/v1/config"}, {"GET", "/api/v1/auth/users"}, {"POST", "/api/v1/auth/tokens"},
		{"POST", "/api/v1/tv/install"}, {"POST", "/api/v1/tv/uninstall"}, {"PATCH", "/api/v1/tv/watchdog"},
		{"GET", "/api/v1/update"}, {"POST", "/api/v1/update/apply"}, {"GET", "/api/v1/service"}, {"GET", "/channel.zip"},
		{"POST", "/api/v1/schedules"}, {"POST", "/api/v1/youtube/auth/start"},
	}
	for _, d := range denied {
		if rec := h.do(d.m, d.p, map[string]any{}, bearer(agent)); rec.Code != 403 {
			t.Errorf("agent %s %s: got %d want 403", d.m, d.p, rec.Code)
		}
	}
	// The master token is admin.
	if rec := h.do("GET", "/api/v1/config", nil, bearer(h.cfg.APIToken)); rec.Code != 200 {
		t.Errorf("master config: %d", rec.Code)
	}
}

func TestConfigNeverLeaksSecrets(t *testing.T) {
	h := newHarness(t)
	h.srv.cfg.TV.DevPassword = "hunter2-dev"
	h.srv.cfg.YouTube.APIKey = "AIza-secret"
	h.srv.cfg.Update.Token = "ghp_secret"
	rec := h.do("GET", "/api/v1/config", nil, bearer(h.cfg.APIToken))
	body := rec.Body.String()
	for _, secret := range []string{"hunter2-dev", "AIza-secret", "ghp_secret", h.cfg.APIToken} {
		if strings.Contains(body, secret) {
			t.Errorf("config response contains secret %q", secret)
		}
	}
	rec = h.do("GET", "/api/v1/status", nil, bearer(h.cfg.APIToken))
	if strings.Contains(rec.Body.String(), h.cfg.APIToken) {
		t.Error("status leaks the api token")
	}
}

func TestCSRFRejectedForSessions(t *testing.T) {
	h := newHarness(t)
	h.user("drew", "correct horse battery", "admin")
	sid := h.login("drew", "correct horse battery")
	body := map[string]string{"title": "csrf"}
	// Cross-site: browser sends Sec-Fetch-Site: cross-site.
	if rec := h.do("POST", "/api/v1/notifications", body, cookie(sid), header("Sec-Fetch-Site", "cross-site"), header("Origin", "https://evil.example")); rec.Code != 403 {
		t.Errorf("cross-site POST: got %d want 403", rec.Code)
	}
	// No fetch metadata, foreign Origin.
	if rec := h.do("POST", "/api/v1/notifications", body, cookie(sid), header("Origin", "https://evil.example")); rec.Code != 403 {
		t.Errorf("foreign origin POST: got %d want 403", rec.Code)
	}
	// Nothing at all (curl-style with a stolen cookie): rejected too.
	if rec := h.do("POST", "/api/v1/notifications", body, cookie(sid)); rec.Code != 403 {
		t.Errorf("headerless POST: got %d want 403", rec.Code)
	}
	// Same-origin works.
	if rec := h.do("POST", "/api/v1/notifications", body, cookie(sid), header("Sec-Fetch-Site", "same-origin")); rec.Code != 201 {
		t.Errorf("same-origin POST: got %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("POST", "/api/v1/notifications", body, cookie(sid), header("Origin", "http://example.com")); rec.Code != 201 {
		t.Errorf("matching Origin POST: got %d %s", rec.Code, rec.Body)
	}
	// GETs with a cookie need no CSRF proof.
	if rec := h.do("GET", "/api/v1/lists", nil, cookie(sid)); rec.Code != 200 {
		t.Errorf("GET with cookie: %d", rec.Code)
	}
	// Bearer tokens are exempt (a browser cannot forge the header cross-site).
	if rec := h.do("POST", "/api/v1/notifications", body, bearer(h.agentToken()), header("Origin", "https://evil.example")); rec.Code != 201 {
		t.Errorf("bearer POST with foreign origin: %d", rec.Code)
	}
}

func TestLoginLockout(t *testing.T) {
	h := newHarness(t)
	h.user("drew", "correct horse battery", "admin")
	so := header("Sec-Fetch-Site", "same-origin")
	bad := map[string]string{"username": "drew", "password": "wrong-password"}
	for i := 0; i < 3; i++ {
		if rec := h.do("POST", "/api/v1/auth/login", bad, so); rec.Code != 401 {
			t.Fatalf("attempt %d: %d", i, rec.Code)
		}
	}
	rec := h.do("POST", "/api/v1/auth/login", map[string]string{"username": "drew", "password": "correct horse battery"}, so)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("locked out login: got %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	// Another address is unaffected.
	if rec := h.do("POST", "/api/v1/auth/login", map[string]string{"username": "drew", "password": "correct horse battery"}, so, from("198.51.100.7")); rec.Code != 200 {
		t.Fatalf("other ip: %d %s", rec.Code, rec.Body)
	}
	// Proxy headers are ignored from a public peer, so they cannot dodge the lockout.
	if rec := h.do("POST", "/api/v1/auth/login", bad, so, header("CF-Connecting-IP", "10.9.9.9")); rec.Code != 429 {
		t.Fatalf("spoofed CF-Connecting-IP from public peer: %d", rec.Code)
	}
}

func TestTokenGuessingLockout(t *testing.T) {
	h := newHarness(t)
	var code int
	for i := 0; i < 20; i++ {
		code = h.do("GET", "/api/v1/lists", nil, bearer("guess-"+itoa(i))).Code
		if code == 429 {
			break
		}
	}
	if code != 429 {
		t.Fatalf("token guessing never locked out (last %d)", code)
	}
}

func TestForcedPasswordChange(t *testing.T) {
	h := newHarness(t)
	u, err := h.store.CreateBootstrapAdmin(context.Background(), "admin", "temporary-pass-1")
	if err != nil || !u.MustChangePassword {
		t.Fatal(err)
	}
	sid := h.login("admin", "temporary-pass-1")
	so := header("Sec-Fetch-Site", "same-origin")
	if rec := h.do("GET", "/api/v1/lists", nil, cookie(sid)); rec.Code != 403 {
		t.Errorf("blocked until password change: got %d", rec.Code)
	}
	var me Principal
	rec := h.do("GET", "/api/v1/auth/me", nil, cookie(sid))
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if rec.Code != 200 || !me.MustChangePassword {
		t.Fatalf("me: %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("POST", "/api/v1/auth/password", map[string]string{"current": "temporary-pass-1", "new": "short"}, cookie(sid), so); rec.Code != 400 {
		t.Errorf("short password accepted: %d", rec.Code)
	}
	rec = h.do("POST", "/api/v1/auth/password", map[string]string{"current": "temporary-pass-1", "new": "a-much-better-password"}, cookie(sid), so)
	if rec.Code != 200 {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	// Old session is gone, new cookie works and is unrestricted.
	if rec := h.do("GET", "/api/v1/lists", nil, cookie(sid)); rec.Code != 401 {
		t.Errorf("old session still valid: %d", rec.Code)
	}
	var newSid string
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			newSid = c.Value
		}
	}
	if rec := h.do("GET", "/api/v1/lists", nil, cookie(newSid)); rec.Code != 200 {
		t.Errorf("new session: %d", rec.Code)
	}
}

func TestTOTPLogin(t *testing.T) {
	h := newHarness(t)
	h.user("drew", "correct horse battery", "admin")
	sid := h.login("drew", "correct horse battery")
	so := header("Sec-Fetch-Site", "same-origin")
	rec := h.do("POST", "/api/v1/auth/totp/setup", nil, cookie(sid), so)
	var setup struct{ Secret string }
	_ = json.Unmarshal(rec.Body.Bytes(), &setup)
	if rec.Code != 200 || setup.Secret == "" {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("POST", "/api/v1/auth/totp/confirm", map[string]string{"code": "000000"}, cookie(sid), so); rec.Code != 400 {
		t.Errorf("wrong confirm code accepted: %d", rec.Code)
	}
	code, _ := totpCode(setup.Secret, time.Now())
	if rec := h.do("POST", "/api/v1/auth/totp/confirm", map[string]string{"code": code}, cookie(sid), so); rec.Code != 200 {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	// Password alone is no longer enough.
	rec = h.do("POST", "/api/v1/auth/login", map[string]string{"username": "drew", "password": "correct horse battery"}, so)
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "totp_required") {
		t.Fatalf("login without code: %d %s", rec.Code, rec.Body)
	}
	code, _ = totpCode(setup.Secret, time.Now())
	if rec := h.do("POST", "/api/v1/auth/login", map[string]string{"username": "drew", "password": "correct horse battery", "code": code}, so); rec.Code != 200 {
		t.Fatalf("login with code: %d %s", rec.Code, rec.Body)
	}
}

func TestSecurityHeadersAndBodyLimit(t *testing.T) {
	h := newHarness(t)
	rec := h.do("GET", "/", nil)
	for k, want := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY"} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q", k, got)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline'; img") && false {
		t.Errorf("csp: %q", csp)
	}
	if rec := h.do("GET", "/web/", nil); rec.Code != 404 {
		t.Errorf("directory listing: %d", rec.Code)
	}
	big := strings.Repeat("x", 2<<20)
	req := httptest.NewRequest("POST", "/api/v1/notes", strings.NewReader(`{"title":"`+big+`"}`))
	req.Header.Set("Authorization", "Bearer "+h.cfg.APIToken)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.h.ServeHTTP(rr, req)
	if rr.Code != 400 && rr.Code != 413 {
		t.Errorf("2 MB body accepted: %d", rr.Code)
	}
}

func TestECPInputValidation(t *testing.T) {
	if ecp.ValidAppID("12") == false || ecp.ValidAppID("tvinput.hdmi1") == false || ecp.ValidAppID("dev") == false {
		t.Error("valid ids rejected")
	}
	for _, bad := range []string{"", "../x", "12?x=1", "a b", strings.Repeat("9", 65)} {
		if ecp.ValidAppID(bad) {
			t.Errorf("accepted bad app id %q", bad)
		}
	}
	h := newHarness(t)
	if rec := h.do("POST", "/api/v1/tv/launch/..%2Fquery", nil, bearer(h.cfg.APIToken)); rec.Code == 200 {
		t.Error("path-traversal app id launched")
	}
}
