//! Design gates, black box: a tick's cost must not depend on rules it cannot fire.
//! If the engine scanned every rule (or every rule of its symbol) per tick, adding
//! thousands of unrelated rules would slow the probe symbol's ticks; it must not.
//! Run against a local engine: this creates thousands of rules, then deletes them.

use super::{base_time, offset_time, parallel_map, Gates};
use crate::client::Api;
use crate::report::{Report, Section};
use crate::timefmt::now_rfc3339;
use crate::timing::{as_millis, Endpoint, LatencyStats};
use chrono::{DateTime, Utc};
use serde_json::{json, Value};
use std::time::{Duration, Instant};

const HTTP_OK: u16 = 200;
const HTTP_CREATED: u16 = 201;
const UNREACHABLE_PRICE: f64 = 1e12;
const PROBE_BASE_PRICE: f64 = 1.0;
const PROBE_PRICE_STEP: f64 = 0.001;
const PROBE_PRICE_CYCLE: usize = 7;
const PROBE_TICK_SPACING_MS: f64 = 10.0;
const NOISE_USERS: usize = 200;
const NOISE_LEVEL_BASE: usize = 50;
const NOISE_LEVEL_SPREAD: usize = 50;
const FAR_THRESHOLD_BASE: usize = 1_000;
const FAN_LEVEL: f64 = 100.0;
const FAN_BELOW: f64 = 99.0;
const FAN_ABOVE: f64 = 101.0;

struct Probe<'a> {
    api: &'a Api,
    symbol: String,
    base: DateTime<Utc>,
    next_tick: usize,
}

impl Probe<'_> {
    /// Fastest round trip of batches that fire nothing on the probe symbol: jitter only adds.
    fn fastest_ms(&mut self, gates: &Gates) -> Option<f64> {
        let size = gates.scale_probe_batch_size;
        let mut samples = Vec::with_capacity(gates.scale_probe_batches);
        for _ in 0..gates.scale_probe_batches {
            let batch: Vec<Value> = (0..size)
                .map(|i| {
                    let n = self.next_tick + i;
                    let price =
                        PROBE_BASE_PRICE + PROBE_PRICE_STEP * (n % PROBE_PRICE_CYCLE) as f64;
                    let at = offset_time(self.base, n as f64 * PROBE_TICK_SPACING_MS / 1_000.0);
                    json!({"symbol": self.symbol, "price": price, "timestamp": at})
                })
                .collect();
            self.next_tick += size;
            let resp = self.api.post_ticks_as(Endpoint::ScaleProbe, &batch);
            if resp.status != HTTP_OK {
                return None;
            }
            samples.push(as_millis(resp.elapsed));
        }
        LatencyStats::from_millis(&samples).map(|s| s.min_ms)
    }
}

/// Extra microseconds per tick between two batch times in milliseconds.
fn extra_us_per_tick(before_ms: f64, after_ms: f64, batch_size: f64) -> f64 {
    (after_ms - before_ms) * 1_000.0 / batch_size
}

fn price_rule(name: &str, symbol: &str, op: &str, level: f64) -> Value {
    json!({"name": name, "symbols": [symbol], "condition": {"left": {"price": {}}, "op": op, "right": {"value": level}}})
}

