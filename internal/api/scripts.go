package api

import (
	"net/http"
	"time"

	"nova/internal/store"
)

func (s *Server) handleScripts(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	sc, err := s.store.Scripts(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"scripts": sc})
}

func (s *Server) handleSaveScript(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string `json:"name"`
		Source      string `json:"source"`
		Description string `json:"description"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	sc, err := s.store.SaveScript(ctx, in.Name, in.Source, in.Description)
	if err != nil {
		failErr(w, err)
		return
	}
	s.bus.Publish("data", map[string]any{"kind": "scripts"})
	writeJSON(w, 201, sc)
}

func (s *Server) handleGetScript(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	sc, err := s.store.GetScript(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, sc)
}

func (s *Server) handleUpdateScript(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var in struct {
		Name        *string `json:"name"`
		Source      *string `json:"source"`
		Description *string `json:"description"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	sc, err := s.store.UpdateScript(ctx, id, in.Name, in.Source, in.Description)
	if err != nil {
		failErr(w, err)
		return
	}
	s.bus.Publish("data", map[string]any{"kind": "scripts"})
	writeJSON(w, 200, sc)
}

func (s *Server) handleDeleteScript(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteScript(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	s.bus.Publish("data", map[string]any{"kind": "scripts"})
	w.WriteHeader(204)
}

// POST /api/v1/scripts/run {source, timeout_s}
func (s *Server) handleRunScript(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Source   string `json:"source"`
		TimeoutS int    `json:"timeout_s"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Source == "" {
		fail(w, 400, "source is required")
		return
	}
	res := s.engine.Run(r.Context(), in.Source, time.Duration(in.TimeoutS)*time.Second, "inline")
	s.log.Info("script run", "by", principalFrom(r.Context()).Name, "ok", res.OK, "ms", res.DurationMs)
	writeJSON(w, 200, res)
}

// POST /api/v1/scripts/{id}/run
func (s *Server) handleRunSavedScript(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	sc, err := s.store.GetScript(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	res := s.engine.Run(r.Context(), sc.Source, 0, sc.Name)
	s.store.RecordScriptRun(ctx, sc.ID, summarize(res.OK, res.Error, res.Log))
	s.log.Info("saved script run", "name", sc.Name, "by", principalFrom(r.Context()).Name, "ok", res.OK, "ms", res.DurationMs)
	s.bus.Publish("data", map[string]any{"kind": "scripts"})
	writeJSON(w, 200, res)
}

// ---- schedules ----

func (s *Server) handleSchedules(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	sh, err := s.store.Schedules(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"schedules": sh})
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind      string     `json:"kind"`
		RunAt     *time.Time `json:"run_at"`
		IntervalS int        `json:"interval_s"`
		AtTime    string     `json:"at_time"`
		ScriptID  *int64     `json:"script_id"`
		Source    string     `json:"source"`
		Label     string     `json:"label"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	si := store.ScheduleInput{Kind: in.Kind, IntervalS: in.IntervalS, AtTime: in.AtTime, ScriptID: in.ScriptID, Source: in.Source, Label: in.Label}
	if in.RunAt != nil {
		si.RunAt = *in.RunAt
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	sh, err := s.store.CreateSchedule(ctx, si)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 201, sh)
}

func (s *Server) handlePatchSchedule(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if in.Enabled != nil {
		if err := s.store.SetScheduleEnabled(ctx, id, *in.Enabled); err != nil {
			failErr(w, err)
			return
		}
	}
	sh, err := s.store.GetSchedule(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, sh)
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteSchedule(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	w.WriteHeader(204)
}
