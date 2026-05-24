package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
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

	if err := initLog(cfg.LogFile); err != nil {
		fmt.Fprintf(os.Stderr, "init log failed: %v\n", err)
		os.Exit(1)
	}

	m := manager.New(cfg)
	if err := m.Reload(); err != nil {
		log.Printf("initial reload failed: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go m.Loop(ctx)
	go m.PersistLoop()

	go func() {
		mux := http.NewServeMux()
		m.RegisterRoutes(mux)

		log.Printf("watchdogd listening on %s", cfg.ListenAddr)
		if err := http.ListenAndServe(cfg.ListenAddr, mux); err != nil {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
}

func initLog(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	log.SetOutput(io.MultiWriter(os.Stdout, f))
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	return nil
}
