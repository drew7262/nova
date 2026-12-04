package api

import (
	"errors"
	"net/http"
	"strconv"

	"nova/internal/youtube"
)

func ytFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, youtube.ErrNotConfigured):
		fail(w, 412, err.Error())
	case errors.Is(err, youtube.ErrNeedOAuth):
		fail(w, 412, err.Error())
	default:
		fail(w, 502, err.Error())
	}
}

func qint(r *http.Request, k string, def int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get(k)); err == nil && n > 0 {
		return n
	}
	return def
}

func (s *Server) handleYTStatus(w http.ResponseWriter, r *http.Request) {
	st := s.yt.Status()
	writeJSON(w, 200, map[string]any{"status": st, "channels": s.cfg.YouTube.Channels, "app_id": "837"})
}

func (s *Server) handleYTSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		fail(w, 400, "q is required")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	vids, err := s.yt.Search(ctx, q, qint(r, "limit", 24))
	if err != nil {
		ytFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"videos": vids, "query": q})
}

func (s *Server) handleYTPopular(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	vids, err := s.yt.Popular(ctx, qint(r, "limit", 24))
	if err != nil {
		ytFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"videos": vids})
}

func (s *Server) handleYTChannel(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	vids, err := s.yt.ChannelUploads(ctx, r.PathValue("id"), qint(r, "limit", 24))
	if err != nil {
		ytFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"videos": vids})
}

func (s *Server) handleYTSubscriptions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ch, err := s.yt.Subscriptions(ctx, qint(r, "limit", 50))
	if err != nil {
		ytFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"channels": ch})
}

func (s *Server) handleYTFeed(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	vids, err := s.yt.Feed(ctx, qint(r, "channels", 12), qint(r, "per_channel", 3))
	if err != nil {
		ytFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"videos": vids})
}

func (s *Server) handleYTLiked(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	vids, err := s.yt.Liked(ctx, qint(r, "limit", 24))
	if err != nil {
		ytFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"videos": vids})
}

func (s *Server) handleYTAuthStart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	da, err := s.yt.StartDeviceAuth(ctx)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"user_code": da.UserCode, "verification_url": da.VerificationURL, "expires_in": da.ExpiresIn, "interval": da.Interval})
}

func (s *Server) handleYTAuthPoll(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	done, err := s.yt.PollDeviceAuth(ctx)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"done": done, "status": s.yt.Status()})
}

func (s *Server) handleYTSignOut(w http.ResponseWriter, r *http.Request) {
	if err := s.yt.SignOut(); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
