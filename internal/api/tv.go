package api

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"nova/internal/config"
	"nova/internal/ecp"
)

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	out := map[string]any{
		"name":        "nova",
		"version":     s.version,
		"uptime_s":    int(time.Since(s.started).Seconds()),
		"tv_ip":       s.cfg.TV.IP,
		"watchdog":    s.wd.Status(),
		"server_time": time.Now().Format(time.RFC3339),
	}
	if di, err := s.ecp.DeviceInfo(ctx); err == nil {
		out["tv"] = map[string]any{
			"reachable":         true,
			"name":              di.UserDeviceName,
			"model":             di.Vendor + " " + di.ModelName,
			"software":          di.SoftwareVersion + " build " + di.SoftwareBuild,
			"power_mode":        di.PowerMode,
			"ecp_mode":          di.ECPSettingMode,
			"developer_enabled": di.DeveloperEnabled,
		}
	} else {
		out["tv"] = map[string]any{"reachable": false, "error": err.Error()}
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleTheme(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.cfg.Theme)
}

// Config exposed to clients (never the dev password or token).
func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"listen":        s.cfg.Listen,
		"tv":            map[string]any{"ip": s.cfg.TV.IP, "ecp_port": s.cfg.TV.ECPPort, "dev_user": s.cfg.TV.DevUser, "dev_password_set": s.cfg.TV.DevPassword != ""},
		"watchdog":      s.wd.Status(),
		"theme":         s.cfg.Theme,
		"pinned_apps":   s.cfg.Pinned,
		"show_all_apps": s.cfg.ShowAllApps,
		"config_path":   s.cfgPath,
		"youtube":       map[string]any{"api_key_set": s.cfg.YouTube.APIKey != "", "client_id": s.cfg.YouTube.ClientID, "client_secret_set": s.cfg.YouTube.ClientSecret != "", "signed_in": s.cfg.YouTube.RefreshToken != "", "region": s.cfg.YouTube.Region, "channels": s.cfg.YouTube.Channels},
		"update":        map[string]any{"repo": s.cfg.Update.Repo, "token_set": s.cfg.Update.Token != "", "auto": s.cfg.Update.Auto, "quiet_hours": s.cfg.Update.QuietHours},
		"plane":         s.cfg.Plane,
		"version":       s.version,
	})
}

