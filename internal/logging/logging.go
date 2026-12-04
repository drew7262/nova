// Package logging sets up slog to console plus a size-rotated file.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

type rolling struct {
	mu      sync.Mutex
	dir     string
	name    string
	maxSize int64
	keep    int
	f       *os.File
	size    int64
}

func (r *rolling) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	if r.size+int64(len(p)) > r.maxSize {
		r.rotate()
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rolling) path(i int) string {
	if i == 0 {
		return filepath.Join(r.dir, r.name+".log")
	}
	return filepath.Join(r.dir, fmt.Sprintf("%s.%d.log", r.name, i))
}

func (r *rolling) open() error {
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(r.path(0), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	st, _ := f.Stat()
	r.f = f
	if st != nil {
		r.size = st.Size()
	}
	return nil
}

func (r *rolling) rotate() {
	r.f.Close()
	for i := r.keep - 1; i >= 1; i-- {
		os.Rename(r.path(i), r.path(i+1))
	}
	os.Rename(r.path(0), r.path(1))
	os.Remove(r.path(r.keep + 1))
	r.f = nil
	r.size = 0
	_ = r.open()
}

// Setup returns a logger writing to stdout and <dir>/nova.log (5 MB, keep 5).
func Setup(dir string, debug bool) *slog.Logger {
	lvl := slog.LevelInfo
	if debug {
		lvl = slog.LevelDebug
	}
	var w io.Writer = os.Stdout
	if dir != "" {
		w = io.MultiWriter(os.Stdout, &rolling{dir: dir, name: "nova", maxSize: 5 << 20, keep: 5})
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: lvl}))
}
