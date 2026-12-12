//! The API contract the brief spells out: shapes, time format, ordering, `since`,
//! ownership, 404s, malformed eval ticks, and a machine-readable description.

use super::{base_time, is_error_body, offset_time, preview, Gates};
use crate::client::{items, rule_id_of, Api, ALERTS_KEY, RULES_KEY};
use crate::report::{Report, Section};
use crate::timefmt::{now_rfc3339, parse_time};
use crate::timing::Endpoint;
use serde_json::{json, Value};
use std::time::Duration;

const HTTP_OK: u16 = 200;
const HTTP_CREATED: u16 = 201;
const HTTP_BAD_REQUEST: u16 = 400;
const HTTP_NOT_FOUND: u16 = 404;
const RULE_FIELDS: [&str; 4] = ["rule_id", "name", "symbols", "condition"];
const ALERT_FIELDS: [&str; 6] = [
    "alert_id",
    "rule_id",
    "symbol",
    "triggered_at",
    "detected_at",
    "values",
];
const OPENAPI_PATHS: [&str; 3] = ["/openapi.json", "/openapi.yaml", "/docs/openapi.json"];
const LEVEL: f64 = 100.0;
const BELOW: f64 = 99.0;
const ABOVE: f64 = 101.0;
const UNKNOWN_RULE: &str = "r_does_not_exist";
/// Lets the second batch's alerts get a strictly later detected_at than the mid point.
const SINCE_GAP: Duration = Duration::from_millis(10);
const PREVIEW_CHARS: usize = 60;
const DAILY_SYMBOL: &str = "AAPL";
const BACKTEST_DAYS: u32 = 30;
const BBANDS_DAILY_PERIOD: u32 = 20;
/// Price crossing a short daily SMA happens several times a month, which gives the
/// band operand alerts to show its value in; a band alone rarely has an edge.
const CROSS_SMA_PERIOD: u32 = 3;
const UPPER_BAND: &str = "upper_band";
const EVAL_PREFIX: &str = "EVAL:";
const MIDDLE_BAND: &str = "middle_band";

/// One backtest alert reduced to what K-OUTPUT-* compare: its date and every number in its values.
type DailyAlert = (Option<String>, Vec<f64>);

