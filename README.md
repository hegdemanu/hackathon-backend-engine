# Alert engine

Traders describe market events as rules. The engine checks them on every tick from the Twelve Data WebSocket and on daily candles, and records exactly one alert each time a rule's condition becomes true.

## Run

```bash
export TWELVEDATA_API_KEY=...   # required for live data and backtests
go run . serve                  # :8080, database in ./alertengine.db
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `PORT` | `8080` | HTTP port |
| `DB_PATH` | `alertengine.db` | bbolt database file |
| `CREDITS_PER_MINUTE` | `610` | Twelve Data budget for the whole engine |
| `TICK_SHARDS` | `64` | tick worker goroutines |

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
| 7 Daily at scale | built: a worker checks each daily rule once per new closed candle (hourly pass, new rules at once); one cached call per symbol and operand serves every rule; all calls share the credit limiter |
| 8 Earnings and news | built: earnings through `field` (`earnings.earnings.0.surprise_prc`); news rules `{"event": {"type": "news", "match": "..."}}` fire once per press release that reaches the API after the rule was created |
| 9 UI | built: trader UI at `/`, served from the same binary (`app/web`) |

## How rules are found for a tick

The stream keeps one state per symbol: its rules, its candles, its last values, and its own lock. A tick only reads its own symbol's state, so different symbols are evaluated in parallel and the cost of a tick does not depend on the number of users.

Within a symbol, rules that compare the price with a constant (the common case) are kept sorted by that constant. Such a rule can only change state when the price moves across its constant, so a tick from p0 to p1 visits only the constants in [p0, p1]: a binary search plus the rules that can actually fire. Every other rule is checked on every tick of its symbol. A property test checks that the index fires exactly what a full scan fires.

Live ticks go to `TICK_SHARDS` workers by a hash of the symbol, so each symbol's ticks stay in order. The queues are bounded, so a slow disk slows the feed instead of growing memory.

## How duplicate alerts are prevented

A rule fires when its condition goes from false to true, and re-arms only after it has been false. That active flag is stored per (rule, symbol). The alert and the flag are written in **one bbolt transaction**, so after a `kill -9` either both exist or neither does: an alert is never repeated or lost. `crosses_*` compares with the symbol's previous tick or candle; with no previous value it is false.

`POST /eval/ticks` validates the whole request (symbols, prices, timestamps, order against the saved last tick) before applying anything, then applies it and saves the alerts, rule state and candles in one transaction before answering 200.

A news rule fires on items, not on a condition. Each (rule, symbol, release id) it has accounted for is a key in `news_seen`, written in the same transaction as the alert, so a release fires a rule once however often it is polled or the engine restarts. On a rule's first poll of a symbol, releases already out and dated before the rule are recorded as seen without alerting; anything that shows up later fires, even if its datetime is a few minutes before the rule (releases reach the API late).

## How credits are spent

All REST calls go through one limiter of `CREDITS_PER_MINUTE` per wall-clock minute. On a 429 the limiter marks the minute as spent and every caller waits for the next minute. Responses are cached for ten minutes and concurrent identical requests share one call, so many rules on the same symbol cost one credit. A backtest or a daily check costs, per symbol, one `time_series` call, one call per distinct indicator and one per fundamentals endpoint, shared by every rule on that symbol. Daily rules are rechecked hourly; news is polled every five minutes, one call per symbol with news rules (a new rule's symbols are polled at once; a symbol with more than ten releases since the last poll reads up to three pages). Stream warm-up costs one call per (symbol, interval). The stream itself is WebSocket and costs no REST credits.

## Scale

`go run . loadtest` builds an engine in-process, pushes ticks through the same `Submit` path as the WebSocket, and measures. With 1,000,000 rules on 5,000 symbols on a 4-core cloud VM:

| | |
| --- | --- |
| memory | about 940 bytes per rule (900 MiB for 1M rules) |
| throughput | about 18,000 ticks/s at full load (200 rules per symbol) |
| latency at 4,000 ticks/s | p50 0.24 ms, p99 5 ms, from tick received to alerts saved |

For a billion users with 5 rules each, the run projects about 4.3 TiB of rule index and, if every symbol ticked once a second, about 1,300 nodes like this one, with symbols sharded across nodes by consistent hashing. Nothing in a node reads another symbol's state, so nodes share nothing and the engine runs unchanged on each one. These are projections from measured numbers, not a billion-user run.

## Layout

```
main.go              calls cmd.Execute, nothing else
cmd/                 cobra run modes (serve, loadtest) and env config
app/rule/            rule schema, validation, evaluator, operators, operands, CRUD
app/indicator/       incremental stream indicators
app/stream/          per-symbol state, threshold index, eval ticks, WebSocket feed
app/daily/           daily candles: backtests and the live daily worker
app/news/            news event rules
app/web/             trader UI, embedded
app/alert/           alert storage and listing
internal/twelvedata/ REST client, credit limiter, cache
```

A new operator is one entry in `operators` (`app/rule/condition.go`). A new operand is one entry in `operandParsers` (`app/rule/operand.go`): snapshots map operand keys to values, so nothing else changes. A new stream indicator is one entry in `constructors` (`app/indicator`).

## Assumptions

- A stock's daily candle counts as closed after 16:00 in the exchange's time zone. Crypto and forex candles close at midnight UTC.
- Multi-output indicators use the series named like the indicator (`macd`, `middle_band`) unless the operand sets `"output"`.
- A rule that mixes intraday indicators with `1day` indicators or fields is rejected. Price-only rules run on both the stream and backtests.
- A new daily rule is checked against the latest closed candle at once, and fires if its condition is already true there, like a new stream rule on its first tick.
- A live alert's `triggered_at` is the tick's timestamp from Twelve Data, as the brief defines it. Twelve Data rounds WebSocket timestamps down to the minute, so `detected_at - triggered_at` on live alerts reads up to 60 s even though detection takes milliseconds; eval ticks carry exact timestamps and show the real latency.
