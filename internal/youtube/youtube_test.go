package youtube

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nova/internal/config"
)

func testClient(t *testing.T, cfg config.YouTube, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(func() config.YouTube { return cfg }, func(string) error { return nil })
	c.base = srv.URL + "/"
	return c
}

func TestSearchUsesKeyAndParses(t *testing.T) {
	var gotPath, gotKey, gotRegion, gotMax string
	c := testClient(t, config.YouTube{APIKey: "k123", Region: "DE"}, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey, gotRegion, gotMax = r.URL.Path, r.URL.Query().Get("key"), r.URL.Query().Get("regionCode"), r.URL.Query().Get("maxResults")
		if r.Header.Get("Authorization") != "" {
			t.Error("API-key requests must not carry a bearer token")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"id":{"videoId":"abc123"},"snippet":{"title":"Lo-fi","channelTitle":"Chill","channelId":"UC1","publishedAt":"2026-01-01T00:00:00Z","thumbnails":{"default":{"url":"d"},"medium":{"url":"m"}}}}]}`))
	})
	vids, err := c.Search(context.Background(), "lofi", 500)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/search" || gotKey != "k123" || gotRegion != "DE" || gotMax != "50" {
		t.Fatalf("request: path=%s key=%s region=%s max=%s", gotPath, gotKey, gotRegion, gotMax)
	}
	if len(vids) != 1 || vids[0].ID != "abc123" || vids[0].Thumb != "m" || vids[0].Channel != "Chill" || !strings.Contains(vids[0].Launch, "abc123") {
		t.Fatalf("parsed %+v", vids)
	}
}

func TestNotConfigured(t *testing.T) {
	c := testClient(t, config.YouTube{}, func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request expected without credentials")
	})
	if _, err := c.Search(context.Background(), "x", 5); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v", err)
	}
	if c.Enabled() {
		t.Fatal("Enabled() without key or OAuth")
	}
}

func TestAPIErrorMessageSurfaces(t *testing.T) {
	c := testClient(t, config.YouTube{APIKey: "k"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":{"message":"quotaExceeded"}}`))
	})
	_, err := c.Popular(context.Background(), 5)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "quotaExceeded") {
		t.Fatalf("got %v", err)
	}
}

func TestItoaAndRegion(t *testing.T) {
	if itoa(0, 25) != "25" || itoa(80, 25) != "50" || itoa(7, 25) != "7" {
		t.Fatal("itoa clamps wrong")
	}
	c := New(func() config.YouTube { return config.YouTube{} }, nil)
	if c.region() != "US" {
		t.Fatal("default region")
	}
}
