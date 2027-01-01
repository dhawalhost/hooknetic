// Command server runs Hookento.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/dhawalhost/gokit/logger"
	"github.com/dhawalhost/gokit/observability"
	"github.com/dhawalhost/gokit/server"
	"github.com/dhawalhost/hookento/config"
	"github.com/dhawalhost/hookento/internal/app"
	"github.com/dhawalhost/hookento/internal/repository"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "hookento stopped:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log, err := logger.New(cfg.Log.Level, cfg.Log.Development)
	if err != nil {
		return err
	}
	logger.SetGlobal(log)
	defer log.Sync() //nolint:errcheck // nothing useful to do about it on the way out

	db, err := openDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	observability.InitMetrics("hookento")
	if cfg.Telemetry.Enabled {
		flush, err := observability.InitTracer(ctx, cfg.Telemetry)
		if err != nil {
			return err
		}
		defer flush(context.WithoutCancel(ctx)) //nolint:errcheck // best effort on the way out
	}

	a := app.New(cfg, db, log)
	if v := a.License.View(time.Now()); v.State != "not_needed" && v.State != "active" {
		log.Warn("licence needs attention; webhooks are still received", zap.String("state", v.State), zap.String("problem", v.Problem))
	}

	var wg sync.WaitGroup
	wg.Go(func() { a.Run(ctx) })
	if cfg.MetricsAddr != "" {
		m := server.New(server.WithAddr(cfg.MetricsAddr))
		m.Mount("/metrics", observability.MetricsHandler())
		wg.Go(func() {
			if err := m.Run(ctx); err != nil {
				log.Error("metrics server", zap.Error(err))
			}
		})
	}
	srv := server.New(server.WithAddr(cfg.Server.Addr), server.WithReadTimeout(cfg.Server.ReadTimeout), server.WithWriteTimeout(cfg.Server.WriteTimeout),
		server.WithIdleTimeout(cfg.Server.IdleTimeout), server.WithShutdownTimeout(cfg.Server.ShutdownTimeout))
	srv.Mount("/", a.Handler)
	log.Info("hookento listening", zap.String("addr", cfg.Server.Addr))
	err = srv.Run(ctx)
	stop()
	wg.Wait()
	return err
}

func openDB(ctx context.Context, cfg *config.Config) (*pgxpool.Pool, error) {
	pc, err := pgxpool.ParseConfig(cfg.Database.DSN)
	if err != nil {
		return nil, err
	}
	pc.MaxConns = int32(min(cfg.Database.MaxOpenConns, 1000)) //nolint:gosec // bounded
	pc.MaxConnLifetime = cfg.Database.ConnMaxLifetime
	db, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, err
	}
	if err := repository.Migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
