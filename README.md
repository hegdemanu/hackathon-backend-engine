# Alert engine

Traders describe market events as rules. The engine checks them on every tick from the Twelve Data WebSocket and on daily candles, and records exactly one alert each time a rule's condition becomes true.

**Live:** https://buoyant-pebble-180.fly.dev (trader UI at `/`, API docs at `/openapi.json`). The organizers' public evals pass against it: `python3 evals/run_evals.py --url https://buoyant-pebble-180.fly.dev` (Levels 1 to 3, including a kill -9 restart with `--save-state` / `--after-restart`).

**Design:** [docs/hld.html](docs/hld.html) is an interactive high-level and low-level design of the engine. Download it and open it in a browser.

**Load tests:** [evals/load](evals/load) holds k6, vegeta and JMeter runs against the live URL. In [RESULTS.md](evals/load/RESULTS.md) every run had 0 errors and exactly one alert per applied tick, including across two outside restarts.

## Run

```bash
export TWELVEDATA_API_KEY=...   # required for live data and backtests
go run . serve                  # :8080, database in ./alertengine.db
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `PORT` | `8080` | HTTP port |
| `DB_PATH` | `alertengine.db` | bbolt database file |
| `TWELVEDATA_API_KEY` | none | Twelve Data key, required for live data; sent in the `Authorization` header |
| `TWELVEDATA_URL` | `https://api.twelvedata.com` | REST base URL (tests point it at a fake) |
| `TWELVEDATA_WS_URL` | `wss://ws.twelvedata.com/v1/quotes/price` | WebSocket price stream |
| `CREDITS_PER_MINUTE` | `600` | Twelve Data budget for the whole engine: the plan's 610 less a margin for clock skew against the provider's minute |
| `INTERACTIVE_CREDITS` | `110` | credits a minute background work leaves for backtests and warm-up |
| `TICK_SHARDS` | `64` | tick worker goroutines |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `ADMIN_PORT` | `9091` | private port for `/metrics` and pprof |
| `PPROF_ENABLED` | `false` | serve `/debug/pprof/` on the admin port |

`GET /openapi.json` describes every endpoint and the full rule schema. Docker: `docker build -t alertengine . && docker run -p 8080:8080 -v $PWD/data:/data -e TWELVEDATA_API_KEY=... alertengine`. `fly.toml` deploys it with a persistent volume.

```bash
go test -race ./...                  # unit tests, incl. all public daily cases on captured candles
golangci-lint run ./...
go run . loadtest --users 200000     # scale test, see below
python3 evals/run_evals.py --url http://localhost:8080
```

## Levels

| Level | State |
| --- | --- |
| 1 Daily | done: price and any API indicator on `1day`, `all`/`any` nested, `backtest` |
| 2 Stream | done: WebSocket prices, one alert per crossing, `/eval/ticks` on the same code path |
| 3 Restart | done: rules, rule state, alerts and EVAL candles are on disk; the stream reconnects in at most 5 s |
| 4 Stream indicators | done: candles from ticks, incremental sma/ema/rsi/macd/bbands/roc, warm-up from `/time_series` (500 candles); an integration test (`go test -tags integration ./app/indicator/`) matches the API within 0.0002% on BTC/USD and EUR/USD, 1min/5min/1h |
| 5 Scale | built: per-symbol index and locks, sharded workers, bounded memory, load test below |
| 6 Fundamentals | done: `field` on any endpoint, compared with values or other fields |
| 7 Daily at scale | done: a worker checks each daily rule once per new closed candle (hourly pass, new rules at once). Each (symbol, operand) is fetched once for every user and refetched only after a candle close. Background work leaves a reserve for backtests, and a 429 waits for the next minute. A fake-API load test checks the budget (see credits below) |
| 8 Earnings and news | built: earnings through `field` (`earnings.earnings.0.surprise_prc`); news rules `{"event": {"type": "news", "match": "..."}}` fire once per press release that reaches the API after the rule was created |
| 9 UI | built: trader UI at `/`, served from the same binary (`app/web`) |

## How rules are found for a tick

The stream keeps one state per symbol: its rules, its candles, its last values, and its own lock. A tick only reads its own symbol's state, so different symbols are evaluated in parallel and the cost of a tick does not depend on the number of users.

Within a symbol, rules that compare the price with a constant (the common case) are kept sorted by that constant. Such a rule can only change state when the price moves across its constant, so a tick from p0 to p1 visits only the constants in [p0, p1]: a binary search plus the rules that can actually fire. Every other rule is checked on every tick of its symbol. A property test checks that the index fires exactly what a full scan fires.

