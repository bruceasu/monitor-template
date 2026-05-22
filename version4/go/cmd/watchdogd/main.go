package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"watchdogd/internal/api"
	"watchdogd/internal/config"
	"watchdogd/internal/manager"
)

func main() {
	configFile := flag.String("config", "/opt/watchdog/watchdogd.toml", "daemon config file")
	flag.Parse()

	cfg, err := config.LoadDaemon(*configFile)
	if err != nil {
		fmt.Println("load daemon config failed:", err)
		os.Exit(1)
	}

	mgr := manager.New(cfg)
	if err := mgr.Reload(); err != nil {
		fmt.Println("initial reload failed:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go mgr.Run(ctx)

	srv := &http.Server{Addr: cfg.ListenAddr, Handler: api.New(cfg, mgr).Handler()}
	go func() {
		mgr.Log("api listening on " + cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			mgr.Log("api error: " + err.Error())
		}
	}()

	<-ctx.Done()
	_ = srv.Shutdown(context.Background())
}