func (s *Server) handlePatchConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Pinned      *[]config.PinnedApp `json:"pinned_apps"`
		ShowAllApps *bool               `json:"show_all_apps"`
		DevPassword *string             `json:"dev_password"`
		Theme       *config.Theme       `json:"theme"`
		YouTube     *struct {
			APIKey       *string             `json:"api_key"`
			ClientID     *string             `json:"client_id"`
			ClientSecret *string             `json:"client_secret"`
			Region       *string             `json:"region"`
			Channels     *[]config.PinnedApp `json:"channels"`
		} `json:"youtube"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Pinned != nil {
		s.cfg.Pinned = *in.Pinned
	}
	if in.ShowAllApps != nil {
		s.cfg.ShowAllApps = *in.ShowAllApps
	}
	if in.DevPassword != nil {
		s.cfg.TV.DevPassword = *in.DevPassword
		s.installer.Password = *in.DevPassword
	}
	if in.Theme != nil {
		s.cfg.Theme = *in.Theme
	}
	if in.YouTube != nil {
		y := &s.cfg.YouTube
		if in.YouTube.APIKey != nil {
			y.APIKey = strings.TrimSpace(*in.YouTube.APIKey)
		}
		if in.YouTube.ClientID != nil {
			y.ClientID = strings.TrimSpace(*in.YouTube.ClientID)
		}
		if in.YouTube.ClientSecret != nil {
			y.ClientSecret = strings.TrimSpace(*in.YouTube.ClientSecret)
		}
		if in.YouTube.Region != nil {
			y.Region = *in.YouTube.Region
		}
		if in.YouTube.Channels != nil {
			y.Channels = *in.YouTube.Channels
		}
	}
	if in.Pinned != nil || in.ShowAllApps != nil {
		s.bus.Publish("data", map[string]any{"kind": "tiles"})
	}
	if err := config.Save(s.cfgPath, s.cfg); err != nil {
		fail(w, 500, "save config: "+err.Error())
		return
	}
	s.handleGetConfig(w, r)
}

// ---- TV ----

func (s *Server) handleTVInfo(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	di, err := s.ecp.DeviceInfo(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, di)
}

func (s *Server) apps(r *http.Request) ([]ecp.App, error) {
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	if time.Since(s.appsAt) < 60*time.Second && s.appsCache != nil {
		return s.appsCache, nil
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	apps, err := s.ecp.Apps(ctx)
	if err != nil {
		return nil, err
	}
	s.appsCache, s.appsAt = apps, time.Now()
	return apps, nil
}

func (s *Server) handleTVApps(w http.ResponseWriter, r *http.Request) {
	apps, err := s.apps(r)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"apps": apps})
}

func (s *Server) handleTVIcon(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	b, ctype, err := s.ecp.Icon(ctx, r.PathValue("id"))
	if err != nil {
		failErr(w, err)
		return
	}
	if ctype == "" {
		ctype = "image/png"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(b)
}

func (s *Server) handleTVActive(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	a, err := s.ecp.ActiveApp(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"app": a.App, "screensaver": a.Screensaver, "is_home": a.IsHome()})
}

func (s *Server) handleTVInputs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"inputs": ecp.Inputs})
}

// Tile is what the Roku channel and web remote render in the rail.
type Tile struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Kind      string `json:"kind"` // input | app | youtube | mirror
	Action    string `json:"action"`
	Icon      string `json:"icon,omitempty"`
	ContentID string `json:"content_id,omitempty"`
}

// handleTVTiles returns inputs plus pinned apps (or every installed app).
// Pinned app labels fall back to the installed name when ECP can list apps.
func (s *Server) handleTVTiles(w http.ResponseWriter, r *http.Request) {
	tiles := []Tile{}
	for _, in := range ecp.Inputs {
		tiles = append(tiles, Tile{ID: in.ID, Label: in.Label, Kind: "input", Action: "/api/v1/tv/input/" + in.ID})
	}
	apps, err := s.apps(r)
	byID := map[string]ecp.App{}
	for _, a := range apps {
		byID[a.ID] = a
	}
	if s.cfg.ShowAllApps && err == nil {
		for _, a := range apps {
			if a.Type != "appl" {
				continue
			}
			tiles = append(tiles, Tile{ID: a.ID, Label: a.Name, Kind: "app", Action: "/api/v1/tv/launch/" + a.ID, Icon: "/api/v1/tv/apps/" + a.ID + "/icon"})
		}
	} else {
		for _, p := range s.cfg.Pinned {
			label := p.Label
			if a, ok := byID[p.ID]; ok && label == "" {
				label = a.Name
			}
			action := "/api/v1/tv/launch/" + p.ID
			if p.ContentID != "" {
				q := url.Values{"contentID": {p.ContentID}, "contentId": {p.ContentID}}
				if p.MediaType != "" {
					q.Set("mediaType", p.MediaType)
				}
				action += "?" + q.Encode()
			}
			tiles = append(tiles, Tile{ID: p.ID, Label: label, Kind: "app", Action: action, Icon: "/api/v1/tv/apps/" + p.ID + "/icon", ContentID: p.ContentID})
		}
	}
	if s.yt != nil && s.yt.Enabled() {
		tiles = append(tiles, Tile{ID: "youtube-browse", Label: "YouTube Browse", Kind: "youtube", Action: "", Icon: "/api/v1/tv/apps/837/icon"})
	}
	for _, n := range s.mirrors.Names() {
		if mi := s.mirrors.Get(n); mi != nil {
			site := mi.Site()
			tiles = append(tiles, Tile{ID: "mirror:" + site.Name, Label: site.Label, Kind: "mirror", Action: site.Name})
		}
	}
	out := map[string]any{"tiles": tiles, "plane": s.planeInfo()}
	if err != nil {
		out["apps_error"] = err.Error()
	}
	writeJSON(w, 200, out)
}

func (s *Server) ok(w http.ResponseWriter, what string) {
	writeJSON(w, 200, map[string]any{"ok": true, "action": what})
}

func (s *Server) handleTVInput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !strings.HasPrefix(id, "tvinput.") {
		id = "tvinput." + id
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	s.wd.Suppress(6 * time.Second)
	if err := s.ecp.Input(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "input "+id)
}

func (s *Server) handleTVLaunch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	params := url.Values{}
	for k, v := range r.URL.Query() {
		if k != "token" {
			params[k] = v
		}
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	s.wd.Suppress(8 * time.Second)
	if err := s.ecp.Launch(ctx, id, params); err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "launch "+id)
}

func (s *Server) handleTVKey(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !ecp.ValidKey(key) {
		fail(w, 400, "unknown key; see /api/openapi.json")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if strings.EqualFold(key, "Home") {
		s.wd.Suppress(0)
	}
	if err := s.ecp.Keypress(ctx, key); err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "key "+key)
}

func (s *Server) handleTVKeydown(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.ecp.Keydown(ctx, r.PathValue("key")); err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "keydown")
}

func (s *Server) handleTVKeyup(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.ecp.Keyup(ctx, r.PathValue("key")); err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "keyup")
}

func (s *Server) key(k string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := s.ctx(r)
		defer cancel()
		if err := s.ecp.Keypress(ctx, k); err != nil {
			failErr(w, err)
			return
		}
		s.ok(w, "key "+k)
	}
}

func (s *Server) handlePowerToggle(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	di, err := s.ecp.DeviceInfo(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	key := "PowerOn"
	if di.PowerMode == "PowerOn" {
		key = "PowerOff"
	}
	if err := s.ecp.Keypress(ctx, key); err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "key "+key)
}

// handleTVHome goes to the Roku home screen and pauses the watchdog for a
// minute so the user can actually use it.
func (s *Server) handleTVHome(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	s.wd.Suppress(60 * time.Second)
	err := s.ecp.Keypress(ctx, "Home")
	if err != nil {
		// Limited mode blocks Home; launching the home app id works instead.
		err = s.ecp.Launch(ctx, "562859", nil)
	}
	if err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "home (watchdog paused 60s)")
}

func (s *Server) handleTVDashboard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.ecp.LaunchDev(ctx); err != nil {
		failErr(w, err)
		return
	}
	s.ok(w, "launch dev")
}

// handleTVText types a string using Lit_ keypresses.
func (s *Server) handleTVText(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	for _, ch := range in.Text {
		if err := s.ecp.Keypress(ctx, "Lit_"+url.QueryEscape(string(ch))); err != nil {
			failErr(w, err)
			return
		}
	}
	s.ok(w, "text")
}

func (s *Server) handleWatchdog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.wd.Status())
}

func (s *Server) handlePatchWatchdog(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled *bool `json:"enabled"`
		DelayMs *int  `json:"delay_ms"`
		PollMs  *int  `json:"poll_ms"`
		PauseS  *int  `json:"pause_s"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Enabled != nil {
		s.wd.SetEnabled(*in.Enabled)
		s.cfg.Watchdog.Enabled = *in.Enabled
	}
	if in.DelayMs != nil && *in.DelayMs >= 200 {
		s.wd.SetDelay(*in.DelayMs)
		s.cfg.Watchdog.DelayMs = *in.DelayMs
	}
	if in.PollMs != nil && *in.PollMs >= 250 {
		s.wd.SetPoll(*in.PollMs)
		s.cfg.Watchdog.PollMs = *in.PollMs
	}
	if in.PauseS != nil {
		s.wd.Suppress(time.Duration(*in.PauseS) * time.Second)
	}
	if err := config.Save(s.cfgPath, s.cfg); err != nil {
		s.log.Warn("save config", "err", err)
	}
	writeJSON(w, 200, s.wd.Status())
}

// ---- channel install ----

func (s *Server) handleChannelZip(w http.ResponseWriter, r *http.Request) {
	zip, err := s.channel()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="nova-channel.zip"`)
	w.Write(zip)
}

func (s *Server) handleTVInstall(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TV.DevPassword == "" {
		fail(w, 400, "dev_password is not set in nova.json (PATCH /api/v1/config with {\"dev_password\":\"...\"})")
		return
	}
	zip, err := s.channel()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	s.wd.Suppress(20 * time.Second)
	res, err := s.installer.Install(ctx, zip)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	if res.OK && r.URL.Query().Get("launch") != "false" {
		time.Sleep(1500 * time.Millisecond)
		_ = s.ecp.LaunchDev(ctx)
	}
	status := 200
	if !res.OK {
		status = 502
	}
	writeJSON(w, status, res)
}

func (s *Server) handleTVUninstall(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	s.wd.SetEnabled(false)
	res, err := s.installer.Delete(ctx)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) handleTVScreenshot(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	b, ctype, err := s.installer.Screenshot(ctx)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	if ctype == "" {
		ctype = "image/jpeg"
	}
	w.Header().Set("Content-Type", ctype)
	w.Write(b)
}
