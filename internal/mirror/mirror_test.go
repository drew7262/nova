package mirror

import (
	"testing"
	"time"

	"nova/internal/config"
)

func TestNormalize(t *testing.T) {
	m := Normalize(config.Mirror{Name: " KausLive ", URL: " https://kauslive.com "})
	if m.Name != "kauslive" || m.URL != "https://kauslive.com" || m.IntervalSec != 1 || m.Quality != 75 || m.StreamWidth != 1280 || m.StreamKbps != 4000 {
		t.Fatalf("defaults: %+v", m)
	}
	if Normalize(config.Mirror{IntervalSec: 0.1}).IntervalSec != 0.5 {
		t.Error("interval floor")
	}
	if Normalize(config.Mirror{Quality: 101}).Quality != 75 {
		t.Error("quality range")
	}
}

func TestStoreKeepsETagForIdenticalFrames(t *testing.T) {
	r := &run{spec: Normalize(config.Mirror{Name: "x", URL: "http://x"})}
	if _, ok := r.frame(); ok {
		t.Fatal("frame before any capture")
	}
	r.store([]byte("frame-1"))
	f1, ok := r.frame()
	if !ok || f1.Seq != 1 || f1.ETag == "" || string(f1.Data) != "frame-1" {
		t.Fatalf("first frame: %+v %v", f1, ok)
	}
	r.store([]byte("frame-1"))
	f2, _ := r.frame()
	if f2.ETag != f1.ETag || f2.Seq != 1 {
		t.Fatalf("identical bytes must keep the ETag: %+v", f2)
	}
	r.store([]byte("frame-2"))
	f3, _ := r.frame()
	if f3.ETag == f1.ETag || f3.Seq != 2 {
		t.Fatalf("new bytes must change the ETag: %+v", f3)
	}
	st := r.status()
	if st.Frames != 2 || st.Bytes != len("frame-2") || !st.Ready {
		t.Fatalf("status: %+v", st)
	}
}

func TestServiceWithoutBrowserReportsError(t *testing.T) {
	s := New(nil, "/definitely/not/a/browser", "/no/ffmpeg", []config.Mirror{{Name: "a", URL: "https://example.com", Enabled: true}, {Name: "off", URL: "https://example.com"}})
	if s.Browser() != "" && FindBrowser("") == "" {
		t.Fatalf("browser: %q", s.Browser())
	}
	if !s.Has("a") || s.Has("nope") {
		t.Fatal("Has")
	}
	if _, ok := s.Frame("a"); ok {
		t.Fatal("no frame expected")
	}
	st := s.Status()
	if len(st) != 2 || st[0].Name != "a" || st[1].Name != "off" || st[1].Enabled {
		t.Fatalf("status: %+v", st)
	}
}

func TestUntilNext(t *testing.T) {
	d := untilNext("03:30")
	if d <= 0 || d > 24*time.Hour {
		t.Fatalf("untilNext: %v", d)
	}
	if untilNext("garbage") != 24*time.Hour {
		t.Fatal("bad input fallback")
	}
}