pub fn run(api: &Api, gates: &Gates, run_id: &str, report: &mut Report) {
    report.section("QA API contract gates");
    let min = gates.min_error_reason_chars;
    let user = format!("qa-{run_id}-contract");
    let other = format!("{user}-other");
    let symbol = format!("EVAL:QA{}K", run_id.to_uppercase());
    let condition =
        json!({"left": {"price": {}}, "op": "crosses_above", "right": {"value": LEVEL}});
    let body = json!({"name": "contract", "symbols": [symbol], "condition": condition});

    let created = api.create_rule(&user, &body);
    let rid = created
        .body
        .get("rule_id")
        .and_then(Value::as_str)
        .map(str::to_owned);
    let gate = |report: &mut Report, id: &str, ok: bool, detail: String, elapsed: Duration| {
        report.add(Section::QaContract, id, ok, detail, elapsed);
    };
    gate(
        report,
        "K-CREATE",
        created.status == HTTP_CREATED && rid.as_deref().is_some_and(|s| !s.is_empty()),
        format!(
            "create returns 201 {{\"rule_id\": string}} (got {})",
            created.status
        ),
        created.elapsed,
    );
    let Some(rid) = rid else { return };

    let listed = api.list_rules(&user);
    let rules = listed
        .body
        .get(RULES_KEY)
        .and_then(Value::as_array)
        .cloned();
    let mine: Vec<Value> = rules
        .iter()
        .flatten()
        .filter(|r| rule_id_of(r).as_deref() == Some(rid.as_str()))
        .cloned()
        .collect();
    let shape_ok = listed.status == HTTP_OK
        && rules.is_some()
        && mine.len() == 1
        && RULE_FIELDS.iter().all(|f| mine[0].get(f).is_some());
    gate(
        report,
        "K-LIST-SHAPE",
        shape_ok,
        format!("GET rules is {{\"rules\": [...]}} with {RULE_FIELDS:?}"),
        listed.elapsed,
    );
    let round_trip =
        shape_ok && mine[0]["condition"] == condition && mine[0]["symbols"] == json!([symbol]);
    gate(
        report,
        "K-ROUNDTRIP",
        round_trip,
        "listed condition and symbols equal what was posted".into(),
        Duration::ZERO,
    );

    let base = base_time();
    let tick = |price: f64, s: f64| json!({"symbol": symbol, "price": price, "timestamp": offset_time(base, s)});
    let since0 = now_rfc3339();
    api.post_ticks(&[tick(BELOW, 0.0), tick(ABOVE, 1.0)]);
    let mid = now_rfc3339();
    std::thread::sleep(SINCE_GAP);
    api.post_ticks(&[tick(BELOW, 2.0), tick(ABOVE, 3.0)]);

    let resp = api.alerts_response(&user, &since0);
    let alerts = resp
        .body
        .get(ALERTS_KEY)
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default();
    let shape = resp.status == HTTP_OK
        && resp.body.get(ALERTS_KEY).is_some_and(Value::is_array)
        && alerts.len() == 2
        && alerts
            .iter()
            .all(|a| ALERT_FIELDS.iter().all(|f| a.get(f).is_some()));
    gate(
        report,
        "K-ALERTS-SHAPE",
        shape,
        format!(
            "GET alerts is {{\"alerts\": [...]}}, every field present (got {}, {} alerts)",
            resp.status,
            alerts.len()
        ),
        resp.elapsed,
    );
    let z_times = !alerts.is_empty()
        && alerts.iter().all(|a| {
            ["triggered_at", "detected_at"].iter().all(|k| {
                a.get(k)
                    .and_then(Value::as_str)
                    .is_some_and(|s| s.ends_with('Z'))
            })
        });
    gate(
        report,
        "K-TIME-FORMAT",
        z_times,
        "triggered_at and detected_at are RFC 3339 UTC strings ending in Z".into(),
        Duration::ZERO,
    );
    let detected: Vec<_> = alerts
        .iter()
        .filter_map(|a| a.get("detected_at").and_then(parse_time))
        .collect();
    let ordered = !detected.is_empty() && detected.windows(2).all(|w| w[0] <= w[1]);
    gate(
        report,
        "K-ORDER",
        ordered,
        "alerts are oldest first by detected_at".into(),
        Duration::ZERO,
    );
    let mut triggered: Vec<_> = alerts
        .iter()
        .filter_map(|a| a.get("triggered_at").and_then(parse_time))
        .collect();
    triggered.sort();
    let want: Vec<_> = [1.0, 3.0]
        .iter()
        .filter_map(|s| parse_time(&json!(offset_time(base, *s))))
        .collect();
    gate(
        report,
        "K-TRIGGERED-EXACT",
        triggered == want,
        "triggered_at equals the firing tick's timestamp to the millisecond".into(),
        Duration::ZERO,
    );

    let later = api.alerts_response(&user, &mid);
    let n_later = items(&later.body, ALERTS_KEY).len();
    gate(
        report,
        "K-SINCE",
        later.status == HTTP_OK && n_later == 1,
        format!("since filters by detected_at: only the second alert is at or after the mid point (got {n_later})"),
        later.elapsed,
    );
    let bad_since = api.alerts_response(&user, "yesterday");
    gate(
        report,
        "K-SINCE-BAD",
        bad_since.status == HTTP_BAD_REQUEST && is_error_body(&bad_since.body, min),
        format!(
            "an unparseable since returns 400 with a reason (got {})",
            bad_since.status
        ),
        bad_since.elapsed,
    );

    let foreign = api.delete_rule(&other, &rid);
    let kept = crate::client::rule_ids_in(&api.list_rules(&user).body).contains(&rid);
    gate(
        report,
        "K-DEL-OTHER",
        foreign.status == HTTP_NOT_FOUND && kept,
        format!(
            "another user cannot delete the rule: 404, rule kept (got {})",
            foreign.status
        ),
        foreign.elapsed,
    );
    let unknown = api.delete_rule(&user, UNKNOWN_RULE);
    gate(
        report,
        "K-DEL-404",
        unknown.status == HTTP_NOT_FOUND && is_error_body(&unknown.body, min),
        format!(
            "deleting an unknown rule returns 404 with a reason (got {})",
            unknown.status
        ),
        unknown.elapsed,
    );
    let bt = api.backtest(&user, UNKNOWN_RULE, 30);
    gate(
        report,
        "K-BT-404",
        bt.status == HTTP_NOT_FOUND,
        format!(
            "backtest of an unknown rule returns 404 (got {})",
            bt.status
        ),
        bt.elapsed,
    );

    let later_ts = offset_time(base, 9.0);
    let bad_ticks = [
        (
            "K-TICK-PRICE",
            json!({"ticks": [{"symbol": symbol, "price": "abc", "timestamp": later_ts}]}),
        ),
        (
            "K-TICK-NOPRICE",
            json!({"ticks": [{"symbol": symbol, "timestamp": later_ts}]}),
        ),
        (
            "K-TICK-TIME",
            json!({"ticks": [{"symbol": symbol, "price": 1, "timestamp": "noon"}]}),
        ),
        (
            "K-TICK-NOSYM",
            json!({"ticks": [{"price": 1, "timestamp": later_ts}]}),
        ),
    ];
    let raw = api.post_ticks_raw("not json");
    let tick_gate = |report: &mut Report, id: &str, resp: crate::client::HttpResponse| {
        let ok = resp.status == HTTP_BAD_REQUEST && is_error_body(&resp.body, min);
        let detail = format!(
            "malformed eval ticks return 400 {{\"error\": ...}} (got {} {})",
            resp.status,
            preview(&resp.body, PREVIEW_CHARS)
        );
        report.add(Section::QaContract, id, ok, detail, resp.elapsed);
    };
    tick_gate(report, "K-TICK-JSON", raw);
    for (id, body) in bad_ticks {
        tick_gate(report, id, api.post_ticks_body(Endpoint::EvalTicks, &body));
    }

    let deleted = api.delete_rule(&user, &rid);
    gate(
        report,
        "K-DELETE",
        (200..300).contains(&deleted.status),
        format!("delete own rule returns 2xx (got {})", deleted.status),
        deleted.elapsed,
    );
    let found = OPENAPI_PATHS.iter().find(|path| {
        let r = api.get(Endpoint::OpenApi, path);
        r.status == HTTP_OK && r.body.get("openapi").is_some() && r.body.get("paths").is_some()
    });
    gate(
        report,
        "K-OPENAPI",
        found.is_some(),
        format!(
            "a machine-readable OpenAPI document is served ({})",
            found.copied().unwrap_or("none found")
        ),
        Duration::ZERO,
    );
    run_eval_case(api, run_id, report);
    run_daily_outputs(api, run_id, report);
}