pub fn run(api: &Api, gates: &Gates, run_id: &str, report: &mut Report) {
    report.section("QA scale gates (a tick's cost must not depend on rules it cannot fire)");
    let tag = run_id.to_uppercase();
    let workers = gates.scale_create_concurrency;
    let owner = format!("qa-{run_id}-scale");
    let mut probe = Probe {
        api,
        symbol: format!("EVAL:QA{tag}HOT"),
        base: base_time(),
        next_tick: 0,
    };
    api.create_rule(
        &owner,
        &price_rule("probe", &probe.symbol, "gt", UNREACHABLE_PRICE),
    );
    let create = |(user, body): &(String, Value)| {
        let r = api.create_rule(user, body);
        r.rule_id()
            .filter(|_| r.status == HTTP_CREATED)
            .map(|id| (user.clone(), id))
    };
    let mut created: Vec<(String, String)> = Vec::new();

    let Some(before) = probe.fastest_ms(gates) else {
        report.add(
            Section::QaScale,
            "G-PROBE",
            false,
            "probe batches were rejected",
            Duration::ZERO,
        );
        return;
    };

    let noise: Vec<(String, Value)> = (0..gates.scale_noise_rules)
        .map(|i| {
            let symbol = format!("EVAL:QA{tag}N{}", i % gates.scale_noise_symbols);
            let level = (NOISE_LEVEL_BASE + i % NOISE_LEVEL_SPREAD) as f64;
            let cond = json!({"all": [
                {"left": {"price": {}}, "op": "crosses_above", "right": {"value": level}},
                {"left": {"indicator": {"name": "sma", "interval": "1min", "time_period": 5}}, "op": "lt", "right": {"value": UNREACHABLE_PRICE}},
            ]});
            (format!("qa-{run_id}-noise-{}", i % NOISE_USERS), json!({"name": "noise", "symbols": [symbol], "condition": cond}))
        })
        .collect();
    let started = Instant::now();
    let made: Vec<_> = parallel_map(&noise, workers, create)
        .into_iter()
        .flatten()
        .collect();
    report.note(format!(
        "created {}/{} rules on {} other symbols in {:.1} s",
        made.len(),
        noise.len(),
        gates.scale_noise_symbols,
        started.elapsed().as_secs_f64()
    ));
    let all_noise = made.len() == noise.len();
    created.extend(made);
    let after_other = probe.fastest_ms(gates);
    let size = gates.scale_probe_batch_size as f64;
    let limit = gates.scale_other_symbols_max_extra_us_per_tick;
    let extra = after_other.map_or(f64::INFINITY, |a| extra_us_per_tick(before, a, size));
    report.add(
        Section::QaScale,
        "G-OTHER-SYMBOLS",
        all_noise && extra <= limit,
        format!(
            "{} rules on other symbols: fastest {size}-tick batch {before:.1} -> {:.1} ms, \
             {extra:+.1} us per tick <= {limit} us",
            noise.len(),
            after_other.unwrap_or_default()
        ),
        Duration::ZERO,
    );

    let far: Vec<(String, Value)> = (0..gates.scale_threshold_rules)
        .map(|i| {
            let level = (FAR_THRESHOLD_BASE + i) as f64;
            (
                format!("qa-{run_id}-thr-{}", i % NOISE_USERS),
                price_rule("far", &probe.symbol, "crosses_above", level),
            )
        })
        .collect();
    let made: Vec<_> = parallel_map(&far, workers, create)
        .into_iter()
        .flatten()
        .collect();
    let all_far = made.len() == far.len();
    created.extend(made);
    let after_same = probe.fastest_ms(gates);
    let limit = gates.scale_same_symbol_max_extra_us_per_tick;
    let extra = match (after_other, after_same) {
        (Some(o), Some(s)) => extra_us_per_tick(o, s, size),
        _ => f64::INFINITY,
    };
    report.add(
        Section::QaScale,
        "G-SAME-SYMBOL",
        all_far && extra <= limit,
        format!(
            "{} untouched price thresholds on the ticking symbol: {:.1} -> {:.1} ms, \
             {extra:+.1} us per tick <= {limit} us",
            far.len(),
            after_other.unwrap_or_default(),
            after_same.unwrap_or_default()
        ),
        Duration::ZERO,
    );

    let fan_symbol = format!("EVAL:QA{tag}FAN");
    let fan: Vec<(String, Value)> = (0..gates.scale_fanout_users)
        .map(|i| {
            (
                format!("qa-{run_id}-fan-{i}"),
                price_rule("fan", &fan_symbol, "crosses_above", FAN_LEVEL),
            )
        })
        .collect();
    let made: Vec<_> = parallel_map(&fan, workers, create)
        .into_iter()
        .flatten()
        .collect();
    let since = now_rfc3339();
    let base = probe.base;
    api.post_ticks(&[
        json!({"symbol": fan_symbol, "price": FAN_BELOW, "timestamp": offset_time(base, 0.0)}),
    ]);
    let fire = api.post_ticks(&[
        json!({"symbol": fan_symbol, "price": FAN_ABOVE, "timestamp": offset_time(base, 1.0)}),
    ]);
    let counts = parallel_map(&made, workers, |(user, _)| api.alerts(user, &since).len());
    let wrong = counts.iter().filter(|c| **c != 1).count();
    report.add(
        Section::QaScale,
        "G-FANOUT",
        fire.status == HTTP_OK && made.len() == fan.len() && wrong == 0,
        format!(
            "one crossing tick fans out to {} users, exactly one alert each, saved before 200 (users with !=1 alert: {wrong})",
            fan.len()
        ),
        fire.elapsed,
    );
    created.extend(made);

    let started = Instant::now();
    let deleted = parallel_map(&created, workers, |(user, id)| {
        (200..300).contains(&api.delete_rule(user, id).status)
    });
    report.note(format!(
        "cleanup: deleted {}/{} rules in {:.1} s",
        deleted.iter().filter(|d| **d).count(),
        created.len(),
        started.elapsed().as_secs_f64()
    ));
}
