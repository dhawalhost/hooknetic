package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/dhawalhost/hookento/config"
	"github.com/dhawalhost/hookento/delivery"
	"github.com/dhawalhost/hookento/handlers"
	"github.com/dhawalhost/hookento/license"
	"github.com/dhawalhost/hookento/monitor"
	"github.com/dhawalhost/hookento/repository"
	"github.com/dhawalhost/hookento/routes"
	"github.com/dhawalhost/hookento/utility"
	"github.com/gin-gonic/gin"
)

func main() {
	cmd := run
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "listen":
			cmd = listen
		case "license":
			cmd = licenses
		default:
			fmt.Fprintln(os.Stderr, "usage: hookento            run the service\n       hookento listen     forward events to your machine (-h for options)\n       hookento license    create licence keys for customers who self-host")
			os.Exit(2)
		}
	}
	if err := cmd(); err != nil {
		slog.Error("hookento stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := repository.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer store.DB.Close()
	vault, err := utility.NewVault(cfg.SecretKey)
	if err != nil {
		return err
	}
	lic := license.Load(cfg.LicenseKey)
	if v := lic.View(time.Now()); v.State != "not_needed" && v.State != "active" {
		slog.Warn("licence needs attention; webhooks are still received", "state", v.State, "problem", v.Problem)
	}
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	// Gin's request logger is left out because ingest and confirm URLs contain secrets.
	r.Use(gin.Recovery())
	routes.SetupRoutes(r, &handlers.API{Store: store, Vault: vault, Config: cfg, License: lic})
	srv := &http.Server{Addr: cfg.Addr, Handler: r, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}

	var wg sync.WaitGroup
	wg.Go(func() { delivery.New(store, vault, cfg.PublicURL, cfg.Workers, cfg.AllowPrivate).Run(ctx) })
	wg.Go(func() { monitor.New(store, vault, cfg.PublicURL, cfg.RetentionDays).Run(ctx) })
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("hookento listening", "addr", cfg.Addr)
	select {
	case err = <-failed:
		stop()
	case <-ctx.Done():
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err = srv.Shutdown(c)
	}
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
