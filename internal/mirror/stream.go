package mirror

// H.264 streaming of a mirror. Plane mode at 30 fps needs the Roku's
// hardware video decoder, so when ffmpeg is available the page is captured
// with the DevTools screencast (JPEG frames as the page repaints), pushed to
// ffmpeg at a constant rate and encoded with libx264 into 1-second HLS
// segments that the channel plays in a Video node. Without ffmpeg only the
// JPEG frame endpoint exists (a few fps on the TV).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// FindFFmpeg returns the configured ffmpeg when it exists, else one next to
// the executable, on PATH or in the usual Windows spots, else "".
func FindFFmpeg(configured string) string {
	exe := "ffmpeg"
	if runtime.GOOS == "windows" {
		exe = "ffmpeg.exe"
	}
	if configured != "" {
		if _, err := os.Stat(configured); err == nil {
			return configured
		}
		if p, err := exec.LookPath(configured); err == nil {
			return p
		}
	}
	if self, err := os.Executable(); err == nil {
		for _, c := range []string{filepath.Join(filepath.Dir(self), exe), filepath.Join(filepath.Dir(self), "ffmpeg", "bin", exe)} {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		cands := []string{`C:\ffmpeg\bin\ffmpeg.exe`, `C:\ProgramData\chocolatey\bin\ffmpeg.exe`}
		if la := os.Getenv("LocalAppData"); la != "" {
			cands = append(cands, filepath.Join(la, "Microsoft", "WinGet", "Links", "ffmpeg.exe"))
		}
		if up := os.Getenv("UserProfile"); up != "" {
			cands = append(cands, filepath.Join(up, "scoop", "shims", "ffmpeg.exe"))
		}
		if ad := os.Getenv("AppData"); ad != "" {
			m, _ := filepath.Glob(filepath.Join(ad, "Python", "Python3*", "site-packages", "imageio_ffmpeg", "binaries", "ffmpeg-win-*.exe"))
			cands = append(cands, m...)
		}
		for _, c := range cands {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return ""
}

// streamer owns the screencast subscription and the ffmpeg process of one
// browser session.
type streamer struct {
	r      *run
	ffmpeg string
	dir    string // HLS output directory
	fps    int
	width  int
	height int
	kbps   int

	mu       sync.Mutex
	latest   []byte
	latestAt time.Time
	frames   int64 // screencast frames received
	rate     float64
	err      string
	ready    bool // playlist exists
	cancel   context.CancelFunc
	done     chan struct{}
}

func newStreamer(r *run, ffmpeg, dir string) *streamer {
	w := r.spec.StreamWidth
	return &streamer{r: r, ffmpeg: ffmpeg, dir: dir, fps: r.spec.StreamFPS, width: w, height: w * Height / Width, kbps: r.spec.StreamKbps}
}

// start begins the screencast on bctx and the encoder; it returns at once.
func (s *streamer) start(bctx context.Context) {
	ctx, cancel := context.WithCancel(bctx)
	s.cancel = cancel
	s.done = make(chan struct{})
	_ = os.RemoveAll(s.dir)
	_ = os.MkdirAll(s.dir, 0o700)
	go s.captureLoop(ctx)
	go s.encodeLoop(ctx)
}

func (s *streamer) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.done != nil {
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
		}
	}
	_ = os.RemoveAll(s.dir)
}

// alive reports whether screencast frames arrived recently.
func (s *streamer) alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.latestAt.IsZero() && time.Since(s.latestAt) < 10*time.Second
}

// playable reports whether a playlist exists and frames flow.
func (s *streamer) playable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready && s.err == "" && !s.latestAt.IsZero() && time.Since(s.latestAt) < 10*time.Second
}

func (s *streamer) status() (fps float64, frames int64, errText string, playable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ok := s.ready && s.err == "" && !s.latestAt.IsZero() && time.Since(s.latestAt) < 10*time.Second
	return s.rate, s.frames, s.err, ok
}

func (s *streamer) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.err = ""
	} else {
		s.err = err.Error()
	}
}

