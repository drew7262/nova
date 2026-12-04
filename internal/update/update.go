// Package update checks GitHub Releases for a newer nova.exe, downloads and
// verifies it, swaps binaries and restarts, rolling back if the new build
// does not come up healthy.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Repo          string
	Token         string
	Auto          bool
	CheckInterval time.Duration
	QuietHours    string
	Current       string
	IsService     bool
	Shutdown      func() // stops the HTTP listener before the swap
	HealthWait    time.Duration
	AssetName     string
}

type Status struct {
	Current         string    `json:"current"`
	Latest          string    `json:"latest,omitempty"`
	UpdateAvailable bool      `json:"update_available"`
	ReleaseNotes    string    `json:"release_notes,omitempty"`
	ReleaseURL      string    `json:"release_url,omitempty"`
	PublishedAt     string    `json:"published_at,omitempty"`
	LastCheck       time.Time `json:"last_check,omitempty"`
	Error           string    `json:"error,omitempty"`
	InProgress      bool      `json:"in_progress"`
	Message         string    `json:"message,omitempty"`
	Auto            bool      `json:"auto"`
	QuietHours      string    `json:"quiet_hours"`
	InQuietHours    bool      `json:"in_quiet_hours"`
	Repo            string    `json:"repo"`
	RolledBack      string    `json:"rolled_back,omitempty"`
	JustUpdated     bool      `json:"just_updated"`
	assetURL        string
	sumsURL         string
}

type Updater struct {
	cfg  Config
	log  *slog.Logger
	http *http.Client
	mu   sync.Mutex
	st   Status
	// OnUpdated runs once in the new process after a successful swap.
	OnUpdated func()
}

const (
	okMarker      = "update.ok"
	pendingMarker = "update.pending"
	oldName       = "nova.old.exe"
	newName       = "nova-new.exe"
)

type pending struct {
	From     string    `json:"from"`
	To       string    `json:"to"`
	At       time.Time `json:"at"`
	Attempts int       `json:"attempts"`
}

func New(cfg Config, log *slog.Logger) *Updater {
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = 6 * time.Hour
	}
	if cfg.HealthWait <= 0 {
		cfg.HealthWait = 30 * time.Second
	}
	if cfg.AssetName == "" {
		cfg.AssetName = "nova.exe"
	}
	u := &Updater{cfg: cfg, log: log, http: &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if !githubHost(req.URL.String()) {
			return fmt.Errorf("redirect to non-GitHub host %s refused", req.URL.Host)
		}
		// GitHub's asset CDN rejects the API Authorization header.
		req.Header.Del("Authorization")
		return nil
	}}}
	u.st = Status{Current: cfg.Current, Auto: cfg.Auto, QuietHours: cfg.QuietHours, Repo: cfg.Repo}
	return u
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

// Boot must be called first thing in main: it handles the post-swap
// bookkeeping. Returns true when this process is the freshly updated one.
func Boot(log *slog.Logger, version string) (justUpdated bool, rolledBack string) {
	dir := exeDir()
	data, err := os.ReadFile(filepath.Join(dir, pendingMarker))
	if err != nil {
		return false, ""
	}
	var p pending
	_ = json.Unmarshal(data, &p)
	p.Attempts++
	if p.Attempts > 3 {
		// We keep failing to come up after the swap (service recovery is
		// restarting us): put the old binary back and exit so it starts.
		log.Error("update: new build failed to start repeatedly, rolling back", "to", p.To, "from", p.From)
		_ = os.Remove(filepath.Join(dir, pendingMarker))
		if swapBack(dir) == nil {
			os.Exit(3)
		}
		return false, p.To
	}
	b, _ := json.Marshal(p)
	_ = os.WriteFile(filepath.Join(dir, pendingMarker), b, 0o644)
	return true, ""
}

// Healthy is called once the HTTP server is listening: it finalises the
// update (marker for the watching parent, pending file removed).
func (u *Updater) Healthy() {
	dir := exeDir()
	if data, err := os.ReadFile(filepath.Join(dir, pendingMarker)); err == nil {
		var p pending
		_ = json.Unmarshal(data, &p)
		_ = os.Remove(filepath.Join(dir, pendingMarker))
		_ = os.WriteFile(filepath.Join(dir, okMarker), []byte(u.cfg.Current+"\n"), 0o644)
		u.mu.Lock()
		u.st.JustUpdated = true
		u.st.Message = "updated from " + p.From + " to " + u.cfg.Current
		u.mu.Unlock()
		u.log.Info("update: new build healthy", "version", u.cfg.Current, "from", p.From)
		if u.OnUpdated != nil {
			go u.OnUpdated()
		}
	}
	// Tidy a successful earlier swap.
	if _, err := os.Stat(filepath.Join(dir, oldName)); err == nil {
		if data, err := os.ReadFile(filepath.Join(dir, okMarker)); err == nil && strings.TrimSpace(string(data)) == u.cfg.Current {
			_ = os.Remove(filepath.Join(dir, oldName))
		}
	}
}

