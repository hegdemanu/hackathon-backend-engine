package cmd

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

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
}

// Defaults.
const (
	defaultPort             = "8080"
	defaultDBPath           = "alertengine.db"
	defaultRESTURL          = "https://api.twelvedata.com"
	defaultWSURL            = "wss://ws.twelvedata.com/v1/quotes/price"
	defaultCreditsPerMinute = 610 // the whole engine's Twelve Data budget
	// Credits per minute that background work (daily passes, news polls)
	// leaves for backtests and stream warm-up: background gets 500 a minute.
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
	}
	var err error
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
