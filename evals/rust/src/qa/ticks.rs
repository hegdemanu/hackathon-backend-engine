//! Exact alert sets on eval ticks: no misses, no extras, no duplicates, statuses and
//! bodies exactly as the brief specifies, alerts readable as soon as the POST returns.

use super::{base_time, is_error_body, offset_time, preview, Gates, Step, TickCase};
use crate::client::Api;
use crate::report::{Report, Section};
use crate::suites::alert_rule_id;
use crate::timefmt::{now_rfc3339, parse_time};
use chrono::{DateTime, Utc};
use serde_json::{json, Value};
use std::collections::{BTreeMap, HashMap, HashSet};
use std::time::Duration;

const HTTP_OK: u16 = 200;
const HTTP_CREATED: u16 = 201;
const HTTP_BAD_REQUEST: u16 = 400;
const PLACEHOLDERS: [&str; 3] = ["$A", "$B", "$C"];
const ALERT_FIELDS: [&str; 6] = [
    "alert_id",
    "rule_id",
    "symbol",
    "triggered_at",
    "detected_at",
    "values",
];
const PREVIEW_CHARS: usize = 80;
const MAX_PROBLEMS_SHOWN: usize = 4;
const MAX_PAIRS_SHOWN: usize = 4;

/// (symbol placeholder, milliseconds after the base time), counted: a repeat is an extra.
type Fired = BTreeMap<(String, i64), usize>;

struct Materialised {
    symbols: HashMap<String, String>,
    users: HashMap<String, String>,
}

impl Materialised {
    fn new(case: &TickCase, run_id: &str) -> Self {
        let tag = format!("{run_id}{}", case.id.replace('-', "")).to_uppercase();
        let symbols = PLACEHOLDERS
            .iter()
            .map(|p| (p.to_string(), format!("EVAL:{tag}{}", &p[1..])))
            .collect();
        let users = case
            .rules
            .iter()
            .map(|r| {
                (
                    r.user.clone(),
                    format!("qa-{run_id}-{}-{}", case.id.to_lowercase(), r.user),
                )
            })
            .collect();
        Self { symbols, users }
    }

    fn rule(&self, rule: &Value) -> Value {
        let mut out = rule.clone();
        if let Some(list) = out.get_mut("symbols").and_then(Value::as_array_mut) {
            for s in list.iter_mut() {
                if let Some(real) = s.as_str().and_then(|p| self.symbols.get(p)) {
                    *s = json!(real);
                }
            }
        }
        out
    }

    fn placeholder(&self, symbol: &str) -> String {
        self.symbols
            .iter()
            .find(|(_, real)| real.as_str() == symbol)
            .map(|(p, _)| p.clone())
            .unwrap_or_else(|| symbol.to_owned())
    }
}

pub fn run(api: &Api, cases: &[TickCase], gates: &Gates, run_id: &str, report: &mut Report) {
    report.section(&format!(
        "QA eval tick gates ({} cases: exact alert sets, no duplicates, no misses)",
        cases.len()
    ));
    let base = base_time();
    for case in cases {
        run_case(api, case, gates, run_id, base, report);
    }
}

