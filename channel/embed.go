// Package channel embeds the Roku SceneGraph channel source and builds the
// sideload zip, injecting the server URL and token as pkg:/config/server.json.
package channel

import (
	"archive/zip"
	"bytes"
	"embed"
	"encoding/json"
	"io/fs"
	"strings"
	"sync"

	"nova/internal/config"
)

//go:embed manifest source components images sounds
var files embed.FS

type Options struct {
	ServerURL string
	Token     string
	Theme     config.Theme
	Version   string
}

var (
	mu    sync.Mutex
	cache map[string][]byte
)

// Build returns the channel zip for the given options (cached per options).
func Build(o Options) ([]byte, error) {
	key, _ := json.Marshal(o)
	mu.Lock()
	defer mu.Unlock()
	if cache == nil {
		cache = map[string][]byte{}
	}
	if b, ok := cache[string(key)]; ok {
		return b, nil
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".go") {
			return err
		}
		data, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		if path == "manifest" {
			data = []byte(strings.ReplaceAll(string(data), "{{VERSION}}", versionTriple(o.Version)))
		}
		w, err := zw.Create(path)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	if err != nil {
		return nil, err
	}
	cfg, _ := json.MarshalIndent(map[string]any{
		"server_url": o.ServerURL,
		"token":      o.Token,
		"theme":      o.Theme,
		"version":    o.Version,
	}, "", "  ")
	w, err := zw.Create("config/server.json")
	if err != nil {
		return nil, err
	}
	w.Write(cfg)
	if err := zw.Close(); err != nil {
		return nil, err
	}
	cache[string(key)] = buf.Bytes()
	return buf.Bytes(), nil
}

// versionTriple turns "1.2.3" or "dev" into manifest-safe major/minor/build.
func versionTriple(v string) string {
	v = strings.TrimPrefix(v, "v")
	parts := strings.SplitN(v, ".", 3)
	if len(parts) != 3 {
		return "major_version=0\nminor_version=1\nbuild_version=0"
	}
	for i := range parts {
		if strings.Trim(parts[i], "0123456789") != "" {
			return "major_version=0\nminor_version=1\nbuild_version=0"
		}
	}
	return "major_version=" + parts[0] + "\nminor_version=" + parts[1] + "\nbuild_version=" + parts[2]
}