func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.st
	st.InQuietHours = inQuietHours(u.cfg.QuietHours, time.Now())
	return st
}

func (u *Updater) SetAuto(auto bool, quiet string) {
	u.mu.Lock()
	u.cfg.Auto, u.cfg.QuietHours = auto, quiet
	u.st.Auto, u.st.QuietHours = auto, quiet
	u.mu.Unlock()
}

// inQuietHours parses "HH:MM-HH:MM" (local), wrapping midnight.
func inQuietHours(spec string, now time.Time) bool {
	parts := strings.Split(spec, "-")
	if len(parts) != 2 {
		return false
	}
	toMin := func(s string) (int, bool) {
		var h, m int
		if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &h, &m); err != nil {
			return 0, false
		}
		return h*60 + m, true
	}
	a, ok1 := toMin(parts[0])
	b, ok2 := toMin(parts[1])
	if !ok1 || !ok2 {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if a <= b {
		return cur >= a && cur < b
	}
	return cur >= a || cur < b
}

// ---- GitHub ----

type release struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	Assets      []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		API  string `json:"url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// githubHost says whether a URL is an HTTPS GitHub endpoint. The updater
// never fetches from anywhere else, redirects included.
func githubHost(raw string) bool {
	u, err := neturl.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "api.github.com" || h == "github.com" || h == "objects.githubusercontent.com" ||
		strings.HasSuffix(h, ".githubusercontent.com")
}

func (u *Updater) ghGet(ctx context.Context, url, accept string) (*http.Response, error) {
	if !githubHost(url) {
		return nil, fmt.Errorf("refusing to fetch %q: not an https GitHub URL", url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "nova-updater")
	if u.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+u.cfg.Token)
	}
	resp, err := u.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub %s: HTTP %d %s", url, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return resp, nil
}

// Check fetches releases/latest and records whether it is newer.
func (u *Updater) Check(ctx context.Context) (Status, error) {
	if u.cfg.Repo == "" {
		return u.Status(), errors.New("update.repo is not set")
	}
	resp, err := u.ghGet(ctx, "https://api.github.com/repos/"+u.cfg.Repo+"/releases/latest", "application/vnd.github+json")
	u.mu.Lock()
	defer u.mu.Unlock()
	u.st.LastCheck = time.Now()
	if err != nil {
		u.st.Error = err.Error()
		return u.st, err
	}
	defer resp.Body.Close()
	var rel release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		u.st.Error = err.Error()
		return u.st, err
	}
	u.st.Error = ""
	u.st.Latest = strings.TrimPrefix(rel.TagName, "v")
	u.st.ReleaseNotes = rel.Body
	u.st.ReleaseURL = rel.HTMLURL
	u.st.PublishedAt = rel.PublishedAt
	u.st.assetURL, u.st.sumsURL = "", ""
	for _, a := range rel.Assets {
		switch a.Name {
		case u.cfg.AssetName:
			u.st.assetURL = a.API
		case "SHA256SUMS", "SHA256SUMS.txt":
			u.st.sumsURL = a.API
		}
	}
	u.st.UpdateAvailable = u.st.assetURL != "" && Newer(u.st.Latest, u.cfg.Current)
	return u.st, nil
}

// Newer reports whether a > b for dotted numeric versions ("dev" is never
// newer, and anything numeric is newer than "dev").
func Newer(a, b string) bool {
	pa, pb := parseVer(a), parseVer(b)
	if pa == nil {
		return false
	}
	if pb == nil {
		return true
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parseVer(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return nil
	}
	out := []int{0, 0, 0}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		out[i] = n
	}
	return out
}

// ---- apply ----

// Apply downloads the latest asset, verifies it and restarts into it.
// It only returns on failure (or when nothing is available).
func (u *Updater) Apply(ctx context.Context) error {
	u.mu.Lock()
	if u.st.InProgress {
		u.mu.Unlock()
		return errors.New("an update is already in progress")
	}
	u.st.InProgress = true
	u.st.Message = "checking"
	u.mu.Unlock()
	err := u.apply(ctx)
	u.mu.Lock()
	u.st.InProgress = false
	if err != nil {
		u.st.Message = "failed: " + err.Error()
	}
	u.mu.Unlock()
	return err
}

func (u *Updater) setMsg(m string) {
	u.mu.Lock()
	u.st.Message = m
	u.mu.Unlock()
	u.log.Info("update: " + m)
}

func (u *Updater) apply(ctx context.Context) error {
	st, err := u.Check(ctx)
	if err != nil {
		return err
	}
	if !st.UpdateAvailable {
		return fmt.Errorf("no update available (current %s, latest %s)", st.Current, st.Latest)
	}
	dir := exeDir()
	exe, _ := os.Executable()
	newPath := filepath.Join(dir, newName)
	oldPath := filepath.Join(dir, oldName)

	u.setMsg("downloading " + st.Latest)
	if err := u.download(ctx, st.assetURL, newPath); err != nil {
		return err
	}
	u.setMsg("verifying checksum")
	if st.sumsURL == "" {
		os.Remove(newPath)
		return errors.New("release has no SHA256SUMS asset; refusing to install")
	}
	want, err := u.expectedSum(ctx, st.sumsURL)
	if err != nil {
		os.Remove(newPath)
		return err
	}
	got, err := fileSum(newPath)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, want) {
		os.Remove(newPath)
		return fmt.Errorf("checksum mismatch: got %s want %s", got, want)
	}

	u.setMsg("swapping binaries")
	_ = os.Remove(oldPath)
	_ = os.Remove(filepath.Join(dir, okMarker))
	p := pending{From: u.cfg.Current, To: st.Latest, At: time.Now()}
	pb, _ := json.Marshal(p)
	if err := os.WriteFile(filepath.Join(dir, pendingMarker), pb, 0o644); err != nil {
		return err
	}
	if err := os.Rename(exe, oldPath); err != nil {
		os.Remove(filepath.Join(dir, pendingMarker))
		return fmt.Errorf("rename running exe: %w", err)
	}
	if err := os.Rename(newPath, exe); err != nil {
		_ = os.Rename(oldPath, exe)
		os.Remove(filepath.Join(dir, pendingMarker))
		return fmt.Errorf("move new exe into place: %w", err)
	}

	u.setMsg("restarting into " + st.Latest)
	if u.cfg.Shutdown != nil {
		u.cfg.Shutdown()
	}
	if u.cfg.IsService {
		// The Service Control Manager restarts us (recovery actions); Boot()
		// in the new build handles roll-back if it keeps failing.
		time.Sleep(500 * time.Millisecond)
		os.Exit(3)
	}
	return u.spawnAndWatch(exe, oldPath)
}

// spawnAndWatch starts the new exe, waits for its health marker and rolls
// back when it does not appear in time.
func (u *Updater) spawnAndWatch(exe, oldPath string) error {
	dir := filepath.Dir(exe)
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	detach(cmd)
	if err := cmd.Start(); err != nil {
		_ = swapBack(dir)
		return fmt.Errorf("start new exe: %w", err)
	}
	deadline := time.Now().Add(u.cfg.HealthWait)
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		if data, err := os.ReadFile(filepath.Join(dir, okMarker)); err == nil && strings.TrimSpace(string(data)) != "" {
			u.log.Info("update: new build reported healthy; exiting old process")
			os.Exit(0)
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			break
		}
	}
	u.log.Error("update: new build did not become healthy; rolling back")
	_ = cmd.Process.Kill()
	_ = os.Remove(filepath.Join(dir, pendingMarker))
	if err := swapBack(dir); err != nil {
		return fmt.Errorf("rollback failed: %w", err)
	}
	back := exec.Command(filepath.Join(dir, "nova.exe"), os.Args[1:]...)
	back.Dir = dir
	back.Stdout, back.Stderr = os.Stdout, os.Stderr
	detach(back)
	if err := back.Start(); err != nil {
		return fmt.Errorf("restart old exe: %w", err)
	}
	os.Exit(0)
	return nil
}

// swapBack restores nova.old.exe as nova.exe, keeping the bad build aside.
func swapBack(dir string) error {
	exe := filepath.Join(dir, "nova.exe")
	bad := filepath.Join(dir, "nova-failed.exe")
	_ = os.Remove(bad)
	if err := os.Rename(exe, bad); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(filepath.Join(dir, oldName), exe)
}

const maxAssetBytes = 200 << 20

func (u *Updater) download(ctx context.Context, url, dest string) error {
	resp, err := u.ghGet(ctx, url, "application/octet-stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxAssetBytes+1))
	if err == nil && n > maxAssetBytes {
		err = fmt.Errorf("asset larger than %d MB; refusing", maxAssetBytes>>20)
	}
	if err != nil {
		f.Close()
		os.Remove(dest)
		return err
	}
	return f.Close()
}

func (u *Updater) expectedSum(ctx context.Context, url string) (string, error) {
	resp, err := u.ghGet(ctx, url, "application/octet-stream")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && strings.TrimPrefix(f[1], "*") == u.cfg.AssetName {
			return f[0], nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS has no entry for %s", u.cfg.AssetName)
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Run checks periodically and auto-applies outside quiet hours.
func (u *Updater) Run(ctx context.Context) {
	time.Sleep(30 * time.Second)
	for {
		if _, err := u.Check(ctx); err == nil {
			st := u.Status()
			if st.UpdateAvailable && st.Auto && !st.InQuietHours {
				u.log.Info("update: auto-applying", "latest", st.Latest)
				if err := u.Apply(ctx); err != nil {
					u.log.Warn("update: auto-apply failed", "err", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(u.cfg.CheckInterval):
		}
	}
}
