// Package mirror renders web pages the Roku cannot show itself. A headless
// Chromium (Microsoft Edge on Windows, so nothing has to be installed) keeps
// each configured page open at 1920x1080 and a JPEG of it is captured every
// interval. Only the latest frame is kept in memory; the TV channel and the
// web UI poll it with If-None-Match.
package mirror

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"

	"nova/internal/config"
)

const (
	Width  = 1920
	Height = 1080

	// A browser that has not produced a frame for this long is restarted.
	staleAfter = 30 * time.Second
	// The page is reloaded once a day at this local time (HH:MM).
	reloadAt = "03:30"
)

// Frame is the latest capture of one mirror.
type Frame struct {
	Data []byte
	ETag string
	At   time.Time
	Seq  int64
}

// Status describes one mirror for /api/v1/mirror/status.
type Status struct {
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Enabled     bool      `json:"enabled"`
	Running     bool      `json:"running"`
	Ready       bool      `json:"ready"`
	IntervalSec float64   `json:"interval_sec"`
	Quality     int       `json:"quality"`
	Frames      int64     `json:"frames"`
	Bytes       int       `json:"bytes"`
	ETag        string    `json:"etag,omitempty"`
	LastFrameAt time.Time `json:"last_frame_at"`
	LastError   string    `json:"last_error,omitempty"`
	Restarts    int       `json:"restarts"`
	StartedAt   time.Time `json:"started_at"`
	Browser     string    `json:"browser"`
	// H.264 stream
	Streaming   bool    `json:"streaming"` // playlist available
	StreamFPS   int     `json:"stream_fps"`
	CaptureFPS  float64 `json:"capture_fps"` // screencast frames per second from the page
	StreamError string  `json:"stream_error,omitempty"`
	FFmpeg      string  `json:"ffmpeg,omitempty"`
}

// Service runs every enabled mirror from the config.
type Service struct {
	log     *slog.Logger
	mu      sync.Mutex
	browser string
	ffmpeg  string
	runs    map[string]*run
	ctx     context.Context
}

// New prepares a service; Start launches the browsers. ffmpegPath may be ""
// (auto-detect); without ffmpeg there is no H.264 stream, only JPEG frames.
func New(log *slog.Logger, browserPath, ffmpegPath string, specs []config.Mirror) *Service {
	if log == nil {
		log = slog.Default()
	}
	s := &Service{log: log, runs: map[string]*run{}}
	s.set(browserPath, ffmpegPath, specs)
	return s
}

func (s *Service) set(browserPath, ffmpegPath string, specs []config.Mirror) {
	s.browser = FindBrowser(browserPath)
	s.ffmpeg = FindFFmpeg(ffmpegPath)
	for _, sp := range specs {
		sp = Normalize(sp)
		if sp.Name == "" {
			continue
		}
		s.runs[sp.Name] = &run{spec: sp, log: s.log.With("mirror", sp.Name), browser: s.browser, ffmpeg: s.ffmpeg}
	}
}

// Start launches every enabled mirror. It returns at once.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = ctx
	for _, r := range s.runs {
		r.start(ctx)
	}
}

// Stop closes every browser.
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		r.stop()
	}
}

// Reconfigure replaces the mirror set: changed or removed mirrors are
// stopped, new ones started. Unchanged ones keep their browser.
func (s *Service) Reconfigure(browserPath, ffmpegPath string, specs []config.Mirror) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.runs
	s.runs = map[string]*run{}
	s.set(browserPath, ffmpegPath, specs)
	for name, r := range old {
		if nr, ok := s.runs[name]; ok && nr.spec == r.spec && nr.browser == r.browser && nr.ffmpeg == r.ffmpeg {
			s.runs[name] = r // unchanged: keep running
			continue
		}
		r.stop()
	}
	if s.ctx != nil {
		for _, r := range s.runs {
			r.start(s.ctx)
		}
	}
}

