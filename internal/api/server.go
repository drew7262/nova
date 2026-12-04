// Package api serves the REST API, the MCP endpoint, the embedded web UI and
// the Roku channel package.
package api

import (
	"context"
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
	"nova/internal/mirror"
	"nova/internal/rokuinstall"
	"nova/internal/scripts"
	"nova/internal/store"
	"nova/internal/update"
	"nova/internal/watchdog"
	"nova/internal/youtube"
)

//go:embed web
var webFS embed.FS

// Options wires the server.
type Options struct {
	Config   config.Config
	CfgPath  string
	Log      *slog.Logger
	Store    *store.Store
	ECP      *ecp.Client
	Watchdog *watchdog.Watchdog
	Channel  func() ([]byte, error)
	Version  string
	Updater  *update.Updater
	YouTube  *youtube.Client
}

// Server wires everything together.
type Server struct {
	cfg       config.Config
	cfgPath   string
	log       *slog.Logger
	store     *store.Store
	ecp       *ecp.Client
	wd        *watchdog.Watchdog
	installer *rokuinstall.Installer
	channel   func() ([]byte, error)
	started   time.Time
	version   string
	bus       *Bus
	engine    *scripts.Engine
	upd       *update.Updater
	yt        *youtube.Client

	appsMu    sync.Mutex
	appsCache []ecp.App
	appsAt    time.Time

	lastChannelMu sync.Mutex
	lastChannel   []map[string]any

	loginLimiter *limiter
	authLimiter  *limiter
	pendingTOTP  sync.Map // user id -> secret awaiting confirmation

	// Plane mode: mirrored pages and the TV's current mode.
	mirrors  *mirror.Manager
	modeMu   sync.Mutex
	tvMode   string // dashboard | plane
	tvMirror string
	tvModeAt time.Time
}

func New(o Options) *Server {
	s := &Server{
		cfg: o.Config, cfgPath: o.CfgPath, log: o.Log, store: o.Store, ecp: o.ECP, wd: o.Watchdog,
		installer: rokuinstall.New(o.Config.TV.IP, o.Config.TV.DevUser, o.Config.TV.DevPassword),
		channel:   o.Channel, started: time.Now(), version: o.Version,
		bus: NewBus(), upd: o.Updater, yt: o.YouTube,
	}
	sec := o.Config.Security
	s.loginLimiter = newLimiter(sec.LoginMaxFailures, time.Duration(sec.LoginWindowMin)*time.Minute, time.Duration(sec.LoginLockoutMin)*time.Minute)
	// Token guessing gets a bigger budget than password guessing (the TV
	// channel can retry with a stale token after a reinstall).
	s.authLimiter = newLimiter(sec.LoginMaxFailures*5, time.Duration(sec.LoginWindowMin)*time.Minute, time.Duration(sec.LoginLockoutMin)*time.Minute)
	s.engine = scripts.New(s, o.Store, o.Log, scripts.Options{
		DefaultTimeout: time.Duration(o.Config.Scripts.DefaultTimeoutS) * time.Second,
		MaxTimeout:     time.Duration(o.Config.Scripts.MaxTimeoutS) * time.Second,
	})
	s.tvMode, s.tvModeAt = "dashboard", time.Now()
	s.mirrors = mirror.New(o.Config.Plane.Mirrors, s.mirrorOptions())
	return s
}

// Close stops background browsers.
func (s *Server) Close() {
	if s.mirrors != nil {
		s.mirrors.Stop()
	}
}

// Engine exposes the script engine (for the scheduler goroutine).
func (s *Server) Engine() *scripts.Engine { return s.engine }

// Bus exposes the event bus.
func (s *Server) EventBus() *Bus { return s.bus }

// Config returns the live config (handlers may have patched it).
func (s *Server) Config() config.Config { return s.cfg }

