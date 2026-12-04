package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"nova/internal/store"
)

// Principal is who is calling: the master token, a minted token, or a
// logged-in user.
type Principal struct {
	Name string `json:"name"`
	Role string `json:"role"`
	Via  string `json:"via"` // master | token | session
}

type ctxKey struct{}

func principalFrom(ctx context.Context) Principal {
	if p, ok := ctx.Value(ctxKey{}).(Principal); ok {
		return p
	}
	return Principal{Name: "anonymous", Role: ""}
}

const sessionCookie = "nova_session"
const sessionTTL = 30 * 24 * time.Hour

// resolve finds the principal for a request, or returns ok=false.
func (s *Server) resolve(r *http.Request) (Principal, bool) {
	tok := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
		tok = strings.TrimSpace(h[7:])
	} else if t := r.Header.Get("X-Api-Token"); t != "" {
		tok = t
	} else if t := r.URL.Query().Get("token"); t != "" {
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
			return Principal{Name: u.Username, Role: u.Role, Via: "session"}, true
		}
	}
	if s.cfg.APIToken == "" {
		// Auth disabled by config: everyone is admin.
		return Principal{Name: "anonymous", Role: store.RoleAdmin, Via: "none"}, true
	}
	return Principal{}, false
}

// adminOnly lists what the agent role may not touch.
func adminOnly(method, path string) bool {
	switch {
	case strings.HasPrefix(path, "/api/v1/config"),
		strings.HasPrefix(path, "/api/v1/update"),
		strings.HasPrefix(path, "/api/v1/auth/users"),
		strings.HasPrefix(path, "/api/v1/auth/tokens"),
		path == "/api/v1/tv/install",
		path == "/api/v1/tv/uninstall",
		strings.HasPrefix(path, "/api/v1/youtube/auth"),
		strings.HasPrefix(path, "/api/v1/service"):
		return true
	case path == "/api/v1/tv/watchdog" && method != http.MethodGet:
		return true
	}
	return false
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		p, ok := s.resolve(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="nova"`)
			fail(w, 401, "missing or invalid bearer token or session")
			return
		}
		if p.Role != store.RoleAdmin && adminOnly(r.Method, r.URL.Path) {
			fail(w, 403, "the "+p.Role+" role may not do that")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// ---- login / session ----

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	u, sid, err := s.store.Login(ctx, in.Username, in.Password, sessionTTL)
	if err != nil {
		time.Sleep(400 * time.Millisecond)
		fail(w, 401, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sid, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
	s.log.Info("login", "user", u.Username, "from", r.RemoteAddr)
	writeJSON(w, 200, map[string]any{"user": u})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		ctx, cancel := s.ctx(r)
		defer cancel()
		_ = s.store.Logout(ctx, c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, MaxAge: -1})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, principalFrom(r.Context()))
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
	ctx, cancel := s.ctx(r)
	defer cancel()
	t, plain, err := s.store.CreateToken(ctx, in.Name, in.Role)
	if err != nil {
		failErr(w, err)
		return
	}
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
	if err := s.store.SetPassword(ctx, id, in.Password); err != nil {
		failErr(w, err)
		return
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
	w.WriteHeader(204)
}
