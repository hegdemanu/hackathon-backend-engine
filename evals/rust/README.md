# alert-evals

A Rust port of [`../run_evals.py`](../run_evals.py) that also times every request. Same cases, same
checks, same level score; on top of that it reports per-case wall time, p50/p95/p99 per endpoint,
stream detection lag, restart recovery time, and `POST /eval/ticks` correctness and throughput.

```bash
cargo run --release -- --url https://YOUR-ENGINE
cargo run --release -- --url https://YOUR-ENGINE --only daily,fundamentals --json-out report.json
cargo test
```

Full case list, flags and the restart procedure: [`docs/EVALS.md`](../../docs/EVALS.md).

## Layout

| File | Role |
| --- | --- |
| `src/main.rs` | CLI (clap) and section order |
| `src/client.rs` | timed HTTP client for the engine API |
| `src/timing.rs` | latency samples, nearest-rank percentiles |
| `src/report.rs` | results, level table, summary and JSON output |
| `src/cases.rs` | shape of `public_cases.json` |
| `src/timefmt.rs` | timestamp parsing (RFC 3339, dates, unix s/ms) |
| `src/suites/*.rs` | one module per section: health, validation, crud, backtest, stream, restart, ticks |
