//! Latency budgets on engine time: each p99 minus the round trip measured on a cheap request.

use super::{base_time, offset_time, Gates};
use crate::client::Api;
use crate::report::{Report, Section};
use crate::timing::{as_millis, Endpoint, LatencyStats};
use serde_json::json;
use std::time::Duration;

const RTT_PROBES: usize = 10;
const SINGLE_TICK_PROBES: usize = 20;
/// Never fires: the latency probe must measure evaluation, not alert writes.
const UNREACHABLE_PRICE: f64 = 1e12;
const PROBE_PRICE: f64 = 1.0;

/// Minimum of a few cheap GETs: the network floor every request pays.
pub fn rtt_baseline(api: &Api, run_id: &str) -> f64 {
    let probe = format!("qa-{run_id}-rtt");
    (0..RTT_PROBES)
        .map(|_| as_millis(api.list_rules(&probe).elapsed))
        .fold(f64::INFINITY, f64::min)
}

pub fn run(api: &Api, gates: &Gates, run_id: &str, rtt_ms: f64, report: &mut Report) {
    report.section(&format!(
        "QA latency gates (engine time = measured - round trip {rtt_ms:.1} ms)"
    ));
    if rtt_ms > gates.latency_max_rtt_ms {
        report.note(format!(
            "NOT JUDGED: round trip {rtt_ms:.0} ms > {} ms, network jitter would swamp engine time. \
             Run against a local engine or from the engine's region.",
            gates.latency_max_rtt_ms
        ));
        return;
    }
    let user = format!("qa-{run_id}-lat");
    let symbol = format!("EVAL:QA{}LAT", run_id.to_uppercase());
    let rule = json!({
        "name": "lat",
        "symbols": [symbol],
        "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": UNREACHABLE_PRICE}},
    });
    api.create_rule(&user, &rule);
    let base = base_time();
    for i in 0..SINGLE_TICK_PROBES {
        let tick = json!({"symbol": symbol, "price": PROBE_PRICE, "timestamp": offset_time(base, i as f64)});
        api.post_ticks_as(Endpoint::EvalTicksSingle, &[tick]);
    }
    let checks = [
        (
            "L-TICK-1",
            Endpoint::EvalTicksSingle,
            gates.eval_ticks_single_p99_ms,
            "single-tick POST /eval/ticks",
        ),
        (
            "L-TICK-BATCH",
            Endpoint::EvalTicks,
            gates.eval_ticks_batch_p99_ms,
            "POST /eval/ticks batches",
        ),
        (
            "L-CREATE",
            Endpoint::CreateRule,
            gates.create_rule_p99_ms,
            "POST /users/{id}/rules",
        ),
        (
            "L-ALERTS",
            Endpoint::ListAlerts,
            gates.list_alerts_p99_ms,
            "GET /users/{id}/alerts",
        ),
    ];
    for (id, endpoint, budget, what) in checks {
        let samples = api.timings().millis(endpoint);
        let Some(stats) = LatencyStats::from_millis(&samples) else {
            report.add(
                Section::QaLatency,
                id,
                false,
                format!("{what}: no samples"),
                Duration::ZERO,
            );
            continue;
        };
        let engine_p99 = stats.p99_ms - rtt_ms;
        report.add(
            Section::QaLatency,
            id,
            engine_p99 <= budget,
            format!(
                "{what}: p99 engine time {engine_p99:.1} ms <= {budget} ms (n={})",
                stats.count
            ),
            Duration::from_secs_f64(engine_p99.max(0.0) / 1_000.0),
        );
    }
}
