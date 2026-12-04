// Package youtube proxies the YouTube Data API v3 (API key for public data,
// OAuth device flow for the user's subscriptions and liked videos). Results
// deep-link into the Roku YouTube app; nothing is streamed here.
package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"nova/internal/config"
)

type Video struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Channel     string `json:"channel"`
	ChannelID   string `json:"channel_id"`
	Thumb       string `json:"thumb"`
	PublishedAt string `json:"published_at"`
	Description string `json:"description,omitempty"`
	// Launch params for the Roku YouTube app (id 837).
	Launch string `json:"launch"`
}

type Channel struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Thumb string `json:"thumb"`
}

type DeviceAuth struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURL string `json:"verification_url"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	StartedAt       time.Time
}

type Client struct {
	cfg  func() config.YouTube
	save func(refreshToken string) error
	http *http.Client
	base string // API base, overridable in tests

	mu        sync.Mutex
	accessTok string
	accessExp time.Time
	device    *DeviceAuth
}

func New(cfg func() config.YouTube, save func(string) error) *Client {
	return &Client{cfg: cfg, save: save, http: &http.Client{Timeout: 15 * time.Second}, base: "https://www.googleapis.com/youtube/v3/"}
}

type Status struct {
	APIKey     bool   `json:"api_key"`
	OAuth      bool   `json:"oauth"`
	OAuthReady bool   `json:"oauth_ready"` // client id+secret configured
	Pending    bool   `json:"auth_pending"`
	UserCode   string `json:"user_code,omitempty"`
	VerifyURL  string `json:"verification_url,omitempty"`
	Region     string `json:"region"`
}

func (c *Client) Status() Status {
	cfg := c.cfg()
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Status{APIKey: cfg.APIKey != "", OAuth: cfg.RefreshToken != "", OAuthReady: cfg.ClientID != "" && cfg.ClientSecret != "", Region: cfg.Region}
	if c.device != nil && time.Since(c.device.StartedAt) < time.Duration(c.device.ExpiresIn)*time.Second {
		st.Pending, st.UserCode, st.VerifyURL = true, c.device.UserCode, c.device.VerificationURL
	}
	return st
}

func (c *Client) Enabled() bool {
	cfg := c.cfg()
	return cfg.APIKey != "" || cfg.RefreshToken != ""
}

var ErrNotConfigured = errors.New("YouTube is not configured: set youtube.api_key (Setup tab) or sign in with Google")
var ErrNeedOAuth = errors.New("this needs a Google sign-in (Setup > YouTube > Sign in)")

func launchParams(videoID string) string {
	return "contentID=" + url.QueryEscape(videoID) + "&mediaType=video"
}

// ---- transport ----

func (c *Client) accessToken(ctx context.Context) (string, error) {
	cfg := c.cfg()
	if cfg.RefreshToken == "" {
		return "", ErrNeedOAuth
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessTok != "" && time.Now().Before(c.accessExp) {
		return c.accessTok, nil
	}
	form := url.Values{"client_id": {cfg.ClientID}, "client_secret": {cfg.ClientSecret}, "refresh_token": {cfg.RefreshToken}, "grant_type": {"refresh_token"}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tok)
	if tok.AccessToken == "" {
		return "", fmt.Errorf("google token refresh failed: %s %s", tok.Error, tok.ErrorDesc)
	}
	c.accessTok = tok.AccessToken
	c.accessExp = time.Now().Add(time.Duration(tok.ExpiresIn-60) * time.Second)
	return c.accessTok, nil
}

// get calls the Data API. oauth=true forces the user's token.
func (c *Client) get(ctx context.Context, endpoint string, q url.Values, oauth bool, out any) error {
	cfg := c.cfg()
	q.Set("maxResults", firstNonEmpty(q.Get("maxResults"), "25"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if oauth || cfg.APIKey == "" {
		tok, err := c.accessToken(ctx)
		if err != nil {
			if cfg.APIKey == "" && !oauth {
				return ErrNotConfigured
			}
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	} else {
		q.Set("key", cfg.APIKey)
		req.URL.RawQuery = q.Encode()
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		return fmt.Errorf("YouTube API HTTP %d: %s", resp.StatusCode, firstNonEmpty(e.Error.Message, string(body)))
	}
	return json.Unmarshal(body, out)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

type thumbs struct {
	Default struct{ URL string } `json:"default"`
	Medium  struct{ URL string } `json:"medium"`
	High    struct{ URL string } `json:"high"`
}

func (t thumbs) best() string {
	return firstNonEmpty(t.Medium.URL, firstNonEmpty(t.High.URL, t.Default.URL))
}

type snippet struct {
	Title        string `json:"title"`
	Description  string `json:"description"`
	ChannelTitle string `json:"channelTitle"`
	ChannelID    string `json:"channelId"`
	PublishedAt  string `json:"publishedAt"`
	Thumbnails   thumbs `json:"thumbnails"`
	ResourceID   struct {
		VideoID   string `json:"videoId"`
		ChannelID string `json:"channelId"`
	} `json:"resourceId"`
}

// ---- public data ----

func (c *Client) Search(ctx context.Context, query string, max int) ([]Video, error) {
	if !c.Enabled() {
		return nil, ErrNotConfigured
	}
	var res struct {
		Items []struct {
			ID struct {
				VideoID string `json:"videoId"`
			} `json:"id"`
			Snippet snippet `json:"snippet"`
		} `json:"items"`
	}
	q := url.Values{"part": {"snippet"}, "type": {"video"}, "q": {query}, "maxResults": {itoa(max, 25)}, "safeSearch": {"none"}, "regionCode": {c.region()}}
	if err := c.get(ctx, "search", q, false, &res); err != nil {
		return nil, err
	}
	out := []Video{}
	for _, it := range res.Items {
		out = append(out, video(it.ID.VideoID, it.Snippet))
	}
	return out, nil
}

func (c *Client) Popular(ctx context.Context, max int) ([]Video, error) {
	if !c.Enabled() {
		return nil, ErrNotConfigured
	}
	var res struct {
		Items []struct {
			ID      string  `json:"id"`
			Snippet snippet `json:"snippet"`
		} `json:"items"`
	}
	q := url.Values{"part": {"snippet"}, "chart": {"mostPopular"}, "regionCode": {c.region()}, "maxResults": {itoa(max, 25)}}
	if err := c.get(ctx, "videos", q, false, &res); err != nil {
		return nil, err
	}
	out := []Video{}
	for _, it := range res.Items {
		out = append(out, video(it.ID, it.Snippet))
	}
	return out, nil
}

// ChannelUploads lists a channel's newest uploads (1 quota unit).
func (c *Client) ChannelUploads(ctx context.Context, channelID string, max int) ([]Video, error) {
	if !c.Enabled() {
		return nil, ErrNotConfigured
	}
	if !strings.HasPrefix(channelID, "UC") {
		return nil, fmt.Errorf("channel id must start with UC")
	}
	return c.playlist(ctx, "UU"+channelID[2:], max, false)
}

func (c *Client) playlist(ctx context.Context, playlistID string, max int, oauth bool) ([]Video, error) {
	var res struct {
		Items []struct {
			Snippet snippet `json:"snippet"`
		} `json:"items"`
	}
	q := url.Values{"part": {"snippet"}, "playlistId": {playlistID}, "maxResults": {itoa(max, 25)}}
	if err := c.get(ctx, "playlistItems", q, oauth, &res); err != nil {
		return nil, err
	}
	out := []Video{}
	for _, it := range res.Items {
		if it.Snippet.ResourceID.VideoID == "" {
			continue
		}
		out = append(out, video(it.Snippet.ResourceID.VideoID, it.Snippet))
	}
	return out, nil
}

func video(id string, s snippet) Video {
	return Video{ID: id, Title: s.Title, Channel: s.ChannelTitle, ChannelID: s.ChannelID, Thumb: s.Thumbnails.best(), PublishedAt: s.PublishedAt, Description: s.Description, Launch: launchParams(id)}
}

func (c *Client) region() string {
	if r := c.cfg().Region; r != "" {
		return r
	}
	return "US"
}

func itoa(n, def int) string {
	if n <= 0 {
		n = def
	}
	if n > 50 {
		n = 50
	}
	return fmt.Sprint(n)
}

// ---- OAuth-only data ----

func (c *Client) Subscriptions(ctx context.Context, max int) ([]Channel, error) {
	var res struct {
		Items []struct {
			Snippet snippet `json:"snippet"`
		} `json:"items"`
	}
	q := url.Values{"part": {"snippet"}, "mine": {"true"}, "order": {"relevance"}, "maxResults": {itoa(max, 50)}}
	if err := c.get(ctx, "subscriptions", q, true, &res); err != nil {
		return nil, err
	}
	out := []Channel{}
	for _, it := range res.Items {
		out = append(out, Channel{ID: it.Snippet.ResourceID.ChannelID, Title: it.Snippet.Title, Thumb: it.Snippet.Thumbnails.best()})
	}
	return out, nil
}

// Feed merges the newest uploads of the user's top subscriptions.
func (c *Client) Feed(ctx context.Context, channels, perChannel int) ([]Video, error) {
	subs, err := c.Subscriptions(ctx, channels)
	if err != nil {
		return nil, err
	}
	var out []Video
	for i, ch := range subs {
		if i >= channels {
			break
		}
		vids, err := c.playlist(ctx, "UU"+strings.TrimPrefix(ch.ID, "UC"), perChannel, true)
		if err != nil {
			continue
		}
		out = append(out, vids...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PublishedAt > out[j].PublishedAt })
	if out == nil {
		out = []Video{}
	}
	return out, nil
}

// Liked returns the user's liked videos (the Watch Later list is not
// exposed by the Data API since 2016).
func (c *Client) Liked(ctx context.Context, max int) ([]Video, error) {
	return c.playlist(ctx, "LL", max, true)
}

// ---- device flow ----

func (c *Client) StartDeviceAuth(ctx context.Context) (*DeviceAuth, error) {
	cfg := c.cfg()
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("set youtube.client_id and client_secret first (Google Cloud > OAuth client, type 'TVs and Limited Input devices')")
	}
	form := url.Values{"client_id": {cfg.ClientID}, "scope": {"https://www.googleapis.com/auth/youtube.readonly"}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/device/code", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var da DeviceAuth
	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &da); err != nil || da.DeviceCode == "" {
		return nil, fmt.Errorf("device auth failed: %s", strings.TrimSpace(string(body)))
	}
	da.StartedAt = time.Now()
	if da.Interval <= 0 {
		da.Interval = 5
	}
	c.mu.Lock()
	c.device = &da
	c.mu.Unlock()
	return &da, nil
}

// PollDeviceAuth exchanges the device code once; done=true when signed in.
func (c *Client) PollDeviceAuth(ctx context.Context) (done bool, err error) {
	cfg := c.cfg()
	c.mu.Lock()
	da := c.device
	c.mu.Unlock()
	if da == nil {
		return false, errors.New("no sign-in in progress")
	}
	form := url.Values{"client_id": {cfg.ClientID}, "client_secret": {cfg.ClientSecret}, "device_code": {da.DeviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tok)
	switch tok.Error {
	case "authorization_pending", "slow_down":
		return false, nil
	case "":
	default:
		c.mu.Lock()
		c.device = nil
		c.mu.Unlock()
		return false, fmt.Errorf("google sign-in failed: %s", tok.Error)
	}
	if tok.RefreshToken == "" {
		return false, errors.New("google did not return a refresh token")
	}
	c.mu.Lock()
	c.accessTok, c.accessExp, c.device = tok.AccessToken, time.Now().Add(time.Duration(tok.ExpiresIn-60)*time.Second), nil
	c.mu.Unlock()
	return true, c.save(tok.RefreshToken)
}

func (c *Client) SignOut() error {
	c.mu.Lock()
	c.accessTok, c.device = "", nil
	c.mu.Unlock()
	return c.save("")
}
