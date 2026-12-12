# QA gates: what "pass" means

From now on a change passes only if **every gate below passes**. There is no partial credit: both
runners exit non-zero on any failed gate, the same way the organisers score levels.

| Runner | Command |
| --- | --- |
| Python (stdlib only) | `cd evals/qa && python3 run_qa.py --url URL` |
| Rust (same cases, same gates) | `cd evals/rust && cargo run --release -- --url URL --qa` |
| Scale design gates (local engine) | `python3 run_qa.py --url http://localhost:8080 --only scale` or Rust `--only qa-scale` |
| Profile gate (Go toolchain) | `python3 evals/qa/profile_gate.py --engine-dir .` |
| Public evals (organisers' checks) | `python3 evals/run_evals.py --url URL` and the Rust port, see [EVALS.md](EVALS.md) |

Gate thresholds are data, not code: they are in [`evals/qa/qa_cases.json`](../evals/qa/qa_cases.json)
under `"gates"` (written by `gen_cases.py`), so both runners always judge by the same numbers.

## Where the cases come from

`evals/qa/gen_cases.py` writes `qa_cases.json` from two sources:

1. **Hand-written cases**, one per sentence of the brief that a hidden check could test: every
   operator at and around equality, re-arming, first-tick behaviour, `all`/`any` at depth 4,
   several symbols per rule, two users on the same rule, deleting a rule mid-stream, out-of-order
   ticks, ticks sharing one timestamp, a 1000-tick batch, and indicators (`sma`, `ema`, `rsi`,
   `roc`) on 1min and 5min candles built from ticks.
2. **48 seeded random cases**: random price walks on 1 to 3 symbols, random conditions nested up
   to depth 4 over every operator and every price-based indicator, sent in random batch sizes.
   This is the brief's "other symbols, other operators, deeper nesting".

Every expected alert comes from [`evals/qa/reference.py`](../evals/qa/reference.py), a small
reference evaluator that implements the brief's semantics and nothing else. Indicator values may
differ between implementations (EMA seeding, RSI smoothing), so the reference runs each case
under two variants and **a case is kept only if both variants produce the same alerts**. No case
depends on an implementation detail the brief leaves open.

Regenerate with `python3 evals/qa/gen_cases.py` (same seed, same file).

## The gates

### Correctness: `ticks` (84 cases, 892 exact alerts)

A case passes only if all of these hold:

- every rule is created with `201` and a `rule_id`
- every batch gets exactly the expected status; `200` bodies are exactly `{"accepted": N}`;
  `400` bodies are exactly `{"error": "<reason of 10+ chars>"}`
- reading `/alerts` **immediately** after the last POST returns exactly the expected multiset of
  `(symbol, triggered_at)` per rule: no missing alert, no extra alert, no duplicate. `triggered_at`
  must equal the firing tick's timestamp to the millisecond
- every alert has all six fields, unique `alert_id`, and `detected_at >= triggered_at`

Multi-line indicators (the brief's `output`): Q-OUT-01 pins that `bbands` without `output` fires
exactly like `output: upper_band`; Q-OUT-02 that `middle_band` fires exactly like `sma` of the same
period and `lower_band` is honoured; Q-OUT-03 that `macd` without `output` is the `macd` line and
`macd_hist` crossing 0 fires exactly like `macd` crossing `macd_signal`. The reference evaluator
computes bands with both population and sample deviation and MACD with both EMA seedings, and a
case is kept only if every variant gives the same alerts.

The organisers' FAQ answers of Dec 12 are pinned too:

| Case | FAQ answer it pins |
| --- | --- |
| Q-FAQ-GAP-01 | an `EVAL:` symbol behaves like a real one: a minute with no ticks makes no candle, so `sma(2)` after a two-minute gap averages the last two candles that had ticks (our reading of "do what you'd do with a real symbol": Twelve Data has no candle for an interval without trades) |
| Q-FAQ-WARM-01 | until an indicator has enough candles every comparison with it is false and nothing fires; the first tick after the third candle closes fires `sma(3) > 0` and `price > sma(3)` |
| Q-FAQ-CROSS-01 | an indicator `crosses_above` inside `all` with a price condition is true only on the tick that closes the candle; if the price condition turns true one tick later, nothing fires |

Not gated here: warm-up of real symbols from `/time_series` (live data only), and corrections
(a WebSocket event with an older minute updates that closed candle's close).

The stream suite's S-LATENCY gate follows FAQ 6: `triggered_at` is the event's arrival and
`detected_at - triggered_at` must stay under 1 s.

### Correctness: `validation` (41 cases)

Bad rules (unknown indicator, missing interval, unsupported interval, zero, negative or string
`time_period`, string constant, missing `op` or `left`, empty condition, empty `all`/`any`, an
invalid leaf four levels deep, malformed `symbols`, two operand kinds in one operand, `all` and
`any` in one node, a condition that is an array, `GT` instead of `gt`, empty `field` path,
non-JSON, a JSON array, truncated JSON, empty body, `macd` output `macd_line` on `1day` and on
`5min`, a `bbands` output that is not a band, `ema 1h` mixed with `sma 1day`, a stream indicator
mixed with a `field`) must return `400` with **exactly**
`{"error": "<reason>"}`. Good rules (depth-5 nesting, every operator, every stream indicator on
1min/5min/1h, `macd`, `bbands`, `macd_signal` on `1day`, `lower_band` on `5min`, `price` mixed
with a `1day` or a `1h` indicator, daily rules, `field` operands) must return `201` with a string
`rule_id`.

### Contract: `contract`

| Gate | Pass means |
| --- | --- |
| K-CREATE, K-LIST-SHAPE, K-ROUNDTRIP | `201 {"rule_id"}`; `GET rules` is `{"rules": [...]}` with `rule_id, name, symbols, condition`; the listed condition equals what was posted |
| K-ALERTS-SHAPE, K-TIME-FORMAT | `{"alerts": [...]}`, every field present, times are RFC 3339 UTC ending in `Z` |
| K-ORDER, K-SINCE, K-SINCE-BAD | oldest first by `detected_at`; `since` filters by `detected_at`; an unparseable `since` is `400` with a reason |
| K-TRIGGERED-EXACT | `triggered_at` is the tick's timestamp, not the time of detection |
| K-DEL-OTHER, K-DEL-404, K-BT-404 | another user cannot delete your rule (404, rule kept); unknown rules give 404 |
| K-TICK-* | malformed eval ticks (not JSON, string price, no price, bad timestamp, no symbol) give `400 {"error"}` |
| K-OPENAPI | an OpenAPI document is served, for AI agents |
| K-EVAL-CASE | a rule on `EVAL:Qa…Mixed` is listed exactly as sent and fires on ticks for exactly that spelling, not on the upper-cased one |
| K-OUTPUT-DAILY | backtest on AAPL of `price crosses_above sma(1day, 3)` and `bbands(1day) > 0`: without `output` the alerts (dates and values) equal those with `output: upper_band`, and there is at least one |
| K-OUTPUT-HONOURED | the same rule with `output: middle_band` reports different band values: `output` is not ignored |

### Latency: `latency`

Budgets are on **engine time**: each p99 minus the round trip of the cheapest request (minimum of
10 `GET /rules`), so the gate holds from any network.

| Gate | Budget (p99, engine time) |
| --- | --- |
| L-TICK-1: single-tick `POST /eval/ticks` (rule check + persisted state) | 50 ms |
| L-TICK-BATCH: tick batches from the cases (up to 1000 ticks) | 250 ms |
| L-CREATE: `POST /rules` | 100 ms |
| L-ALERTS: `GET /alerts` | 100 ms |

### Design at scale: `scale` (black box, opt-in, run on a local engine)

These prove the design is not the bottleneck without reading the code. Each creates thousands of
rules over the public API, measures, then deletes them. Cost is read from the fastest of ten
1000-tick batches before and after, because fsync jitter only ever adds time; a per-tick scan over
2000 rules would add tens of microseconds per tick, far above the 10 µs budget.

| Gate | Pass means |
| --- | --- |
| G-OTHER-SYMBOLS | after 2000 rules on 200 other symbols, a probe tick costs at most 10 µs more: a tick never looks at other symbols' rules |
| G-SAME-SYMBOL | after 2000 price thresholds on the probe symbol that the price never reaches, a probe tick costs at most 10 µs more: the threshold index skips them instead of scanning |
| G-FANOUT | one crossing tick on a symbol watched by 300 users yields exactly one alert per user, all saved before the `200` |

### Design at scale: `profile_gate.py` (white box, Go toolchain)

Runs the engine's own `loadtest` mode (in-process engine, the WebSocket feed's `Submit` path,
real bbolt writes) and reads the CPU profile.

| Gate | Pass means |
| --- | --- |
| G-CORES | throughput from 1 to N cores reaches at least 60% of linear: no global lock serialises ticks |
| G-SYMBOLS | 4x users on 4x symbols (same rules per symbol, same ticks per symbol) keeps at least 75% of the ticks/s: per-tick work depends on the tick's own symbol only, not on the user count |
| G-SYMBOLS-EVAL | the same with flat prices (`loadtest --volatility 0`), so nothing fires: the tick path alone. If G-SYMBOLS fails while this passes, the loss is in the alert and state writes |
| G-MEMORY | bytes per rule stay within x1.5 as rules grow 4x: memory is linear and bounded |
| G-PROFILE | no single engine function above 25% of CPU and lock waiting under 15%: time goes to the Go runtime, syscalls and storage, which is where it should saturate |
| G-TARGET | Manu's target: 1,000,000 users on 5,000 symbols, ticks offered at 5,000/s (every symbol once a second): p99 tick-to-alert-saved under 1 s and at most 2 KB per rule |
| G-HOT | the same with 10% of all rules on one hot symbol: p99 still under 1 s (needs `loadtest --hot-share`) |
| G-STORM | 100,000 users cross one threshold on one tick: exactly 100,000 alerts saved, p99 under 1 s (needs `loadtest --storm-users`) |
| G-RESTART | a database with 1,000,000 rules: `serve` answers `/healthz` with every rule loaded within 30 s (needs a `seed` command) |

Gates whose engine hook is missing fail with a message naming the flag to add, so a missing
feature never reads as a pass.

A billion users is then a question of how many nodes, not of a rewrite: rules shard by symbol
with no shared state between nodes, and these gates show one node is limited by cores, memory and
disk, not by the code.

## Latest results (Dec 12, about 11:00 to 11:30 UTC)

| Target | validation | contract | ticks | latency | scale |
| --- | --- | --- | --- | --- | --- |
| Live engine, `buoyant-pebble-180.fly.dev` (from Dubai, ~500 ms round trip) | 32/32 | 19/19 | 78/78 | not judged (round trip over 25 ms) | not run (would add 4,300 rules to production) |
| Local build of the 14:09 Dubai snapshot | 31/32 (QV06: a string `time_period` is accepted) | 19/19 | 78/78 | 4/4 (p99 engine time 5 to 9 ms) | 3/3 |

Python and Rust agreed on every gate in both runs.

`profile_gate.py` on the same snapshot (macOS, arm64): **G-CORES fails**. Throughput falls as
cores are added (17.2k ticks/s at 1 core, 11.7k at 2, 4.6k at 4) with p99 rising from 4.4 s to
18.8 s. The CPU profile shows bbolt fsync (`runtime.fcntl`, 17%) and waiting on condition
variables (11%): ticks that fire or change state each commit their own transaction, and bbolt's
single writer serialises them. G-SYMBOLS, G-MEMORY (977 bytes per rule, flat) and G-PROFILE
pass. **G-TARGET fails**: with 1,000,000 rules and ticks offered at 5,000/s, p99 tick-to-saved is
44 s (p50 29 s) because the snapshot sustains only about 3,000 ticks/s on 4 cores, so the queue
grows without bound. Memory is fine at 920 bytes per rule. G-HOT, G-STORM and G-RESTART wait on
the engine hooks listed above. macOS `F_FULLFSYNC` is much slower than Linux `fdatasync`, so judge the fix on Linux too.

### Rerun on the `engine` branch (Dec 12, 11:20 to 11:45 UTC)

Live engine (17d0822, with the brief's `output` rules), Python and Rust agree: validation 41/41,
contract 21/21, ticks 81/81.

`profile_gate.py` on the Mac, engine at d89f721 with group commit and the hooks, cores 1/2/4:

| Gate | Result |
| --- | --- |
| G-CORES | pass: 174.8k, 249.6k, 538.5k ticks/s (x3.08, 77%) |
| G-SYMBOLS | **fail**: 538k to 253k ticks/s at 4x users on 4x symbols (x0.47). Same with `GOMAXPROCS=1`, `GOGC=off` and 4x longer runs; pprof put the growth in per-rule string-keyed map lookups (`MapSnapshot.Value`, `resolvePair`). Sent to the engine as a design bug |
| G-MEMORY | pass: 957 to 958 bytes per rule |
| G-TARGET | pass: p99 52 ms, 937 bytes per rule |
| G-HOT | pass: p99 61 ms |
| G-STORM | pass: 100,000 alerts exactly once, p99 5.6 ms |
| G-RESTART | pass: serving with 1,000,000 rules after 2.3 s |
| G-PROFILE | pass: hottest engine function 7.5%, lock waiting 3.9% |

### Rerun on compiled rule programs (engine 3a4aa7c, Dec 12, about 12:00 UTC)

| Gate | Result |
| --- | --- |
| G-CORES | **borderline fail**: 313.8k, 541.2k, 730.3k ticks/s (x2.33, 58%). Runs 8x longer gave x2.3 to x2.8 (58 to 71%); the 1-core figure alone swings 240k to 306k between runs on this Mac (6 performance and 4 efficiency cores). Judge it on Linux too |
| G-SYMBOLS | **fail**: 730k to 469k ticks/s (x0.64) |
| G-MEMORY | pass: 1,189 to 1,190 bytes per rule |
| G-TARGET | pass: p99 14.8 ms, 1,163 bytes per rule |
| G-HOT | pass: p99 17.9 ms |
| G-STORM | pass: exactly once, p99 8.7 ms |
| G-RESTART | pass: 2.3 s |
| G-PROFILE | pass: hottest engine function 1.9%, lock waiting 6.0% |

**G-SYMBOLS is the code's memory layout, not the hardware.** `cachebench/` (run it with
`cd evals/qa/cachebench && GOMAXPROCS=1 go run . -layout scattered -symbols 2000`, then `8000`,
then `-layout arena`) does the same per-tick work as the load test: 50 threshold checks on a random
symbol, with 1,190 bytes per rule kept on the heap.

| Layout | 2,000 symbols | 8,000 symbols | Ratio |
| --- | --- | --- | --- |
| scattered: each rule its own heap object, like the engine's `[]*ruleRef` | 123 MiB, 409 to 429 ns/tick | 492 MiB, 551 to 556 ns/tick | x0.76 |
| arena: a symbol's hot fields in one contiguous slice, same heap as ballast | 126 MiB, 222 ns/tick | 506 MiB, 226 ns/tick | x0.98 |
| engine, 1 core, load test | 114 MiB, 244k ticks/s | 455 MiB, 184k ticks/s | x0.75 |

The engine matches the scattered layout exactly. The same heap costs nothing when a symbol's hot
bytes sit together, so the gate stays at x0.75 and the fix is a per-symbol contiguous arena.

### Rerun on slot arrays (engine 4726f18, Dec 12, about 12:30 UTC)

All gates pass except G-SYMBOLS: G-CORES x3.07 (77%), G-MEMORY 1,123 bytes per rule, G-TARGET p99
36 ms, G-HOT p99 25 ms, G-STORM p99 8 ms exactly once, G-RESTART 2.8 s, G-PROFILE 3.5%.

| Gate | Result |
| --- | --- |
| G-SYMBOLS | **fail**: 759k to 379k ticks/s (x0.50), same ticks per symbol |
| G-SYMBOLS-EVAL | pass: 1.45M to 1.39M ticks/s (x0.96) with flat prices |

So the tick path now scales with symbols, and the whole loss is in writing alerts and active
flags. It is not the garbage collector: with `GOGC=off` the ratio is the same (x0.55).
`boltbench/` is the control: 64 writes per commit into a bbolt tree of 100k or 400k keys,
without fsync so only CPU counts:

| Keys | random keys (like alerts keyed by user, state keyed by rule id) | appended keys |
| --- | --- | --- |
| 100,000 | 12.9 µs per write | 1.5 µs per write |
| 400,000 | 15.3 µs per write | 1.2 µs per write |

Random keys in one B-tree cost about 10x more than appends, and the cost grows as the tree grows;
appends stay flat. That makes the remaining loss a choice in how the engine keys its writes, not a
limit of the disk or of Go.

## Final pre-freeze results (build ea208ad, Dec 12, about 12:45 UTC)

Live engine `buoyant-pebble-180.fly.dev`, Python and Rust in agreement:

| Suite | Result |
| --- | --- |
| Public evals (`run_evals.py` and Rust) | 25/25: validation 8/8, crud 5/5, daily 13/13, fundamentals 3/3, stream 9/9 (Rust 10/10 with S-LATENCY, max lag 0.0 ms), Rust ticks 5/5; Levels 1 and 2 pass |
| QA validation | 41/41 |
| QA contract | 21/21 |
| QA ticks | 84/84 (892 exact alerts) |
| QA latency | not judged: 511 ms round trip from Dubai, over the 25 ms limit |

`profile_gate.py` on the Mac (arm64), cores 1 and 4:

| Gate | Result |
| --- | --- |
| G-CORES | pass: 213.7k to 703.7k ticks/s, x3.29 (82%) |
| G-SYMBOLS | **fail, known limit**: 703.7k to 478.0k ticks/s (x0.68 against x0.75) |
| G-SYMBOLS-EVAL | pass: 1.47M to 1.40M ticks/s (x0.95) |
| G-MEMORY | pass: 1,122 to 1,123 bytes per rule |
| G-TARGET | pass: 1M users on 5,000 symbols at 5,000 ticks/s, p99 16.7 ms, 1,105 bytes per rule |
| G-HOT | pass: p99 71.7 ms |
| G-STORM | pass: 100,000 alerts exactly once, p99 8.0 ms |
| G-RESTART | pass: 1M rules serving after 2.3 s |
| G-PROFILE | pass: hottest engine function 3.0%, lock waiting 6.1% |

**G-SYMBOLS, root cause:** checking rules scales with symbols (G-SYMBOLS-EVAL x0.95). The loss is
in saving alerts and active flags. Alerts are keyed by (user, time) and active flags by
(rule, symbol), so each batch writes to random places in one bbolt B-tree. `boltbench/` shows such
writes cost about 10x an append and slow down as the tree grows. **Planned fix** (skipped for the
freeze): an append-only write path. Alerts and flag changes would go into one bucket keyed by a
global sequence, in the same transaction to keep exactly once, with per-user reads served from an
index built from it. State would be keyed by (symbol, rule), and symbol snapshots written less
often than every batch.

## Candidate branches (Dec 12, about 13:50 UTC, Mac)

| Check | append-log 8224e55 | symbol-search b8012ea |
| --- | --- | --- |
| QA validation / ticks / latency (local build) | 41/41, 84/84, 4/4 | 41/41, 84/84, 4/4 |
| QA contract (local build) | 20/22 | 20/22 |
| `kill9.py` (exactly once across two kill -9) | 5/5 | not run |
| Public validation, crud, Rust ticks | crud 5/5 | 8/8, 5/5, 5/5 |
| G-SYMBOLS (the append-log thread's own Mac run) | x0.69, fail (engine branch x0.65 in the same session) | not run |
| G-SYMBOLS-EVAL | x0.82 | not run |

On both local builds, the only contract misses are K-OUTPUT-DAILY and K-OUTPUT-HONOURED. They need
backtests, and the local engines ran without a Twelve Data key; the live engine passes both.
K-EVAL-CASE passes on symbol-search. Ticks for `eur/usd` reach `EUR/USD` rules, `eval:x` becomes
`EVAL:X` on rules and ticks alike, and duplicates that differ only in case collapse to one symbol.
One risk: rules saved before this change keep their old spelling, because nothing re-normalises
them on load.

## Real-world failure modes behind the cases

From Twelve Data's own docs and issue tracker, and from incidents at other alerting and trading
platforms (sources in the linked pages):

| Failure mode | How it is covered |
| --- | --- |
| Twelve Data WebSocket timestamps are whole UNIX seconds, so many ticks share one ([docs](https://twelvedata.com/docs/llms/websocket/ws-real-time-price.md)) | Q-ORD-03: ticks with the same timestamp apply in arrival order, each crossing counts |
| Feeds resend or reorder after reconnects ([twelvedata-python #45](https://github.com/twelvedata/twelvedata-python/issues/45), [Coinbase sequence gaps](https://docs.cdp.coinbase.com/exchange/websocket-feed/overview)) | Q-ORD-01/02: out-of-order ticks rejected whole, state untouched |
| Duplicate or lost alerts after a crash ([Stripe on idempotency](https://stripe.com/blog/idempotency)) | exact-multiset gates on every case; restart R01 to R03 in the public suites |
| Flapping around a level spams alerts ([Prometheus `for`](https://prometheus.io/docs/prometheus/latest/configuration/alerting_rules/)) | Q-ARM-03: 50 alternations give exactly 25 alerts, as the brief's re-arm rule says |
| Crossing semantics at equality and on the first tick ([TradingView alerts](https://www.tradingview.com/support/solutions/43000520149-about-tradingview-alerts/)) | Q-OP-03/04/07 |
| Indicator warm-up and seeding differ between implementations ([TA-Lib unstable period](https://raw.githubusercontent.com/TA-Lib/ta-lib/main/include/ta_func.h)) | Q-IND-*: undefined until enough closed candles; variant filter on all random cases |
| Thundering herd: one move fires many rules at once ([Robinhood, March 2020](https://newsroom.aboutrobinhood.com/an-update-from-robinhoods-founders/)) | G-FANOUT |
| Hot symbols and per-tick scans over all rules | G-OTHER-SYMBOLS, G-SAME-SYMBOL, G-SYMBOLS |
| GC pauses and unbounded memory in large Go caches ([Discord](https://discord.com/blog/why-discord-is-switching-from-go-to-rust), [Go GC guide](https://go.dev/doc/gc-guide)) | G-MEMORY, G-PROFILE, latency p99 budgets |
| Error bodies agents cannot act on | exact `{"error": reason}` shape on every 400 |

Not covered by a black-box gate yet (needs a fake Twelve Data server): HTTP 200 with
`"status": "error"` bodies, 429 bursts and back-off, WebSocket subscription caps (1,500 symbols on
the 610 plan), and outlier ticks.

## Known limit at submission: G-SYMBOLS on the Mac

G-SYMBOLS (4x users on 4x symbols keeps at least 75% of ticks/s) still fails on the Mac (arm64, `profile_gate.py --cores 1,4`). On a 4-core Linux VM it passes.

| Build | Mac G-SYMBOLS | Linux, 4 cores |
| --- | --- | --- |
| engine 14237dd | x0.65 | |
| append-log 8224e55 | x0.69 | x0.77, pass |
| append-log follow-up d02c7bc (shipped in main, live as Fly v21) | x0.71 to x0.73 | |

In the d02c7bc runs every other gate passed: G-SYMBOLS-EVAL x0.85 to x0.91, G-STORM exactly once with p99 7 ms, G-RESTART 2.5 to 3.6 s, G-TARGET p99 15 to 22 ms, G-PROFILE 4%. The append-only log removed the storage cost. What remains is GC and allocation pressure on the alert-firing path: on the Mac, madvise and span scanning are the top functions. It is not the B-tree writes. The tick path alone (G-SYMBOLS-EVAL) is flat.

The shipped build includes d02c7bc, which reads a firing rule's values from its compiled program. Next step: cut the remaining allocations when a rule fires (reuse the per-tick value maps and alert structs), then rerun G-SYMBOLS.

## Linux VM run (12 Dec, 14:30–14:43 UTC)

Ubuntu 24.04.5 LTS, kernel 6.18.44, 4 vCPU Intel Xeon @ 2.10 GHz, 15 GB RAM, Go 1.26.12.
Command: `python3 evals/qa/profile_gate.py --engine-dir . --cores 1,2,4`

| Gate | append-log 8224e55 (main 6572146 write path) | append-log-speedup d02c7bc (cores 2,4) |
|---|---|---|
| 4-core ticks/s | 567,661 | 600,212 |
| G-CORES | pass, x3.04 1→4 cores (76%) | pass, x2.03 2→4 cores |
| G-SYMBOLS (bar x0.75) | fail, x0.74 (x0.77 an hour earlier on the same kind of VM) | fail, x0.73 |
| G-SYMBOLS-EVAL | pass, x0.87 | pass, x0.78 |
| G-MEMORY | pass, 1,159 B/rule, x1.00 | pass, x1.00 |
| G-TARGET (1M users, 5k ticks/s) | pass, p99 3.0 ms | pass, p99 3.5 ms |
| G-HOT | pass, p99 3.9 ms | pass, p99 3.3 ms |
| G-STORM (100k exactly once) | pass, p99 0.74 ms | not finished by the cutoff |
| G-PROFILE | pass: hottest engine fn 1.7%, lock wait 0.6%, Go runtime/GC 47% | not finished by the cutoff |

G-SYMBOLS sits at the bar on Linux (x0.73–0.77 across runs); the remaining loss is Go GC and JSON on the firing path.
