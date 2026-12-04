package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Event is something the TV channel and web UI should react to.
type Event struct {
	Seq  int64     `json:"seq"`
	Type string    `json:"type"` // notification | sidecard | data | tv
	Data any       `json:"data,omitempty"`
	At   time.Time `json:"at"`
}

// Bus is an in-memory ring of recent events with wakeups for long-pollers.
type Bus struct {
	mu   sync.Mutex
	seq  int64
	ring []Event
	wake chan struct{}
}

func NewBus() *Bus { return &Bus{wake: make(chan struct{})} }

func (b *Bus) Publish(typ string, data any) Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	ev := Event{Seq: b.seq, Type: typ, Data: data, At: time.Now()}
	b.ring = append(b.ring, ev)
	if len(b.ring) > 300 {
		b.ring = b.ring[len(b.ring)-300:]
	}
	close(b.wake)
	b.wake = make(chan struct{})
	return ev
}

func (b *Bus) Seq() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seq
}

func (b *Bus) since(n int64) ([]Event, chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Event
	for _, e := range b.ring {
		if e.Seq > n {
			out = append(out, e)
		}
	}
	return out, b.wake
}

// Wait blocks until there are events after `since`, or timeout/ctx.
func (b *Bus) Wait(ctx context.Context, since int64, timeout time.Duration) []Event {
	deadline := time.After(timeout)
	for {
		evs, wake := b.since(since)
		if len(evs) > 0 {
			return evs
		}
		select {
		case <-wake:
		case <-deadline:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// GET /api/v1/events?since=N&wait=25  (long-poll)
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	if wait <= 0 {
		wait = 0
	}
	if wait > 50 {
		wait = 50
	}
	if since < 0 || since > s.bus.Seq() {
		since = s.bus.Seq() // client ahead of us (server restarted): resync
	}
	var evs []Event
	if wait > 0 {
		evs = s.bus.Wait(r.Context(), since, time.Duration(wait)*time.Second)
	} else {
		evs, _ = s.bus.since(since)
	}
	if evs == nil {
		evs = []Event{}
	}
	writeJSON(w, 200, map[string]any{"seq": s.bus.Seq(), "events": evs, "server_time": time.Now().Format(time.RFC3339)})
}

// GET /api/v1/events/stream  (SSE for the web UI)
func (s *Server) handleEventStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		fail(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	if since > s.bus.Seq() {
		since = s.bus.Seq()
	}
	fmt.Fprintf(w, "event: hello\ndata: {\"seq\":%d}\n\n", s.bus.Seq())
	fl.Flush()
	for {
		evs := s.bus.Wait(r.Context(), since, 20*time.Second)
		if r.Context().Err() != nil {
			return
		}
		if len(evs) == 0 {
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
			continue
		}
		for _, e := range evs {
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.Seq, e.Type, b)
			since = e.Seq
		}
		fl.Flush()
	}
}
