package update

import (
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.0.1", "1.0.0", true}, {"1.0.0", "1.0.1", false}, {"v2.0.0", "1.9.9", true},
		{"1.0.0", "dev", true}, {"dev", "1.0.0", false}, {"1.0.0", "1.0.0", false}, {"1.2", "1.1.9", true},
	}
	for _, c := range cases {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%s,%s)=%v want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestQuietHours(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.Local) }
	if !inQuietHours("18:00-23:30", at(20, 0)) || inQuietHours("18:00-23:30", at(9, 0)) {
		t.Error("same-day window")
	}
	if !inQuietHours("22:00-06:00", at(2, 0)) || inQuietHours("22:00-06:00", at(12, 0)) {
		t.Error("wrapping window")
	}
	if inQuietHours("", at(2, 0)) || inQuietHours("garbage", at(2, 0)) {
		t.Error("invalid spec should be false")
	}
}
