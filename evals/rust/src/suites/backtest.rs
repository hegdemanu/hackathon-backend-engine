use crate::cases::BacktestCase;
use crate::client::{items, Api, ALERTS_KEY};
use crate::report::{Report, Section};
use crate::timefmt::parse_time;
use serde_json::Value;
use std::collections::BTreeMap;

const HTTP_CREATED: u16 = 201;
const HTTP_OK: u16 = 200;
const UNPARSEABLE_SYMBOL: &str = "<unparseable>";
const UNPARSEABLE_PREVIEW_CHARS: usize = 60;

/// A multiset of (symbol, date) pairs: repeats count, so a duplicate alert is an extra.
type AlertCounts = BTreeMap<(String, String), usize>;

/// `backtest?days=N` returns exactly the expected alerts: no misses, no extras, no repeats.
/// Used for both the daily and the fundamentals sections.
pub fn run(
    api: &Api,
    user: &str,
    cases: &[BacktestCase],
    section: Section,
    title: &str,
    report: &mut Report,
) {
    report.section(title);
    for c in cases {
        let created = api.create_rule(user, &c.rule);
        let Some(rule_id) = created.rule_id().filter(|_| created.status == HTTP_CREATED) else {
            let detail = format!("{}: create failed ({})", c.description, created.status);
            report.add(section, &c.id, false, detail, created.elapsed);
            continue;
        };
        let resp = api.backtest(user, &rule_id, c.days);
        if resp.status != HTTP_OK {
            let detail = format!("{}: backtest returned {}", c.description, resp.status);
            report.add(section, &c.id, false, detail, resp.elapsed);
            continue;
        }
        let got = count_alerts(&items(&resp.body, ALERTS_KEY));
        let want = count_pairs(
            c.expected
                .iter()
                .map(|e| (e.symbol.clone(), e.date.clone())),
        );
        let missing = difference(&want, &got);
        let extra = difference(&got, &want);
        let mut detail = c.description.clone();
        if !missing.is_empty() {
            detail.push_str(&format!(" | missing {missing:?}"));
        }
        if !extra.is_empty() {
            detail.push_str(&format!(" | extra or repeated {extra:?}"));
        }
        report.add(
            section,
            &c.id,
            missing.is_empty() && extra.is_empty(),
            detail,
            resp.elapsed,
        );
    }
}

fn count_alerts(alerts: &[Value]) -> AlertCounts {
    count_pairs(alerts.iter().map(|a| {
        let symbol = a.get("symbol").and_then(Value::as_str);
        let date = a
            .get("triggered_at")
            .and_then(parse_time)
            .map(|t| t.date_naive().to_string());
        match (symbol, date) {
            (Some(s), Some(d)) => (s.to_owned(), d),
            _ => (
                UNPARSEABLE_SYMBOL.to_owned(),
                a.to_string()
                    .chars()
                    .take(UNPARSEABLE_PREVIEW_CHARS)
                    .collect(),
            ),
        }
    }))
}

fn count_pairs(pairs: impl Iterator<Item = (String, String)>) -> AlertCounts {
    let mut counts = AlertCounts::new();
    for pair in pairs {
        *counts.entry(pair).or_default() += 1;
    }
    counts
}

/// Multiset difference `a - b`, expanded into a sorted list.
fn difference(a: &AlertCounts, b: &AlertCounts) -> Vec<(String, String)> {
    a.iter()
        .flat_map(|(pair, n)| {
            let surplus = n.saturating_sub(b.get(pair).copied().unwrap_or(0));
            std::iter::repeat_n(pair.clone(), surplus)
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn repeats_count_as_extras() {
        let got = count_alerts(&[
            json!({"symbol": "AAPL", "triggered_at": "2026-11-11"}),
            json!({"symbol": "AAPL", "triggered_at": "2026-11-11T00:00:00Z"}),
        ]);
        let want = count_pairs(std::iter::once((
            "AAPL".to_owned(),
            "2026-11-11".to_owned(),
        )));
        assert!(difference(&want, &got).is_empty());
        assert_eq!(
            difference(&got, &want),
            vec![("AAPL".to_owned(), "2026-11-11".to_owned())]
        );
    }

    #[test]
    fn unparseable_alerts_are_extras() {
        let got = count_alerts(&[json!({"symbol": "AAPL"})]);
        assert_eq!(got.keys().next().unwrap().0, UNPARSEABLE_SYMBOL);
    }
}
