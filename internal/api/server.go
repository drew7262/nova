// Package api serves the REST API, the embedded web UI and the Roku channel
// package.
package api

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"nova/internal/config"
	"nova/internal/ecp"
	"nova/internal/rokuinstall"
	"nova/internal/store"
	"nova/internal/watchdog"
)

//go:embed web
var webFS embed.FS

// Server wires everything together.
type Server struct {
	cfg       config.Config
	cfgPath   string
	log       *slog.Logger
	store     *store.Store
	ecp       *ecp.Client
	wd        *watchdog.Watchdog
	installer *rokuinstall.Installer
	channel   func() ([]byte, error) // builds the channel zip
	started   time.Time
	version   string

	appsMu    sync.Mutex
	appsCache []ecp.App
	appsAt    time.Time

	lastChannelMu sync.Mutex
	lastChannel   []map[string]any
}

func New(cfg config.Config, cfgPath string, log *slog.Logger, st *store.Store, ec *ecp.Client, wd *watchdog.Watchdog, channel func() ([]byte, error), version string) *Server {
	return &Server{
		cfg: cfg, cfgPath: cfgPath, log: log, store: st, ecp: ec, wd: wd,
		installer: rokuinstall.New(cfg.TV.IP, cfg.TV.DevUser, cfg.TV.DevPassword),
		channel:   channel, started: time.Now(), version: version,
	}
}

// ---- helpers ----

