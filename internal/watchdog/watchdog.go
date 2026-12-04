// Package watchdog relaunches the sideloaded dev channel whenever the Roku
// home screen is active for longer than the configured delay.
package watchdog

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"nova/internal/ecp"
)

type Status struct {
	Enabled       bool      `json:"enabled"`
	Paused        bool      `json:"paused"`
	PollMs        int       `json:"poll_ms"`
	DelayMs       int       `json:"delay_ms"`
	LastActiveApp string    `json:"last_active_app"`
	LastActiveID  string    `json:"last_active_id"`
	HomeSince     time.Time `json:"home_since,omitempty"`
	LastRelaunch  time.Time `json:"last_relaunch,omitempty"`
	RelaunchCount int64     `json:"relaunch_count"`
	LastError     string    `json:"last_error,omitempty"`
	Reachable     bool      `json:"reachable"`
	PowerMode     string    `json:"power_mode"`
}

type Watchdog struct {
	ecp            *ecp.Client
	log            *slog.Logger
	enabled        atomic.Bool
	paused         atomic.Bool
	pollMs         atomic.Int64
	delayMs        atomic.Int64
	requirePowerOn bool
	mu             sync.Mutex
	st             Status
	relaunchCount  atomic.Int64
	// PauseUntil lets API callers suppress relaunches briefly (e.g. after
	// deliberately launching another app from the dashboard).
	pauseUntil atomic.Int64
	wake       chan struct{}
}

func New(c *ecp.Client, log *slog.Logger, enabled bool, pollMs, delayMs int, requirePowerOn bool) *Watchdog {
	w := &Watchdog{ecp: c, log: log, requirePowerOn: requirePowerOn, wake: make(chan struct{}, 1)}
	w.enabled.Store(enabled)
	w.pollMs.Store(int64(pollMs))
	w.delayMs.Store(int64(delayMs))
	return w
}

func (w *Watchdog) SetEnabled(b bool) {
	w.enabled.Store(b)
	select {
	case w.wake <- struct{}{}:
	default:
	}
}
func (w *Watchdog) Enabled() bool   { return w.enabled.Load() }
func (w *Watchdog) SetDelay(ms int) { w.delayMs.Store(int64(ms)) }
func (w *Watchdog) SetPoll(ms int)  { w.pollMs.Store(int64(ms)) }

// Suppress stops relaunches for d. Used when the dashboard itself launches
// something that passes through the home screen.
func (w *Watchdog) Suppress(d time.Duration) {
	w.pauseUntil.Store(time.Now().Add(d).UnixNano())
}

func (w *Watchdog) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := w.st
	st.Enabled = w.enabled.Load()
	st.Paused = time.Now().UnixNano() < w.pauseUntil.Load()
	st.PollMs = int(w.pollMs.Load())
	st.DelayMs = int(w.delayMs.Load())
	st.RelaunchCount = w.relaunchCount.Load()
	return st
}

// Run blocks until ctx is done.
func (w *Watchdog) Run(ctx context.Context) {
	var homeSince time.Time
	var powerCheck time.Time
	var backoffUntil time.Time
	powerOn := true
	for {
		poll := time.Duration(w.pollMs.Load()) * time.Millisecond
		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
		case <-w.wake:
		}
		if !w.enabled.Load() {
			homeSince = time.Time{}
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		active, err := w.ecp.ActiveApp(cctx)
		cancel()
		w.mu.Lock()
		if err != nil {
			w.st.Reachable = false
			w.st.LastError = err.Error()
			w.mu.Unlock()
			homeSince = time.Time{}
			continue
		}
		w.st.Reachable = true
		w.st.LastError = ""
		w.st.LastActiveApp = active.App.Name
		w.st.LastActiveID = active.App.ID
		w.mu.Unlock()

		if !active.IsHome() {
			homeSince = time.Time{}
			w.setHomeSince(homeSince)
			continue
		}
		// Home is showing. Check power state every few seconds (device-info
		// is heavier than active-app).
		if w.requirePowerOn && time.Since(powerCheck) > 5*time.Second {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			di, err := w.ecp.DeviceInfo(cctx)
			cancel()
			powerCheck = time.Now()
			if err == nil {
				powerOn = di.PowerMode == "PowerOn"
				w.mu.Lock()
				w.st.PowerMode = di.PowerMode
				w.mu.Unlock()
			}
		}
		if homeSince.IsZero() {
			homeSince = time.Now()
			w.setHomeSince(homeSince)
		}
		if time.Now().UnixNano() < w.pauseUntil.Load() {
			continue
		}
		if w.requirePowerOn && !powerOn {
			continue
		}
		if time.Since(homeSince) < time.Duration(w.delayMs.Load())*time.Millisecond || time.Now().Before(backoffUntil) {
			continue
		}
		cctx, cancel = context.WithTimeout(ctx, 4*time.Second)
		err = w.ecp.LaunchDev(cctx)
		cancel()
		w.mu.Lock()
		if err != nil {
			w.st.LastError = "launch dev: " + err.Error()
			var ee *ecp.Error
			if errors.As(err, &ee) && ee.Status == 404 {
				w.st.LastError = "dev channel is not installed (launch/dev returned 404); install it from the web UI"
				backoffUntil = time.Now().Add(30 * time.Second)
			} else {
				backoffUntil = time.Now().Add(10 * time.Second)
			}
			w.log.Warn("watchdog: launch dev failed", "err", err, "retry_in", time.Until(backoffUntil).Round(time.Second))
		} else {
			w.st.LastRelaunch = time.Now()
			w.relaunchCount.Add(1)
			w.log.Info("watchdog: relaunched dev channel", "home_for", time.Since(homeSince).Round(time.Millisecond))
		}
		w.mu.Unlock()
		// Back off so a failing launch doesn't hammer the TV.
		homeSince = time.Now()
	}
}

func (w *Watchdog) setHomeSince(t time.Time) {
	w.mu.Lock()
	w.st.HomeSince = t
	w.mu.Unlock()
}
