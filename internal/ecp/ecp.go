// Package ecp is a small client for the Roku External Control Protocol
// (ECP) served by every Roku device on TCP 8060.
package ecp

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Client talks to one Roku device.
type Client struct {
	Base string // e.g. http://192.168.0.214:8060
	HTTP *http.Client
}

func New(ip string, port int) *Client {
	return &Client{
		Base: fmt.Sprintf("http://%s:%d", ip, port),
		HTTP: &http.Client{Timeout: 4 * time.Second},
	}
}

// Error is an ECP failure with the HTTP status and body (Roku returns
// plain-text reasons such as "ECP command not allowed in Limited mode.").
type Error struct {
	Status int
	Body   string
	Path   string
}

func (e *Error) Error() string {
	b := strings.TrimSpace(e.Body)
	if b == "" {
		return fmt.Sprintf("ecp %s: HTTP %d", e.Path, e.Status)
	}
	return fmt.Sprintf("ecp %s: HTTP %d: %s", e.Path, e.Status, b)
}

// Limited reports whether the error is Roku's "Limited mode" refusal, which
// means Settings > System > Advanced > Control by mobile apps > Network
// access is not set to Default/Permissive.
func (e *Error) Limited() bool { return strings.Contains(e.Body, "Limited mode") }

func (c *Client) do(ctx context.Context, method, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return body, &Error{Status: resp.StatusCode, Body: string(body), Path: path}
	}
	// Roku returns 200 with a text body for refused queries.
	if method == http.MethodGet && strings.HasPrefix(strings.TrimSpace(string(body)), "ECP command not allowed") {
		return body, &Error{Status: resp.StatusCode, Body: string(body), Path: path}
	}
	return body, nil
}

func (c *Client) get(ctx context.Context, path string, v any) error {
	body, err := c.do(ctx, http.MethodGet, path)
	if err != nil {
		return err
	}
	if v == nil {
		return nil
	}
	return xml.Unmarshal(body, v)
}

func (c *Client) post(ctx context.Context, path string) error {
	_, err := c.do(ctx, http.MethodPost, path)
	return err
}

// ---- types ----

type DeviceInfo struct {
	FriendlyName     string `xml:"friendly-device-name" json:"friendly_name"`
	UserDeviceName   string `xml:"user-device-name" json:"user_device_name"`
	Vendor           string `xml:"vendor-name" json:"vendor"`
	ModelName        string `xml:"model-name" json:"model_name"`
	ModelNumber      string `xml:"model-number" json:"model_number"`
	SerialNumber     string `xml:"serial-number" json:"serial_number"`
	DeviceID         string `xml:"device-id" json:"device_id"`
	SoftwareVersion  string `xml:"software-version" json:"software_version"`
	SoftwareBuild    string `xml:"software-build" json:"software_build"`
	IsTV             bool   `xml:"is-tv" json:"is_tv"`
	UIResolution     string `xml:"ui-resolution" json:"ui_resolution"`
	PowerMode        string `xml:"power-mode" json:"power_mode"`
	ECPSettingMode   string `xml:"ecp-setting-mode" json:"ecp_setting_mode"`
	DeveloperEnabled bool   `xml:"developer-enabled" json:"developer_enabled"`
	TimeZone         string `xml:"time-zone-tz" json:"time_zone"`
	ClockFormat      string `xml:"clock-format" json:"clock_format"`
	Uptime           int    `xml:"uptime" json:"uptime"`
	WiFiMAC          string `xml:"wifi-mac" json:"wifi_mac"`
	EthernetMAC      string `xml:"ethernet-mac" json:"ethernet_mac"`
	NetworkType      string `xml:"network-type" json:"network_type"`
	Language         string `xml:"language" json:"language"`
}

type App struct {
	ID         string `xml:"id,attr" json:"id"`
	Type       string `xml:"type,attr" json:"type"`
	Version    string `xml:"version,attr" json:"version"`
	UILocation string `xml:"ui-location,attr" json:"ui_location,omitempty"`
	Name       string `xml:",chardata" json:"name"`
}

type apps struct {
	Apps []App `xml:"app"`
}

type ActiveApp struct {
	App         App  `xml:"app" json:"app"`
	Screensaver *App `xml:"screensaver" json:"screensaver,omitempty"`
}

// IsHome reports whether the active app is the Roku home screen (or nothing).
// Roku OS 15 reports the home screen as id "native-ui" / "Native UI" with
// ui-location="home"; older builds use type="home" (id 562859) or an empty app
// named "Roku".
func (a ActiveApp) IsHome() bool {
	switch {
	case a.App.UILocation == "home":
		return true
	case a.App.Type == "home", a.App.ID == "", a.App.ID == "native-ui", a.App.ID == "562859":
		return true
	case strings.EqualFold(a.App.Name, "Roku"):
		return true
	}
	return false
}

// ---- queries ----

