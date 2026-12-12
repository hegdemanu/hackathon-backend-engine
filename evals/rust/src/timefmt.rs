//! Timestamp parsing that matches what `run_evals.py` accepts: RFC 3339 strings,
//! bare dates, and unix seconds or milliseconds.

use chrono::{DateTime, NaiveDate, NaiveDateTime, SecondsFormat, TimeZone, Utc};
use serde_json::Value;

/// Numbers above this are unix milliseconds, below it unix seconds.
const UNIX_MILLIS_THRESHOLD: f64 = 1e11;
const MILLIS_PER_SECOND: f64 = 1_000.0;
const DATE_ONLY_FORMAT: &str = "%Y-%m-%d";
const NAIVE_DATETIME_FORMAT: &str = "%Y-%m-%dT%H:%M:%S%.f";

/// Parses a JSON timestamp the engine returned. Returns `None` if it has no recognisable shape.
pub fn parse_time(value: &Value) -> Option<DateTime<Utc>> {
    match value {
        Value::Number(n) => {
            let raw = n.as_f64()?;
            let seconds = if raw > UNIX_MILLIS_THRESHOLD {
                raw / MILLIS_PER_SECOND
            } else {
                raw
            };
            let millis = (seconds * MILLIS_PER_SECOND).round() as i64;
            Utc.timestamp_millis_opt(millis).single()
        }
        Value::String(s) => parse_time_str(s),
        _ => None,
    }
}

fn parse_time_str(s: &str) -> Option<DateTime<Utc>> {
    if let Ok(t) = DateTime::parse_from_rfc3339(s) {
        return Some(t.with_timezone(&Utc));
    }
    if let Ok(d) = NaiveDate::parse_from_str(s, DATE_ONLY_FORMAT) {
        return d.and_hms_opt(0, 0, 0).map(|t| t.and_utc());
    }
    NaiveDateTime::parse_from_str(s, NAIVE_DATETIME_FORMAT)
        .ok()
        .map(|t| t.and_utc())
}

/// Formats a time the way the brief does: RFC 3339, UTC, millisecond precision, `Z` suffix.
pub fn to_rfc3339(t: DateTime<Utc>) -> String {
    t.to_rfc3339_opts(SecondsFormat::Millis, true)
}

pub fn now_rfc3339() -> String {
    to_rfc3339(Utc::now())
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn parses_every_accepted_shape() {
        let want = Utc.with_ymd_and_hms(2026, 12, 12, 15, 0, 0).unwrap();
        assert_eq!(parse_time(&json!("2026-12-12T15:00:00Z")), Some(want));
        assert_eq!(parse_time(&json!("2026-12-12T19:00:00+04:00")), Some(want));
        assert_eq!(parse_time(&json!(want.timestamp())), Some(want));
        assert_eq!(parse_time(&json!(want.timestamp_millis())), Some(want));
        assert_eq!(
            parse_time(&json!("2026-12-12")).map(|t| t.date_naive()),
            Some(want.date_naive())
        );
        assert_eq!(parse_time(&json!(null)), None);
        assert_eq!(parse_time(&json!("yesterday")), None);
    }

    #[test]
    fn formats_with_millis_and_z() {
        let t = Utc.with_ymd_and_hms(2026, 12, 12, 15, 0, 0).unwrap();
        assert_eq!(to_rfc3339(t), "2026-12-12T15:00:00.000Z");
    }
}
