// Nova: a PC-side control server that turns a Roku TV into a custom
// dashboard. Serves the todo/notes API, a web UI, the Roku channel package,
// drives the TV over ECP and runs the home-screen watchdog.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nova/channel"
	"nova/internal/api"
	"nova/internal/config"
	"nova/internal/ecp"
	"nova/internal/logging"
	"nova/internal/store"
	"nova/internal/watchdog"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", config.Path(), "path to nova.json")
	debug := flag.Bool("debug", false, "debug logging")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	if *showVersion {
		fmt.Println("nova", version)
		return
	}

	cfg, created, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	log := logging.Setup(config.Resolve(*cfgPath, cfg.LogDir), *debug)
	if created {
		log.Info("wrote default config", "path", *cfgPath)
	}
	log.Info("nova starting", "version", version, "config", *cfgPath, "tv", cfg.TV.IP, "listen", cfg.Listen)

	st, err := store.Open(config.Resolve(*cfgPath, cfg.DBPath))
	if err != nil {
		log.Error("open database", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	ec := ecp.New(cfg.TV.IP, cfg.TV.ECPPort)
	wd := watchdog.New(ec, log, cfg.Watchdog.Enabled, cfg.Watchdog.PollMs, cfg.Watchdog.DelayMs, cfg.Watchdog.RequirePowerOn)

	serverURL := advertiseURL(cfg.Listen, cfg.TV.IP)
	chanBuilder := func() ([]byte, error) {
		return channel.Build(channel.Options{ServerURL: serverURL, Token: cfg.APIToken, Theme: cfg.Theme, Version: version})
	}

	srv := api.New(cfg, *cfgPath, log, st, ec, wd, chanBuilder, version)
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go wd.Run(ctx)

	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sctx)
	}()

	log.Info("web UI", "url", serverURL, "token", cfg.APIToken)
	if cctx, cancel := context.WithTimeout(ctx, 3*time.Second); true {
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
		cancel()
	}

	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("http", "err", err)
		os.Exit(1)
	}
	log.Info("nova stopped")
}

// advertiseURL picks the LAN address the TV should use to reach this server:
// the local interface that routes to the TV.
func advertiseURL(listen, tvIP string) string {
	_, port, _ := net.SplitHostPort(listen)
	host, _, _ := net.SplitHostPort(listen)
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

var _ = filepath.Join
var _ = strings.TrimSpace
