// Package app wires the service together. It is the only place that knows every part.
package app

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/dhawalhost/gokit/health"
	"github.com/dhawalhost/gokit/middleware"
	"github.com/dhawalhost/gokit/observability"
	"github.com/dhawalhost/gokit/ratelimit"
	"github.com/dhawalhost/hookento/config"
	"github.com/dhawalhost/hookento/internal/handler"
	"github.com/dhawalhost/hookento/internal/license"
	"github.com/dhawalhost/hookento/internal/provider"
	"github.com/dhawalhost/hookento/internal/repository"
	"github.com/dhawalhost/hookento/internal/security"
	"github.com/dhawalhost/hookento/internal/service"
	"github.com/dhawalhost/hookento/internal/worker"
)

// App is a wired service, ready to serve and run.
type App struct {
	Handler   http.Handler
	Deliverer *worker.Deliverer
	Monitor   *worker.Monitor
	License   *license.Status
}

// New builds the service on an open database whose schema is up to date.
func New(cfg *config.Config, db *pgxpool.Pool, log *zap.Logger) *App {
	store := repository.New(db)
	vault := security.NewVault(cfg.SecretKey)
	lic := license.Load(cfg.LicenseKey)

	issues := service.NewIssues(store)
	sources := service.NewSources(store, vault, issues, cfg.PublicURL, log)
	h := handler.New(handler.Services{
		Sources:   sources,
		Endpoints: service.NewEndpoints(store, vault, cfg.AllowPrivate),
		Events:    service.NewEvents(store, vault, lic),
		Issues:    issues,
		Projects:  service.NewProjects(store, vault, issues, cfg.PublicURL),
		Accounts:  service.NewAccounts(store, service.AccountOptions{PublicURL: cfg.PublicURL, OpenSignup: cfg.OpenSignup, FreeEvents: int64(cfg.FreeEvents)}),
		License:   lic,
	}, cfg.AdminToken, strings.HasPrefix(cfg.PublicURL, "https://"), log)

	ready := health.NewHandler()
	ready.Register("database", store)

	r := chi.NewRouter()
	r.Use(middleware.RequestID(), requestLog(log), middleware.Recovery(log), middleware.SecureHeaders(), observability.Metrics())
	r.Get("/health/live", ready.LiveHandler())
	r.Get("/health/ready", ready.ReadyHandler())
	// Keyed by the connecting address. Behind a proxy that is the proxy, so this is a
	// ceiling on everyone together; the per-account lockout still applies to each person.
	r.Mount("/", h.Router(middleware.RateLimit(middleware.RateLimitConfig{RequestsPerSecond: 10, Burst: 50, Store: ratelimit.NewInMemoryStore(), Logger: log})))

	return &App{
		Handler:   r,
		Deliverer: worker.NewDeliverer(store, issues, vault, worker.SafeClient(cfg.AllowPrivate), cfg.PublicURL, cfg.Workers, log),
		Monitor:   worker.NewMonitor(store, sources, issues, vault, provider.Connectors(), cfg.PublicURL, cfg.RetentionDays, log),
		License:   lic,
	}
}

// Run delivers and monitors until ctx ends and sends in progress have finished.
func (a *App) Run(ctx context.Context) {
	finished := make(chan struct{})
	go func() { defer close(finished); a.Monitor.Run(ctx) }()
	a.Deliverer.Run(ctx)
	<-finished
}

// requestLog records each request by its route, such as /in/{token}. gokit's logger masks
// tokens only when a route matches, so a mistyped address such as /in/<token>/ would be
// logged in full.
func requestLog(log *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := &middleware.StatusRecorder{ResponseWriter: w, Status: http.StatusOK}
			start := time.Now()
			next.ServeHTTP(rec, r)
			route := chi.RouteContext(r.Context()).RoutePattern()
			if strings.HasPrefix(route, "/health") || strings.HasPrefix(route, "/assets") {
				return
			}
			log.Info("request", zap.String("method", r.Method), zap.String("route", route), zap.Int("status", rec.Status),
				zap.Duration("latency", time.Since(start)), zap.String("request_id", middleware.RequestIDFromContext(r.Context())))
		})
	}
}
