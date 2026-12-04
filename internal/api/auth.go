package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"nova/internal/store"
)

// Principal is who is calling: the master token, a minted token, a logged-in
// user, or (opt-in) an unauthenticated LAN client.
type Principal struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	Via    string `json:"via"` // master | token | session | lan
	UserID int64  `json:"-"`
	// MustChangePassword blocks everything but the password endpoints.
	MustChangePassword bool `json:"must_change_password,omitempty"`
	TOTPEnabled        bool `json:"totp_enabled,omitempty"`
}

type ctxKey struct{}

func principalFrom(ctx context.Context) Principal {
	if p, ok := ctx.Value(ctxKey{}).(Principal); ok {
		return p
	}
	return Principal{Name: "anonymous", Role: ""}
}

const sessionCookie = "nova_session"

// resolve finds the principal for a request, or returns ok=false.
// Bearer tokens win over cookies; a token in the query string is accepted
// for GET only (images and EventSource cannot set headers).
func (s *Server) resolve(r *http.Request) (Principal, bool) {
	tok := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
		tok = strings.TrimSpace(h[7:])
	} else if t := r.Header.Get("X-Api-Token"); t != "" {
		tok = t
	} else if t := r.URL.Query().Get("token"); t != "" && r.Method == http.MethodGet {
		tok = t
	}
	if tok != "" {
		if s.cfg.APIToken != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.APIToken)) == 1 {
			return Principal{Name: "master", Role: store.RoleAdmin, Via: "master"}, true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if t, err := s.store.LookupToken(ctx, tok); err == nil {
			return Principal{Name: t.Name, Role: t.Role, Via: "token"}, true
		}
		return Principal{}, false
	}
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if u, err := s.store.SessionUser(ctx, c.Value); err == nil {
			return Principal{Name: u.Username, Role: u.Role, Via: "session", UserID: u.ID, MustChangePassword: u.MustChangePassword, TOTPEnabled: u.TOTPEnabled}, true
		}
		return Principal{}, false
	}
	if s.cfg.Security.AllowLANUnauthenticated && isPrivateLAN(s.clientIP(r)) && isPrivateLAN(remoteHost(r)) {
		return Principal{Name: "lan", Role: store.RoleAgent, Via: "lan"}, true
	}
	return Principal{}, false
}

func remoteHost(r *http.Request) string {
	h := r.RemoteAddr
	if i := strings.LastIndexByte(h, ':'); i > 0 {
		h = strings.Trim(h[:i], "[]")
	}
	return h
}

// adminOnly lists what the agent role may not touch.
func adminOnly(method, path string) bool {
	switch {
	case strings.HasPrefix(path, "/api/v1/config"),
		strings.HasPrefix(path, "/api/v1/update"),
		strings.HasPrefix(path, "/api/v1/auth/users"),
		strings.HasPrefix(path, "/api/v1/auth/tokens"),
		strings.HasPrefix(path, "/api/v1/mirror/config"),
		strings.HasPrefix(path, "/api/v1/mirrors"),
		strings.HasPrefix(path, "/api/v1/mirror/") && strings.HasSuffix(path, "/restart"),
		path == "/api/v1/tv/install",
		path == "/channel.zip",
		path == "/api/v1/tv/uninstall",
		strings.HasPrefix(path, "/api/v1/youtube/auth"),
		strings.HasPrefix(path, "/api/v1/service"),
		strings.HasPrefix(path, "/api/v1/channel/log") && method == http.MethodGet:
		return true
	case path == "/api/v1/tv/watchdog" && method != http.MethodGet:
		return true
	case strings.HasPrefix(path, "/api/v1/schedules") && method != http.MethodGet:
		// Only admins may schedule scripts to run later.
		return true
	}
	return false
}

