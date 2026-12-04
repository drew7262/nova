package api

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ---- client address ----

// clientIP returns the address to rate-limit and log. Proxy headers
// (cloudflared's CF-Connecting-IP, X-Forwarded-For) are believed only when
// the TCP peer is loopback and security.trust_proxy_headers is on.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.cfg.Security.TrustProxyHeaders && isLoopback(host) {
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			return v
		}
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			if i := strings.IndexByte(v, ','); i > 0 {
				v = v[:i]
			}
			return strings.TrimSpace(v)
		}
	}
	return host
}

// isHTTPS says whether the client reached us over TLS (directly, or through
// a trusted local proxy that says so).
func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s.cfg.Security.TrustProxyHeaders && isLoopback(host) {
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") || r.Header.Get("CF-Visitor") != ""
	}
	return false
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isPrivateLAN is true for RFC 1918 / link-local / loopback addresses.
func isPrivateLAN(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

// ---- failure limiter (login lockout) ----

type failEntry struct {
	times     []time.Time
	lockUntil time.Time
}

// limiter counts authentication failures per key (client IP) and locks the
// key out after too many inside the window.
type limiter struct {
	mu      sync.Mutex
	entries map[string]*failEntry
	max     int
	window  time.Duration
	lockout time.Duration
}

func newLimiter(max int, window, lockout time.Duration) *limiter {
	return &limiter{entries: map[string]*failEntry{}, max: max, window: window, lockout: lockout}
}

// locked reports whether key is currently locked out and for how long.
func (l *limiter) locked(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e == nil {
		return false, 0
	}
	if rem := time.Until(e.lockUntil); rem > 0 {
		return true, rem
	}
	return false, 0
}

// fail records a failure and returns true when that failure caused a lockout.
func (l *limiter) fail(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	e := l.entries[key]
	if e == nil {
		e = &failEntry{}
		l.entries[key] = e
	}
	keep := e.times[:0]
	for _, t := range e.times {
		if now.Sub(t) < l.window {
			keep = append(keep, t)
		}
	}
	e.times = append(keep, now)
	if len(e.times) >= l.max {
		e.lockUntil = now.Add(l.lockout)
		e.times = nil
		l.gc(now)
		return true
	}
	return false
}

// reset clears the record after a success.
func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *limiter) gc(now time.Time) {
	if len(l.entries) < 5000 {
		return
	}
	for k, e := range l.entries {
		if now.After(e.lockUntil) && len(e.times) == 0 {
			delete(l.entries, k)
		}
	}
}

// ---- CSRF ----

// sameOrigin checks that a browser-originated state-changing request came
// from our own origin. Browsers always send Sec-Fetch-Site or Origin on
// cross-site requests, so missing headers on a same-site form post are fine
// only when Referer agrees too.
func sameOrigin(r *http.Request) bool {
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" {
		return sfs == "same-origin" || sfs == "none"
	}
	host := r.Host
	check := func(raw string) (bool, bool) {
		if raw == "" {
			return false, false
		}
		u, err := url.Parse(raw)
		if err != nil {
			return false, true
		}
		return strings.EqualFold(u.Host, host), true
	}
	if ok, present := check(r.Header.Get("Origin")); present {
		return ok
	}
	if ok, present := check(r.Header.Get("Referer")); present {
		return ok
	}
	// No fetch metadata, no Origin, no Referer: not something a browser sends
	// for a cross-site request, but also not provably ours. Reject.
	return false
}

// ---- response headers ----

const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https://i.ytimg.com https://yt3.ggpht.com https://*.ytimg.com https://*.ggpht.com; " +
	"connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"

func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/mcp" {
			h.Set("Content-Security-Policy", csp)
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// noDirListing serves the embedded web files without directory indexes.
func noDirListing(fs http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		fs.ServeHTTP(w, r)
	})
}