fn run_case(
    api: &Api,
    case: &TickCase,
    gates: &Gates,
    run_id: &str,
    base: DateTime<Utc>,
    report: &mut Report,
) {
    let since = now_rfc3339();
    let m = Materialised::new(case, run_id);
    let mut problems: Vec<String> = Vec::new();
    let mut spent = Duration::ZERO;
    let mut ids: HashMap<String, (String, String)> = HashMap::new();

    for r in &case.rules {
        let user = &m.users[&r.user];
        let resp = api.create_rule(user, &m.rule(&r.rule));
        spent += resp.elapsed;
        match resp.rule_id().filter(|_| resp.status == HTTP_CREATED) {
            Some(id) => {
                ids.insert(r.key.clone(), (user.clone(), id));
            }
            None => problems.push(format!(
                "create {}: {} {}",
                r.key,
                resp.status,
                preview(&resp.body, PREVIEW_CHARS)
            )),
        }
    }

    for (i, step) in case.steps.iter().enumerate() {
        match step {
            Step::Delete { delete } => {
                if let Some((user, id)) = ids.get(delete) {
                    let resp = api.delete_rule(user, id);
                    spent += resp.elapsed;
                    if !(200..300).contains(&resp.status) {
                        problems.push(format!("step {i} delete: {}", resp.status));
                    }
                }
            }
            Step::Post {
                post,
                expect_status,
            } => {
                let ticks: Vec<Value> = post
                    .iter()
                    .map(|t| json!({"symbol": m.symbols[&t.symbol], "price": t.price, "timestamp": offset_time(base, t.t)}))
                    .collect();
                let resp = api.post_ticks(&ticks);
                spent += resp.elapsed;
                if resp.status != *expect_status {
                    problems.push(format!(
                        "step {i}: expected {expect_status}, got {} {}",
                        resp.status,
                        preview(&resp.body, PREVIEW_CHARS)
                    ));
                } else if *expect_status == HTTP_OK && resp.body != json!({"accepted": ticks.len()})
                {
                    problems.push(format!(
                        "step {i}: body {} is not {{\"accepted\": {}}}",
                        preview(&resp.body, 60),
                        ticks.len()
                    ));
                } else if *expect_status == HTTP_BAD_REQUEST
                    && !is_error_body(&resp.body, gates.min_error_reason_chars)
                {
                    problems.push(format!(
                        "step {i}: 400 body {} is not {{\"error\": reason}}",
                        preview(&resp.body, 60)
                    ));
                }
            }
        }
    }

    let by_rule: HashMap<&str, &str> = ids
        .iter()
        .map(|(key, (_, id))| (id.as_str(), key.as_str()))
        .collect();
    let mut got: BTreeMap<String, Fired> = case
        .expected
        .keys()
        .map(|k| (k.clone(), Fired::new()))
        .collect();
    let mut alert_ids = HashSet::new();
    let users: HashSet<&String> = m.users.values().collect();
    for user in users {
        let resp = api.alerts_response(user, &since);
        spent += resp.elapsed;
        for a in crate::client::items(&resp.body, crate::client::ALERTS_KEY) {
            let Some(key) = by_rule.get(alert_rule_id(&a).as_str()) else {
                continue;
            };
            if !alert_ids.insert(a.get("alert_id").map(Value::to_string).unwrap_or_default()) {
                problems.push("duplicate alert_id".to_owned());
            }
            if !ALERT_FIELDS.iter().all(|f| a.get(f).is_some()) {
                problems.push(format!("alert {} misses fields", preview(&a, 40)));
            }
            let trig = a.get("triggered_at").and_then(parse_time);
            let det = a.get("detected_at").and_then(parse_time);
            let symbol = a.get("symbol").and_then(Value::as_str).unwrap_or_default();
            match (trig, det) {
                (Some(t), Some(d)) => {
                    if d < t {
                        problems.push("detected_at before triggered_at".to_owned());
                    }
                    let millis = (t - base).num_milliseconds();
                    *got.entry(key.to_string())
                        .or_default()
                        .entry((m.placeholder(symbol), millis))
                        .or_default() += 1;
                }
                _ => problems.push(format!("unparseable alert {}", preview(&a, PREVIEW_CHARS))),
            }
        }
    }

    for (key, want_list) in &case.expected {
        let mut want = Fired::new();
        for (sym, t) in want_list {
            *want
                .entry((sym.clone(), (t * 1_000.0).round() as i64))
                .or_default() += 1;
        }
        let have = got.get(key).cloned().unwrap_or_default();
        let missing = surplus(&want, &have);
        let extra = surplus(&have, &want);
        if !missing.is_empty() {
            problems.push(format!("{key} missing {}", shown(&missing)));
        }
        if !extra.is_empty() {
            problems.push(format!("{key} extra/duplicate {}", shown(&extra)));
        }
    }

    let expected_total: usize = case.expected.values().map(Vec::len).sum();
    let mut detail = format!(
        "[{}] {} ({expected_total} expected)",
        case.category, case.description
    );
    if !problems.is_empty() {
        let shown: Vec<&str> = problems
            .iter()
            .take(MAX_PROBLEMS_SHOWN)
            .map(String::as_str)
            .collect();
        detail.push_str(&format!(" | {}", shown.join("; ")));
    }
    report.add(
        Section::QaTicks,
        &case.id,
        problems.is_empty(),
        detail,
        spent,
    );
}

fn surplus(a: &Fired, b: &Fired) -> Vec<(String, i64)> {
    a.iter()
        .flat_map(|(pair, n)| {
            std::iter::repeat_n(
                pair.clone(),
                n.saturating_sub(b.get(pair).copied().unwrap_or(0)),
            )
        })
        .collect()
}

fn shown(pairs: &[(String, i64)]) -> String {
    let head: Vec<String> = pairs
        .iter()
        .take(MAX_PAIRS_SHOWN)
        .map(|(s, ms)| format!("({s}, {:.3}s)", *ms as f64 / 1_000.0))
        .collect();
    let more = if pairs.len() > MAX_PAIRS_SHOWN {
        "..."
    } else {
        ""
    };
    format!("[{}]{more}", head.join(", "))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn surplus_counts_repeats() {
        let mut a = Fired::new();
        a.insert(("$A".into(), 20_000), 2);
        let mut b = Fired::new();
        b.insert(("$A".into(), 20_000), 1);
        assert_eq!(surplus(&a, &b), vec![("$A".to_owned(), 20_000)]);
        assert!(surplus(&b, &a).is_empty());
    }
}
