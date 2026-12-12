# HTTP load tests: k6, vegeta, JMeter

External, black-box load on the engine's public API. They complement
`go run . loadtest`, which drives the heavy in-process path (ticks fanning
out to millions of rules) without the network in the way.

| Tool | What it does here | Entry point |
| --- | --- | --- |
| k6 | three scenarios side by side (ticks, reads, rule CRUD), each ramping to its own arrival rate, aborts on error rate or p99 | `k6/alertengine.js` |
| vegeta | stepped constant-rate attacks per endpoint group (25, 50, 100, 200 req/s), stops at the first step over the limits | `vegeta/run.sh` |
| JMeter | headless `.jmx` plan: 20 "trader" threads, each with its own user and symbol, looping over every endpoint under a shared rate cap | `jmeter/run.sh` |

Endpoints covered: `GET /healthz`, `POST/GET/DELETE /users/{id}/rules[/{rule_id}]`,
`GET /users/{id}/alerts`, `POST /eval/ticks`.

## Safety rules built in

- Only `EVAL:LOAD*` symbols, fed by `POST /eval/ticks`. Nothing calls Twelve
  Data (no backtests, no real symbols), so no API credits are spent.
- Only `loadtest-<tool>-<n>` users. Every rule created is deleted again;
  `cleanup.sh <tool>...` removes leftovers. Alerts cannot be deleted through
  the API and stay with those users.
- Ticks fall either side of the rule threshold, so rules keep firing and the
  alert write path is under load too, not just reads.
- `/eval/ticks` answers 400 to a tick older than its symbol's last one. k6
  gives each VU its own symbol, JMeter each thread, and vegeta streams fresh
  timestamps round robin over 64 symbols (`vegeta/tick_targets.py`).
- Every run stops on `MAX_ERROR_RATE` (5%) or `MAX_P99_MS` (2000 ms).

## Run

Settings live in `config.env`; any of them can be overridden from the
environment (`BASE_URL=http://localhost:8080 ...`).

```sh
evals/load/watch-health.sh &          # optional: /healthz latency every 5 s

. evals/load/config.env && k6 run evals/load/k6/alertengine.js
evals/load/vegeta/run.sh              # or: run.sh reads | ticks | create
evals/load/jmeter/run.sh              # HTML dashboard in results/jmeter-report/
```

Per-endpoint tables: k6 prints `lat_*` (p50/p95/p99), `err_*` and `req_*`
for each endpoint; `summarize.py` builds the same table from vegeta's JSON
reports and JMeter's `.jtl`. Raw output goes to `results/` (git-ignored).

Requires k6 ≥ 1.0, vegeta 12, JMeter 5.6 (Java 17+), jq and Python 3.

## Results

See `RESULTS.md`. Numbers are for one Fly `shared-cpu-1x` 256 MB machine,
measured from a cloud container over the internet (~120 ms round trip), so
latency is mostly network and the ceilings are that box's, not the design's.
