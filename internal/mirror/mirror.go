// Package mirror renders web pages in a headless Chromium (Edge or Chrome)
// on the server and keeps the latest JPEG frame of each page in memory, so a
// device that cannot run a browser (the Roku TV) can show the page as a slow
// video: "plane mode" shows kasuslive.com this way.
//
// Each configured site has its own browser process that starts on the first
// frame request and stops again after IdleStop without a viewer (unless the
// site is AlwaysOn). The browser is restarted on crashes and stale frames and
// the page is reloaded once a night.
package mirror

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"

	"nova/internal/config"
)

// Options apply to every mirror.
type Options struct {
	BrowserPath string
	ExtraArgs   []string
	IdleStop    time.Duration // 0 = never stop
	Log         *slog.Logger
	// Capture overrides the browser for tests: it is called instead of
	// launching Chromium and must return a JPEG.
	Capture func(ctx context.Context, site config.MirrorSite) ([]byte, error)
}

// Frame is one captured image.
type Frame struct {
	Data []byte
	ETag string
	Seq  int64
	At   time.Time
}

// Mirror is one page.
type Mirror struct {
	site config.MirrorSite
	opts Options
	log  *slog.Logger

	mu        sync.Mutex
	frame     *Frame
	wake      chan struct{}
	running   bool
	cancel    context.CancelFunc
	lastReq   time.Time
	startedAt time.Time
	frames    int64
	errors    int64
	restarts  int64
	lastErr   string
	lastErrAt time.Time
	browser   string
	pathIdx   int // which auto-detected browser to try next
	restartCh chan struct{}
	state     string // stopped | starting | loading | live | error
}

// Manager holds the configured mirrors.
type Manager struct {
	mu      sync.Mutex
	opts    Options
	mirrors map[string]*Mirror
	order   []string
}

// New builds a manager; browsers start lazily.
func New(sites []config.MirrorSite, opts Options) *Manager {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	m := &Manager{opts: opts, mirrors: map[string]*Mirror{}}
	m.Reconfigure(sites, opts)
	return m
}

// Reconfigure applies a new site list: removed mirrors are stopped, changed
// ones restarted, unchanged ones kept.
func (m *Manager) Reconfigure(sites []config.MirrorSite, opts Options) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if opts.Log == nil {
		opts.Log = m.opts.Log
	}
	optsChanged := opts.BrowserPath != m.opts.BrowserPath || strings.Join(opts.ExtraArgs, " ") != strings.Join(m.opts.ExtraArgs, " ") || opts.IdleStop != m.opts.IdleStop
	m.opts = opts
	keep := map[string]bool{}
	var order []string
	for _, s := range sites {
		s = s.Normalize()
		if s.Name == "" || s.URL == "" {
			continue
		}
		keep[s.Name] = true
		order = append(order, s.Name)
		if old, ok := m.mirrors[s.Name]; ok {
			if old.site == s && !optsChanged {
				continue
			}
			old.stop()
		}
		mi := &Mirror{site: s, opts: opts, log: opts.Log.With("mirror", s.Name), wake: make(chan struct{}), restartCh: make(chan struct{}, 1), state: "stopped"}
		m.mirrors[s.Name] = mi
		if s.AlwaysOn {
			mi.ensureRunning()
		}
	}
	for name, mi := range m.mirrors {
		if !keep[name] {
			mi.stop()
			delete(m.mirrors, name)
		}
	}
	m.order = order
}

// Get returns a mirror by name; "" means the first configured one.
func (m *Manager) Get(name string) *Mirror {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == "" && len(m.order) > 0 {
		name = m.order[0]
	}
	return m.mirrors[name]
}

// Names lists the mirrors in configuration order.
func (m *Manager) Names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.order...)
}

// Status describes every mirror.
func (m *Manager) Status() []map[string]any {
	m.mu.Lock()
	names := append([]string(nil), m.order...)
	mirrors := map[string]*Mirror{}
	for k, v := range m.mirrors {
		mirrors[k] = v
	}
	m.mu.Unlock()
	out := []map[string]any{}
	for _, n := range names {
		out = append(out, mirrors[n].Status())
	}
	return out
}

// Stop ends every browser.
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mi := range m.mirrors {
		mi.stop()
	}
}

// Site returns the mirror's configuration.
func (mi *Mirror) Site() config.MirrorSite { return mi.site }

