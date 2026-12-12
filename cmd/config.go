package cmd

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/daily"
	"github.com/hegdemanu/hackathon-backend/app/news"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/app/stream"
)

// buckets are every bbolt bucket the engine uses, created on open, so serve
// and seed always open the same database layout.
var buckets = []string{rule.Bucket, alert.Bucket, stream.StateBucket, stream.SymbolBucket, daily.StateBucket, news.SeenBucket}

// Environment variables the engine reads.
const (
	envPort          = "PORT"
	envDBPath        = "DB_PATH"
	envAPIKey        = "TWELVEDATA_API_KEY"
	envRESTURL       = "TWELVEDATA_URL"
	envWSURL         = "TWELVEDATA_WS_URL"
	envCreditsPerMin = "CREDITS_PER_MINUTE"
	envInteractive   = "INTERACTIVE_CREDITS"
	envTickShards    = "TICK_SHARDS"
	envLogLevel      = "LOG_LEVEL"
	envAdminPort     = "ADMIN_PORT"
	envPprof         = "PPROF_ENABLED"
)

// config is everything serve needs from the environment.
type config struct {
	Port              string
	DBPath            string
	APIKey            string
	RESTURL           string
	WSURL             string
	CreditsPerMinute  int
	InteractiveCredit int
	TickShards        int
	DailyEvery        time.Duration
	DailyConcurrency  int
	NewsEvery         time.Duration
	FlushEvery        time.Duration
	ShutdownTimeout   time.Duration
	ReadHeaderTimeout time.Duration
	AdminPort         string // serves /metrics, and pprof when Pprof is set
	Pprof             bool
	StatsEvery        time.Duration
}

// Defaults.
const (
	defaultPort    = "8080"
	defaultDBPath  = "alertengine.db"
	defaultRESTURL = "https://api.twelvedata.com"
	defaultWSURL   = "wss://ws.twelvedata.com/v1/quotes/price"
	// defaultCreditsPerMinute is the plan's 610 credits a minute less a
	// margin of 10, since our minute window and the provider's can be a
	// little out of step.
	defaultCreditsPerMinute = 600
	// Credits per minute that background work (daily passes, news polls)
	// leaves for backtests and stream warm-up: background gets 490 a minute.
	defaultInteractiveCredits = 110
	defaultShards             = 64
	defaultFlushEvery         = time.Second
	// Daily rules are rechecked hourly: a new candle is seen within an hour
	// of the close, and thousands of symbols stay well inside the credits.
	defaultDailyEvery       = time.Hour
	defaultDailyConcurrency = 8
	// News is polled every five minutes: one credit per symbol with news
	// rules, so 1,000 such symbols cost 200 credits a minute.
	defaultNewsEvery         = 5 * time.Minute
	defaultShutdownTimeout   = 10 * time.Second
	defaultReadHeaderTimeout = 10 * time.Second
	// The admin port is not in fly.toml's http_service, so it is reachable
	// only inside Fly's private network: Fly's metrics scraper, fly proxy.
	defaultAdminPort = "9091"
	// One stats log line a minute: enough to read an incident from fly logs.
	defaultStatsEvery = time.Minute
)

func loadConfig() (config, error) {
	cfg := config{
		Port:              env(envPort, defaultPort),
		DBPath:            env(envDBPath, defaultDBPath),
		APIKey:            env(envAPIKey, ""),
		RESTURL:           env(envRESTURL, defaultRESTURL),
		WSURL:             env(envWSURL, defaultWSURL),
		DailyEvery:        defaultDailyEvery,
		DailyConcurrency:  defaultDailyConcurrency,
		NewsEvery:         defaultNewsEvery,
		FlushEvery:        defaultFlushEvery,
		ShutdownTimeout:   defaultShutdownTimeout,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		AdminPort:         env(envAdminPort, defaultAdminPort),
		StatsEvery:        defaultStatsEvery,
	}
	var err error
	if cfg.Pprof, err = envBool(envPprof); err != nil {
		return cfg, err
	}
	if cfg.CreditsPerMinute, err = envInt(envCreditsPerMin, defaultCreditsPerMinute); err != nil {
		return cfg, err
	}
	if cfg.InteractiveCredit, err = envInt(envInteractive, defaultInteractiveCredits); err != nil {
		return cfg, err
	}
	if cfg.TickShards, err = envInt(envTickShards, defaultShards); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// envBool reads a strconv.ParseBool value; unset is false.
func envBool(key string) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false, got %q", key, v)
	}
	return b, nil
}

func envInt(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", key, v)
	}
	return n, nil
}
