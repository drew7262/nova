// Package config loads and saves nova.json, the single config file that
// lives next to the executable.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type TV struct {
	IP          string `json:"ip"`
	ECPPort     int    `json:"ecp_port"`
	DevUser     string `json:"dev_user"`
	DevPassword string `json:"dev_password"`
}

type Watchdog struct {
	Enabled bool `json:"enabled"`
	PollMs  int  `json:"poll_ms"`
	DelayMs int  `json:"delay_ms"`
	// Only relaunch when the TV reports PowerOn.
	RequirePowerOn bool `json:"require_power_on"`
}

type Theme struct {
	Background  string `json:"background"`
	Background2 string `json:"background2"`
	Panel       string `json:"panel"`
	Accent      string `json:"accent"`
	Text        string `json:"text"`
	Muted       string `json:"muted"`
}

type PinnedApp struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Optional deep link: ECP launch params contentID / mediaType.
	ContentID string `json:"content_id,omitempty"`
	MediaType string `json:"media_type,omitempty"`
}

type Sidecard struct {
	MaxEntries int `json:"max_entries"`
}

type YouTube struct {
	APIKey       string `json:"api_key"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	Region       string `json:"region"`
	// Channels shown on the browse screen without OAuth.
	Channels []PinnedApp `json:"channels"`
}

type Update struct {
	Repo           string `json:"repo"` // owner/name on GitHub
	Token          string `json:"token"`
	Auto           bool   `json:"auto"`
	CheckIntervalH int    `json:"check_interval_h"`
	QuietHours     string `json:"quiet_hours"` // "18:00-23:30": no automatic updates in this local window
}

type Scripts struct {
	DefaultTimeoutS int `json:"default_timeout_s"`
	MaxTimeoutS     int `json:"max_timeout_s"`
}

// MirrorSite is one web page rendered server-side in a headless browser and
// streamed to the TV as JPEG frames ("plane mode").
type MirrorSite struct {
	Name       string `json:"name"`  // short id, also the TV tile id: [a-z0-9-]
	Label      string `json:"label"` // tile label; defaults to the name
	URL        string `json:"url"`
	IntervalMs int    `json:"interval_ms"` // capture period, default 1500
	Quality    int    `json:"quality"`     // JPEG quality 1-100, default 75
	Width      int    `json:"width"`       // default 1920
	Height     int    `json:"height"`      // default 1080
	WaitMs     int    `json:"wait_ms"`     // settle time after page load, default 6000
	ReloadAt   string `json:"reload_at"`   // nightly reload "HH:MM" local, default 03:30
	AlwaysOn   bool   `json:"always_on"`   // keep the browser running even with no viewer
	Zoom       int    `json:"zoom"`        // page zoom percent, default 100
}

// PlaneSidecar is the translucent agent panel drawn over the mirrored page.
type PlaneSidecar struct {
	Enabled  bool    `json:"enabled"`
	X        int     `json:"x"`
	Y        int     `json:"y"`
	W        int     `json:"w"`
	H        int     `json:"h"`
	Alpha    float64 `json:"alpha"`
	Color    string  `json:"color"`
	MaxItems int     `json:"max_items"`
}

// Plane groups the plane-mode settings.
type Plane struct {
	Mirrors      []MirrorSite `json:"mirrors"`
	Default      string       `json:"default_mirror"` // mirror used by the Planes tile / auto-enter; "" = first
	BrowserPath  string       `json:"browser_path"`   // msedge.exe / chrome.exe; "" = auto-detect
	ExtraArgs    []string     `json:"extra_args"`     // extra browser flags
	IdleStopMin  int          `json:"idle_stop_min"`  // stop the browser after no viewer for N minutes (0 = never)
	AutoEnterMin int          `json:"auto_enter_min"` // TV enters plane mode after N idle minutes (0 = off)
	Screensaver  bool         `json:"screensaver"`    // use plane mode when launched as the screensaver
	Sidecar      PlaneSidecar `json:"sidecar"`
}

// Security knobs. Defaults are the safe ones; see docs/security.md.
type Security struct {
	// AllowLANUnauthenticated grants the agent role to requests from private
	// LAN addresses that carry no token. Off by default: the Roku channel
	// gets its own token instead.
	AllowLANUnauthenticated bool `json:"allow_lan_unauthenticated"`
	// TrustProxyHeaders makes Nova believe CF-Connecting-IP / X-Forwarded-Proto
	// from connections that arrive from loopback (a cloudflared tunnel on the
	// same machine). Never trusted from other addresses.
	TrustProxyHeaders bool `json:"trust_proxy_headers"`
	// LoginMaxFailures failed logins per IP within LoginWindowMin minutes
	// lock that IP out of /login for LoginLockoutMin minutes.
	LoginMaxFailures int `json:"login_max_failures"`
	LoginWindowMin   int `json:"login_window_min"`
	LoginLockoutMin  int `json:"login_lockout_min"`
}

type Config struct {
	Listen   string `json:"listen"`
	APIToken string `json:"api_token"`
	// ChannelToken is the agent-role token baked into the Roku channel zip so
	// the TV never holds the admin token. Minted on first install.
	ChannelToken string      `json:"channel_token"`
	Security     Security    `json:"security"`
	DBPath       string      `json:"db_path"`
	LogDir       string      `json:"log_dir"`
	TV           TV          `json:"tv"`
	Watchdog     Watchdog    `json:"watchdog"`
	Theme        Theme       `json:"theme"`
	Pinned       []PinnedApp `json:"pinned_apps"`
	// Which apps to show as tiles. "all" lists every installed channel.
	ShowAllApps bool     `json:"show_all_apps"`
	Sidecard    Sidecard `json:"sidecard"`
	YouTube     YouTube  `json:"youtube"`
	Update      Update   `json:"update"`
	Scripts     Scripts  `json:"scripts"`
	Plane       Plane    `json:"plane"`
}

func Default() Config {
	return Config{
		Listen:   ":8787",
		APIToken: randomToken(),
		DBPath:   "nova.db",
		LogDir:   "logs",
		TV: TV{
			IP:      "192.168.0.214",
			ECPPort: 8060,
			DevUser: "rokudev",
		},
		Watchdog: Watchdog{Enabled: true, PollMs: 1000, DelayMs: 1500, RequirePowerOn: true},
		Theme: Theme{
			Background:  "#0B1A33",
			Background2: "#0F2447",
			Panel:       "#152D5A",
			Accent:      "#4C8DFF",
			Text:        "#E6EEFF",
			Muted:       "#8FA6CC",
		},
		Pinned: []PinnedApp{
			{ID: "12", Label: "Netflix"},
			{ID: "837", Label: "YouTube"},
		},
		Sidecard: Sidecard{MaxEntries: 20},
		YouTube:  YouTube{Region: "US", Channels: []PinnedApp{}},
		Update:   Update{Repo: "drew7262/nova", CheckIntervalH: 6, QuietHours: "18:00-23:30"},
		Scripts:  Scripts{DefaultTimeoutS: 10, MaxTimeoutS: 120},
		Security: Security{TrustProxyHeaders: true, LoginMaxFailures: 8, LoginWindowMin: 15, LoginLockoutMin: 15},
		Plane:    DefaultPlane(),
	}
}

// DefaultPlane is the out-of-the-box plane-mode setup: one mirror of
// kasuslive.com and a sidecar in the bottom-right corner.
func DefaultPlane() Plane {
	return Plane{
		Mirrors:     []MirrorSite{{Name: "planes", Label: "Planes", URL: "https://kasuslive.com", IntervalMs: 1500, Quality: 75, Width: 1920, Height: 1080, WaitMs: 6000, ReloadAt: "03:30", Zoom: 100}},
		IdleStopMin: 10,
		Sidecar:     PlaneSidecar{Enabled: true, X: 1460, Y: 740, W: 420, H: 300, Alpha: 0.6, Color: "#0B1A33", MaxItems: 4},
	}
}

// Normalize fills zero fields of a mirror with defaults.
func (m MirrorSite) Normalize() MirrorSite {
	if m.Label == "" {
		m.Label = m.Name
	}
	if m.IntervalMs < 250 {
		m.IntervalMs = 1500
	}
	if m.Quality < 1 || m.Quality > 100 {
		m.Quality = 75
	}
	if m.Width < 320 || m.Width > 3840 {
		m.Width = 1920
	}
	if m.Height < 240 || m.Height > 2160 {
		m.Height = 1080
	}
	if m.WaitMs <= 0 {
		m.WaitMs = 6000
	}
	if m.ReloadAt == "" {
		m.ReloadAt = "03:30"
	}
	if m.Zoom < 25 || m.Zoom > 400 {
		m.Zoom = 100
	}
	return m
}

// RandomToken returns 128 random bits as hex (API tokens, bootstrap passwords).
func RandomToken() string { return randomToken() }

func randomToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Path returns the config path next to the running executable, unless
// NOVA_CONFIG overrides it.
func Path() string {
	if p := os.Getenv("NOVA_CONFIG"); p != "" {
		return p
	}
	exe, err := os.Executable()
	if err != nil {
		return "nova.json"
	}
	return filepath.Join(filepath.Dir(exe), "nova.json")
}

// Load reads the config at path, creating it with defaults when missing.
func Load(path string) (Config, bool, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := Save(path, cfg); err != nil {
			return cfg, false, err
		}
		return cfg, true, nil
	}
	if err != nil {
		return cfg, false, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, false, err
	}
	if cfg.TV.ECPPort == 0 {
		cfg.TV.ECPPort = 8060
	}
	if cfg.Watchdog.PollMs <= 0 {
		cfg.Watchdog.PollMs = 1000
	}
	if cfg.Watchdog.DelayMs <= 0 {
		cfg.Watchdog.DelayMs = 1500
	}
	if cfg.Sidecard.MaxEntries <= 0 {
		cfg.Sidecard.MaxEntries = 20
	}
	if cfg.Scripts.DefaultTimeoutS <= 0 {
		cfg.Scripts.DefaultTimeoutS = 10
	}
	if cfg.Scripts.MaxTimeoutS <= 0 {
		cfg.Scripts.MaxTimeoutS = 120
	}
	if cfg.Update.CheckIntervalH <= 0 {
		cfg.Update.CheckIntervalH = 6
	}
	if cfg.Update.Repo == "" {
		cfg.Update.Repo = "drew7262/nova"
	}
	if cfg.Security.LoginMaxFailures <= 0 {
		cfg.Security.LoginMaxFailures = 8
	}
	if cfg.Security.LoginWindowMin <= 0 {
		cfg.Security.LoginWindowMin = 15
	}
	if cfg.Security.LoginLockoutMin <= 0 {
		cfg.Security.LoginLockoutMin = 15
	}
	// Older configs: plane mode did not exist yet.
	if cfg.Plane.Mirrors == nil && cfg.Plane.Sidecar.W == 0 {
		cfg.Plane = DefaultPlane()
	}
	if cfg.Plane.Sidecar.W == 0 {
		cfg.Plane.Sidecar = DefaultPlane().Sidecar
	}
	for i := range cfg.Plane.Mirrors {
		cfg.Plane.Mirrors[i] = cfg.Plane.Mirrors[i].Normalize()
	}
	// Never run without an admin token: an empty one used to mean "no auth".
	if cfg.APIToken == "" {
		cfg.APIToken = randomToken()
		if err := Save(path, cfg); err != nil {
			return cfg, false, err
		}
	}
	return cfg, false, nil
}

func Save(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// Resolve makes a relative path relative to the config file's directory.
func Resolve(cfgPath, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(filepath.Dir(cfgPath), p)
}