// Frame returns the latest frame of a mirror.
func (s *Service) Frame(name string) (Frame, bool) {
	s.mu.Lock()
	r, ok := s.runs[name]
	s.mu.Unlock()
	if !ok {
		return Frame{}, false
	}
	return r.frame()
}

// Has reports whether a mirror with this name is configured.
func (s *Service) Has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.runs[name]
	return ok
}

// Status lists every configured mirror, sorted by name.
func (s *Service) Status() []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Status, 0, len(s.runs))
	for _, r := range s.runs {
		out = append(out, r.status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Browser is the executable in use ("" when none was found).
func (s *Service) Browser() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.browser
}

// FFmpeg is the encoder in use ("" when none was found: no H.264 stream).
func (s *Service) FFmpeg() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ffmpeg
}

// StreamDir returns the HLS directory of a mirror when its stream is playable.
func (s *Service) StreamDir(name string) (string, bool) {
	s.mu.Lock()
	r, ok := s.runs[name]
	s.mu.Unlock()
	if !ok {
		return "", false
	}
	return r.streamDir()
}

// Normalize fills defaults into a mirror spec.
func Normalize(m config.Mirror) config.Mirror {
	m.Name = strings.ToLower(strings.TrimSpace(m.Name))
	m.URL = strings.TrimSpace(m.URL)
	if m.IntervalSec <= 0 {
		m.IntervalSec = 1
	}
	if m.StreamFPS < 0 {
		m.StreamFPS = 0
	}
	if m.StreamFPS > 60 {
		m.StreamFPS = 60
	}
	if m.StreamWidth <= 0 {
		m.StreamWidth = 1280
	}
	if m.StreamWidth < 640 {
		m.StreamWidth = 640
	}
	if m.StreamWidth > Width {
		m.StreamWidth = Width
	}
	m.StreamWidth -= m.StreamWidth % 16 // even dimensions for yuv420p, 16:9 keeps height even
	if m.StreamKbps <= 0 {
		m.StreamKbps = 4000
	}
	if m.IntervalSec < 0.5 {
		m.IntervalSec = 0.5
	}
	if m.Quality <= 0 || m.Quality > 100 {
		m.Quality = 75
	}
	return m
}

// FindBrowser returns the configured browser when it exists, else the system
// Edge or Chrome, else "".
func FindBrowser(configured string) string {
	if configured != "" {
		if _, err := os.Stat(configured); err == nil {
			return configured
		}
		if p, err := exec.LookPath(configured); err == nil {
			return p
		}
	}
	var cands []string
	if runtime.GOOS == "windows" {
		for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			if root == "" {
				continue
			}
			cands = append(cands,
				filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
			)
		}
		for _, c := range cands {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
		return ""
	}
	if runtime.GOOS == "darwin" {
		cands = append(cands,
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		)
		for _, c := range cands {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	for _, n := range []string{"microsoft-edge", "microsoft-edge-stable", "google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

// ---- one mirror ----

type run struct {
	spec    config.Mirror
	log     *slog.Logger
	browser string
	ffmpeg  string
	stream  *streamer // current session's streamer, nil when not streaming

	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	running  bool
	fr       Frame
	frames   int64
	lastErr  string
	restarts int
	started  time.Time
	lastAt   time.Time // last capture attempt that produced bytes (frame or identical)
}

func (r *run) start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running || !r.spec.Enabled {
		return
	}
	if r.spec.URL == "" {
		r.lastErr = "no url"
		return
	}
	if r.browser == "" {
		r.lastErr = "no browser found: install Microsoft Edge or set browser_path in nova.json"
		return
	}
	rctx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.running = true
	r.started = time.Now()
	r.done = make(chan struct{})
	go r.loop(rctx)
}

// stop cancels the loop and waits (bounded) for the browser to be closed.
func (r *run) stop() {
	r.mu.Lock()
	c := r.cancel
	done := r.done
	r.cancel = nil
	r.running = false
	r.mu.Unlock()
	if c != nil {
		c()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(8 * time.Second):
		}
	}
}

func (r *run) frame() (Frame, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fr.Data == nil {
		return Frame{}, false
	}
	return r.fr, true
}

func (r *run) status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{
		Name: r.spec.Name, URL: r.spec.URL, Enabled: r.spec.Enabled, Running: r.running,
		Ready:       r.fr.Data != nil && time.Since(r.lastAt) < staleAfter,
		IntervalSec: r.spec.IntervalSec, Quality: r.spec.Quality,
		Frames: r.frames, Bytes: len(r.fr.Data), ETag: r.fr.ETag, LastFrameAt: r.fr.At,
		LastError: r.lastErr, Restarts: r.restarts, StartedAt: r.started, Browser: r.browser,
		StreamFPS: r.spec.StreamFPS, FFmpeg: r.ffmpeg,
	}
	if r.spec.StreamFPS > 0 && r.ffmpeg == "" {
		st.StreamError = "ffmpeg not found: put ffmpeg.exe next to nova.exe or set ffmpeg_path"
	}
	if s := r.stream; s != nil {
		st.CaptureFPS, _, st.StreamError, st.Streaming = s.status()
	}
	return st
}

func (r *run) streamDir() (string, bool) {
	r.mu.Lock()
	s := r.stream
	r.mu.Unlock()
	if s == nil || !s.playable() {
		return "", false
	}
	return s.dir, true
}

func (r *run) setErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.lastErr = ""
		return
	}
	r.lastErr = err.Error()
}

