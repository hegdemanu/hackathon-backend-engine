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
	envEvalToken     = "EVAL_TOKEN"
	envCreditsPerMin = "CREDITS_PER_MINUTE"
	envTickShards    = "TICK_SHARDS"
)

// config is everything serve needs from the environment.
type config struct {
	Port              string
	DBPath            string
	APIKey            string
	RESTURL           string
	WSURL             string
	EvalToken         string
	CreditsPerMinute  int
	TickShards        int
	CacheTTL          time.Duration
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
	defaultShards           = 64
	// Daily data changes once a day; ten minutes keeps backtests cheap
	// without serving a stale close for long after it changes.
	defaultCacheTTL          = 10 * time.Minute
	defaultFlushEvery        = time.Second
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
		EvalToken:         env(envEvalToken, ""),
		CacheTTL:          defaultCacheTTL,
		FlushEvery:        defaultFlushEvery,
		ShutdownTimeout:   defaultShutdownTimeout,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
	}
	var err error
	if cfg.CreditsPerMinute, err = envInt(envCreditsPerMin, defaultCreditsPerMinute); err != nil {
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