Live ticks go to `TICK_SHARDS` workers by a hash of the symbol, so each symbol's ticks stay in order. The queues are bounded, so a slow disk slows the feed instead of growing memory.

## How duplicate alerts are prevented

A rule fires when its condition goes from false to true, and re-arms only after it has been false. That active flag is stored per (rule, symbol). The alert and the flag are written in **one bbolt transaction**, so after a `kill -9` either both exist or neither does: an alert is never repeated or lost. `crosses_*` compares with the symbol's previous tick or candle; with no previous value it is false.

`POST /eval/ticks` validates the whole request (symbols, prices, timestamps, order against the saved last tick) before applying anything, then applies it and saves the alerts, rule state and candles in one transaction before answering 200. If that save fails, the rules whose alerts were lost are put back to inactive, so the next tick that meets them fires (the live path does the same when the committer fails a write). A real symbol runs on the wall clock, so `/eval/ticks` rejects a tick for one dated more than a minute ahead: otherwise a single far-future tick would make every live tick look out of order.

A news rule fires on items, not on a condition. Each (rule, symbol, release id) it has accounted for is a key in `news_seen`, written in the same transaction as the alert, so a release fires a rule once however often it is polled or the engine restarts. On a rule's first poll of a symbol, releases already out and dated before the rule are recorded as seen without alerting; anything that shows up later fires, even if its datetime is a few minutes before the rule (releases reach the API late).

## How credits are spent

Every REST call costs one credit and goes through one limiter in `internal/twelvedata`:

- **One budget per wall-clock minute**, as Twelve Data counts it: at most `CREDITS_PER_MINUTE` calls.
- **Priorities.** Daily rule passes and news polls are background work and stop at 500 a minute, leaving `INTERACTIVE_CREDITS` (110) for backtests and stream warm-up. A pass over thousands of symbols never makes a trader's backtest wait.
- **429.** If the API still answers 429, the minute is marked as spent and every caller waits for the next minute before retrying.
- **Shared across users.** Responses are cached by endpoint and parameters, and identical concurrent calls share one request. A symbol's candles, each distinct indicator and each fundamentals endpoint are fetched once, whether one rule needs them or every user's rules do. Live checks ask for the same 33 candles as a default backtest, so the two share one call too.
- **Fetched when stale, not on every check.** Daily candles and indicators stay cached until the next daily close (midnight UTC for crypto and forex, 16:00 New York for US stocks, plus 15 minutes for the API to publish the candle), and never longer than 6 hours. Fundamentals stay cached for 20 hours, so they are always less than a day old. Daily rules are rechecked hourly, so an hourly pass between closes costs nothing.
- **No batching.** A comma-separated batch call costs one credit per symbol, so it saves no credits.