// passwordChangeAllowed is what a user who must change their password may do.
func passwordChangeAllowed(path string) bool {
	return path == "/api/v1/auth/me" || path == "/api/v1/auth/password" || path == "/api/v1/auth/logout"
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		ip := s.clientIP(r)
		if locked, rem := s.authLimiter.locked(ip); locked {
			w.Header().Set("Retry-After", itoa(int(rem.Seconds())+1))
			fail(w, 429, "too many failed authentications; try again later")
			return
		}
		p, ok := s.resolve(r)
		if !ok {
			if s.authLimiter.fail(ip) {
				s.log.Warn("auth: ip locked out after repeated failures", "ip", ip)
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="nova"`)
			fail(w, 401, "missing or invalid bearer token or session")
			return
		}
		// Browser sessions must prove same-origin for anything that changes state.
		if p.Via == "session" && r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			s.log.Warn("csrf: cross-origin request rejected", "path", r.URL.Path, "origin", r.Header.Get("Origin"), "ip", ip)
			fail(w, 403, "cross-origin request rejected")
			return
		}
		if p.MustChangePassword && !passwordChangeAllowed(r.URL.Path) {
			fail(w, 403, "password change required before anything else")
			return
		}
		if p.Role != store.RoleAdmin && adminOnly(r.Method, r.URL.Path) {
			fail(w, 403, "the "+p.Role+" role may not do that")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

func itoa(n int) string {
	if n <= 0 {
		return "1"
	}
	b := [20]byte{}
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ---- login / session ----

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, sid string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: sid, Path: "/", HttpOnly: true, Secure: s.isHTTPS(r),
		SameSite: http.SameSiteLaxMode, MaxAge: maxAge,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if locked, rem := s.loginLimiter.locked(ip); locked {
		w.Header().Set("Retry-After", itoa(int(rem.Seconds())+1))
		fail(w, 429, "too many failed logins; try again later")
		return
	}
	if !sameOrigin(r) {
		fail(w, 403, "cross-origin login rejected")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	u, err := s.store.Authenticate(ctx, in.Username, in.Password)
	if err != nil {
		if s.loginLimiter.fail(ip) {
			s.log.Warn("login: ip locked out", "ip", ip)
		}
		s.log.Warn("login failed", "user", in.Username, "ip", ip)
		time.Sleep(300 * time.Millisecond)
		fail(w, 401, "invalid username or password")
		return
	}
	if u.TOTPEnabled {
		secret, _ := s.store.TOTPSecret(ctx, u.ID)
		if in.Code == "" {
			writeJSON(w, 401, map[string]any{"error": "two-factor code required", "status": 401, "totp_required": true})
			return
		}
		if !verifyTOTP(secret, in.Code) {
			if s.loginLimiter.fail(ip) {
				s.log.Warn("login: ip locked out", "ip", ip)
			}
			s.log.Warn("login: bad 2FA code", "user", u.Username, "ip", ip)
			time.Sleep(300 * time.Millisecond)
			writeJSON(w, 401, map[string]any{"error": "wrong two-factor code", "status": 401, "totp_required": true})
			return
		}
	}
	sid, err := s.store.OpenSession(ctx, u.ID)
	if err != nil {
		failErr(w, err)
		return
	}
	s.loginLimiter.reset(ip)
	s.setSessionCookie(w, r, sid, int(store.SessionMax.Seconds()))
	s.log.Info("login", "user", u.Username, "ip", ip)
	writeJSON(w, 200, map[string]any{"user": u})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		ctx, cancel := s.ctx(r)
		defer cancel()
		_ = s.store.Logout(ctx, c.Value)
	}
	s.setSessionCookie(w, r, "", -1)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, principalFrom(r.Context()))
}

// handleChangePassword lets a signed-in user change their own password.
// Other sessions of the user are ended; this one is re-issued.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p.Via != "session" {
		fail(w, 400, "sign in with a username and password to change it")
		return
	}
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if !s.store.CheckPassword(ctx, p.UserID, in.Current) {
		time.Sleep(300 * time.Millisecond)
		fail(w, 401, "current password is wrong")
		return
	}
	if in.New == in.Current {
		fail(w, 400, "choose a different password")
		return
	}
	if err := s.store.SetPassword(ctx, p.UserID, in.New, false); err != nil {
		fail(w, 400, err.Error())
		return
	}
	sid, err := s.store.OpenSession(ctx, p.UserID)
	if err != nil {
		failErr(w, err)
		return
	}
	s.setSessionCookie(w, r, sid, int(store.SessionMax.Seconds()))
	s.log.Info("password changed", "user", p.Name)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- TOTP (optional 2FA for web users) ----

// handleTOTPSetup returns a fresh secret for the signed-in user; it is not
// active until confirmed with a valid code.
func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p.Via != "session" {
		fail(w, 400, "2FA applies to username/password sign-in")
		return
	}
	secret := newTOTPSecret()
	s.pendingTOTP.Store(p.UserID, secret)
	writeJSON(w, 200, map[string]any{"secret": secret, "otpauth_url": otpauthURL("Nova", p.Name, secret)})
}

func (s *Server) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	var in struct {
		Code string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	v, ok := s.pendingTOTP.Load(p.UserID)
	if !ok {
		fail(w, 400, "start 2FA setup first")
		return
	}
	secret := v.(string)
	if !verifyTOTP(secret, in.Code) {
		fail(w, 400, "code does not match; check the clock on your phone")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.SetTOTP(ctx, p.UserID, secret); err != nil {
		failErr(w, err)
		return
	}
	s.pendingTOTP.Delete(p.UserID)
	s.log.Info("2fa enabled", "user", p.Name)
	writeJSON(w, 200, map[string]any{"ok": true, "totp_enabled": true})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	secret, _ := s.store.TOTPSecret(ctx, p.UserID)
	if !s.store.CheckPassword(ctx, p.UserID, in.Password) || (secret != "" && !verifyTOTP(secret, in.Code)) {
		time.Sleep(300 * time.Millisecond)
		fail(w, 401, "password or code is wrong")
		return
	}
	if err := s.store.SetTOTP(ctx, p.UserID, ""); err != nil {
		failErr(w, err)
		return
	}
	s.log.Info("2fa disabled", "user", p.Name)
	writeJSON(w, 200, map[string]any{"ok": true, "totp_enabled": false})
}

// ---- tokens ----

func (s *Server) handleTokens(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ts, err := s.store.Tokens(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tokens": ts, "master_token_set": s.cfg.APIToken != ""})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
		Role string `json:"role"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Role == "" {
		in.Role = store.RoleAgent
	}
	if strings.TrimSpace(in.Name) == "" {
		fail(w, 400, "name is required")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	t, plain, err := s.store.CreateToken(ctx, in.Name, in.Role)
	if err != nil {
		failErr(w, err)
		return
	}
	s.log.Info("token created", "name", t.Name, "role", t.Role, "by", principalFrom(r.Context()).Name)
	writeJSON(w, 201, map[string]any{"token": t, "value": plain, "note": "store this value now; it is not shown again"})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteToken(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	s.log.Info("token revoked", "id", id, "by", principalFrom(r.Context()).Name)
	w.WriteHeader(204)
}

// ---- users ----

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	us, err := s.store.Users(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"users": us})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Role == "" {
		in.Role = store.RoleAgent
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	u, err := s.store.CreateUser(ctx, in.Username, in.Password, in.Role)
	if err != nil {
		failErr(w, err)
		return
	}
	s.log.Info("user created", "user", u.Username, "role", u.Role, "by", principalFrom(r.Context()).Name)
	writeJSON(w, 201, u)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var in struct {
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if _, err := s.store.GetUser(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	if in.Password != "" {
		// An admin-set password is temporary: the user must pick their own.
		if err := s.store.SetPassword(ctx, id, in.Password, true); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	if in.Role != "" {
		if err := s.store.SetRole(ctx, id, in.Role); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteUser(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	s.log.Info("user deleted", "id", id, "by", principalFrom(r.Context()).Name)
	w.WriteHeader(204)
}
