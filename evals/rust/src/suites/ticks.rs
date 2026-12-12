//! Checks for `POST /eval/ticks`, which the Python script does not cover: public access, exact
//! firing on our own ticks, out-of-order rejection, all-or-nothing batches, and throughput.
//! Because the endpoint answers only after alerts are saved, its latency is the engine's
//! full tick -> rule check -> persisted alert path, measured without polling.

use super::{alert_rule_id, random_hex};
use crate::client::{Api, HttpResponse};
use crate::report::{Report, Section};
use crate::timefmt::{now_rfc3339, parse_time, to_rfc3339};
use crate::timing::as_millis;
use chrono::{DateTime, DurationRound, TimeDelta, Utc};
use serde_json::{json, Value};
use std::collections::BTreeSet;
use std::time::Duration;

const HTTP_OK: u16 = 200;
const HTTP_CREATED: u16 = 201;
const HTTP_BAD_REQUEST: u16 = 400;
const SYMBOL_ID_BYTES: usize = 4;
const EVAL_SYMBOL_PREFIX: &str = "EVAL:RS";
/// Ticks start this far in the past so `triggered_at` is never after `detected_at`.
const TICK_START_OFFSET: TimeDelta = TimeDelta::seconds(120);
const STEP: TimeDelta = TimeDelta::seconds(1);
const LEVEL: f64 = 100.0;
const BELOW: f64 = 99.0;
const ABOVE: f64 = 101.0;
const FAR_ABOVE: f64 = 102.0;
const FAR_BELOW: f64 = 50.0;
/// Bench ticks oscillate around this with this amplitude; the bench rule never fires.
const BENCH_BASE_PRICE: f64 = 1.0;
const BENCH_AMPLITUDE: f64 = 0.01;
const BENCH_UNREACHABLE: f64 = 1e9;
const BENCH_STEP: TimeDelta = TimeDelta::milliseconds(10);
const MILLIS_PER_SECOND: f64 = 1_000.0;

pub struct TicksConfig {
    pub bench_batches: usize,
    pub bench_batch_size: usize,
}

pub fn run(api: &Api, user: &str, cfg: &TicksConfig, report: &mut Report) {
    report.section("Eval ticks (POST /eval/ticks)");
    let symbol = format!(
        "{EVAL_SYMBOL_PREFIX}{}",
        random_hex(SYMBOL_ID_BYTES).to_uppercase()
    );
    // Whole seconds, so the times we compare survive the millisecond precision of the wire format.
    let t0 = (Utc::now() - TICK_START_OFFSET)
        .duration_trunc(STEP)
        .expect("one second is a valid truncation unit");
    let at = |steps: i32| t0 + STEP * steps;
    let since = now_rfc3339();

    let rule = json!({
        "name": "ticks crosses_above",
        "symbols": [symbol],
        "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": LEVEL}},
    });
    let created = api.create_rule(user, &rule);
    let Some(rule_id) = created.rule_id().filter(|_| created.status == HTTP_CREATED) else {
        report.add(
            Section::Ticks,
            "T00",
            false,
            format!("create rule on {symbol} failed ({})", created.status),
            created.elapsed,
        );
        return;
    };
    let fired = || -> Vec<Value> {
        api.alerts(user, &since)
            .into_iter()
            .filter(|a| alert_rule_id(a) == rule_id)
            .collect()
    };

    // One step before t0 and below the level, so it cannot fire or collide with the ticks below.
    let public = api.post_ticks(&[tick(&symbol, BELOW, at(-1))]);
    report.add(
        Section::Ticks,
        "T01",
        is_accepted(&public, 1),
        format!(
            "the endpoint is public: a tick with no auth header is accepted (got {})",
            public.status
        ),
        public.elapsed,
    );

    // Two crossings: at step 1 and, after going false, at step 4. Step 2 stays above: no crossing.
    let prices = [
        (0, BELOW),
        (1, ABOVE),
        (2, FAR_ABOVE),
        (3, BELOW),
        (4, ABOVE),
    ];
    let batch: Vec<Value> = prices
        .iter()
        .map(|(s, p)| tick(&symbol, *p, at(*s)))
        .collect();
    let resp = api.post_ticks(&batch);
    let accepted_ok = is_accepted(&resp, batch.len());
    let alerts = fired();
    let want: BTreeSet<DateTime<Utc>> = [at(1), at(4)].into();
    let got: BTreeSet<DateTime<Utc>> = alerts
        .iter()
        .filter_map(|a| a.get("triggered_at").and_then(parse_time))
        .collect();
    report.add(
        Section::Ticks,
        "T02",
        accepted_ok && alerts.len() == want.len() && got == want,
        format!(
            "200 {{accepted: {}}}, then exactly {} alerts at the crossing ticks, readable at once (status {}, got {} alerts)",
            batch.len(),
            want.len(),
            resp.status,
            alerts.len()
        ),
        resp.elapsed,
    );

    // Out of order inside one batch: rejected whole.
    let bad = [
        tick(&symbol, BELOW, at(10)),
        tick(&symbol, ABOVE, at(11)),
        tick(&symbol, FAR_BELOW, at(10) + STEP / 2),
    ];
    let rejected = api.post_ticks(&bad);
    let still = fired().len();
    report.add(
        Section::Ticks,
        "T03",
        rejected.status == HTTP_BAD_REQUEST && rejected.has_reason() && still == want.len(),
        format!(
            "out-of-order tick returns 400 with a reason and fires nothing (status {}, alerts {still})",
            rejected.status
        ),
        rejected.elapsed,
    );

    // If any tick of the rejected batch had been applied, step 10 would now be out of order.
    let retry = [tick(&symbol, BELOW, at(10)), tick(&symbol, ABOVE, at(11))];
    let resp = api.post_ticks(&retry);
    let after = fired().len();
    report.add(
        Section::Ticks,
        "T04",
        is_accepted(&resp, retry.len()) && after == want.len() + 1,
        format!("a rejected batch applied nothing: the same ticks are accepted later and fire once (status {}, alerts {after})", resp.status),
        resp.elapsed,
    );

    bench(api, user, cfg, report);
}