Cost, then, depends on instruments, not on users or rules: one credit per symbol plus one per distinct (symbol, indicator) or (symbol, fundamentals endpoint), about twice a day. With 5,000 instruments and two operands each, that is 15,000 credits per close: 30 minutes at 500 a minute, inside the 6-hour window. News is polled every five minutes, one call per symbol with news rules (a new rule's symbols are polled at once; a symbol with more than ten releases since the last poll reads up to three pages). Stream warm-up costs one call per (symbol, interval). The stream itself is WebSocket and costs no REST credits.

`go test -race ./app/daily/ -run TestDailyLoad` proves the budget. It runs the real daily worker for 300 users with 3,000 rules on 2,000 symbols against a fake Twelve Data that refuses calls over 610 a minute, using a fake clock. It checks that:

- no minute goes over budget and no call is refused;
- every (symbol, operand) is fetched once;
- the first pass is spread over the minutes that 500 a minute requires;
- a pass before the next close costs nothing;
- after the midnight close only daily data is refetched;
- every rule fires exactly once.

## Scale

`go run . loadtest` builds an engine in-process, pushes ticks through the same `Submit` path as the WebSocket, and measures. With 1,000,000 rules on 5,000 symbols on a 4-core cloud VM:

| | |
| --- | --- |
| memory | about 940 bytes per rule (900 MiB for 1M rules) |
| throughput | about 395,000 ticks/s at full load (20k users, 2k symbols); grows with cores: 140k at 1, 395k at 4 |
| latency at 5,000 ticks/s | p50 0.2 ms, p99 10 ms, from tick received to alerts saved (1M users, 5k symbols) |
| hot symbol | 10% of all rules on one symbol: p99 8 ms (`--hot-share 0.1`) |
| alert storm | one tick fires 100,000 users' rules: all saved in 0.68 s (`--storm-users 100000`) |
| restart | 1M rules indexed and served 9 s after start (`seed --db x.db --rules 1000000`, then `serve`) |

For a billion users with 5 rules each, the run projects about 4.3 TiB of rule index and, if every symbol ticked once a second, about 1,300 nodes like this one, with symbols sharded across nodes by consistent hashing. Nothing in a node reads another symbol's state, so nodes share nothing and the engine runs unchanged on each one. These are projections from measured numbers, not a billion-user run.

## Symbol search

`GET /symbols?q=apple&kind=stock&limit=10` searches Twelve Data's `/stocks`, `/forex_pairs` and `/cryptocurrencies` lists by ticker and name, and returns symbol, name, exchange, type, kind, country and currency. The trader UI's symbol picker uses it.

- **Loaded once, refreshed daily.** Each list costs one credit, so the catalog costs 3 credits a day, spent as background work through the same limiter. The stock list is about 60 MB of JSON, so it is decoded as a stream, row by row. One instrument is kept per symbol (a stock's US listing, which the bare symbol means at the provider): about 157,000 instruments in 35 MB of heap, loaded in about 7 seconds in the background. A failed refresh keeps the previous catalog and retries in 5 minutes.
- **Lock-free reads.** A refresh builds a new sorted index and swaps it in atomically. A ticker prefix is a binary search (microseconds); a name search is a scan of about 5 ms that only runs when ticker matches leave room in the results.
- **Ranking.** Exact and popular tickers first (`btc` gives `BTC/USD` before the stock `BTC`), then ticker prefixes, then names starting with the query, then names containing it; US listings and USD quotes before others, shorter tickers first. An empty query returns popular symbols.
- **Not a gate.** A rule may use a symbol the catalog does not list, as the provider adds instruments between refreshes and `EVAL:` symbols are never listed.

## How to debug and watch it

Every log line is one JSON object on stdout (`LOG_LEVEL=debug` adds one line per fired alert). HTTP requests carry an `X-Request-ID`: the caller's, or a generated one that is echoed back, and every line logged while serving that request has it as `request_id`.

| Where | What |
| --- | --- |
| `GET /healthz` | liveness, uptime, version, stream symbols and rules. Fly's health check. It ignores dependencies, so a WebSocket blip never restarts the machine |
| `GET /readyz` | 503 unless the store answers and the WebSocket is connected; shows `last_tick_age_seconds` without failing on it (stocks do not tick when markets are closed) |
| `:9091/metrics` | Prometheus metrics, on the private admin port (`ADMIN_PORT`) |
| `:9091/debug/pprof/` | Go profiles, only with `PPROF_ENABLED=true`; `go run . loadtest --pprof-addr localhost:6060` serves them during a load test |

Log lines worth grepping: `websocket connected`, `websocket disconnected, reconnecting` (with session length and retry delay), `websocket subscriptions`, `twelve data credits used up` (a 429, with credits used this minute), `twelve data error`, `persist tick`, `flush`, `panic`. Once a minute `engine stats` sums up the last minute: ticks, alerts, credits spent, 429s, reconnects, store errors, deepest shard queue, WebSocket state, symbols, rules, goroutines.

Main metrics, all prefixed `alertengine_`:

| Metric | Meaning |
| --- | --- |
| `ticks_total{shard}` | ticks processed per shard worker; `rate()` is ticks/s, an uneven spread shows a hot symbol |
| `shard_queue_depth{shard}` | ticks waiting; near 1024 means the disk or evaluator is the bottleneck |
| `tick_eval_seconds` | histogram, tick received to alerts saved |
| `alerts_fired_total` | alerts committed (counted on commit, so a rolled-back batch never counts) |
| `credits_used_this_minute`, `credits_remaining_this_minute`, `credits_per_minute` | the limiter's current minute |
| `credits_spent_total{priority}`, `credit_waits_total{priority}` | credits taken and calls that had to wait, interactive vs background |
| `twelvedata_requests_total{endpoint,outcome}`, `twelvedata_rate_limited_total` | REST calls: ok, error, rate_limited, cache_hit |
| `ws_connected`, `ws_reconnects_total`, `ws_subscribed_symbols`, `last_tick_timestamp_seconds` | market feed health |
| `store_errors_total{op}` | failed bbolt transactions |
| `http_requests_total{method,route,status}`, `http_request_duration_seconds{route}` | API traffic, by route template |
| `uptime_seconds`, `build_info`, `go_*`, `process_*` | uptime, version and Go runtime (goroutines, GC, heap) |

On Fly:

```bash
fly logs -a buoyant-pebble-180                        # live JSON logs
fly logs -a buoyant-pebble-180 | grep '"engine stats"' # one summary a minute
fly proxy 9091 -a buoyant-pebble-180 &                # then:
curl -s localhost:9091/metrics | grep ^alertengine_
curl -s https://buoyant-pebble-180.fly.dev/readyz
```

Fly scrapes `:9091/metrics` (see `[metrics]` in `fly.toml`) into its managed Prometheus; open Metrics in the Fly dashboard, or Grafana at fly-metrics.net, and query for example `sum(rate(alertengine_ticks_total[1m]))`, `histogram_quantile(0.99, rate(alertengine_tick_eval_seconds_bucket[5m]))` or `alertengine_credits_remaining_this_minute`. To profile on Fly, `fly secrets set PPROF_ENABLED=true`, then `go tool pprof http://localhost:9091/debug/pprof/profile` through the proxy.

The tick path pays two atomic adds and one lock-free histogram observe per tick; shard counters are padded to a cache line, and queue depths, symbol counts and credits are read only when Prometheus scrapes. A load test with and without this instrumentation measured the same throughput within run-to-run noise.

## Layout

```
main.go              calls cmd.Execute, nothing else
cmd/                 cobra run modes (serve, loadtest, seed) and env config
app/rule/            rule schema, validation, evaluator, operators, operands, CRUD
app/indicator/       incremental stream indicators
app/stream/          per-symbol state, threshold index, eval ticks, WebSocket feed
app/daily/           daily candles: backtests and the live daily worker
app/news/            news event rules
app/symbol/          symbol catalog and search
app/web/             trader UI, embedded
app/alert/           alert storage and listing
app/health/          /healthz and /readyz probes
internal/twelvedata/ REST client, credit limiter, cache
internal/obs/        metrics registry, request-id logging, stats line, admin listener
```

A new operator is one entry in `operators` (`app/rule/condition.go`). A new operand is one entry in `operandParsers` (`app/rule/operand.go`): snapshots map operand keys to values, so nothing else changes. A new stream indicator is one entry in `constructors` (`app/indicator`).

## Assumptions

- A stock's daily candle counts as closed after 16:00 in the exchange's time zone. Crypto and forex candles close at midnight UTC.
- A multi-line indicator picks its line with `"output"`, the key in the API's `values`; without it the rule uses the first line, `macd` for `macd` and `upper_band` for `bbands`. An unknown `output` is a `400` that lists the lines.
- A rule that mixes stream intervals (`1min`, `5min`, `1h`) with `1day` indicators or `field` is a `400` with a reason: the two halves change on different clocks (every tick vs once a day), so any combined meaning would be a guess. Split it into a stream rule and a daily rule. `price` mixes with either: on the stream it is the tick, in a daily rule the daily close. Price-only rules run on both the stream and backtests.
- A new daily rule is checked against the latest closed candle at once, and fires if its condition is already true there, like a new stream rule on its first tick.
- A backtest reports the days a condition became true: the window starts in the state of the day before it, so a condition that held before the window opened does not fire in it (the organizers' public case F03 expects exactly this). A new live rule, by contrast, fires on its first evaluation if its condition already holds. `EVAL:` symbols have no daily history, so a backtest on one is a `400`.
- A WebSocket price's timestamp is the minute the price belongs to, not the moment of the price (the organizers confirmed this). The moment is when the event arrives, so that is a live tick's time and its alerts' `triggered_at`, and `detected_at - triggered_at` is the engine's real latency. The minute places the price in its candles. An event for an older minute than the newest seen is a correction of a closed candle's close: the engine updates that candle and recomputes its indicators, evaluates no rule on it, and keeps the latest price.
- Indicators change only when a candle closes, so `crosses_above` on an indicator is true only on the tick that closes the candle where it crossed. Values recomputed between ticks (a correction, or a warm-up merging API candles) replace both the last and the previous tick's values, so they never read as a crossing.
- Symbols are trimmed and spelled as the provider spells them, on rules and on `/eval/ticks` alike, so `eur/usd` and `EUR/USD` are one instrument: the catalog's spelling when it lists the symbol in any case (`0xbtc/usd` is `0xBTC/USD`), upper case otherwise. `EVAL:` symbols are kept exactly as sent, as only the caller's ticks define them.
- `EVAL:` symbols are real symbols whose ticks come from `/eval/ticks`. An interval with no ticks makes no candle, for both kinds, as the API makes none for an interval without trades: a real symbol re-fetches the gap from `/time_series`, and an `EVAL:` symbol, which has no API data, just goes on from its last candle. With no warm-up source, an `EVAL:` indicator has no value until it has enough candles, and every comparison with it is false.
