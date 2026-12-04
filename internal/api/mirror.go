package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nova/internal/config"
	"nova/internal/mirror"
)

// ---- plane mode: mirrored web pages + TV mode ----

var mirrorNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (s *Server) mirrorOptions() mirror.Options {
	return mirror.Options{
		BrowserPath: s.cfg.Plane.BrowserPath, ExtraArgs: s.cfg.Plane.ExtraArgs,
		IdleStop: time.Duration(s.cfg.Plane.IdleStopMin) * time.Minute, Log: s.log,
	}
}

// planeInfo is what the TV needs to draw plane mode (also in /tv/tiles).
func (s *Server) planeInfo() map[string]any {
	p := s.cfg.Plane
	names := s.mirrors.Names()
	def := p.Default
	if def == "" && len(names) > 0 {
		def = names[0]
	}
	mirrors := []map[string]any{}
	for _, n := range names {
		if mi := s.mirrors.Get(n); mi != nil {
			site := mi.Site()
			mirrors = append(mirrors, map[string]any{"name": site.Name, "label": site.Label, "interval_ms": site.IntervalMs})
		}
	}
	return map[string]any{
		"enabled": len(names) > 0, "default_mirror": def, "mirrors": mirrors,
		"auto_enter_min": p.AutoEnterMin, "screensaver": p.Screensaver, "sidecar": p.Sidecar,
		"mode": s.currentMode(),
	}
}

func (s *Server) currentMode() map[string]any {
	s.modeMu.Lock()
	defer s.modeMu.Unlock()
	m := map[string]any{"mode": s.tvMode, "since": s.tvModeAt.Format(time.RFC3339)}
	if s.tvMirror != "" {
		m["mirror"] = s.tvMirror
	}
	return m
}

// GET /api/v1/mirror/frame.jpg?name=planes&wait=10
// Returns the newest frame. With If-None-Match (or ?etag=) and wait>0 the
// request blocks until a different frame exists or wait seconds pass, then
// answers 304 if nothing changed. 503 while the browser is still starting.
func (s *Server) handleMirrorFrame(w http.ResponseWriter, r *http.Request) {
	mi := s.mirrors.Get(r.URL.Query().Get("name"))
	if mi == nil {
		fail(w, 404, "no such mirror; configure one under plane.mirrors")
		return
	}
	etag := strings.TrimSpace(r.Header.Get("If-None-Match"))
	if etag == "" {
		etag = r.URL.Query().Get("etag")
	}
	wait := 0
	if v := r.URL.Query().Get("wait"); v != "" {
		wait, _ = strconv.Atoi(v)
		if wait > 25 {
			wait = 25
		}
	}
	f, changed := mi.Frame(r.Context(), etag, time.Duration(wait)*time.Second)
	w.Header().Set("Cache-Control", "no-store")
	if f == nil {
		st := mi.Status()
		w.Header().Set("Retry-After", "2")
		msg := "mirror starting"
		if e, ok := st["last_error"].(string); ok && e != "" {
			msg = "mirror not ready: " + e
		}
		fail(w, 503, msg)
		return
	}
	w.Header().Set("ETag", f.ETag)
	w.Header().Set("Last-Modified", f.At.UTC().Format(http.TimeFormat))
	w.Header().Set("X-Nova-Seq", strconv.FormatInt(f.Seq, 10))
	w.Header().Set("X-Nova-Interval-Ms", strconv.Itoa(mi.Site().IntervalMs))
	if etag != "" && !changed && f.ETag == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(f.Data)))
	w.WriteHeader(200)
	_, _ = w.Write(f.Data)
}

// GET /api/v1/mirror/status
func (s *Server) handleMirrorStatus(w http.ResponseWriter, r *http.Request) {
	if name := r.URL.Query().Get("name"); name != "" {
		mi := s.mirrors.Get(name)
		if mi == nil {
			fail(w, 404, "no such mirror")
			return
		}
		writeJSON(w, 200, map[string]any{"mirror": mi.Status(), "plane": s.planeInfo()})
		return
	}
	writeJSON(w, 200, map[string]any{"mirrors": s.mirrors.Status(), "plane": s.planeInfo(), "browser": firstNonEmpty(s.cfg.Plane.BrowserPath, mirror.FindBrowser())})
}

// POST /api/v1/mirror/{name}/restart  (admin)
func (s *Server) handleMirrorRestart(w http.ResponseWriter, r *http.Request) {
	mi := s.mirrors.Get(r.PathValue("name"))
	if mi == nil {
		fail(w, 404, "no such mirror")
		return
	}
	mi.Restart()
	s.ok(w, "restart mirror "+mi.Site().Name)
}

// GET /api/v1/mirror/config  (admin)
func (s *Server) handleMirrorConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"plane": s.cfg.Plane, "browser_found": mirror.FindBrowser(), "status": s.mirrors.Status()})
}