/// EVAL: symbols exist only in the caller's ticks, so the engine must keep their spelling:
/// a rule on `EVAL:Qa…Mixed` lists it as sent and hears ticks for exactly that symbol.
fn run_eval_case(api: &Api, run_id: &str, report: &mut Report) {
    let user = format!("qa-{run_id}-evalcase");
    let symbol = format!("{EVAL_PREFIX}Qa{run_id}Mixed");
    let shouted = format!(
        "{EVAL_PREFIX}{}",
        symbol[EVAL_PREFIX.len()..].to_uppercase()
    );
    let body = json!({
        "name": "eval case",
        "symbols": [symbol],
        "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": LEVEL}},
    });
    let created = api.create_rule(&user, &body);
    let rid = created.rule_id().filter(|_| created.status == HTTP_CREATED);
    let listed: Vec<Value> = items(&api.list_rules(&user).body, RULES_KEY)
        .into_iter()
        .filter(|r| rid.is_some() && r.get("rule_id").and_then(Value::as_str) == rid.as_deref())
        .filter_map(|r| r.get("symbols").cloned())
        .collect();
    let base = base_time();
    let since = now_rfc3339();
    let ticks = |sym: &str| -> Vec<Value> {
        [BELOW, ABOVE]
            .iter()
            .enumerate()
            .map(|(i, p)| json!({"symbol": sym, "price": p, "timestamp": offset_time(base, i as f64)}))
            .collect()
    };
    api.post_ticks(&ticks(&shouted));
    api.post_ticks(&ticks(&symbol));
    let fired: Vec<String> = api
        .alerts(&user, &since)
        .iter()
        .filter_map(|a| a.get("symbol").and_then(Value::as_str).map(str::to_owned))
        .collect();
    let ok = rid.is_some() && listed == vec![json!([symbol])] && fired == vec![symbol.clone()];
    report.add(
        Section::QaContract,
        "K-EVAL-CASE",
        ok,
        format!(
            "EVAL: symbols keep their exact spelling: listed {listed:?}, alerts on {fired:?} \
             (want [[{symbol:?}]] and one alert on it, none from {shouted:?})"
        ),
        Duration::ZERO,
    );
    if let Some(rid) = rid {
        api.delete_rule(&user, &rid);
    }
}

