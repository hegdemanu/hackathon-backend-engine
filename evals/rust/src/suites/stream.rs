use super::{alert_rule_id, other_user};
use crate::cases::StreamCase;
use crate::client::Api;
use crate::report::{Report, Section};
use crate::timefmt::{now_rfc3339, parse_time};
use crate::timing::as_millis;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::{BTreeMap, HashMap, HashSet};
use std::thread::sleep;
use std::time::{Duration, Instant};

const HTTP_CREATED: u16 = 201;
const ALERT_FIELDS: [&str; 6] = [
    "alert_id",
    "rule_id",
    "symbol",
    "triggered_at",
    "detected_at",
    "values",
];
/// `triggered_at` may lead `detected_at` by this much before it counts as "after" (clock skew).
const ORDER_TOLERANCE_MS: f64 = 500.0;
/// Level 5 asks for detection under this.
const LEVEL5_LATENCY_MS: f64 = 1_000.0;
/// A live tick cannot reach the engine this fast: lag below it means `triggered_at` was taken
/// from the engine's own clock (receive time), not from the tick's timestamp.
const IMPLAUSIBLE_LAG_MS: f64 = 1.0;

pub struct StreamConfig {
    /// How long to wait for the expected alerts.
    pub wait: Duration,
    /// How often to read `/alerts` while waiting. Smaller is a finer time-to-alert measurement.
    pub poll: Duration,
    /// Extra time after that: anything that fires again in it is a repeat.
    pub repeat_window: Duration,
}

/// What the restart check needs; the same JSON shape `run_evals.py --save-state` writes,
/// so state files are interchangeable between the two suites.
#[derive(Debug, Serialize, Deserialize)]
pub struct StreamState {
    pub user: String,
    pub since: String,
    pub rules: BTreeMap<String, usize>,
}

struct Created<'a> {
    rule_id: String,
    case: &'a StreamCase,
    at: Instant,
}

/// Live-stream rules fire the expected number of times, with complete, ordered, unique alerts.
pub fn run(
    api: &Api,
    user: &str,
    cases: &[StreamCase],
    cfg: &StreamConfig,
    report: &mut Report,
) -> Option<StreamState> {
    let total = cfg.wait + cfg.repeat_window;
    report.section(&format!("Stream (up to {} s)", total.as_secs()));
    let since = now_rfc3339();
    let mut created = Vec::new();
    for c in cases {
        let resp = api.create_rule(user, &c.rule);
        match resp.rule_id().filter(|_| resp.status == HTTP_CREATED) {
            Some(rule_id) => created.push(Created {
                rule_id,
                case: c,
                at: Instant::now(),
            }),
            None => {
                let detail = format!("{}: create failed ({})", c.description, resp.status);
                report.add(Section::Stream, &c.id, false, detail, resp.elapsed);
            }
        }
    }
    if created.is_empty() {
        return None;
    }

    let mut first_seen: HashMap<String, Duration> = HashMap::new();
    let deadline = Instant::now() + cfg.wait;
    while Instant::now() < deadline {
        let per = counts(&api.alerts(user, &since));
        for c in &created {
            if per.get(&c.rule_id).copied().unwrap_or(0) > 0 {
                first_seen
                    .entry(c.rule_id.clone())
                    .or_insert_with(|| c.at.elapsed());
            }
        }
        if created
            .iter()
            .all(|c| per.get(&c.rule_id).copied().unwrap_or(0) >= c.case.expected_count)
        {
            break;
        }
        sleep(cfg.poll);
    }
    sleep(cfg.repeat_window);
    let alerts = api.alerts(user, &since);
    let per = counts(&alerts);

    for c in &created {
        let got = per.get(&c.rule_id).copied().unwrap_or(0);
        let observed = first_seen.get(&c.rule_id).copied();
        let mut detail = format!(
            "{}: expected {}, got {got}",
            c.case.description, c.case.expected_count
        );
        if let Some(t) = observed {
            detail.push_str(&format!(
                ", first seen {:.2} s after create",
                t.as_secs_f64()
            ));
        }
        report.add(
            Section::Stream,
            &c.case.id,
            got == c.case.expected_count,
            detail,
            observed.unwrap_or(total),
        );
    }
    let time_to_alert: Vec<f64> = first_seen.values().map(|d| as_millis(*d)).collect();
    report.latency(
        &format!(
            "rule create -> alert visible (poll every {} ms)",
            cfg.poll.as_millis()
        ),
        &time_to_alert,
    );

    check_alert_shape(&alerts, &created, report);

    let other = api.alerts(&other_user(user), &since);
    report.add(
        Section::Stream,
        "S-ISOLATION",
        other.is_empty(),
        "another user receives none of these alerts",
        Duration::ZERO,
    );

    Some(StreamState {
        user: user.to_owned(),
        since,
        rules: created
            .iter()
            .map(|c| (c.rule_id.clone(), per.get(&c.rule_id).copied().unwrap_or(0)))
            .collect(),
    })
}

