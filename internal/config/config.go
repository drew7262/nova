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
}

type Config struct {
	Listen   string      `json:"listen"`
	APIToken string      `json:"api_token"`
	DBPath   string      `json:"db_path"`
	LogDir   string      `json:"log_dir"`
	TV       TV          `json:"tv"`
	Watchdog Watchdog    `json:"watchdog"`
	Theme    Theme       `json:"theme"`
	Pinned   []PinnedApp `json:"pinned_apps"`
	// Which apps to show as tiles. "all" lists every installed channel.
	ShowAllApps bool `json:"show_all_apps"`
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
	}
}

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
