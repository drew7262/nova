package api

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"nova/internal/store"
)

// Server implements scripts.Host so sandboxed scripts and MCP tools share
// one code path with the REST handlers.

func (s *Server) Notify(ctx context.Context, in store.NotificationInput) (*store.Notification, error) {
	return s.deliver(ctx, in)
}

func (s *Server) TVLaunch(ctx context.Context, appID, contentID, mediaType string) error {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return fmt.Errorf("app id is required")
	}
	if strings.HasPrefix(appID, "tvinput.") {
		return s.TVInput(ctx, appID)
	}
	params := url.Values{}
	if contentID != "" {
		params.Set("contentID", contentID)
		params.Set("contentId", contentID)
	}
	if mediaType != "" {
		params.Set("mediaType", mediaType)
	}
	s.wd.Suppress(8 * time.Second)
	return s.ecp.Launch(ctx, appID, params)
}

func (s *Server) TVInput(ctx context.Context, name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "live", "livetv", "tv", "dtv", "antenna":
		name = "tvinput.dtv"
	case "av", "cvbs":
		name = "tvinput.cvbs"
	}
	if !strings.HasPrefix(name, "tvinput.") {
		name = "tvinput." + name
	}
	s.wd.Suppress(6 * time.Second)
	return s.ecp.Input(ctx, name)
}

func (s *Server) TVKey(ctx context.Context, key string) error {
	if strings.EqualFold(key, "Home") {
		s.wd.Suppress(60 * time.Second)
	}
	return s.ecp.Keypress(ctx, key)
}

// TVPower sets "on", "off" or "toggle" and returns the resulting state.
func (s *Server) TVPower(ctx context.Context, state string) (string, error) {
	key := ""
	switch state {
	case "on", "poweron", "true":
		key = "PowerOn"
	case "off", "poweroff", "false", "standby":
		key = "PowerOff"
	case "", "toggle":
		di, err := s.ecp.DeviceInfo(ctx)
		if err != nil {
			return "", err
		}
		key = "PowerOn"
		if di.PowerMode == "PowerOn" {
			key = "PowerOff"
		}
	default:
		return "", fmt.Errorf("power: use on, off or toggle")
	}
	if err := s.ecp.Keypress(ctx, key); err != nil {
		return "", err
	}
	if key == "PowerOn" {
		return "PowerOn", nil
	}
	return "PowerOff", nil
}

func (s *Server) TVStatus(ctx context.Context) (map[string]any, error) {
	di, err := s.ecp.DeviceInfo(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"name": di.UserDeviceName, "power_mode": di.PowerMode, "model": di.Vendor + " " + di.ModelName, "software": di.SoftwareVersion}
	if a, err := s.ecp.ActiveApp(ctx); err == nil {
		out["active_app"] = a.App.Name
		out["active_app_id"] = a.App.ID
		out["is_home"] = a.IsHome()
		out["dashboard_in_front"] = a.App.ID == "dev"
	}
	out["watchdog"] = s.wd.Status()
	return out, nil
}

func (s *Server) SidecardSet(ctx context.Context, sc store.Sidecard) error {
	if _, err := s.store.PutSidecard(ctx, sc); err != nil {
		return err
	}
	p, err := s.sidecardPayload(ctx)
	if err != nil {
		return err
	}
	s.bus.Publish("sidecard", p)
	return nil
}

func (s *Server) SidecardAppend(ctx context.Context, title, body, accent string) error {
	if _, err := s.store.AddSidecardEntry(ctx, title, body, accent, s.cfg.Sidecard.MaxEntries); err != nil {
		return err
	}
	p, err := s.sidecardPayload(ctx)
	if err != nil {
		return err
	}
	s.bus.Publish("sidecard", p)
	return nil
}

func (s *Server) DataChanged(kind string) {
	s.bus.Publish("data", map[string]any{"kind": kind})
}