// store keeps the frame when the bytes changed; identical captures keep the
// ETag so clients get a 304.
func (r *run) store(data []byte) {
	h := fnv.New64a()
	_, _ = h.Write(data)
	etag := fmt.Sprintf("\"%x\"", h.Sum64())
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastAt = now
	r.lastErr = ""
	if r.fr.ETag == etag {
		return
	}
	r.frames++
	r.fr = Frame{Data: data, ETag: etag, At: now, Seq: r.frames}
}

func (r *run) loop(ctx context.Context) {
	backoff := 3 * time.Second
	for ctx.Err() == nil {
		err := r.session(ctx)
		if ctx.Err() != nil {
			break
		}
		r.mu.Lock()
		r.restarts++
		if err != nil {
			r.lastErr = err.Error()
		}
		r.mu.Unlock()
		r.log.Warn("mirror browser restarting", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		if backoff < 60*time.Second {
			backoff *= 2
		}
	}
	r.mu.Lock()
	r.running = false
	done := r.done
	r.mu.Unlock()
	if done != nil {
		close(done)
	}
}

// session runs one browser until it dies, goes stale or ctx ends.
//
// The browser is launched by hand and chromedp attaches to the DevTools port
// it writes into DevToolsActivePort in its profile directory. chromedp's own
// launcher does not work with Edge on Windows: msedge.exe hands over to a
// child process and the launcher process exits at once, so the pipe closes
// and the real browser would be left running. For the same reason a browser
// that is still up from an earlier nova process is reused, and shutdown
// goes through Browser.close rather than killing a PID.
func (r *run) session(ctx context.Context) error {
	dataDir := filepath.Join(os.TempDir(), "nova-mirror-"+sanitize(r.spec.Name))
	endpoint, reused, err := r.attachOrLaunch(ctx, dataDir)
	if err != nil {
		return err
	}
	// Runs last (after the chromedp contexts are gone): ask the browser to
	// quit. Killing the launcher PID would not do it, see above.
	defer closeBrowser(endpoint)
	// bctx must outlive ctx a little so Browser.close can still be sent.
	root, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()
	actx, cancelA := remote.NewAllocator(root, endpoint)
	defer cancelA()
	bctx, cancelB := chromedp.NewContext(actx,
		chromedp.WithLogf(func(f string, a ...any) { r.log.Debug(fmt.Sprintf(f, a...)) }),
		chromedp.WithErrorf(func(f string, a ...any) { r.log.Debug("cdp: " + fmt.Sprintf(f, a...)) }),
	)
	defer cancelB()

	if err := chromedp.Do(bctx, viewport()); err != nil {
		return fmt.Errorf("attach to %s: %w", endpoint, err)
	}
	r.log.Info("mirror browser ready", "browser", filepath.Base(r.browser), "devtools", endpoint, "reused", reused, "url", r.spec.URL)
	if err := r.navigate(bctx); err != nil {
		return err
	}
	if reused {
		r.closeOtherTabs(bctx)
	}
	var st *streamer
	if r.spec.StreamFPS > 0 && r.ffmpeg != "" {
		st = newStreamer(r, r.ffmpeg, filepath.Join(dataDir, "hls"))
		st.start(bctx)
		r.mu.Lock()
		r.stream = st
		r.mu.Unlock()
		defer func() {
			r.mu.Lock()
			r.stream = nil
			r.mu.Unlock()
			st.stop()
		}()
	}

	interval := time.Duration(r.spec.IntervalSec * float64(time.Second))
	tick := time.NewTicker(interval)
	defer tick.Stop()
	reload := time.NewTimer(untilNext(reloadAt))
	defer reload.Stop()
	lastOK := time.Now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-bctx.Done():
			return errors.New("browser connection closed")
		case <-reload.C:
			r.log.Info("mirror nightly reload")
			if err := r.navigate(bctx); err != nil {
				return err
			}
			reload.Reset(untilNext(reloadAt))
		case <-tick.C:
			if st != nil && st.alive() {
				// The screencast feeds the frame store; no separate capture.
				lastOK = time.Now()
				continue
			}
			cctx, cancel := context.WithTimeout(bctx, 10*time.Second)
			data, err := chromedp.Run(cctx, jpeg(r.spec.Quality))
			cancel()
			if err != nil {
				if bctx.Err() != nil {
					return fmt.Errorf("browser gone: %w", err)
				}
				r.setErr(err)
				if time.Since(lastOK) > staleAfter {
					return fmt.Errorf("no frame for %s: %w", staleAfter, err)
				}
				continue
			}
			lastOK = time.Now()
			r.store(data)
		}
	}
}

