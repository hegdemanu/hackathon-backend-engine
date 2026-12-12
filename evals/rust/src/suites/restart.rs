use super::alert_rule_id;
use super::stream::StreamState;
use crate::client::Api;
use crate::report::{Report, Section};
use crate::timefmt::now_rfc3339;
use serde_json::json;
use std::collections::BTreeMap;
use std::thread::sleep;
use std::time::{Duration, Instant};

const HTTP_CREATED: u16 = 201;
const LIVE_SYMBOL: &str = "BTC/USD";

pub struct RestartConfig {
    /// Wait before re-reading alerts: anything that re-fires after restart shows up in it.
    pub settle: Duration,
    /// The stream must be live again within this (level 3 says 30 s).
    pub live_deadline: Duration,
    pub poll: Duration,
}

/// Rules survive `kill -9`, alerts are not repeated, and the stream is live again.
pub fn run(api: &Api, state: &StreamState, cfg: &RestartConfig, report: &mut Report) {
    let total = cfg.settle + cfg.live_deadline;
    report.section(&format!("After restart (up to {} s)", total.as_secs()));
    let user = state.user.as_str();

    let listed = api.list_rules(user);
    let have = crate::client::rule_ids_in(&listed.body);
    let kept = state.rules.keys().all(|r| have.contains(r));
    report.add(
        Section::Restart,
        "R01",
        kept,
        "all rules are still there",
        listed.elapsed,
    );

    sleep(cfg.settle);
    let started = Instant::now();
    let mut per: BTreeMap<String, usize> = BTreeMap::new();
    for a in api.alerts(user, &state.since) {
        *per.entry(alert_rule_id(&a)).or_default() += 1;
    }
    let changed: BTreeMap<&String, usize> = state
        .rules
        .iter()
        .filter_map(|(r, n)| {
            let now = per.get(r).copied().unwrap_or(0);
            (now != *n).then_some((r, now))
        })
        .collect();
    let mut detail = "no alert repeated or lost after restart".to_owned();
    if !changed.is_empty() {
        detail.push_str(&format!(" | {changed:?}"));
    }
    report.add(
        Section::Restart,
        "R02",
        changed.is_empty(),
        detail,
        started.elapsed(),
    );

    let since = now_rfc3339();
    let rule = json!({
        "name": "post-restart",
        "symbols": [LIVE_SYMBOL],
        "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 0}},
    });
    let created = api.create_rule(user, &rule);
    let started = Instant::now();
    let fired_after = created
        .rule_id()
        .filter(|_| created.status == HTTP_CREATED)
        .and_then(|id| {
            while started.elapsed() < cfg.live_deadline {
                if api
                    .alerts(user, &since)
                    .iter()
                    .any(|a| alert_rule_id(a) == id)
                {
                    return Some(started.elapsed());
                }
                sleep(cfg.poll);
            }
            None
        });
    let detail = match fired_after {
        Some(t) => format!(
            "stream is live again: a new rule fired after {:.2} s",
            t.as_secs_f64()
        ),
        None => format!(
            "stream is live again: a new rule fires within {} s",
            cfg.live_deadline.as_secs()
        ),
    };
    report.add(
        Section::Restart,
        "R03",
        fired_after.is_some(),
        detail,
        fired_after.unwrap_or(started.elapsed()),
    );
}