fn counts(alerts: &[Value]) -> HashMap<String, usize> {
    let mut per = HashMap::new();
    for a in alerts {
        *per.entry(alert_rule_id(a)).or_default() += 1;
    }
    per
}

/// Every field present, `triggered_at` not after `detected_at`, unique `alert_id`s, and the
/// detection lag (`detected_at - triggered_at`) as a latency series.
fn check_alert_shape(alerts: &[Value], created: &[Created<'_>], report: &mut Report) {
    let ours: HashSet<&str> = created.iter().map(|c| c.rule_id.as_str()).collect();
    let mine: Vec<&Value> = alerts
        .iter()
        .filter(|a| ours.contains(alert_rule_id(a).as_str()))
        .collect();
    if mine.is_empty() {
        return;
    }
    let mut lag_ms = Vec::new();
    let mut incomplete = 0;
    for a in &mine {
        let has_fields = ALERT_FIELDS.iter().all(|f| a.get(f).is_some());
        let lag = a
            .get("detected_at")
            .and_then(parse_time)
            .zip(a.get("triggered_at").and_then(parse_time))
            .map(|(detected, triggered)| {
                (detected - triggered)
                    .num_microseconds()
                    .unwrap_or(i64::MAX) as f64
                    / 1_000.0
            });
        match (has_fields, lag) {
            (true, Some(ms)) => lag_ms.push(ms),
            _ => incomplete += 1,
        }
    }
    let out_of_order = lag_ms
        .iter()
        .filter(|ms| **ms < -ORDER_TOLERANCE_MS)
        .count();
    let ids: Vec<String> = mine
        .iter()
        .map(|a| a.get("alert_id").map(Value::to_string).unwrap_or_default())
        .collect();
    let unique: HashSet<&String> = ids.iter().collect();

    report.add(
        Section::Stream,
        "S-FIELDS",
        incomplete == 0,
        format!("alerts carry {ALERT_FIELDS:?} ({incomplete} incomplete)"),
        Duration::ZERO,
    );
    report.add(
        Section::Stream,
        "S-ORDER",
        out_of_order == 0,
        "triggered_at is the tick time, not after detected_at",
        Duration::ZERO,
    );
    report.add(
        Section::Stream,
        "S-UNIQUE",
        unique.len() == ids.len(),
        "alert_id values are unique",
        Duration::ZERO,
    );
    report.latency("detection lag (detected_at - triggered_at)", &lag_ms);
    let Some(max) = lag_ms.iter().copied().reduce(f64::max) else {
        return;
    };
    if max < IMPLAUSIBLE_LAG_MS {
        report.note(format!(
            "every detection lag is under {IMPLAUSIBLE_LAG_MS} ms: triggered_at looks like the engine's \
             receive time, not the tick's own timestamp, so this cannot measure latency"
        ));
    } else {
        let verdict = if max < LEVEL5_LATENCY_MS {
            "within"
        } else {
            "over"
        };
        report.note(format!(
            "max detection lag {max:.1} ms is {verdict} the level 5 bound of {LEVEL5_LATENCY_MS} ms"
        ));
    }
}
