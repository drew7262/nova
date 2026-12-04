// Nova: a PC-side control server that turns a Roku TV into a custom
// dashboard. Serves the todo/notes API, web UI, MCP endpoint and the Roku
// channel package, drives the TV over ECP and runs the home-screen watchdog.
//
//	nova.exe                       run in the console
//	nova.exe service install|uninstall|start|stop|status|run
//	nova.exe user add <name> [role]     (prompts for password; role admin|agent)
//	nova.exe token add <name> [role]    (prints a new API token once)
//	nova.exe -version
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"nova/channel"
	"nova/internal/api"
	"nova/internal/config"
	"nova/internal/ecp"
	"nova/internal/logging"
	"nova/internal/store"
	"nova/internal/svc"
	"nova/internal/update"
	"nova/internal/watchdog"
	"nova/internal/youtube"
)

var version = "dev"

func main() {
	fs := flag.NewFlagSet("nova", flag.ExitOnError)
	cfgPath := fs.String("config", config.Path(), "path to nova.json")
	debug := fs.Bool("debug", false, "debug logging")
	showVersion := fs.Bool("version", false, "print version")
	// Allow flags after the subcommand too.
	args := os.Args[1:]
	var sub []string
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			sub = args[i:]
			args = args[:i]
			break
		}
	}
	_ = fs.Parse(args)
	if *showVersion {
		fmt.Println("nova", version)
		return
	}

	if len(sub) > 0 {
		if err := runSubcommand(sub, *cfgPath); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	if svc.IsService() {
		if err := svc.Run(func(ctx context.Context) error { return run(ctx, *cfgPath, *debug, true) }); err != nil {
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *cfgPath, *debug, false); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func runSubcommand(sub []string, cfgPath string) error {
	switch sub[0] {
	case "service":
		if len(sub) < 2 {
			return errors.New("usage: nova service install|uninstall|start|stop|status|run")
		}
		switch sub[1] {
		case "install":
			if err := svc.Install(); err != nil {
				return err
			}
			fmt.Println("Service", svc.Name, "installed (automatic start, restart on failure). Starting it...")
			if err := svc.Start(); err != nil {
				fmt.Println("start:", err, "- start it with: nova service start")
			}
			return nil
		case "uninstall":
			if err := svc.Uninstall(); err != nil {
				return err
			}
			fmt.Println("Service removed.")
			return nil
		case "start":
			return svc.Start()
		case "stop":
			return svc.Stop()
		case "status":
			fmt.Println(svc.StatusText())
			return nil
		case "run":
			if svc.IsService() {
				return svc.Run(func(ctx context.Context) error { return run(ctx, cfgPath, false, true) })
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return run(ctx, cfgPath, false, false)
		}
		return fmt.Errorf("unknown service command %q", sub[1])
	case "user", "token":
		if len(sub) < 3 || sub[1] != "add" {
			return fmt.Errorf("usage: nova %s add <name> [admin|agent]", sub[0])
		}
		role := store.RoleAgent
		if len(sub) > 3 {
			role = sub[3]
		}
		cfg, _, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		st, err := store.Open(config.Resolve(cfgPath, cfg.DBPath))
		if err != nil {
			return err
		}
		defer st.Close()
		ctx := context.Background()
		if sub[0] == "token" {
			t, plain, err := st.CreateToken(ctx, sub[2], role)
			if err != nil {
				return err
			}
			fmt.Printf("Token %q (%s) created. Value (shown once):\n%s\n", t.Name, t.Role, plain)
			return nil
		}
		fmt.Printf("Password for %s: ", sub[2])
		pw, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		pw = strings.TrimRight(pw, "\r\n")
		u, err := st.CreateUser(ctx, sub[2], pw, role)
		if err != nil {
			return err
		}
		fmt.Printf("User %q (%s) created. Log in at the web UI.\n", u.Username, u.Role)
		return nil
	}
	return fmt.Errorf("unknown command %q", sub[0])
}

// run starts everything and blocks until ctx is cancelled.
func run(ctx context.Context, cfgPath string, debug, asService bool) error {
	cfg, created, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	log := logging.Setup(config.Resolve(cfgPath, cfg.LogDir), debug)
	justUpdated, rolledBack := update.Boot(log, version)
	if created {
		log.Info("wrote default config", "path", cfgPath)
	}
	log.Info("nova starting", "version", version, "config", cfgPath, "tv", cfg.TV.IP, "listen", cfg.Listen, "service", asService, "just_updated", justUpdated)
	if rolledBack != "" {
		log.Warn("a previous update was rolled back", "failed_version", rolledBack)
	}

	st, err := store.Open(config.Resolve(cfgPath, cfg.DBPath))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	ec := ecp.New(cfg.TV.IP, cfg.TV.ECPPort)
	wd := watchdog.New(ec, log, cfg.Watchdog.Enabled, cfg.Watchdog.PollMs, cfg.Watchdog.DelayMs, cfg.Watchdog.RequirePowerOn)

	// First run: an admin account with a one-time password, printed once.
	if n, err := st.CountUsers(ctx); err == nil && n == 0 {
		pw := config.RandomToken()
		if _, err := st.CreateBootstrapAdmin(ctx, "admin", pw); err == nil {
			fmt.Printf("\n  First run: web sign-in created.\n  username: admin\n  password: %s   (you must change it at first login)\n  API token (admin): %s   (nova.json: api_token)\n\n", pw, cfg.APIToken)
			log.Warn("bootstrap admin user created; password printed to the console once")
		}
	}

	serverURL := advertiseURL(cfg.Listen, cfg.TV.IP)
	// The Roku channel gets its own agent-role token, never the admin one.
	channelToken := func() string {
		if cfg.ChannelToken != "" {
			if _, err := st.LookupToken(ctx, cfg.ChannelToken); err == nil {
				return cfg.ChannelToken
			}
		}
		_, plain, err := st.CreateToken(ctx, "roku-channel", store.RoleAgent)
		if err != nil {
			log.Error("mint channel token", "err", err)
			return ""
		}
		cfg.ChannelToken = plain
		if err := config.Save(cfgPath, cfg); err != nil {
			log.Error("save config", "err", err)
		}
		log.Info("minted a new agent token for the Roku channel")
		return plain
	}
	chanBuilder := func() ([]byte, error) {
		return channel.Build(channel.Options{ServerURL: serverURL, Token: channelToken(), Theme: cfg.Theme, Version: version})
	}

	var httpSrv *http.Server
	upd := update.New(update.Config{
		Repo: cfg.Update.Repo, Token: cfg.Update.Token, Auto: cfg.Update.Auto,
		CheckInterval: time.Duration(cfg.Update.CheckIntervalH) * time.Hour,
		QuietHours:    cfg.Update.QuietHours, Current: version, IsService: asService,
		Shutdown: func() {
			if httpSrv != nil {
				sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = httpSrv.Shutdown(sctx)
			}
		},
	}, log)

	var srv *api.Server
	yt := youtube.New(func() config.YouTube { return srv.Config().YouTube }, func(refresh string) error {
		c := srv.Config()
		c.YouTube.RefreshToken = refresh
		return config.Save(cfgPath, c)
	})

	srv = api.New(api.Options{Config: cfg, CfgPath: cfgPath, Log: log, Store: st, ECP: ec, Watchdog: wd, Channel: chanBuilder, Version: version, Updater: upd, YouTube: yt})
	upd.OnUpdated = func() {
		// Give the TV a moment, then push the channel that matches this build.
		time.Sleep(10 * time.Second)
		ictx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if res, err := srv.InstallChannel(ictx); err != nil {
			log.Warn("post-update channel install failed", "err", err)
		} else {
			log.Info("post-update channel install", "ok", res.OK, "msg", res.Message)
		}
		_, _ = srv.Notify(ictx, store.NotificationInput{Kind: "notification", Title: "Nova updated", Body: "Now running version " + version, Level: "info", Source: "nova"})
	}

	httpSrv = &http.Server{
		Addr: cfg.Listen, Handler: srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 120 * time.Second, MaxHeaderBytes: 64 << 10,
		// No WriteTimeout: SSE and long-poll responses stay open on purpose.
	}
	defer srv.Close() // plane-mode mirror browsers

	go wd.Run(ctx)
	go srv.Engine().RunScheduler(ctx)
	go upd.Run(ctx)
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sctx)
	}()

	log.Info("web UI", "url", serverURL, "mcp", serverURL+"/mcp", "api_token", "see nova.json")
	probeTV := func() {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if di, err := ec.DeviceInfo(cctx); err != nil {
			log.Warn("TV not reachable yet", "err", err)
		} else {
			log.Info("TV", "name", di.UserDeviceName, "model", di.Vendor+" "+di.ModelName, "os", di.SoftwareVersion, "ecp_mode", di.ECPSettingMode, "dev_mode", di.DeveloperEnabled, "power", di.PowerMode)
			if di.ECPSettingMode == "limited" {
				log.Warn("TV ECP is in Limited mode: app list and navigation keys are blocked. Set Settings > System > Advanced system settings > Control by mobile apps > Network access = Default")
			}
			if !di.DeveloperEnabled {
				log.Warn("TV developer mode is off: the channel cannot be installed until it is enabled (Home x3, Up x2, Right, Left, Right, Left, Right)")
			}
		}
	}
	probeTV()

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Listen, err)
	}
	// Listening means we are healthy from the updater's point of view.
	upd.Healthy()
	if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http: %w", err)
	}
	log.Info("nova stopped")
	return nil
}

// advertiseURL picks the LAN address the TV should use to reach this server:
// the local interface that routes to the TV.
func advertiseURL(listen, tvIP string) string {
	host, port, _ := net.SplitHostPort(listen)
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
		conn, err := net.DialTimeout("udp", net.JoinHostPort(tvIP, "8060"), time.Second)
		if err == nil {
			host = conn.LocalAddr().(*net.UDPAddr).IP.String()
			conn.Close()
		}
	}
	return "http://" + net.JoinHostPort(host, port)
}