// captureLoop subscribes to Page.screencastFrame, acks every frame and keeps
// the latest one. Frames arrive only when the page repaints.
func (s *streamer) captureLoop(ctx context.Context) {
	events := chromedp.Events(ctx, page.ScreencastFrame)
	q := int64(80)
	start := chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, page.StartScreencast, page.StartScreencastParams{
			Format: page.StartScreencastFormatJpeg, Quality: &q,
			MaxWidth: int64(s.width), MaxHeight: int64(s.height), EveryNthFrame: 1, MaxFramesInFlight: 2,
		})
		return err
	})
	if err := chromedp.Do(ctx, start); err != nil {
		s.setErr(fmt.Errorf("screencast: %w", err))
		return
	}
	defer func() {
		cctx, c := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer c()
		_ = chromedp.Do(cctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
			_, err := cdp.Call(ctx, t, page.StopScreencast, cdp.Empty{})
			return err
		}))
	}()
	window := time.Now()
	n := 0
	for ev, err := range events {
		if err != nil {
			if ctx.Err() == nil {
				s.setErr(fmt.Errorf("screencast: %w", err))
			}
			return
		}
		sid := ev.SessionID
		go func() {
			actx, c := context.WithTimeout(ctx, 2*time.Second)
			defer c()
			_ = chromedp.Do(actx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
				_, err := cdp.Call(ctx, t, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: sid})
				return err
			}))
		}()
		if len(ev.Data) == 0 {
			continue
		}
		s.mu.Lock()
		s.latest = ev.Data
		s.latestAt = time.Now()
		s.frames++
		n++
		if d := time.Since(window); d >= 2*time.Second {
			s.rate = float64(n) / d.Seconds()
			n, window = 0, time.Now()
		}
		s.mu.Unlock()
		s.r.store(ev.Data) // the JPEG endpoint and the web preview follow the stream
	}
}

// encodeLoop runs ffmpeg (restarting it if it dies) and feeds it the latest
// frame at a constant rate so the output is a steady 30 fps even when the
// page repaints less often.
func (s *streamer) encodeLoop(ctx context.Context) {
	defer close(s.done)
	for ctx.Err() == nil {
		err := s.runFFmpeg(ctx)
		if ctx.Err() != nil {
			return
		}
		s.setErr(err)
		s.r.log.Warn("ffmpeg restarting", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *streamer) runFFmpeg(ctx context.Context) error {
	// Wait for the first frame so ffmpeg sees a real stream from the start.
	for {
		s.mu.Lock()
		have := s.latest != nil
		s.mu.Unlock()
		if have {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
	g := strconv.Itoa(s.fps)
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "image2pipe", "-framerate", g, "-vcodec", "mjpeg", "-i", "pipe:0",
		"-an", "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-pix_fmt", "yuv420p", "-profile:v", "main", "-level", "4.0",
		"-r", g, "-g", g, "-keyint_min", g, "-sc_threshold", "0",
		"-b:v", fmt.Sprintf("%dk", s.kbps), "-maxrate", fmt.Sprintf("%dk", s.kbps), "-bufsize", fmt.Sprintf("%dk", s.kbps),
		"-f", "hls", "-hls_time", "1", "-hls_list_size", "6",
		"-hls_flags", "delete_segments+independent_segments+omit_endlist",
		"-hls_segment_filename", "seg_%05d.ts", "stream.m3u8",
	}
	cmd := exec.CommandContext(ctx, s.ffmpeg, args...)
	cmd.Dir = s.dir
	var errOut tail
	cmd.Stderr = &errOut
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	s.r.log.Info("ffmpeg started", "pid", cmd.Process.Pid, "fps", s.fps, "size", fmt.Sprintf("%dx%d", s.width, s.height), "kbps", s.kbps)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	tick := time.NewTicker(time.Second / time.Duration(s.fps))
	defer tick.Stop()
	readyCheck := time.NewTicker(500 * time.Millisecond)
	defer readyCheck.Stop()
	var last []byte
	pushErr := make(chan error, 1)
	for {
		select {
		case <-ctx.Done():
			_ = stdin.Close()
			select {
			case <-exited:
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
			}
			return nil
		case err := <-exited:
			s.mu.Lock()
			s.ready = false
			s.mu.Unlock()
			return fmt.Errorf("ffmpeg exited: %v: %s", err, strings.TrimSpace(errOut.String()))
		case err := <-pushErr:
			_ = cmd.Process.Kill()
			<-exited
			return fmt.Errorf("ffmpeg stdin: %w: %s", err, strings.TrimSpace(errOut.String()))
		case <-readyCheck.C:
			if _, err := os.Stat(filepath.Join(s.dir, "stream.m3u8")); err == nil {
				s.mu.Lock()
				if !s.ready {
					s.r.log.Info("hls stream ready", "dir", s.dir)
				}
				s.ready = true
				s.err = ""
				s.mu.Unlock()
			}
		case <-tick.C:
			s.mu.Lock()
			fr := s.latest
			s.mu.Unlock()
			if fr == nil {
				continue
			}
			last = fr
			// A slow encoder must not stall the ticker forever: write with a bound.
			done := make(chan error, 1)
			go func(b []byte) { _, err := stdin.Write(b); done <- err }(last)
			select {
			case err := <-done:
				if err != nil && !errors.Is(err, io.ErrClosedPipe) {
					select {
					case pushErr <- err:
					default:
					}
				}
			case <-time.After(2 * time.Second):
				select {
				case pushErr <- errors.New("encoder stalled"):
				default:
				}
			}
		}
	}
}