// Status is the mirror's state for the API.
func (mi *Mirror) Status() map[string]any {
	mi.mu.Lock()
	defer mi.mu.Unlock()
	st := map[string]any{
		"name": mi.site.Name, "label": mi.site.Label, "url": mi.site.URL,
		"interval_ms": mi.site.IntervalMs, "quality": mi.site.Quality,
		"width": mi.site.Width, "height": mi.site.Height, "always_on": mi.site.AlwaysOn,
		"running": mi.running, "state": mi.state, "frames": mi.frames, "errors": mi.errors,
		"restarts": mi.restarts, "browser": mi.browser,
	}
	if mi.frame != nil {
		st["last_frame_at"] = mi.frame.At.Format(time.RFC3339)
		st["seq"] = mi.frame.Seq
		st["etag"] = mi.frame.ETag
		st["bytes"] = len(mi.frame.Data)
		st["age_s"] = int(time.Since(mi.frame.At).Seconds())
	}
	if mi.lastErr != "" {
		st["last_error"] = mi.lastErr
		st["last_error_at"] = mi.lastErrAt.Format(time.RFC3339)
	}
	if !mi.lastReq.IsZero() {
		st["last_viewer_at"] = mi.lastReq.Format(time.RFC3339)
	}
	if mi.running {
		st["uptime_s"] = int(time.Since(mi.startedAt).Seconds())
	}
	return st
}

// Frame returns the newest frame, starting the browser if needed. With a
// non-empty etag and wait > 0 it blocks until a frame with a different ETag
// exists or wait elapses; changed is false when the caller's frame is still
// current. A nil frame means nothing has been captured yet.
func (mi *Mirror) Frame(ctx context.Context, etag string, wait time.Duration) (f *Frame, changed bool) {
	mi.mu.Lock()
	mi.lastReq = time.Now()
	mi.mu.Unlock()
	mi.ensureRunning()
	deadline := time.Now().Add(wait)
	for {
		mi.mu.Lock()
		f, wake := mi.frame, mi.wake
		mi.mu.Unlock()
		if f != nil && (etag == "" || f.ETag != etag) {
			return f, true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return f, false
		}
		select {
		case <-wake:
		case <-time.After(remaining):
			mi.mu.Lock()
			f = mi.frame
			mi.mu.Unlock()
			return f, f != nil && etag != "" && f.ETag != etag
		case <-ctx.Done():
			return f, false
		}
	}
}

// Restart kills and relaunches the browser.
func (mi *Mirror) Restart() {
	mi.mu.Lock()
	running := mi.running
	mi.mu.Unlock()
	if !running {
		mi.ensureRunning()
		return
	}
	select {
	case mi.restartCh <- struct{}{}:
	default:
	}
}

