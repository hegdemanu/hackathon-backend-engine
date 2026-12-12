package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/signal"
	"syscall"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/backtest"
	"github.com/hegdemanu/hackathon-backend/app/docs"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/app/stream"
	"github.com/hegdemanu/hackathon-backend/internal/httpx"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	"github.com/hegdemanu/hackathon-backend/internal/twelvedata"
	"github.com/gin-gonic/gin"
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
  EVAL_TOKEN            Bearer token for POST /eval/ticks
  CREDITS_PER_MINUTE    Twelve Data credit budget (default 610)`,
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

	db, err := store.Open(cfg.DBPath, rule.Bucket, alert.Bucket, stream.StateBucket, stream.SymbolBucket)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	td := twelvedata.NewClient(cfg.RESTURL, cfg.APIKey, twelvedata.NewLimiter(cfg.CreditsPerMinute), cfg.CacheTTL)
	rules := rule.NewService(rule.NewRepository(db))
	streamSvc := stream.NewService(db)
	rules.Subscribe(streamSvc)
	if cfg.APIKey != "" {
		streamSvc.UseHistory(ctx, td)
	}
	if err := loadRules(rules, streamSvc); err != nil {
		return err
	}
	streamSvc.StartWorkers(ctx, cfg.TickShards)
	go streamSvc.RunFlusher(ctx, cfg.FlushEvery)
	if cfg.APIKey != "" {
		go stream.NewFeed(streamSvc, cfg.WSURL, cfg.APIKey).Run(ctx)
	} else {
		slog.Warn(envAPIKey + " is not set: no live stream, backtests will fail")
	}
	if cfg.EvalToken == "" {
		slog.Warn(envEvalToken + " is not set: POST /eval/ticks rejects every request")
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router(rules, streamSvc, alert.NewRepository(db), backtest.NewService(td), cfg.EvalToken),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", srv.Addr)
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdown)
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
func router(rules *rule.Service, streamSvc *stream.Service, alerts *alert.Repository, bt *backtest.Service, evalToken string) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(httpx.Recovery(), httpx.Logger())
	r.NoRoute(httpx.NotFound)
	r.GET("/healthz", func(c *gin.Context) {
		symbols, n := streamSvc.Stats()
		c.JSON(http.StatusOK, gin.H{"status": "ok", "stream_symbols": symbols, "stream_rules": n})
	})
	docs.Register(r)
	rule.NewController(rules).Register(r)
	alert.NewController(alerts).Register(r)
	backtest.NewController(rules, bt).Register(r)
	stream.NewController(streamSvc, evalToken).Register(r)
	return r
}