// closeOtherTabs closes every page of a reused browser except ours. A nova
// process that was killed leaves its tab behind, and each attach opens a new
// one; a few dozen copies of the page were seen eating 17 GB.
func (r *run) closeOtherTabs(bctx context.Context) {
	c := chromedp.FromContext(bctx)
	if c == nil || c.Target == nil {
		return
	}
	infos, err := chromedp.Targets(bctx)
	if err != nil {
		return
	}
	n := 0
	for _, ti := range infos {
		if ti.Type != "page" || ti.TargetID == c.Target.TargetID {
			continue
		}
		cctx, cancel := context.WithTimeout(bctx, 5*time.Second)
		_, err := chromedp.CallBrowser(cctx, target.CloseTarget, target.CloseTargetParams{TargetID: ti.TargetID})
		cancel()
		if err == nil {
			n++
		}
	}
	if n > 0 {
		r.log.Info("closed leftover mirror tabs", "count", n)
	}
}

// attachOrLaunch returns the DevTools endpoint of a browser using dataDir:
// one that is still running from before, or a freshly started one.
func (r *run) attachOrLaunch(ctx context.Context, dataDir string) (endpoint string, reused bool, err error) {
	portFile := filepath.Join(dataDir, "DevToolsActivePort")
	if ep := readActivePort(portFile); ep != "" && devToolsUp(ctx, ep) {
		return ep, true, nil
	}
	_ = os.MkdirAll(dataDir, 0o700)
	_ = os.Remove(portFile)
	args := []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--user-data-dir=" + dataDir,
		"--window-size=" + strconv.Itoa(Width) + "," + strconv.Itoa(Height),
		"--no-first-run", "--no-default-browser-check", "--disable-sync",
		"--disable-extensions", "--disable-background-networking", "--disable-component-update",
		"--disable-features=Translate,msEdgeStartupBoost,msEdgeSidebar,msHubApps,msEntityExtraction",
		"--disable-infobars", "--disable-session-crashed-bubble", "--disable-popup-blocking",
		"--disable-background-timer-throttling", "--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding", "--disable-hang-monitor", "--disable-breakpad",
		"--hide-scrollbars", "--mute-audio", "--autoplay-policy=no-user-gesture-required",
		"--force-device-scale-factor=1", "about:blank",
	}
	cmd := exec.Command(r.browser, args...)
	var out tail
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return "", false, fmt.Errorf("start %s: %w", filepath.Base(r.browser), err)
	}
	// The launcher process may exit while the browser lives on; just reap it.
	go func() { _ = cmd.Wait() }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if ep := readActivePort(portFile); ep != "" && devToolsUp(ctx, ep) {
			return ep, false, nil
		}
		if time.Now().After(deadline) {
			return "", false, fmt.Errorf("%s did not open a DevTools port within 30s (output: %q)", filepath.Base(r.browser), strings.TrimSpace(out.String()))
		}
		select {
		case <-ctx.Done():
			return "", false, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// readActivePort parses Chromium's DevToolsActivePort file (port, newline, path).
func readActivePort(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	port, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || port <= 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/", port)
}

// closeBrowser sends Browser.close over a fresh DevTools connection; the
// whole browser process tree exits. chromedp.Cancel does not do this for a
// browser it attached to.
func closeBrowser(endpoint string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"json/version", nil)
	if err != nil {
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&v)
	resp.Body.Close()
	if v.WS == "" {
		return
	}
	conn, err := remote.DialContext(ctx, v.WS)
	if err != nil {
		return
	}
	defer conn.Close()
	if err := conn.Write(ctx, &cdproto.Message{ID: 1, Method: "Browser.close"}); err != nil {
		return
	}
	var m cdproto.Message
	_ = conn.Read(ctx, &m)
}

