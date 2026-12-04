package api

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"nova/internal/config"
	"nova/internal/svc"
)

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	st := s.upd.Status()
	writeJSON(w, 200, st)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, err := s.upd.Check(ctx)
	if err != nil {
		writeJSON(w, 502, st)
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	st := s.upd.Status()
	if st.InProgress {
		fail(w, 409, "update already in progress")
		return
	}
	s.log.Info("update: apply requested", "by", principalFrom(r.Context()).Name)
	// Respond first: a successful apply restarts the process.
	writeJSON(w, 202, map[string]any{"ok": true, "message": "updating; the server will restart"})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := s.upd.Apply(ctx); err != nil {
			s.log.Warn("update failed", "err", err)
		}
	}()
}

func (s *Server) handlePatchUpdate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Auto       *bool   `json:"auto"`
		QuietHours *string `json:"quiet_hours"`
		Repo       *string `json:"repo"`
		Token      *string `json:"token"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Auto != nil {
		s.cfg.Update.Auto = *in.Auto
	}
	if in.QuietHours != nil {
		s.cfg.Update.QuietHours = *in.QuietHours
	}
	if in.Repo != nil {
		if !repoRe.MatchString(*in.Repo) {
			fail(w, 400, "repo must look like owner/name")
			return
		}
		s.cfg.Update.Repo = *in.Repo
	}
	if in.Token != nil {
		s.cfg.Update.Token = *in.Token
	}
	s.upd.SetAuto(s.cfg.Update.Auto, s.cfg.Update.QuietHours)
	if err := config.Save(s.cfgPath, s.cfg); err != nil {
		fail(w, 500, err.Error())
		return
	}
	st := s.upd.Status()
	if in.Repo != nil || in.Token != nil {
		st.Message = "repo/token saved; restart nova to use them for checks"
	}
	writeJSON(w, 200, st)
}

func (s *Server) handleServiceStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"name": svc.Name, "status": svc.StatusText(), "running_as_service": svc.IsService()})
}