/// Throughput: many batches on a symbol with a rule that is checked on every tick but never fires.
fn bench(api: &Api, user: &str, cfg: &TicksConfig, report: &mut Report) {
    if cfg.bench_batches == 0 || cfg.bench_batch_size == 0 {
        return;
    }
    let symbol = format!(
        "{EVAL_SYMBOL_PREFIX}{}",
        random_hex(SYMBOL_ID_BYTES).to_uppercase()
    );
    let rule = json!({
        "name": "ticks bench",
        "symbols": [symbol],
        "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": BENCH_UNREACHABLE}},
    });
    let created = api.create_rule(user, &rule);
    if created.status != HTTP_CREATED {
        report.add(
            Section::Ticks,
            "T05",
            false,
            format!("create bench rule failed ({})", created.status),
            created.elapsed,
        );
        return;
    }
    let total_ticks = cfg.bench_batches * cfg.bench_batch_size;
    let t0 = Utc::now() - BENCH_STEP * total_ticks as i32 - TICK_START_OFFSET;
    let mut batch_ms = Vec::with_capacity(cfg.bench_batches);
    let mut failures = 0;
    for b in 0..cfg.bench_batches {
        let batch: Vec<Value> = (0..cfg.bench_batch_size)
            .map(|i| {
                let n = b * cfg.bench_batch_size + i;
                let price = BENCH_BASE_PRICE + BENCH_AMPLITUDE * (n as f64).sin();
                tick(&symbol, price, t0 + BENCH_STEP * n as i32)
            })
            .collect();
        let resp = api.post_ticks(&batch);
        failures += usize::from(!is_accepted(&resp, batch.len()));
        batch_ms.push(as_millis(resp.elapsed));
    }
    let busy_ms: f64 = batch_ms.iter().sum();
    let ticks_per_second = total_ticks as f64 / (busy_ms / MILLIS_PER_SECOND);
    report.add(
        Section::Ticks,
        "T05",
        failures == 0,
        format!(
            "{} batches of {} ticks all accepted ({failures} failed), {ticks_per_second:.0} ticks/s over HTTP",
            cfg.bench_batches, cfg.bench_batch_size
        ),
        Duration::from_secs_f64(busy_ms / MILLIS_PER_SECOND),
    );
    report.latency(
        &format!("eval ticks round trip, batch of {}", cfg.bench_batch_size),
        &batch_ms,
    );
    let per_tick: Vec<f64> = batch_ms
        .iter()
        .map(|ms| ms / cfg.bench_batch_size as f64)
        .collect();
    report.latency("eval ticks, per tick (batch time / batch size)", &per_tick);
}

fn tick(symbol: &str, price: f64, at: DateTime<Utc>) -> Value {
    json!({"symbol": symbol, "price": price, "timestamp": to_rfc3339(at)})
}

fn is_accepted(resp: &HttpResponse, n: usize) -> bool {
    resp.status == HTTP_OK && resp.body.get("accepted").and_then(Value::as_u64) == Some(n as u64)
}
