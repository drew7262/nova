package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nova/internal/config"
	"nova/internal/ecp"
	"nova/internal/mirror"
	"nova/internal/store"
	"nova/internal/watchdog"
)

type fakeMirror struct {
	frames map[string]mirror.Frame
	recfg  int
	hls    string
}

func (f *fakeMirror) Frame(name string) (mirror.Frame, bool) {
	fr, ok := f.frames[name]
	return fr, ok && fr.Data != nil
}
func (f *fakeMirror) Has(name string) bool { _, ok := f.frames[name]; return ok }
func (f *fakeMirror) Status() []mirror.Status {
	out := []mirror.Status{}
	for n, fr := range f.frames {
		out = append(out, mirror.Status{Name: n, Running: true, Ready: fr.Data != nil, ETag: fr.ETag})
	}
	return out
}
func (f *fakeMirror) Reconfigure(string, string, []config.Mirror) { f.recfg++ }
func (f *fakeMirror) Browser() string                             { return "fake" }
func (f *fakeMirror) FFmpeg() string                              { return "" }
func (f *fakeMirror) StreamDir(name string) (string, bool) {
	if f.hls != "" && name == "kauslive" {
		return f.hls, true
	}
	return "", false
}

func newTestServer(t *testing.T, fm *fakeMirror) (*Server, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.APIToken = "testtoken"
	cfg.DBPath = filepath.Join(dir, "t.db")
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ec := ecp.New("127.0.0.1", 1)
	s := New(Options{Config: cfg, CfgPath: filepath.Join(dir, "nova.json"), Log: log, Store: st, ECP: ec,
		Watchdog: watchdog.New(ec, log, false, 1000, 1500, true), Version: "test", Mirror: fm})
	return s, s.Handler(), "Bearer testtoken"
}