/// The brief: without `output` a multi-line indicator reads its first line, `upper_band` for bbands.
fn run_daily_outputs(api: &Api, run_id: &str, report: &mut Report) {
    let user = format!("qa-{run_id}-outputs");
    let default = daily_band_alerts(api, &user, None);
    let upper = daily_band_alerts(api, &user, Some(UPPER_BAND));
    let middle = daily_band_alerts(api, &user, Some(MIDDLE_BAND));
    let count = |a: &Option<Vec<DailyAlert>>| a.as_ref().map_or(0, Vec::len);
    let same = default.as_ref().is_some_and(|d| !d.is_empty()) && default == upper;
    report.add(
        Section::QaContract,
        "K-OUTPUT-DAILY",
        same,
        format!(
            "backtest of bbands(1day) without output equals output upper_band on {DAILY_SYMBOL} ({} vs {} alerts)",
            count(&default),
            count(&upper)
        ),
        Duration::ZERO,
    );
    let values = |a: &Vec<DailyAlert>| a.iter().map(|(_, n)| n.clone()).collect::<Vec<_>>();
    let honoured = match (&default, &middle) {
        (Some(d), Some(m)) => !d.is_empty() && !m.is_empty() && values(d) != values(m),
        _ => false,
    };
    report.add(
        Section::QaContract,
        "K-OUTPUT-HONOURED",
        honoured,
        "output middle_band reads a different line than the default (values differ)".to_owned(),
        Duration::ZERO,
    );
}

/// Backtest of `price crosses sma(3) and bbands(1day) > 0` on the daily symbol, or None when any step fails.
fn daily_band_alerts(api: &Api, user: &str, output: Option<&str>) -> Option<Vec<DailyAlert>> {
    let mut spec =
        json!({"name": "bbands", "interval": "1day", "time_period": BBANDS_DAILY_PERIOD});
    if let Some(o) = output {
        spec["output"] = json!(o);
    }
    let body = json!({
        "name": format!("bands-{}", output.unwrap_or("default")),
        "symbols": [DAILY_SYMBOL],
        "condition": {"all": [
            {"left": {"price": {}}, "op": "crosses_above",
             "right": {"indicator": {"name": "sma", "interval": "1day", "time_period": CROSS_SMA_PERIOD}}},
            {"left": {"indicator": spec}, "op": "gt", "right": {"value": 0}},
        ]},
    });
    let created = api.create_rule(user, &body);
    let rid = created
        .rule_id()
        .filter(|_| created.status == HTTP_CREATED)?;
    let bt = api.backtest(user, &rid, BACKTEST_DAYS);
    api.delete_rule(user, &rid);
    if bt.status != HTTP_OK {
        return None;
    }
    let alerts = bt.body.get(ALERTS_KEY)?.as_array()?;
    Some(
        alerts
            .iter()
            .map(|a| {
                let mut nums = numbers(a.get("values").unwrap_or(&Value::Null));
                nums.sort_by(f64::total_cmp);
                let at = a
                    .get("triggered_at")
                    .and_then(Value::as_str)
                    .map(str::to_owned);
                (at, nums)
            })
            .collect(),
    )
}

/// Every number inside an alert's values, whatever shape the engine gives them.
fn numbers(node: &Value) -> Vec<f64> {
    match node {
        Value::Number(n) => n.as_f64().into_iter().collect(),
        Value::Array(items) => items.iter().flat_map(numbers).collect(),
        Value::Object(map) => map.values().flat_map(numbers).collect(),
        _ => Vec::new(),
    }
}

#[cfg(test)]
mod tests {
    use super::numbers;
    use serde_json::json;

    #[test]
    fn numbers_walks_any_shape() {
        let v = json!({"bbands": 3.5, "nested": [1, {"x": 2}], "flag": true, "s": "7"});
        let mut got = numbers(&v);
        got.sort_by(f64::total_cmp);
        assert_eq!(got, vec![1.0, 2.0, 3.5]);
    }
}