func (c *Client) DeviceInfo(ctx context.Context) (*DeviceInfo, error) {
	var d DeviceInfo
	if err := c.get(ctx, "/query/device-info", &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (c *Client) Apps(ctx context.Context) ([]App, error) {
	var a apps
	if err := c.get(ctx, "/query/apps", &a); err != nil {
		return nil, err
	}
	for i := range a.Apps {
		a.Apps[i].Name = strings.TrimSpace(a.Apps[i].Name)
	}
	return a.Apps, nil
}

func (c *Client) ActiveApp(ctx context.Context) (*ActiveApp, error) {
	var a ActiveApp
	if err := c.get(ctx, "/query/active-app", &a); err != nil {
		return nil, err
	}
	a.App.Name = strings.TrimSpace(a.App.Name)
	return &a, nil
}

// Icon fetches an app's icon PNG/JPEG bytes.
func (c *Client) Icon(ctx context.Context, appID string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/query/icon/"+url.PathEscape(appID), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, "", &Error{Status: resp.StatusCode, Path: "/query/icon/" + appID}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.Header.Get("Content-Type"), err
}

// ---- commands ----

// Keys that ECP accepts for /keypress.
var Keys = []string{
	"Home", "Rev", "Fwd", "Play", "Select", "Left", "Right", "Down", "Up", "Back",
	"InstantReplay", "Info", "Backspace", "Search", "Enter", "FindRemote",
	"VolumeDown", "VolumeMute", "VolumeUp", "PowerOff", "PowerOn", "Power",
	"ChannelUp", "ChannelDown", "InputTuner", "InputHDMI1", "InputHDMI2",
	"InputHDMI3", "InputHDMI4", "InputAV1",
}

func ValidKey(k string) bool {
	for _, v := range Keys {
		if strings.EqualFold(v, k) {
			return true
		}
	}
	// Lit_<char> keyboard input.
	return strings.HasPrefix(k, "Lit_")
}

func (c *Client) Keypress(ctx context.Context, key string) error {
	return c.post(ctx, "/keypress/"+url.PathEscape(key))
}

func (c *Client) Keydown(ctx context.Context, key string) error {
	return c.post(ctx, "/keydown/"+url.PathEscape(key))
}

func (c *Client) Keyup(ctx context.Context, key string) error {
	return c.post(ctx, "/keyup/"+url.PathEscape(key))
}

// Launch starts an app by id ("12", "dev", "tvinput.hdmi1"). params are
// appended as a query string.
var appIDRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// ValidAppID accepts Roku channel ids ("12", "dev", "tvinput.hdmi1").
func ValidAppID(id string) bool { return appIDRe.MatchString(id) }

// allowedLaunchParams are the only deep-link parameters forwarded to the TV.
var allowedLaunchParams = map[string]bool{"contentid": true, "mediatype": true, "nova": true, "id": true, "source": true, "mirror": true}

// CleanLaunchParams keeps only known deep-link keys with short printable values.
func CleanLaunchParams(params url.Values) url.Values {
	out := url.Values{}
	for k, vs := range params {
		if !allowedLaunchParams[strings.ToLower(k)] {
			continue
		}
		for _, v := range vs {
			if len(v) == 0 || len(v) > 256 || strings.ContainsAny(v, "\r\n\x00") {
				continue
			}
			out.Add(k, v)
		}
	}
	return out
}

func (c *Client) Launch(ctx context.Context, appID string, params url.Values) error {
	if !ValidAppID(appID) {
		return &Error{Status: 400, Body: "invalid app id"}
	}
	p := "/launch/" + url.PathEscape(appID)
	if clean := CleanLaunchParams(params); len(clean) > 0 {
		p += "?" + clean.Encode()
	}
	return c.post(ctx, p)
}

// Inputs the TV knows about, in tile order.
var Inputs = []struct{ ID, Label string }{
	{"tvinput.hdmi1", "HDMI 1"},
	{"tvinput.hdmi2", "HDMI 2"},
	{"tvinput.hdmi3", "HDMI 3"},
	{"tvinput.hdmi4", "HDMI 4"},
	{"tvinput.dtv", "Live TV"},
}

func ValidInput(id string) bool {
	for _, in := range Inputs {
		if in.ID == id {
			return true
		}
	}
	return id == "tvinput.cvbs" || id == "tvinput.av1"
}

func (c *Client) Input(ctx context.Context, id string) error {
	if !ValidInput(id) {
		return fmt.Errorf("unknown input %q", id)
	}
	return c.Launch(ctx, id, nil)
}

func (c *Client) LaunchDev(ctx context.Context) error { return c.Launch(ctx, "dev", nil) }
func (c *Client) PowerOn(ctx context.Context) error   { return c.Keypress(ctx, "PowerOn") }
func (c *Client) PowerOff(ctx context.Context) error  { return c.Keypress(ctx, "PowerOff") }