func do(h http.Handler, method, path, auth, body string, hdr map[string]string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMirrorFrameETag(t *testing.T) {
	at := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	fm := &fakeMirror{frames: map[string]mirror.Frame{
		"kauslive": {Data: []byte("JPEGDATA"), ETag: `"abc"`, At: at, Seq: 7},
		"empty":    {},
	}}
	_, h, auth := newTestServer(t, fm)

	if rec := do(h, "GET", "/api/v1/mirror/kauslive/frame.jpg", "", "", nil); rec.Code != 401 {
		t.Fatalf("no auth: %d", rec.Code)
	}
	rec := do(h, "GET", "/api/v1/mirror/kauslive/frame.jpg", auth, "", nil)
	if rec.Code != 200 || rec.Body.String() != "JPEGDATA" {
		t.Fatalf("frame: %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("ETag") != `"abc"` || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Header().Get("Last-Modified") != at.Format(http.TimeFormat) || rec.Header().Get("X-Frame-Seq") != "7" {
		t.Fatalf("headers: %v", rec.Header())
	}
	rec = do(h, "GET", "/api/v1/mirror/kauslive/frame.jpg", auth, "", map[string]string{"If-None-Match": `"abc"`})
	if rec.Code != 304 || rec.Body.Len() != 0 || rec.Header().Get("ETag") != `"abc"` {
		t.Fatalf("304 expected: %d %d", rec.Code, rec.Body.Len())
	}
	rec = do(h, "GET", "/api/v1/mirror/kauslive/frame.jpg", auth, "", map[string]string{"If-None-Match": `W/"zzz", "abc"`})
	if rec.Code != 304 {
		t.Fatalf("304 for list expected: %d", rec.Code)
	}
	rec = do(h, "GET", "/api/v1/mirror/kauslive/frame.jpg", auth, "", map[string]string{"If-None-Match": `"old"`})
	if rec.Code != 200 {
		t.Fatalf("stale etag must get 200: %d", rec.Code)
	}
	rec = do(h, "GET", "/api/v1/mirror/kauslive/frame.jpg", auth, "", map[string]string{"If-Modified-Since": at.Format(http.TimeFormat)})
	if rec.Code != 304 {
		t.Fatalf("If-Modified-Since: %d", rec.Code)
	}
	rec = do(h, "HEAD", "/api/v1/mirror/KausLive/frame.jpg", auth, "", nil)
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != "8" {
		t.Fatalf("HEAD: %d %d %q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"))
	}
	if rec := do(h, "GET", "/api/v1/mirror/nope/frame.jpg", auth, "", nil); rec.Code != 404 {
		t.Fatalf("unknown mirror: %d", rec.Code)
	}
	rec = do(h, "GET", "/api/v1/mirror/empty/frame.jpg", auth, "", nil)
	if rec.Code != 503 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("no frame yet: %d", rec.Code)
	}
	rec = do(h, "GET", "/api/v1/mirror/status", auth, "", nil)
	var st struct {
		Mirrors []mirror.Status `json:"mirrors"`
		Browser string          `json:"browser"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || len(st.Mirrors) != 2 || st.Browser != "fake" {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
}

func TestModeEndpoint(t *testing.T) {
	fm := &fakeMirror{frames: map[string]mirror.Frame{"kauslive": {Data: []byte("x"), ETag: `"1"`}}}
	s, h, auth := newTestServer(t, fm)

	rec := do(h, "GET", "/api/v1/tv/mode", auth, "", nil)
	var m map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &m) != nil || m["mode"] != "dashboard" {
		t.Fatalf("default mode: %d %s", rec.Code, rec.Body.String())
	}
	mi, _ := m["mirror"].(map[string]any)
	if mi["name"] != "kauslive" || mi["frame"] != "/api/v1/mirror/kauslive/frame.jpg" || mi["ready"] != true {
		t.Fatalf("mirror info: %v", m["mirror"])
	}
	sc, _ := m["sidecar"].(map[string]any)
	if sc["w"] != float64(420) || sc["alpha"] != 0.6 {
		t.Fatalf("sidecar geometry: %v", m["sidecar"])
	}

	seq := s.bus.Seq()
	rec = do(h, "POST", "/api/v1/tv/mode", auth, `{"mode":"plane"}`, nil)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &m) != nil || m["mode"] != "plane" {
		t.Fatalf("set plane: %d %s", rec.Code, rec.Body.String())
	}
	evs, _ := s.bus.since(seq)
	if len(evs) != 1 || evs[0].Type != "mode" {
		t.Fatalf("mode event: %+v", evs)
	}
	if d, _ := evs[0].Data.(map[string]any); d["mode"] != "plane" || d["by"] != "master" {
		t.Fatalf("event data: %+v", evs[0].Data)
	}
	// Persisted: a new GET sees it.
	rec = do(h, "GET", "/api/v1/tv/mode", auth, "", nil)
	json.Unmarshal(rec.Body.Bytes(), &m)
	if m["mode"] != "plane" {
		t.Fatalf("persisted mode: %v", m["mode"])
	}
	rec = do(h, "POST", "/api/v1/tv/mode", auth, `{"mode":"toggle"}`, nil)
	json.Unmarshal(rec.Body.Bytes(), &m)
	if rec.Code != 200 || m["mode"] != "dashboard" {
		t.Fatalf("toggle: %d %v", rec.Code, m["mode"])
	}
	if rec := do(h, "POST", "/api/v1/tv/mode", auth, `{"mode":"disco"}`, nil); rec.Code != 400 {
		t.Fatalf("bad mode: %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/v1/tv/mode", auth, `{"mode":"plane","x":1}`, nil); rec.Code != 400 {
		t.Fatalf("unknown field: %d", rec.Code)
	}

	// No enabled mirror: plane mode refused.
	s.cfg.Mirrors = nil
	if rec := do(h, "POST", "/api/v1/tv/mode", auth, `{"mode":"plane"}`, nil); rec.Code != 412 {
		t.Fatalf("no mirror: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPlaneConfigAdminOnly(t *testing.T) {
	fm := &fakeMirror{frames: map[string]mirror.Frame{}}
	s, h, auth := newTestServer(t, fm)
	_, agentTok, err := s.store.CreateToken(t.Context(), "muse", store.RoleAgent)
	if err != nil {
		t.Fatal(err)
	}
	agent := "Bearer " + agentTok

	if rec := do(h, "GET", "/api/v1/config/plane", agent, "", nil); rec.Code != 403 {
		t.Fatalf("agent must not read plane config: %d", rec.Code)
	}
	if rec := do(h, "PATCH", "/api/v1/config/plane", agent, `{"plane_mode_idle_minutes":5}`, nil); rec.Code != 403 {
		t.Fatalf("agent must not patch plane config: %d", rec.Code)
	}
	// Agents may switch the mode.
	if rec := do(h, "POST", "/api/v1/tv/mode", agent, `{"mode":"plane"}`, nil); rec.Code != 200 {
		t.Fatalf("agent mode switch: %d %s", rec.Code, rec.Body.String())
	}

	rec := do(h, "PATCH", "/api/v1/config/plane", auth, `{"plane_mode_idle_minutes":12,"sidecar":{"x":100,"y":100,"w":500,"h":300,"alpha":0.5},"mirrors":[{"name":"Flights","url":"https://kauslive.com","enabled":true}]}`, nil)
	if rec.Code != 200 {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	var pc struct {
		Mirrors []config.Mirror `json:"mirrors"`
		Idle    int             `json:"plane_mode_idle_minutes"`
		Sidecar config.Sidecar  `json:"sidecar"`
	}
	json.Unmarshal(rec.Body.Bytes(), &pc)
	if pc.Idle != 12 || pc.Sidecar.W != 500 || len(pc.Mirrors) != 1 || pc.Mirrors[0].Name != "flights" || pc.Mirrors[0].IntervalSec != 1 || pc.Mirrors[0].Quality != 75 {
		t.Fatalf("patched config: %+v", pc)
	}
	if fm.recfg != 1 {
		t.Fatalf("mirror service not reconfigured: %d", fm.recfg)
	}
	saved, _, err := config.Load(s.cfgPath)
	if err != nil || saved.PlaneModeIdleMinutes != 12 || saved.Sidecar.W != 500 || len(saved.Mirrors) != 1 {
		t.Fatalf("saved config: %+v %v", saved.Sidecar, err)
	}
	for _, bad := range []string{
		`{"sidecar":{"x":1700,"y":100,"w":500,"h":300,"alpha":0.5}}`,
		`{"sidecar":{"x":0,"y":0,"w":500,"h":300,"alpha":2}}`,
		`{"mirrors":[{"name":"a","url":"ftp://x"}]}`,
		`{"mirrors":[{"name":"a","url":"https://x"},{"name":"a","url":"https://y"}]}`,
		`{"plane_mode_idle_minutes":-1}`,
	} {
		if rec := do(h, "PATCH", "/api/v1/config/plane", auth, bad, nil); rec.Code != 400 {
			t.Errorf("%s: want 400, got %d", bad, rec.Code)
		}
	}
}

func TestMirrorHLS(t *testing.T) {
	fm := &fakeMirror{frames: map[string]mirror.Frame{"kauslive": {Data: []byte("jpg"), ETag: "x", At: time.Now()}}}
	_, h, _ := newTestServer(t, fm)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer testtoken")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("/api/v1/mirror/kauslive/hls/stream.m3u8"); rec.Code != 503 {
		t.Fatalf("no stream: want 503, got %d", rec.Code)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "stream.m3u8"), []byte("#EXTM3U\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "seg_00001.ts"), []byte("ts"), 0o600)
	fm.hls = dir
	rec := get("/api/v1/mirror/kauslive/hls/stream.m3u8")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" || rec.Body.String() != "#EXTM3U\n" {
		t.Fatalf("playlist: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if rec := get("/api/v1/mirror/kauslive/hls/seg_00001.ts"); rec.Code != 200 || rec.Header().Get("Content-Type") != "video/mp2t" {
		t.Fatalf("segment: %d", rec.Code)
	}
	if rec := get("/api/v1/mirror/kauslive/hls/seg_00002.ts"); rec.Code != 404 {
		t.Fatalf("missing segment: want 404, got %d", rec.Code)
	}
	if rec := get("/api/v1/mirror/kauslive/hls/..%2Fnova.json"); rec.Code != 404 {
		t.Fatalf("traversal: want 404, got %d", rec.Code)
	}
	req := httptest.NewRequest("GET", "/api/v1/mirror/kauslive/hls/stream.m3u8", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("unauthenticated: want 401, got %d", rec.Code)
	}
}
