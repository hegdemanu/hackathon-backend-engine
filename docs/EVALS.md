# Evals: what is covered and how to run it

Two suites check the engine against the same cases in [`evals/public_cases.json`](../evals/public_cases.json):

| Suite | Where | What it adds |
| --- | --- | --- |
| `run_evals.py` (organisers', unchanged) | [`evals/run_evals.py`](../evals/run_evals.py) | the reference: pass/fail per case and the estimated score for levels 1 to 3 |
| `alert-evals` (Rust) | [`evals/rust/`](../evals/rust/) | the same checks and score, plus the wall time of every case, p50/p95/p99 per endpoint, stream detection lag, time from rule creation to visible alert, restart recovery time, and `POST /eval/ticks` correctness and throughput |

The two are interchangeable for the restart check: a `--save-state` file from either one works with
`--after-restart` in the other.

## Which levels the public evals cover

| Level | Points | Sections that must fully pass | Covered by public cases |
| --- | --- | --- | --- |
| 1 Daily data | 10 | reachability, validation, crud, daily | yes |
| 2 Stream | 15 | reachability, validation, crud, stream | yes |
| 3 Restart | 15 | reachability, restart | yes (needs a manual `kill -9`) |
| 4 Indicators on the stream | | | not by the public cases; the Rust `ticks` section exercises the `/eval/ticks` path they use |
| 5 Stream at scale | | | latency only: detection lag is reported against the 1 s bound |
| 6 Fundamentals | | fundamentals (F01 to F03) | yes, but not scored by the script |
| 7, 8, 9 | | | no |

## Every public case

Status column: result against the public engine (`https://buoyant-pebble-180.fly.dev`) on Dec 12
at about 10:10 to 10:40 UTC. `run_evals.py` and `alert-evals` agreed on every shared case:
validation 8/8, CRUD 5/5, daily 13/13, fundamentals 3/3, stream 9/9; the Rust-only ticks section
passed 5/5. Restart rows are from the engine's own earlier `kill -9` run and were not repeated
here. Cases marked *(Rust only)* are not in the Python script.

### Validation (V01 to V08): `400` with a reason, or `201` with `rule_id`

| Case | Checks | Expected | Status |
| --- | --- | --- | --- |
| V01 | unsupported interval | 400 + reason | pass |
| V02 | unknown operator | 400 + reason | pass |
| V03 | unknown operand | 400 + reason | pass |
| V04 | missing right side | 400 + reason | pass |
| V05 | empty `symbols` | 400 + reason | pass |
| V06 | malformed JSON | 400 + reason | pass |
| V07 | valid daily rule | 201 + `rule_id` | pass |
| V08 | valid stream rule | 201 + `rule_id` | pass |

### CRUD (C01 to C05)

| Case | Checks | Status |
| --- | --- | --- |
| C01 | create returns 201 with `rule_id` | pass |
| C02 | the new rule appears in `GET /rules` | pass |
| C03 | `DELETE` returns 2xx | pass |
| C04 | the deleted rule is gone | pass |
| C05 | another user sees none of these rules | pass |

### Daily backtest (D01 to D13): `backtest?days=30` returns exactly the expected (symbol, date) pairs

| Case | Rule | Expected alerts | Status |
| --- | --- | --- | --- |
| D01 | AAPL price `crosses_above` constant | 3 | pass |
| D02 | price `crosses_below` constant | 2 | pass |
| D03 | indicator below constant, re-arms after going false | 2 | pass |
| D04 | price `crosses_above` an indicator | 4 | pass |
| D05 | `all`: RSI low AND price below a level | 2 | pass |
| D06 | `any`: price below a level OR RSI very low | 1 | pass |
| D07 | one rule, several symbols | 8 | pass |
| D08 | `any` nested inside `all` | 2 | pass |
| D09 | never fires | 0 | pass |
| D10 | crypto: price `crosses_below` constant | 2 | pass |
| D11 | crypto: RSI below constant, re-arms | 3 | pass |
| D12 | forex: price `crosses_below` constant | 2 | pass |
| D13 | forex: `all` with RSI and SMA | 2 | pass |

Daily expectations go stale: crypto and forex cases at 00:00 UTC on Dec 13 (04:00 Dubai), stock
cases on Monday, Dec 14. Both suites print a note once `valid_until` has passed.

### Fundamentals (F01 to F03, level 6)

| Case | Rule | Expected alerts | Status |
| --- | --- | --- | --- |
| F01 | earnings surprise below 5% gates a crossing, per symbol | 2 | pass |
| F02 | `field` compared with `field`: EPS beat AND RSI below 45 | 2 | pass |
| F03 | path missing for an ETF: never fires | 0 | pass |

### Stream (S01 to S05 plus alert-shape checks), live WebSocket prices

| Case | Checks | Expected | Status |
| --- | --- | --- | --- |
| S01 | always-true rule on BTC/USD fires exactly once, never repeats | 1 | pass |
| S02 | always-false rule never fires | 0 | pass |
| S03 | `crosses_above` never fires without a real crossing (no previous tick is not a crossing) | 0 | pass |
| S04 | `any` with one true branch fires once | 1 | pass |
| S05 | forex symbol on the stream | 1 | pass |
| S-FIELDS | every alert has `alert_id, rule_id, symbol, triggered_at, detected_at, values` | | pass |
| S-ORDER | `triggered_at` is not after `detected_at` (0.5 s tolerance) | | pass |
| S-UNIQUE | `alert_id` values are unique | | pass |
| S-ISOLATION | another user receives none of these alerts | | pass |

### Restart (R01 to R03, level 3)

| Case | Checks | Status |
| --- | --- | --- |
| R01 | all rules are still there after `kill -9` | pass |
| R02 | no alert repeated or lost after restart | pass |
| R03 | the stream is live again: a new BTC/USD rule fires within 30 s | pass |

### Eval ticks (T01 to T05) *(Rust only)*

| Case | Checks |
| --- | --- |
| T01 | the endpoint is public: a tick sent with no auth header gets `200 {"accepted": 1}` (the brief dropped bearer auth on Dec 12) |
| T02 | a batch of 5 ticks returns `200 {"accepted": 5}`; `crosses_above 100` fires exactly twice, at the two crossing ticks (`triggered_at` equals those tick timestamps), readable immediately |
| T03 | an out-of-order tick inside a batch returns 400 with a reason and fires nothing |
| T04 | the rejected batch applied nothing: the same leading ticks are accepted afterwards and fire once more |
| T05 | throughput: 20 batches of 100 ticks all accepted; reports ticks per second and per-batch p50/p95/p99 |

Because `/eval/ticks` answers only after alerts are saved, its round trip is the engine's whole
tick → candles → rule check → persisted alert path, measured without polling.

## Measured latency (public URL, from Dubai)

From one `alert-evals` run against the Fly deployment. Every request pays the network round trip
first: about 330 ms here, which is the floor of every number below. Run the suite from a machine in
the same region as the engine to see the engine's own time.

| What | p50 | p95 | p99 |
| --- | --- | --- | --- |
| `POST /users/{id}/rules` (n=32) | 334 ms | 599 ms | 824 ms |
| `GET .../alerts` (n=9) | 332 ms | 345 ms | 345 ms |
| `GET .../backtest?days=30` (n=16) | 434 ms | 632 ms | 632 ms |
| `POST /eval/ticks`, batch of 100 (n=20) | 381 ms | 415 ms | 585 ms |
| rule created → live stream alert visible (n=3, 500 ms polling) | 1.71 s | 2.84 s | 2.84 s |

Rough estimates, obtained by subtracting the round trip, not measured inside the engine: a backtest
adds about 100 ms over the round trip (some of these may have been cache hits, because the Python
run had just asked for the same symbols), and a 100-tick `/eval/ticks` batch adds about 50 ms. The
250 ticks/s the suite prints is for sequential requests over this link, not the engine's capacity.

Stream detection lag (`detected_at - triggered_at`) came out at about 0.01 ms on live alerts.
That is correct: the organisers' FAQ (Dec 12) says a WebSocket event's timestamp is only the
minute the price belongs to, the moment of the price is when the event arrives, and that arrival
is `triggered_at`. Level 5 latency is measured from that arrival to `detected_at`. The Rust stream
suite turns this into the gate S-LATENCY (max lag under 1 s). An earlier version of these docs
called the small lag a bug; it is not.

## How to run

Both suites take the engine's base URL. Use `http://localhost:8080` (or the port the engine prints)
for a local engine, or the public HTTPS URL.

### Python (reference)

```bash
cd evals
python3 run_evals.py --url https://YOUR-ENGINE
python3 run_evals.py --url https://YOUR-ENGINE --only daily,fundamentals
```

### Rust (timed)

Needs a Rust toolchain from [rustup](https://rustup.rs) (if `cargo` is not on your `PATH`, run
`source "$HOME/.cargo/env"` first). The first build downloads crates and takes about 30 s; later
runs start at once.

```bash
cd evals/rust
cargo run --release -- --url https://YOUR-ENGINE
```

Useful flags:

| Flag | Meaning |
| --- | --- |
| `--only validation,crud,daily,fundamentals,stream,ticks` | sections to run (default: all of these) |
| `--stream-wait 60` | seconds to wait for stream alerts, then a 30 s repeat window |
| `--poll-ms 500` | how often `/alerts` is read while waiting; this is the time-to-alert resolution |
| `--json-out report.json` | also write every result, score and latency summary as JSON |
| `--tick-batches 20 --tick-batch-size 100` | size of the eval ticks throughput check (`--tick-batches 0` skips it) |
| `--user NAME` | run as a fixed user instead of a random one |

`POST /eval/ticks` is public, so the `ticks` section needs no token:

```bash
cargo run --release -- --url https://YOUR-ENGINE --only ticks
```

### Restart check (level 3), either suite

```bash
cargo run --release -- --url https://YOUR-ENGINE --only stream --save-state state.json
# kill -9 the engine, start it again, then right away:
cargo run --release -- --url https://YOUR-ENGINE --after-restart state.json
```

Swap `cargo run --release --` for `python3 run_evals.py` to do the same with the Python script.

### Reading the Rust output

Every line shows the case's wall time:

```
  [PASS] D04            412.37 ms  Price crosses above an indicator
```

For backtests that is the backtest request; for validation and CRUD the request itself; for stream
cases the time from rule creation until the alert was first visible; for R03 the time until the
stream fired again. At the end:

```
Request latency by endpoint (send + full body read)
  POST   /users/{id}/rules                   n=31   min  ...  p50  ...  p95  ...  p99  ...  max  ...  mean ... ms
  GET    /users/{id}/rules/{rule_id}/backtest n=16  ...
```

plus `[TIME]` lines for stream detection lag (`detected_at - triggered_at`), rule-to-alert time,
and eval ticks round trips. The exit code is non-zero if any check fails, as in the Python script.

### Unit tests of the suite itself

```bash
cd evals/rust && cargo test
```
