package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"nova/internal/store"
)

// deliver stores a notification, publishes it and runs the interrupt path
// (power on + bring the dashboard forward) when asked.
func (s *Server) deliver(ctx context.Context, in store.NotificationInput) (*store.Notification, error) {
	n, err := s.store.CreateNotification(ctx, in)
	if err != nil {
		return nil, err
	}
	s.bus.Publish("notification", n)
	if n.Interrupt {
		go s.interrupt(n)
	}
	return n, nil
}

// interrupt makes sure the TV is on and the Nova channel is in front.
func (s *Server) interrupt(n *store.Notification) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	di, err := s.ecp.DeviceInfo(ctx)
	if err != nil {
		s.log.Warn("interrupt: TV unreachable", "err", err)
		return
	}
	if di.PowerMode != "PowerOn" {
		_ = s.ecp.PowerOn(ctx)
		// Roku TVs take a few seconds to accept launches after power on.
		for i := 0; i < 10; i++ {
			time.Sleep(time.Second)
			if d, err := s.ecp.DeviceInfo(ctx); err == nil && d.PowerMode == "PowerOn" {
				break
			}
		}
		time.Sleep(2 * time.Second)
	}
	active, err := s.ecp.ActiveApp(ctx)
	if err == nil && active.App.ID == "dev" {
		return
	}
	s.wd.Suppress(0)
	if err := s.ecp.Launch(ctx, "dev", map[string][]string{"nova": {"alert"}, "id": {strconv.FormatInt(n.ID, 10)}}); err != nil {
		s.log.Warn("interrupt: launch dev failed", "err", err)
	} else {
		s.log.Info("interrupt: brought dashboard forward", "notification", n.ID, "was", active)
	}
}

func (s *Server) handleCreateNotification(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in store.NotificationInput
		if err := readJSON(r, &in); err != nil {
			fail(w, 400, err.Error())
			return
		}
		in.Kind = kind
		in.Source = principalFrom(r.Context()).Name
		ctx, cancel := s.ctx(r)
		defer cancel()
		n, err := s.deliver(ctx, in)
		if err != nil {
			failErr(w, err)
			return
		}
		writeJSON(w, 201, n)
	}
}

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.NotifFilter{Unread: q.Get("unread") == "true", Kind: q.Get("kind")}
	f.SinceID, _ = strconv.ParseInt(q.Get("since_id"), 10, 64)
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	ctx, cancel := s.ctx(r)
	defer cancel()
	ns, err := s.store.Notifications(ctx, f)
	if err != nil {
		failErr(w, err)
		return
	}
	unread, _ := s.store.UnreadCount(ctx)
	writeJSON(w, 200, map[string]any{"notifications": ns, "unread": unread})
}

func (s *Server) handleGetNotification(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	n, err := s.store.GetNotification(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, n)
}

func (s *Server) handleNotificationRead(read bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r, "id")
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		ctx, cancel := s.ctx(r)
		defer cancel()
		if err := s.store.MarkRead(ctx, id, read); err != nil {
			failErr(w, err)
			return
		}
		s.bus.Publish("notification_read", map[string]any{"id": id, "read": read})
		writeJSON(w, 200, map[string]any{"ok": true})
	}
}

func (s *Server) handleNotificationsReadAll(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.MarkRead(ctx, 0, true); err != nil {
		failErr(w, err)
		return
	}
	s.bus.Publish("notification_read", map[string]any{"id": 0, "read": true})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleNotificationDismiss(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.Dismiss(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	s.bus.Publish("notification_dismiss", map[string]any{"id": id})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeleteNotification(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteNotification(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) handleClearNotifications(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteNotification(ctx, 0); err != nil {
		failErr(w, err)
		return
	}
	s.bus.Publish("notification_dismiss", map[string]any{"id": 0})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- sidecard ----

func (s *Server) sidecardPayload(ctx context.Context) (map[string]any, error) {
	sc, err := s.store.GetSidecard(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := s.store.SidecardEntries(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"card": sc, "entries": entries}, nil
}

func (s *Server) handleGetSidecard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	p, err := s.sidecardPayload(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) handlePutSidecard(w http.ResponseWriter, r *http.Request) {
	var in store.Sidecard
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	in.Source = principalFrom(r.Context()).Name
	ctx, cancel := s.ctx(r)
	defer cancel()
	if _, err := s.store.PutSidecard(ctx, in); err != nil {
		failErr(w, err)
		return
	}
	p, err := s.sidecardPayload(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	s.bus.Publish("sidecard", p)
	writeJSON(w, 200, p)
}

func (s *Server) handleClearSidecard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.ClearSidecard(ctx); err != nil {
		failErr(w, err)
		return
	}
	p, _ := s.sidecardPayload(ctx)
	s.bus.Publish("sidecard", p)
	writeJSON(w, 200, p)
}

func (s *Server) handleAddSidecardEntry(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Accent string `json:"accent"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	e, err := s.store.AddSidecardEntry(ctx, in.Title, in.Body, in.Accent, s.cfg.Sidecard.MaxEntries)
	if err != nil {
		failErr(w, err)
		return
	}
	p, _ := s.sidecardPayload(ctx)
	s.bus.Publish("sidecard", p)
	writeJSON(w, 201, e)
}

func (s *Server) handleDeleteSidecardEntry(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteSidecardEntry(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	p, _ := s.sidecardPayload(ctx)
	s.bus.Publish("sidecard", p)
	w.WriteHeader(204)
}
