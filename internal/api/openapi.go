package api

import (
	_ "embed"
	"net/http"
	"strings"
)

//go:embed openapi.json
var openapiJSON string

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write([]byte(strings.ReplaceAll(openapiJSON, "{{VERSION}}", s.version)))
}

// handleChannelLog receives diagnostics from the Roku channel and logs them.
func (s *Server) handleChannelLog(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSONLoose(r, &body); err != nil {
		fail(w, 400, err.Error())
		return
	}
	s.log.Info("channel", "from", r.RemoteAddr, "event", body["event"], "data", body)
	s.lastChannelMu.Lock()
	s.lastChannel = append(s.lastChannel, body)
	if len(s.lastChannel) > 50 {
		s.lastChannel = s.lastChannel[len(s.lastChannel)-50:]
	}
	s.lastChannelMu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleChannelLogs(w http.ResponseWriter, r *http.Request) {
	s.lastChannelMu.Lock()
	defer s.lastChannelMu.Unlock()
	ev := s.lastChannel
	if ev == nil {
		ev = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"events": ev})
}