type apiError struct {
	Error  string `json:"error"`
	Status int    `json:"status"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, apiError{Error: msg, Status: status})
}

func failErr(w http.ResponseWriter, err error) {
	var ecpErr *ecp.Error
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, 404, "not found")
	case errors.As(err, &ecpErr):
		status := 502
		if ecpErr.Limited() {
			status = 403
			fail(w, status, "TV refused: ECP is in Limited mode. On the TV: Settings > System > Advanced system settings > Control by mobile apps > Network access > Default.")
			return
		}
		fail(w, status, err.Error())
	default:
		var ne net.Error
		if errors.As(err, &ne) {
			fail(w, 504, "TV unreachable: "+err.Error())
			return
		}
		fail(w, 400, err.Error())
	}
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad JSON: %w", err)
	}
	return nil
}

func readJSONLoose(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad JSON: %w", err)
	}
	return nil
}

func pathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("bad id")
	}
	return id, nil
}

func (s *Server) ctx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 8*time.Second)
}

// ---- middleware ----

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.APIToken == "" || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		tok := ""
		if h := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
			tok = strings.TrimSpace(h[7:])
		} else if t := r.URL.Query().Get("token"); t != "" {
			tok = t
		} else if t := r.Header.Get("X-Api-Token"); t != "" {
			tok = t
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.APIToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="nova"`)
			fail(w, 401, "missing or invalid bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Api-Token")
		w.Header().Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) logReq(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(rw, r)
		if strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasSuffix(r.URL.Path, "/watchdog") && !strings.HasSuffix(r.URL.Path, "/tv/active") {
			s.log.Debug("http", "m", r.Method, "p", r.URL.Path, "s", rw.status, "ms", time.Since(start).Milliseconds(), "from", r.RemoteAddr)
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) { w.status = c; w.ResponseWriter.WriteHeader(c) }

// ---- routes ----

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	api := http.NewServeMux()

	// meta
	api.HandleFunc("GET /api/v1/status", s.handleStatus)
	api.HandleFunc("GET /api/v1/theme", s.handleTheme)
	api.HandleFunc("GET /api/v1/config", s.handleGetConfig)
	api.HandleFunc("PATCH /api/v1/config", s.handlePatchConfig)

	// todos
	api.HandleFunc("GET /api/v1/lists", s.handleLists)
	api.HandleFunc("POST /api/v1/lists", s.handleCreateList)
	api.HandleFunc("POST /api/v1/lists/reorder", s.handleReorderLists)
	api.HandleFunc("GET /api/v1/lists/{id}", s.handleGetList)
	api.HandleFunc("PATCH /api/v1/lists/{id}", s.handleUpdateList)
	api.HandleFunc("DELETE /api/v1/lists/{id}", s.handleDeleteList)
	api.HandleFunc("GET /api/v1/lists/{id}/items", s.handleListItems)
	api.HandleFunc("POST /api/v1/lists/{id}/items", s.handleCreateListItem)
	api.HandleFunc("POST /api/v1/lists/{id}/clear-done", s.handleClearDone)
	api.HandleFunc("GET /api/v1/items", s.handleItems)
	api.HandleFunc("POST /api/v1/items", s.handleCreateItem)
	api.HandleFunc("POST /api/v1/items/reorder", s.handleReorderItems)
	api.HandleFunc("GET /api/v1/items/{id}", s.handleGetItem)
	api.HandleFunc("PATCH /api/v1/items/{id}", s.handleUpdateItem)
	api.HandleFunc("PUT /api/v1/items/{id}", s.handleUpdateItem)
	api.HandleFunc("DELETE /api/v1/items/{id}", s.handleDeleteItem)
	api.HandleFunc("POST /api/v1/items/{id}/toggle", s.handleToggleItem)
	api.HandleFunc("POST /api/v1/items/{id}/complete", s.handleCompleteItem)
	api.HandleFunc("POST /api/v1/items/{id}/uncomplete", s.handleUncompleteItem)
	api.HandleFunc("GET /api/v1/tags", s.handleTags)

	// notes
	api.HandleFunc("GET /api/v1/notes", s.handleNotes)
	api.HandleFunc("POST /api/v1/notes", s.handleCreateNote)
	api.HandleFunc("GET /api/v1/notes/{id}", s.handleGetNote)
	api.HandleFunc("PATCH /api/v1/notes/{id}", s.handleUpdateNote)
	api.HandleFunc("DELETE /api/v1/notes/{id}", s.handleDeleteNote)
	api.HandleFunc("GET /api/v1/quicktext", s.handleGetQuickText)
	api.HandleFunc("PUT /api/v1/quicktext", s.handlePutQuickText)

	// tv
	api.HandleFunc("GET /api/v1/tv/info", s.handleTVInfo)
	api.HandleFunc("GET /api/v1/tv/apps", s.handleTVApps)
	api.HandleFunc("GET /api/v1/tv/apps/{id}/icon", s.handleTVIcon)
	api.HandleFunc("GET /api/v1/tv/active", s.handleTVActive)
	api.HandleFunc("GET /api/v1/tv/inputs", s.handleTVInputs)
	api.HandleFunc("GET /api/v1/tv/tiles", s.handleTVTiles)
	api.HandleFunc("POST /api/v1/tv/input/{id}", s.handleTVInput)
	api.HandleFunc("POST /api/v1/tv/launch/{id}", s.handleTVLaunch)
	api.HandleFunc("POST /api/v1/tv/key/{key}", s.handleTVKey)
	api.HandleFunc("POST /api/v1/tv/keydown/{key}", s.handleTVKeydown)
	api.HandleFunc("POST /api/v1/tv/keyup/{key}", s.handleTVKeyup)
	api.HandleFunc("POST /api/v1/tv/volume/up", s.key("VolumeUp"))
	api.HandleFunc("POST /api/v1/tv/volume/down", s.key("VolumeDown"))
	api.HandleFunc("POST /api/v1/tv/volume/mute", s.key("VolumeMute"))
	api.HandleFunc("POST /api/v1/tv/power/on", s.key("PowerOn"))
	api.HandleFunc("POST /api/v1/tv/power/off", s.key("PowerOff"))
	api.HandleFunc("POST /api/v1/tv/power/toggle", s.handlePowerToggle)
	api.HandleFunc("POST /api/v1/tv/home", s.handleTVHome)
	api.HandleFunc("POST /api/v1/tv/dashboard", s.handleTVDashboard)
	api.HandleFunc("POST /api/v1/tv/text", s.handleTVText)
	api.HandleFunc("GET /api/v1/tv/watchdog", s.handleWatchdog)
	api.HandleFunc("PATCH /api/v1/tv/watchdog", s.handlePatchWatchdog)
	api.HandleFunc("POST /api/v1/tv/install", s.handleTVInstall)
	api.HandleFunc("POST /api/v1/tv/uninstall", s.handleTVUninstall)
	api.HandleFunc("GET /api/v1/tv/screenshot", s.handleTVScreenshot)

	// channel diagnostics
	api.HandleFunc("POST /api/v1/channel/log", s.handleChannelLog)
	api.HandleFunc("GET /api/v1/channel/log", s.handleChannelLogs)

	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "no such endpoint") })

	mux.Handle("/api/v1/", s.auth(api))
	mux.HandleFunc("GET /api/openapi.json", s.handleOpenAPI)
	mux.HandleFunc("GET /api/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "name": "nova", "version": s.version, "auth": s.cfg.APIToken != ""})
	})
	mux.HandleFunc("GET /channel.zip", s.handleChannelZip)

	// Static web UI.
	sub, _ := fs.Sub(webFS, "web")
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("/", fileServer)

	return s.logReq(cors(mux))
}
