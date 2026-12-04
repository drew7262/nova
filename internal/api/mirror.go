package api

// Plane mode: server-side page mirrors (internal/mirror) streamed to the TV
// as JPEG frames, plus the dashboard/plane mode switch.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nova/internal/config"
	"nova/internal/mirror"
)

// MirrorSource is what the handlers need from the mirror service; tests use
// a fake.
type MirrorSource interface {
	Frame(name string) (mirror.Frame, bool)
	Has(name string) bool
	Status() []mirror.Status
	Reconfigure(browserPath, ffmpegPath string, specs []config.Mirror)
	Browser() string
	FFmpeg() string
	StreamDir(name string) (string, bool)
}

const (
	ModeDashboard = "dashboard"
	ModePlane     = "plane"
	modeKey       = "tv_mode"
)

// initMirror starts the mirror service from the config unless Options gave one.
func (s *Server) initMirror(given MirrorSource) {
	if given != nil {
		s.mirror = given
		return
	}
	svc := mirror.New(s.log, s.cfg.BrowserPath, s.cfg.FFmpegPath, s.cfg.Mirrors)
	svc.Start(context.Background())
	s.mirror = svc
}

// Close shuts the mirror browsers down (called when the process exits).
func (s *Server) Close() {
	if c, ok := s.mirror.(interface{ Stop() }); ok {
		c.Stop()
	}
}

// GET /api/v1/mirror/{name}/frame.jpg
func (s *Server) handleMirrorFrame(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(r.PathValue("name"))
	if !s.mirror.Has(name) {
		fail(w, 404, "no such mirror")
		return
	}
	fr, ok := s.mirror.Frame(name)
	if !ok {
		w.Header().Set("Retry-After", "2")
		fail(w, 503, "mirror has no frame yet")
		return
	}
	w.Header().Set("ETag", fr.ETag)
	w.Header().Set("Last-Modified", fr.At.UTC().Format(http.TimeFormat))
	w.Header().Set("Cache-Control", "no-cache, private")
	w.Header().Set("X-Frame-Seq", strconv.FormatInt(fr.Seq, 10))
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatch(inm, fr.ETag) {
		w.WriteHeader(304)
		return
	}
	if ims := r.Header.Get("If-Modified-Since"); ims != "" && r.Header.Get("If-None-Match") == "" {
		if t, err := http.ParseTime(ims); err == nil && !fr.At.Truncate(time.Second).After(t) {
			w.WriteHeader(304)
			return
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(fr.Data)))
	if r.Method == http.MethodHead {
		w.WriteHeader(200)
		return
	}
	w.WriteHeader(200)
	_, _ = w.Write(fr.Data)
}

// etagMatch handles "*", lists and weak validators.
func etagMatch(header, etag string) bool {
	if strings.TrimSpace(header) == "*" {
		return true
	}
	for _, p := range strings.Split(header, ",") {
		p = strings.TrimSpace(p)
		p = strings.TrimPrefix(p, "W/")
		if p == etag {
			return true
		}
	}
	return false
}

// GET /api/v1/mirror/status
func (s *Server) handleMirrorStatus(w http.ResponseWriter, r *http.Request) {
	st := s.mirror.Status()
	if st == nil {
		st = []mirror.Status{}
	}
	writeJSON(w, 200, map[string]any{"mirrors": st, "browser": s.mirror.Browser(), "ffmpeg": s.mirror.FFmpeg(), "server_time": time.Now().Format(time.RFC3339)})
}

var hlsFile = regexp.MustCompile(`^[A-Za-z0-9_-]+\.(m3u8|ts)$`)

// GET /api/v1/mirror/{name}/hls/{file}: the live H.264 stream (playlist and
// 1-second MPEG-TS segments) for the Roku Video node.
func (s *Server) handleMirrorHLS(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(r.PathValue("name"))
	file := r.PathValue("file")
	if !s.mirror.Has(name) {
		fail(w, 404, "no such mirror")
		return
	}
	if !hlsFile.MatchString(file) {
		fail(w, 404, "no such file")
		return
	}
	dir, ok := s.mirror.StreamDir(name)
	if !ok {
		w.Header().Set("Retry-After", "3")
		fail(w, 503, "stream not running (ffmpeg missing or still starting)")
		return
	}
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		fail(w, 404, "segment gone")
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "no-cache, no-store, private")
	if strings.HasSuffix(file, ".m3u8") {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	} else {
		w.Header().Set("Content-Type", "video/mp2t")
	}
	if fi, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	w.WriteHeader(200)
	_, _ = io.Copy(w, f)
}

// ---- mode ----

func (s *Server) currentMode(ctx context.Context) string {
	v, err := s.store.GetKV(ctx, modeKey)
	if err != nil || v != ModePlane {
		return ModeDashboard
	}
	return ModePlane
}

// planeMirror is the mirror plane mode shows: the first enabled one.
func (s *Server) planeMirror() *config.Mirror {
	for i := range s.cfg.Mirrors {
		if s.cfg.Mirrors[i].Enabled {
			m := mirror.Normalize(s.cfg.Mirrors[i])
			return &m
		}
	}
	return nil
}

