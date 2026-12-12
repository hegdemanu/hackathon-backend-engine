package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/daily"
	"github.com/hegdemanu/hackathon-backend/app/docs"
	"github.com/hegdemanu/hackathon-backend/app/health"
	"github.com/hegdemanu/hackathon-backend/app/news"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/app/stream"
	"github.com/hegdemanu/hackathon-backend/app/symbol"
	"github.com/hegdemanu/hackathon-backend/app/web"
	"github.com/hegdemanu/hackathon-backend/internal/clock"
	"github.com/hegdemanu/hackathon-backend/internal/httpx"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP API, the WebSocket feed and the rule evaluator",
		Long: `Configuration comes from the environment:
  PORT                  HTTP port (default 8080)
  DB_PATH               database file (default alertengine.db)
  TWELVEDATA_API_KEY    Twelve Data key (required for live data)
  TWELVEDATA_URL        REST base URL (default https://api.twelvedata.com)
  TWELVEDATA_WS_URL     WebSocket URL (default wss://ws.twelvedata.com/v1/quotes/price)
  CREDITS_PER_MINUTE    Twelve Data credit budget (default 600, the plan's 610 less a skew margin)
  INTERACTIVE_CREDITS   credits a minute kept for backtests and warm-up (default 110)
  LOG_LEVEL             debug, info, warn or error (default info)
  ADMIN_PORT            private port for /metrics and pprof (default 9091)
  PPROF_ENABLED         serve /debug/pprof/ on the admin port (default false)`,
		RunE: serve,
	})
}

func serve(*cobra.Command, []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(cfg.DBPath, buckets...)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if err := stream.MigrateState(db); err != nil {
		return fmt.Errorf("migrate rule state: %w", err)
	}

	limiter, err := twelvedata.NewLimiter(cfg.CreditsPerMinute, cfg.InteractiveCredit, clock.System{})
	if err != nil {
		return err
	}
	td := twelvedata.NewClient(cfg.RESTURL, cfg.APIKey, limiter, clock.System{})
	alerts, err := alert.NewRepository(db)
	if err != nil {
		return err
	}
	symbols := symbol.NewCatalog()
	rules := rule.NewService(rule.NewRepository(db))
	rules.UseResolver(symbols)
	streamSvc := stream.NewService(db, alerts)
	rules.Subscribe(streamSvc)
	loader := daily.NewLoader(td)
	dailyWorker := daily.NewWorker(loader, daily.NewRepository(db, alerts), cfg.DailyEvery, cfg.DailyConcurrency)
	rules.Subscribe(dailyWorker)
	newsWorker := news.NewWorker(td, news.NewRepository(db, alerts), cfg.NewsEvery, cfg.DailyConcurrency)
	rules.Subscribe(newsWorker)
	if cfg.APIKey != "" {
		streamSvc.UseHistory(ctx, td)
	}
	if err := loadRules(rules, streamSvc); err != nil {
		return err
	}
	// Every background goroutine is joined before the deferred db.Close,
	// so a shutdown never cuts a write short.
	streamSvc.Observe(func(d time.Duration) { obs.TickLatency.Observe(d.Seconds()) })
	streamSvc.Start(ctx, cfg.TickShards, cfg.FlushEvery)
	defer streamSvc.Wait()
	var background sync.WaitGroup
	defer background.Wait()
	defer stop()
	var feed health.Feed // nil interface, not a nil *Feed, when the feed is off
	if cfg.APIKey != "" {
		f := stream.NewFeed(streamSvc, cfg.WSURL, cfg.APIKey)
		feed = f
		background.Go(func() { dailyWorker.Run(ctx) })
		background.Go(func() { newsWorker.Run(ctx) })
		background.Go(func() { f.Run(ctx) })
	} else {
		slog.Warn(envAPIKey + " is not set: no live stream, backtests will fail")
	}
	obs.WatchStream(streamSvc)
	obs.WatchCredits(limiter)
	background.Go(func() { obs.RunReporter(ctx, cfg.StatsEvery) })
	// The reference lists are public, so the catalog loads with or without
	// a key.
	background.Go(func() { symbol.NewWorker(td, symbols).Run(ctx) })

	probes := health.NewController(store.Pinger{DB: db}, streamSvc, feed)
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router(probes, rules, streamSvc, alerts, daily.NewService(loader), symbols),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
	}
	admin := &http.Server{
		Addr:              ":" + cfg.AdminPort,
		Handler:           obs.AdminHandler(cfg.Pprof),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
	}
	errc := make(chan error, 2)
	go func() { errc <- srv.ListenAndServe() }()
	go func() { errc <- admin.ListenAndServe() }()
	slog.Info("listening", "addr", srv.Addr, "admin_addr", admin.Addr, "pprof", cfg.Pprof, "version", obs.Version)
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return errors.Join(srv.Shutdown(shutdown), admin.Shutdown(shutdown))
}

// loadRules rebuilds the stream index from the database at startup.
func loadRules(rules *rule.Service, streamSvc *stream.Service) error {
	if err := streamSvc.PreloadStates(); err != nil {
		return fmt.Errorf("load rule states: %w", err)
	}
	defer streamSvc.DonePreload()
	n, err := rules.Load()
	if err != nil {
		return fmt.Errorf("load rules: %w", err)
	}
	symbols, _ := streamSvc.Stats()
	slog.Info("rules loaded", "rules", n, "stream_symbols", symbols)
	return nil
}

// router builds the HTTP API with an explicit middleware chain.
// RequestID runs first so the logger, metrics and recovery all see the id.
func router(probes *health.Controller, rules *rule.Service, streamSvc *stream.Service, alerts *alert.Repository, bt *daily.Service, symbols *symbol.Catalog) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(httpx.RequestID(), httpx.Logger(), httpx.Metrics(), httpx.Recovery(), httpx.ValidUserID())
	r.NoRoute(httpx.NotFound)
	probes.Register(r)
	docs.Register(r)
	web.Register(r)
	rule.NewController(rules).Register(r)
	alert.NewController(alerts).Register(r)
	daily.NewController(rules, bt).Register(r)
	ticks := stream.NewController(streamSvc)
	ticks.UseResolver(symbols)
	ticks.Register(r)
	symbol.NewController(symbols).Register(r)
	return r
}