func (mi *Mirror) ensureRunning() {
	mi.mu.Lock()
	defer mi.mu.Unlock()
	if mi.running {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	mi.running, mi.cancel, mi.startedAt, mi.state = true, cancel, time.Now(), "starting"
	go mi.run(ctx)
}

func (mi *Mirror) stop() {
	mi.mu.Lock()
	defer mi.mu.Unlock()
	if mi.cancel != nil {
		mi.cancel()
	}
	mi.running, mi.cancel, mi.state = false, nil, "stopped"
}

func (mi *Mirror) setErr(err error) {
	mi.mu.Lock()
	defer mi.mu.Unlock()
	mi.errors++
	mi.lastErr, mi.lastErrAt, mi.state = err.Error(), time.Now(), "error"
}

func (mi *Mirror) publish(data []byte) {
	sum := crc32.ChecksumIEEE(data)
	mi.mu.Lock()
	defer mi.mu.Unlock()
	mi.frames++
	mi.state = "live"
	if mi.frame != nil && crc32.ChecksumIEEE(mi.frame.Data) == sum && len(mi.frame.Data) == len(data) {
		mi.frame.At = time.Now() // same picture: still fresh, same ETag
		return
	}
	seq := int64(1)
	if mi.frame != nil {
		seq = mi.frame.Seq + 1
	}
	mi.frame = &Frame{Data: data, Seq: seq, At: time.Now(), ETag: fmt.Sprintf("\"%d-%08x\"", seq, sum)}
	close(mi.wake)
	mi.wake = make(chan struct{})
}

// run keeps a browser alive until ctx ends or the mirror goes idle.
func (mi *Mirror) run(ctx context.Context) {
	defer func() {
		mi.mu.Lock()
		if mi.running && mi.cancel != nil {
			mi.cancel()
		}
		mi.running, mi.cancel, mi.state = false, nil, "stopped"
		mi.mu.Unlock()
	}()
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		err := mi.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errIdle) {
			mi.log.Info("mirror stopped: no viewer", "idle", mi.opts.IdleStop)
			return
		}
		if err != nil {
			mi.setErr(err)
			if mi.opts.BrowserPath == "" && strings.Contains(err.Error(), "failed to start") && len(Candidates()) > 1 {
				// Edge may hand off to a detached process; move on to the next browser.
				mi.mu.Lock()
				mi.pathIdx++
				mi.mu.Unlock()
				backoff = time.Second
			}
			mi.log.Warn("mirror browser session ended", "err", err, "retry_in", backoff)
		}
		mi.mu.Lock()
		mi.restarts++
		mi.mu.Unlock()
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

var errIdle = errors.New("idle")

// session runs one browser process: load the page, then capture frames until
// something goes wrong, the nightly reload is due, or nobody is watching.
func (mi *Mirror) session(ctx context.Context) error {
	site := mi.site
	interval := time.Duration(site.IntervalMs) * time.Millisecond
	if mi.opts.Capture != nil {
		return mi.fakeSession(ctx, interval)
	}
	path := mi.opts.BrowserPath
	if path == "" {
		if cands := Candidates(); len(cands) > 0 {
			mi.mu.Lock()
			path = cands[mi.pathIdx%len(cands)]
			mi.mu.Unlock()
		}
	}
	if path == "" {
		mi.mu.Lock()
		mi.state = "error"
		mi.mu.Unlock()
		return errors.New("no browser found: install Microsoft Edge or Google Chrome, or set plane.browser_path")
	}
	mi.mu.Lock()
	mi.browser, mi.state = path, "loading"
	mi.mu.Unlock()

	// One profile per browser: Edge and Chrome cannot share a user data dir.
	tag := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
	userDir := filepath.Join(os.TempDir(), "nova-mirror", site.Name+"-"+tag)
	_ = os.MkdirAll(userDir, 0o700)
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts,
		// Edge on Windows does not speak the debugging pipe; a local websocket works everywhere.
		remote.WebSocket,
		chromedp.ExecPath(path),
		chromedp.UserDataDir(userDir),
		chromedp.WindowSize(site.Width, site.Height),
		chromedp.Flag("headless", "new"),
		chromedp.Flag("hide-scrollbars", true),
		chromedp.Flag("mute-audio", true),
		chromedp.Flag("autoplay-policy", "no-user-gesture-required"),
		chromedp.Flag("disable-gpu", false),
		chromedp.Flag("use-angle", "swiftshader"),
		chromedp.Flag("enable-unsafe-swiftshader", true),
		chromedp.Flag("ignore-gpu-blocklist", true),
	)
	for _, a := range mi.opts.ExtraArgs {
		a = strings.TrimPrefix(strings.TrimSpace(a), "--")
		if a == "" {
			continue
		}
		if k, v, ok := strings.Cut(a, "="); ok {
			opts = append(opts, chromedp.Flag(k, v))
		} else {
			opts = append(opts, chromedp.Flag(a, true))
		}
	}
	killProfileProcesses(userDir) // leftovers from a crash or a detached launch
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	bctx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	defer killProfileProcesses(userDir)
	// The first Run owns the browser's lifetime, so it must not carry a
	// timeout; every later step uses a derived context.
	if _, err := chromedp.Run(bctx, chromedp.Func(func(context.Context, *chromedp.Target) error { return nil })); err != nil {
		return fmt.Errorf("start browser %s: %w", filepath.Base(path), err)
	}

	load := func() error {
		lctx, cancel := context.WithTimeout(bctx, 90*time.Second)
		defer cancel()
		steps := []chromedp.Action[chromedp.Void]{
			chromedp.EmulateViewport(int64(site.Width), int64(site.Height)),
			chromedp.Navigate(site.URL),
		}
		if site.Zoom != 100 {
			steps = append(steps, chromedp.Func(func(c context.Context, t *chromedp.Target) error {
				_, err := chromedp.Evaluate[any](fmt.Sprintf(`document.documentElement.style.zoom=%q`, fmt.Sprintf("%d%%", site.Zoom)))(c, t)
				return err
			}))
		}
		steps = append(steps, chromedp.Sleep(time.Duration(site.WaitMs)*time.Millisecond))
		return chromedp.Do(lctx, steps...)
	}
	if err := load(); err != nil {
		return fmt.Errorf("load %s: %w", site.URL, err)
	}
	mi.log.Info("mirror page loaded", "url", site.URL, "browser", filepath.Base(path))

	quality := int64(site.Quality)
	capture := func(ctx context.Context, t *chromedp.Target) ([]byte, error) {
		r, err := cdp.Call(ctx, t, page.CaptureScreenshot, page.CaptureScreenshotParams{
			Format: page.CaptureScreenshotFormatJpeg, Quality: &quality, FromSurface: ptr(true), OptimizeForSpeed: ptr(true),
		})
		if err != nil {
			return nil, err
		}
		return r.Data, nil
	}
	nextReload := nextClock(site.ReloadAt)
	consecutive := 0
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		cctx, cancel := context.WithTimeout(bctx, 20*time.Second)
		buf, err := chromedp.Run(cctx, chromedp.Action[[]byte](capture))
		cancel()
		if err != nil {
			consecutive++
			mi.setErr(err)
			if consecutive >= 5 || bctx.Err() != nil {
				return fmt.Errorf("capture failed %d times: %w", consecutive, err)
			}
		} else {
			consecutive = 0
			mi.publish(buf)
		}
		if !site.AlwaysOn && mi.opts.IdleStop > 0 {
			mi.mu.Lock()
			idle := time.Since(mi.lastReq)
			mi.mu.Unlock()
			if idle > mi.opts.IdleStop {
				return errIdle
			}
		}
		if time.Now().After(nextReload) {
			nextReload = nextClock(site.ReloadAt)
			mi.log.Info("mirror nightly reload")
			if err := load(); err != nil {
				return fmt.Errorf("reload: %w", err)
			}
		}
		select {
		case <-ticker.C:
		case <-mi.restartCh:
			return errors.New("restart requested")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// fakeSession is the test path: no browser, frames from Options.Capture.
func (mi *Mirror) fakeSession(ctx context.Context, interval time.Duration) error {
	mi.mu.Lock()
	mi.browser, mi.state = "fake", "loading"
	mi.mu.Unlock()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		b, err := mi.opts.Capture(ctx, mi.site)
		if err != nil {
			return err
		}
		mi.publish(b)
		if !mi.site.AlwaysOn && mi.opts.IdleStop > 0 {
			mi.mu.Lock()
			idle := time.Since(mi.lastReq)
			mi.mu.Unlock()
			if idle > mi.opts.IdleStop {
				return errIdle
			}
		}
		select {
		case <-ticker.C:
		case <-mi.restartCh:
			return errors.New("restart requested")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// nextClock returns the next local time matching "HH:MM" (tomorrow if it has
// passed today); a bad value means "in 24 hours".
func nextClock(hhmm string) time.Time {
	now := time.Now()
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return now.Add(24 * time.Hour)
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !t.After(now) {
		t = t.Add(24 * time.Hour)
	}
	return t
}

// FindBrowser returns the first installed browser (Edge before Chrome), or "".
func FindBrowser() string {
	if c := Candidates(); len(c) > 0 {
		return c[0]
	}
	return ""
}

// Candidates lists every installed Chrome/Chromium/Edge binary, preferred
// first. Chrome comes first on Windows (see the note inside); Edge is the
// fallback when Chrome is not installed.
func Candidates() []string {
	var candidates []string
	if runtime.GOOS == "windows" {
		// Chrome first: Edge hands a headless launch to a detached process
		// when another Edge is running, which DevTools cannot attach to.
		pf := os.Getenv("ProgramFiles")
		pf86 := os.Getenv("ProgramFiles(x86)")
		local := os.Getenv("LocalAppData")
		for _, sub := range [][]string{{"Google", "Chrome", "Application", "chrome.exe"}, {"Chromium", "Application", "chrome.exe"}, {"Microsoft", "Edge", "Application", "msedge.exe"}} {
			for _, base := range []string{pf, pf86, local} {
				if base != "" {
					candidates = append(candidates, filepath.Join(append([]string{base}, sub...)...))
				}
			}
		}
	} else {
		candidates = []string{
			"/usr/bin/microsoft-edge", "/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		}
	}
	var found []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[strings.ToLower(p)] {
			return
		}
		seen[strings.ToLower(p)] = true
		found = append(found, p)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			add(c)
		}
	}
	for _, name := range []string{"chrome", "google-chrome", "chromium", "chromium-browser", "msedge"} {
		if p, err := exec.LookPath(name); err == nil {
			add(p)
		}
	}
	return found
}

func ptr[T any](v T) *T { return &v }