// modePayload is what GET/POST /tv/mode return and what the "mode" event
// carries: everything the channel needs to render plane mode.
func (s *Server) modePayload(ctx context.Context) map[string]any {
	out := map[string]any{
		"mode":         s.currentMode(ctx),
		"idle_minutes": s.cfg.PlaneModeIdleMinutes,
		"sidecar":      s.cfg.Sidecar,
		"server_time":  time.Now().Format(time.RFC3339),
	}
	if m := s.planeMirror(); m != nil {
		info := map[string]any{"name": m.Name, "interval_sec": m.IntervalSec, "frame": "/api/v1/mirror/" + m.Name + "/frame.jpg"}
		for _, st := range s.mirror.Status() {
			if st.Name == m.Name {
				info["ready"] = st.Ready
				info["running"] = st.Running
				if st.LastError != "" {
					info["error"] = st.LastError
				}
				if st.Streaming {
					info["stream"] = "/api/v1/mirror/" + m.Name + "/hls/stream.m3u8"
					info["stream_fps"] = st.StreamFPS
				} else if st.StreamError != "" {
					info["stream_error"] = st.StreamError
				}
			}
		}
		out["mirror"] = info
	} else {
		out["mirror"] = nil
	}
	return out
}

// GET /api/v1/tv/mode
func (s *Server) handleGetMode(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	writeJSON(w, 200, s.modePayload(ctx))
}

// POST /api/v1/tv/mode  {"mode":"dashboard"|"plane"|"toggle"}
func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	switch mode {
	case ModeDashboard, ModePlane:
	case "toggle":
		if s.currentMode(ctx) == ModePlane {
			mode = ModeDashboard
		} else {
			mode = ModePlane
		}
	default:
		fail(w, 400, `mode must be "dashboard" or "plane"`)
		return
	}
	if mode == ModePlane && s.planeMirror() == nil {
		fail(w, 412, "no enabled mirror: add one under mirrors in nova.json or the Plane section of Setup")
		return
	}
	if err := s.setMode(ctx, mode, principalFrom(ctx).Name); err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, s.modePayload(ctx))
}

// setMode persists the mode and tells the TV (and web UI) through the event bus.
func (s *Server) setMode(ctx context.Context, mode, by string) error {
	if err := s.store.SetKV(ctx, modeKey, mode); err != nil {
		return err
	}
	p := s.modePayload(ctx)
	p["by"] = by
	s.bus.Publish("mode", p)
	s.log.Info("tv mode", "mode", mode, "by", by)
	return nil
}

// ---- plane config (admin only: lives under /api/v1/config) ----

func (s *Server) planeConfig() map[string]any {
	ms := s.cfg.Mirrors
	if ms == nil {
		ms = []config.Mirror{}
	}
	return map[string]any{
		"mirrors":                 ms,
		"browser_path":            s.cfg.BrowserPath,
		"browser":                 s.mirror.Browser(),
		"ffmpeg_path":             s.cfg.FFmpegPath,
		"ffmpeg":                  s.mirror.FFmpeg(),
		"plane_mode_idle_minutes": s.cfg.PlaneModeIdleMinutes,
		"sidecar":                 s.cfg.Sidecar,
	}
}

// GET /api/v1/config/plane
func (s *Server) handleGetPlaneConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.planeConfig())
}

// PATCH /api/v1/config/plane
func (s *Server) handlePatchPlaneConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mirrors     *[]config.Mirror `json:"mirrors"`
		BrowserPath *string          `json:"browser_path"`
		FFmpegPath  *string          `json:"ffmpeg_path"`
		IdleMinutes *int             `json:"plane_mode_idle_minutes"`
		Sidecar     *json.RawMessage `json:"sidecar"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Mirrors != nil {
		seen := map[string]bool{}
		clean := make([]config.Mirror, 0, len(*in.Mirrors))
		for _, m := range *in.Mirrors {
			m = mirror.Normalize(m)
			if m.Name == "" || seen[m.Name] {
				fail(w, 400, "every mirror needs a unique name")
				return
			}
			if !strings.HasPrefix(m.URL, "http://") && !strings.HasPrefix(m.URL, "https://") {
				fail(w, 400, "mirror "+m.Name+": url must start with http:// or https://")
				return
			}
			seen[m.Name] = true
			clean = append(clean, m)
		}
		s.cfg.Mirrors = clean
	}
	if in.BrowserPath != nil {
		s.cfg.BrowserPath = strings.TrimSpace(*in.BrowserPath)
	}
	if in.FFmpegPath != nil {
		s.cfg.FFmpegPath = strings.TrimSpace(*in.FFmpegPath)
	}
	if in.IdleMinutes != nil {
		if *in.IdleMinutes < 0 {
			fail(w, 400, "plane_mode_idle_minutes must be >= 0")
			return
		}
		s.cfg.PlaneModeIdleMinutes = *in.IdleMinutes
	}
	if in.Sidecar != nil {
		sc := s.cfg.Sidecar
		if err := json.Unmarshal(*in.Sidecar, &sc); err != nil {
			fail(w, 400, "bad sidecar: "+err.Error())
			return
		}
		if sc.W < 200 || sc.H < 120 || sc.X < 0 || sc.Y < 0 || sc.X+sc.W > mirror.Width || sc.Y+sc.H > mirror.Height {
			fail(w, 400, "sidecar must fit inside 1920x1080 and be at least 200x120")
			return
		}
		if sc.Alpha <= 0 || sc.Alpha > 1 {
			fail(w, 400, "sidecar alpha must be in (0, 1]")
			return
		}
		s.cfg.Sidecar = sc
	}
	if err := config.Save(s.cfgPath, s.cfg); err != nil {
		fail(w, 500, "save config: "+err.Error())
		return
	}
	s.mirror.Reconfigure(s.cfg.BrowserPath, s.cfg.FFmpegPath, s.cfg.Mirrors)
	ctx, cancel := s.ctx(r)
	defer cancel()
	// The channel re-reads geometry and the mirror name from the mode event.
	s.bus.Publish("mode", s.modePayload(ctx))
	writeJSON(w, 200, s.planeConfig())
}