func devToolsUp(ctx context.Context, endpoint string) bool {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, endpoint+"json/version", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// tail keeps the last few KB of browser output for error messages.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2048 {
		t.buf = t.buf[len(t.buf)-2048:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func (r *run) navigate(bctx context.Context) error {
	nctx, cancel := context.WithTimeout(bctx, 60*time.Second)
	defer cancel()
	if err := chromedp.Do(nctx, chromedp.Navigate(r.spec.URL)); err != nil {
		var le *chromedp.LoadError
		if errors.As(err, &le) || errors.Is(err, context.DeadlineExceeded) {
			// The page itself failed; keep the browser and let the next
			// capture show whatever is there. A stale page restarts us.
			r.setErr(fmt.Errorf("load %s: %w", r.spec.URL, err))
			return nil
		}
		return fmt.Errorf("navigate: %w", err)
	}
	return nil
}

// viewport pins the page to 1920x1080 at scale 1 whatever the window is.
func viewport() chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width: Width, Height: Height, DeviceScaleFactor: 1, Mobile: false,
		})
		return err
	})
}

// jpeg captures the viewport as a JPEG of the given quality.
func jpeg(quality int) chromedp.Action[[]byte] {
	return func(ctx context.Context, t *chromedp.Target) ([]byte, error) {
		q := int64(quality)
		fromSurface := true
		res, err := cdp.Call(ctx, t, page.CaptureScreenshot, page.CaptureScreenshotParams{
			Format: page.CaptureScreenshotFormatJpeg, Quality: &q, FromSurface: &fromSurface,
		})
		if err != nil {
			return nil, err
		}
		return res.Data, nil
	}
}

// untilNext returns the time until the next local HH:MM.
func untilNext(hhmm string) time.Duration {
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil {
		return 24 * time.Hour
	}
	now := time.Now()
	next := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(24 * time.Hour)
	}
	return next.Sub(now)
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, strings.ToLower(s))
}