// PUT /api/v1/mirror/config  (admin): replaces the plane settings.
func (s *Server) handlePutMirrorConfig(w http.ResponseWriter, r *http.Request) {
	var in config.Plane
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	seen := map[string]bool{}
	for i, m := range in.Mirrors {
		m.Name = strings.ToLower(strings.TrimSpace(m.Name))
		m.URL = strings.TrimSpace(m.URL)
		if !mirrorNameRe.MatchString(m.Name) {
			fail(w, 400, "mirror name must be 1-32 lowercase letters, digits or dashes")
			return
		}
		if seen[m.Name] {
			fail(w, 400, "duplicate mirror name "+m.Name)
			return
		}
		seen[m.Name] = true
		u, err := url.Parse(m.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			fail(w, 400, "mirror url must be an absolute http(s) URL")
			return
		}
		in.Mirrors[i] = m.Normalize()
	}
	if in.Default != "" && !seen[in.Default] {
		in.Default = ""
	}
	if in.Sidecar.W <= 0 {
		in.Sidecar = config.DefaultPlane().Sidecar
	}
	sc := &in.Sidecar
	sc.X, sc.Y = clamp(sc.X, 0, 1900), clamp(sc.Y, 0, 1060)
	sc.W, sc.H = clamp(sc.W, 200, 1920-sc.X), clamp(sc.H, 120, 1080-sc.Y)
	if sc.Alpha <= 0 || sc.Alpha > 1 {
		sc.Alpha = 0.6
	}
	if sc.Color == "" || !hexColorRe.MatchString(sc.Color) {
		sc.Color = "#0B1A33"
	}
	if sc.MaxItems <= 0 || sc.MaxItems > 8 {
		sc.MaxItems = 4
	}
	if in.IdleStopMin < 0 {
		in.IdleStopMin = 0
	}
	if in.AutoEnterMin < 0 {
		in.AutoEnterMin = 0
	}
	if in.Mirrors == nil {
		in.Mirrors = []config.MirrorSite{}
	}
	s.cfg.Plane = in
	if err := config.Save(s.cfgPath, s.cfg); err != nil {
		fail(w, 500, "save config: "+err.Error())
		return
	}
	s.mirrors.Reconfigure(in.Mirrors, s.mirrorOptions())
	s.bus.Publish("data", map[string]any{"kind": "tiles"})
	s.bus.Publish("plane", s.planeInfo())
	s.handleMirrorConfig(w, r)
}

var hexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// GET /api/v1/tv/mode
func (s *Server) handleGetTVMode(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.currentMode())
}

// POST /api/v1/tv/mode {"mode":"plane"|"dashboard","mirror":"planes"}
// From an agent this switches the TV: the channel is brought to the front if
// needed and told over the event bus. The channel itself reports its own
// switches with from_tv=true (Back pressed, auto-enter), which only records.
func (s *Server) handleSetTVMode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode   string `json:"mode"`
		Mirror string `json:"mirror"`
		FromTV bool   `json:"from_tv"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	mode, mirrorName, err := s.setTVMode(ctx, in.Mode, in.Mirror, in.FromTV)
	if err != nil {
		var me *modeError
		if errors.As(err, &me) {
			fail(w, me.status, me.msg)
		} else {
			failErr(w, err)
		}
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "mode": mode, "mirror": mirrorName})
}

type modeError struct {
	status int
	msg    string
}

func (e *modeError) Error() string { return e.msg }

// setTVMode records the mode and, unless the TV itself reported it, pushes
// the switch to the channel (launching it first when another app is up).
func (s *Server) setTVMode(ctx context.Context, mode, mirrorName string, fromTV bool) (string, string, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "planes" || mode == "mirror" {
		mode = "plane"
	}
	if mode != "plane" && mode != "dashboard" {
		return "", "", &modeError{400, "mode must be plane or dashboard"}
	}
	if mode == "plane" {
		mi := s.mirrors.Get(mirrorName)
		if mi == nil {
			if mirrorName == "" {
				return "", "", &modeError{412, "no mirror configured (Setup → Plane mode)"}
			}
			return "", "", &modeError{404, "no such mirror " + mirrorName}
		}
		mirrorName = mi.Site().Name
	} else {
		mirrorName = ""
	}
	s.modeMu.Lock()
	s.tvMode, s.tvMirror, s.tvModeAt = mode, mirrorName, time.Now()
	s.modeMu.Unlock()
	if fromTV {
		return mode, mirrorName, nil
	}
	s.bus.Publish("mode", map[string]any{"mode": mode, "mirror": mirrorName})
	if mode == "plane" {
		// Warm the browser so the first frame is quick.
		if mi := s.mirrors.Get(mirrorName); mi != nil {
			go mi.Frame(context.Background(), "", 0)
		}
		if a, err := s.ecp.ActiveApp(ctx); err == nil && a.App.ID != "dev" {
			s.wd.Suppress(6 * time.Second)
			q := url.Values{"nova": {"plane"}, "mirror": {mirrorName}}
			if err := s.ecp.Launch(ctx, "dev", q); err != nil {
				s.log.Warn("bring dashboard forward for plane mode", "err", err)
			}
		}
	}
	return mode, mirrorName, nil
}

// TVMode is the scripts host hook behind tv.mode().
func (s *Server) TVMode(ctx context.Context, mode, mirrorName string) error {
	_, _, err := s.setTVMode(ctx, mode, mirrorName, false)
	return err
}
