package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlaneDefaultsWhenKeysMissing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nova.json")
	if err := os.WriteFile(p, []byte(`{"listen":":1","api_token":"t"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, created, err := Load(p)
	if err != nil || created {
		t.Fatalf("load: %v %v", err, created)
	}
	if len(cfg.Mirrors) != 1 || cfg.Mirrors[0].Name != "kasuslive" || cfg.Mirrors[0].URL != "https://kasuslive.com" || !cfg.Mirrors[0].Enabled {
		t.Fatalf("default mirrors: %+v", cfg.Mirrors)
	}
	if cfg.Sidecar != DefaultSidecar() || cfg.PlaneModeIdleMinutes != 0 || cfg.BrowserPath != "" {
		t.Fatalf("plane defaults: %+v %d", cfg.Sidecar, cfg.PlaneModeIdleMinutes)
	}
}

func TestPlaneKeysParsed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nova.json")
	raw := `{"mirrors":[],"browser_path":"C:\\edge.exe","plane_mode_idle_minutes":15,"sidecar":{"x":10,"y":20,"w":400,"h":200,"alpha":0.4}}`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Mirrors) != 0 {
		t.Fatalf("explicit empty mirrors must stay empty: %+v", cfg.Mirrors)
	}
	if cfg.BrowserPath != `C:\edge.exe` || cfg.PlaneModeIdleMinutes != 15 {
		t.Fatalf("keys: %q %d", cfg.BrowserPath, cfg.PlaneModeIdleMinutes)
	}
	if cfg.Sidecar != (Sidecar{X: 10, Y: 20, W: 400, H: 200, Alpha: 0.4}) {
		t.Fatalf("sidecar: %+v", cfg.Sidecar)
	}
	// Round trip keeps them.
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	again, _, err := Load(p)
	if err != nil || again.Sidecar != cfg.Sidecar || again.PlaneModeIdleMinutes != 15 {
		t.Fatalf("round trip: %+v %v", again.Sidecar, err)
	}
}