// InstallChannel pushes the embedded channel to the TV (used after updates).
func (s *Server) InstallChannel(ctx context.Context) (*rokuinstall.Result, error) {
	if s.cfg.TV.DevPassword == "" {
		return nil, errors.New("dev_password not set")
	}
	zip, err := s.channel()
	if err != nil {
		return nil, err
	}
	s.wd.Suppress(20 * time.Second)
	res, err := s.installer.Install(ctx, zip)
	if err == nil && res.OK {
		time.Sleep(1500 * time.Millisecond)
		_ = s.ecp.LaunchDev(ctx)
	}
	return res, err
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
		if ecpErr.Limited() {
			fail(w, 403, "TV refused: ECP is in Limited mode. On the TV: Settings > System > Advanced system settings > Control by mobile apps > Network access > Default.")
			return
		}
		fail(w, 502, err.Error())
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

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Api-Token, Mcp-Session-Id, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
		w.Header().Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var dataPaths = []string{"/api/v1/lists", "/api/v1/items", "/api/v1/notes", "/api/v1/quicktext"}

// logReq logs API calls and publishes a "data" event after any successful
// mutation of todos/notes so the TV and other clients refresh.
func (s *Server) logReq(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(rw, r)
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/") && !strings.HasSuffix(p, "/watchdog") && !strings.HasSuffix(p, "/tv/active") && !strings.HasPrefix(p, "/api/v1/events") {
			s.log.Debug("http", "m", r.Method, "p", p, "s", rw.status, "ms", time.Since(start).Milliseconds(), "from", r.RemoteAddr)
		}
		if r.Method != http.MethodGet && r.Method != http.MethodOptions && rw.status < 300 {
			for _, dp := range dataPaths {
				if strings.HasPrefix(p, dp) {
					kind := "todos"
					if strings.Contains(dp, "note") || strings.Contains(dp, "quick") {
						kind = "notes"
					}
					s.bus.Publish("data", map[string]any{"kind": kind, "path": p})
					break
				}
			}
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) { w.status = c; w.ResponseWriter.WriteHeader(c) }

// Flush lets SSE work through the status wrapper.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// ---- routes ----

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	api := http.NewServeMux()

	// meta
	api.HandleFunc("GET /api/v1/status", s.handleStatus)
	api.HandleFunc("GET /api/v1/theme", s.handleTheme)
	api.HandleFunc("GET /api/v1/config", s.handleGetConfig)
	api.HandleFunc("PATCH /api/v1/config", s.handlePatchConfig)
	api.HandleFunc("GET /api/v1/events", s.handleEvents)
	api.HandleFunc("GET /api/v1/events/stream", s.handleEventStream)

	// auth
	api.HandleFunc("GET /api/v1/auth/me", s.handleMe)
	api.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	api.HandleFunc("POST /api/v1/auth/password", s.handleChangePassword)
	api.HandleFunc("POST /api/v1/auth/totp/setup", s.handleTOTPSetup)
	api.HandleFunc("POST /api/v1/auth/totp/confirm", s.handleTOTPConfirm)
	api.HandleFunc("POST /api/v1/auth/totp/disable", s.handleTOTPDisable)
	api.HandleFunc("GET /api/v1/auth/tokens", s.handleTokens)
	api.HandleFunc("POST /api/v1/auth/tokens", s.handleCreateToken)
	api.HandleFunc("DELETE /api/v1/auth/tokens/{id}", s.handleDeleteToken)
	api.HandleFunc("GET /api/v1/auth/users", s.handleUsers)
	api.HandleFunc("POST /api/v1/auth/users", s.handleCreateUser)
	api.HandleFunc("PATCH /api/v1/auth/users/{id}", s.handleUpdateUser)
	api.HandleFunc("DELETE /api/v1/auth/users/{id}", s.handleDeleteUser)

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

	// notifications, alerts, sidecard
	api.HandleFunc("POST /api/v1/notifications", s.handleCreateNotification("notification"))
	api.HandleFunc("POST /api/v1/tv/alert", s.handleCreateNotification("alert"))
	api.HandleFunc("GET /api/v1/notifications", s.handleNotifications)
	api.HandleFunc("POST /api/v1/notifications/read-all", s.handleNotificationsReadAll)
	api.HandleFunc("DELETE /api/v1/notifications", s.handleClearNotifications)
	api.HandleFunc("GET /api/v1/notifications/{id}", s.handleGetNotification)
	api.HandleFunc("POST /api/v1/notifications/{id}/read", s.handleNotificationRead(true))
	api.HandleFunc("POST /api/v1/notifications/{id}/unread", s.handleNotificationRead(false))
	api.HandleFunc("POST /api/v1/notifications/{id}/dismiss", s.handleNotificationDismiss)
	api.HandleFunc("DELETE /api/v1/notifications/{id}", s.handleDeleteNotification)
	api.HandleFunc("GET /api/v1/sidecard", s.handleGetSidecard)
	api.HandleFunc("PUT /api/v1/sidecard", s.handlePutSidecard)
	api.HandleFunc("DELETE /api/v1/sidecard", s.handleClearSidecard)
	api.HandleFunc("POST /api/v1/sidecard/entries", s.handleAddSidecardEntry)
	api.HandleFunc("DELETE /api/v1/sidecard/entries/{id}", s.handleDeleteSidecardEntry)

	// scripts & schedules
	api.HandleFunc("GET /api/v1/scripts", s.handleScripts)
	api.HandleFunc("POST /api/v1/scripts", s.handleSaveScript)
	api.HandleFunc("POST /api/v1/scripts/run", s.handleRunScript)
	api.HandleFunc("GET /api/v1/scripts/{id}", s.handleGetScript)
	api.HandleFunc("PATCH /api/v1/scripts/{id}", s.handleUpdateScript)
	api.HandleFunc("DELETE /api/v1/scripts/{id}", s.handleDeleteScript)
	api.HandleFunc("POST /api/v1/scripts/{id}/run", s.handleRunSavedScript)
	api.HandleFunc("GET /api/v1/schedules", s.handleSchedules)
	api.HandleFunc("POST /api/v1/schedules", s.handleCreateSchedule)
	api.HandleFunc("PATCH /api/v1/schedules/{id}", s.handlePatchSchedule)
	api.HandleFunc("DELETE /api/v1/schedules/{id}", s.handleDeleteSchedule)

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
	api.HandleFunc("GET /api/v1/tv/mode", s.handleGetTVMode)
	api.HandleFunc("POST /api/v1/tv/mode", s.handleSetTVMode)
	api.HandleFunc("GET /api/v1/mirror/frame.jpg", s.handleMirrorFrame)
	api.HandleFunc("GET /api/v1/mirror/status", s.handleMirrorStatus)
	api.HandleFunc("GET /api/v1/mirror/config", s.handleMirrorConfig)
	api.HandleFunc("PUT /api/v1/mirror/config", s.handlePutMirrorConfig)
	api.HandleFunc("POST /api/v1/mirror/{name}/restart", s.handleMirrorRestart)

	// youtube
	api.HandleFunc("GET /api/v1/youtube/status", s.handleYTStatus)
	api.HandleFunc("GET /api/v1/youtube/search", s.handleYTSearch)
	api.HandleFunc("GET /api/v1/youtube/popular", s.handleYTPopular)
	api.HandleFunc("GET /api/v1/youtube/channel/{id}", s.handleYTChannel)
	api.HandleFunc("GET /api/v1/youtube/subscriptions", s.handleYTSubscriptions)
	api.HandleFunc("GET /api/v1/youtube/feed", s.handleYTFeed)
	api.HandleFunc("GET /api/v1/youtube/liked", s.handleYTLiked)
	api.HandleFunc("POST /api/v1/youtube/auth/start", s.handleYTAuthStart)
	api.HandleFunc("GET /api/v1/youtube/auth/poll", s.handleYTAuthPoll)
	api.HandleFunc("DELETE /api/v1/youtube/auth", s.handleYTSignOut)

	// update & service
	api.HandleFunc("GET /api/v1/update", s.handleUpdateStatus)
	api.HandleFunc("POST /api/v1/update/check", s.handleUpdateCheck)
	api.HandleFunc("POST /api/v1/update/apply", s.handleUpdateApply)
	api.HandleFunc("PATCH /api/v1/update", s.handlePatchUpdate)
	api.HandleFunc("GET /api/v1/service", s.handleServiceStatus)

	// channel diagnostics
	api.HandleFunc("POST /api/v1/channel/log", s.handleChannelLog)
	api.HandleFunc("GET /api/v1/channel/log", s.handleChannelLogs)

	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "no such endpoint") })

	mux.Handle("/api/v1/", s.auth(api))
	mux.Handle("/mcp", s.auth(http.HandlerFunc(s.handleMCP)))
	mux.Handle("/api/v1/mcp", s.auth(http.HandlerFunc(s.handleMCP)))
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("GET /api/openapi.json", s.handleOpenAPI)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "name": "nova", "version": s.version})
	})
	// The zip embeds the channel token, so it is admin-only.
	mux.Handle("GET /channel.zip", s.auth(http.HandlerFunc(s.handleChannelZip)))

	// Static web UI.
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", noDirListing(http.FileServer(http.FS(sub))))

	return secureHeaders(s.logReq(cors(mux)))
}
