package mirror

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"nova/internal/config"
)

func testManager(t *testing.T, capture func(ctx context.Context, site config.MirrorSite) ([]byte, error)) *Manager {
	t.Helper()
	m := New([]config.MirrorSite{{Name: "planes", URL: "https://example.test", IntervalMs: 250}},
		Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), IdleStop: 400 * time.Millisecond, Capture: capture})
	t.Cleanup(m.Stop)
	return m
}

func TestFrameLongPollAndETag(t *testing.T) {
	var n int64
	m := testManager(t, func(context.Context, config.MirrorSite) ([]byte, error) {
		return []byte(fmt.Sprintf("frame-%d", atomic.AddInt64(&n, 1))), nil
	})
	mi := m.Get("")
	if mi == nil {
		t.Fatal("default mirror missing")
	}
	f, changed := mi.Frame(context.Background(), "", 3*time.Second)
	if f == nil || !changed || f.Seq != 1 {
		t.Fatalf("first frame: %+v changed=%v", f, changed)
	}
	// Same ETag with no wait: unchanged.
	f2, changed := mi.Frame(context.Background(), f.ETag, 0)
	if changed && f2.ETag == f.ETag {
		t.Fatal("reported a change for the same ETag")
	}
	// Waiting returns the next frame.
	f3, changed := mi.Frame(context.Background(), f.ETag, 3*time.Second)
	if !changed || f3.Seq <= f.Seq || f3.ETag == f.ETag {
		t.Fatalf("long poll: %+v changed=%v", f3, changed)
	}
	st := mi.Status()
	if st["running"] != true || st["state"] != "live" {
		t.Fatalf("status: %v", st)
	}
}

func TestIdenticalFramesKeepETag(t *testing.T) {
	m := testManager(t, func(context.Context, config.MirrorSite) ([]byte, error) { return []byte("same"), nil })
	mi := m.Get("planes")
	f, _ := mi.Frame(context.Background(), "", 3*time.Second)
	time.Sleep(600 * time.Millisecond)
	f2, changed := mi.Frame(context.Background(), f.ETag, 0)
	if changed || f2.ETag != f.ETag || f2.Seq != 1 {
		t.Fatalf("identical frames changed the ETag: %+v", f2)
	}
}

func TestIdleStopAndRestart(t *testing.T) {
	m := testManager(t, func(context.Context, config.MirrorSite) ([]byte, error) { return []byte("x"), nil })
	mi := m.Get("planes")
	if f, _ := mi.Frame(context.Background(), "", 3*time.Second); f == nil {
		t.Fatal("no frame")
	}
	deadline := time.Now().Add(3 * time.Second)
	for mi.Status()["running"] == true && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if mi.Status()["running"] == true {
		t.Fatal("browser did not stop when idle")
	}
	// A new viewer brings it back.
	if f, _ := mi.Frame(context.Background(), "", 3*time.Second); f == nil {
		t.Fatal("no frame after idle restart")
	}
}

func TestCaptureErrorsAreReported(t *testing.T) {
	m := testManager(t, func(context.Context, config.MirrorSite) ([]byte, error) { return nil, fmt.Errorf("boom") })
	mi := m.Get("planes")
	f, _ := mi.Frame(context.Background(), "", 300*time.Millisecond)
	if f != nil {
		t.Fatal("got a frame from a failing capture")
	}
	deadline := time.Now().Add(2 * time.Second)
	for mi.Status()["last_error"] == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if st := mi.Status(); st["last_error"] != "boom" {
		t.Fatalf("status: %v", st)
	}
}

func TestReconfigure(t *testing.T) {
	m := testManager(t, func(context.Context, config.MirrorSite) ([]byte, error) { return []byte("x"), nil })
	m.Reconfigure([]config.MirrorSite{{Name: "a", URL: "https://a.test"}, {Name: "b", URL: "https://b.test"}}, m.opts)
	if got := m.Names(); len(got) != 2 || got[0] != "a" || m.Get("planes") != nil || m.Get("") == nil {
		t.Fatalf("names %v", got)
	}
	if nextClock("25:99").Sub(time.Now()) < 23*time.Hour {
		t.Fatal("bad clock should mean 24h")
	}
}
