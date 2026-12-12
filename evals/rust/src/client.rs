//! A thin, timed HTTP client for the engine API. Every request's wall time
//! (send + full body read) is recorded per endpoint.

use crate::timing::{Endpoint, Timings};
use percent_encoding::{utf8_percent_encode, NON_ALPHANUMERIC};
use reqwest::blocking::{Client, RequestBuilder};
use reqwest::header::CONTENT_TYPE;
use serde_json::{json, Value};
use std::collections::HashSet;
use std::sync::{Mutex, MutexGuard, PoisonError};
use std::time::{Duration, Instant};

const DEFAULT_TIMEOUT: Duration = Duration::from_secs(30);
const BACKTEST_TIMEOUT: Duration = Duration::from_secs(120);
const JSON_CONTENT_TYPE: &str = "application/json";
/// Status reported when the request never got an HTTP response (DNS, TLS, timeout, ...).
pub const STATUS_TRANSPORT_ERROR: u16 = 0;

pub const RULES_KEY: &str = "rules";
pub const ALERTS_KEY: &str = "alerts";

/// One response: status, parsed body (a JSON string if it was not JSON) and how long it took.
#[derive(Debug)]
pub struct HttpResponse {
    pub status: u16,
    pub body: Value,
    pub elapsed: Duration,
}

impl HttpResponse {
    /// `rule_id` from a create response, if present and non-empty.
    pub fn rule_id(&self) -> Option<String> {
        rule_id_of(&self.body).filter(|id| !id.is_empty())
    }

    /// True if the body carries something a person or agent could read as a reason.
    pub fn has_reason(&self) -> bool {
        match &self.body {
            Value::Null => false,
            Value::String(s) => !s.trim().is_empty(),
            _ => true,
        }
    }
}

/// `rule_id` (or `id`) of a rule object as a string, whether the engine sent a string or a number.
pub fn rule_id_of(rule: &Value) -> Option<String> {
    let id = rule.get("rule_id").or_else(|| rule.get("id"))?;
    match id {
        Value::String(s) => Some(s.clone()),
        Value::Number(n) => Some(n.to_string()),
        _ => None,
    }
}

/// Accepts a bare list or `{"<key>": [...]}`, like the Python script.
pub fn items(payload: &Value, key: &str) -> Vec<Value> {
    match payload {
        Value::Array(list) => list.clone(),
        Value::Object(map) => map
            .get(key)
            .and_then(Value::as_array)
            .cloned()
            .unwrap_or_default(),
        _ => Vec::new(),
    }
}

/// Every rule id in a list-rules response.
pub fn rule_ids_in(payload: &Value) -> HashSet<String> {
    items(payload, RULES_KEY)
        .iter()
        .filter_map(rule_id_of)
        .collect()
}

pub struct Api {
    http: Client,
    base: String,
    timings: Mutex<Timings>,
}

impl Api {
    pub fn new(base: &str) -> anyhow::Result<Self> {
        Ok(Self {
            http: Client::builder().timeout(DEFAULT_TIMEOUT).build()?,
            base: base.trim_end_matches('/').to_owned(),
            timings: Mutex::new(Timings::default()),
        })
    }

    pub fn timings(&self) -> MutexGuard<'_, Timings> {
        self.timings.lock().unwrap_or_else(PoisonError::into_inner)
    }

    fn user_url(&self, user: &str, path: &str) -> String {
        format!("{}/users/{}{}", self.base, encode(user), path)
    }

    pub fn create_rule(&self, user: &str, rule: &Value) -> HttpResponse {
        let req = self.http.post(self.user_url(user, "/rules")).json(rule);
        self.send(Endpoint::CreateRule, req)
    }

    /// Posts a body as-is, for malformed-JSON validation cases.
    pub fn create_rule_raw(&self, user: &str, raw: &str) -> HttpResponse {
        let req = self
            .http
            .post(self.user_url(user, "/rules"))
            .header(CONTENT_TYPE, JSON_CONTENT_TYPE)
            .body(raw.to_owned());
        self.send(Endpoint::CreateRule, req)
    }

    pub fn list_rules(&self, user: &str) -> HttpResponse {
        self.send(
            Endpoint::ListRules,
            self.http.get(self.user_url(user, "/rules")),
        )
    }

    pub fn delete_rule(&self, user: &str, rule_id: &str) -> HttpResponse {
        let url = self.user_url(user, &format!("/rules/{}", encode(rule_id)));
        self.send(Endpoint::DeleteRule, self.http.delete(url))
    }

    pub fn alerts(&self, user: &str, since: &str) -> Vec<Value> {
        items(&self.alerts_response(user, since).body, ALERTS_KEY)
    }

    pub fn alerts_response(&self, user: &str, since: &str) -> HttpResponse {
        let req = self
            .http
            .get(self.user_url(user, "/alerts"))
            .query(&[("since", since)]);
        self.send(Endpoint::ListAlerts, req)
    }

    /// GET on any path under the base URL, timed under `endpoint`.
    pub fn get(&self, endpoint: Endpoint, path: &str) -> HttpResponse {
        self.send(endpoint, self.http.get(format!("{}{path}", self.base)))
    }

    pub fn backtest(&self, user: &str, rule_id: &str, days: u32) -> HttpResponse {
        let url = self.user_url(user, &format!("/rules/{}/backtest", encode(rule_id)));
        let req = self
            .http
            .get(url)
            .query(&[("days", days)])
            .timeout(BACKTEST_TIMEOUT);
        self.send(Endpoint::Backtest, req)
    }

    /// Posts eval ticks. The endpoint is public: no auth header is sent.
    pub fn post_ticks(&self, ticks: &[Value]) -> HttpResponse {
        self.post_ticks_as(Endpoint::EvalTicks, ticks)
    }

    /// Posts eval ticks, timed under `endpoint` so probes can be told apart.
    pub fn post_ticks_as(&self, endpoint: Endpoint, ticks: &[Value]) -> HttpResponse {
        self.post_ticks_body(endpoint, &json!({ "ticks": ticks }))
    }

    /// Posts any JSON body to /eval/ticks, for malformed-input checks.
    pub fn post_ticks_body(&self, endpoint: Endpoint, body: &Value) -> HttpResponse {
        let req = self
            .http
            .post(format!("{}/eval/ticks", self.base))
            .json(body);
        self.send(endpoint, req)
    }

    /// Posts a raw string to /eval/ticks.
    pub fn post_ticks_raw(&self, raw: &str) -> HttpResponse {
        let req = self
            .http
            .post(format!("{}/eval/ticks", self.base))
            .header(CONTENT_TYPE, JSON_CONTENT_TYPE)
            .body(raw.to_owned());
        self.send(Endpoint::EvalTicks, req)
    }

    fn send(&self, endpoint: Endpoint, req: RequestBuilder) -> HttpResponse {
        let started = Instant::now();
        let result = req.send().and_then(|r| {
            let status = r.status().as_u16();
            r.text().map(|text| (status, text))
        });
        let elapsed = started.elapsed();
        self.timings().record(endpoint, elapsed);
        match result {
            Ok((status, text)) => HttpResponse {
                status,
                body: parse_body(&text),
                elapsed,
            },
            Err(e) => HttpResponse {
                status: STATUS_TRANSPORT_ERROR,
                body: json!({ "error": e.to_string() }),
                elapsed,
            },
        }
    }
}

fn encode(segment: &str) -> String {
    utf8_percent_encode(segment, NON_ALPHANUMERIC).to_string()
}

fn parse_body(text: &str) -> Value {
    if text.is_empty() {
        return Value::Null;
    }
    serde_json::from_str(text).unwrap_or_else(|_| Value::String(text.to_owned()))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn items_accepts_list_or_wrapped() {
        assert_eq!(items(&json!([1, 2]), "rules").len(), 2);
        assert_eq!(items(&json!({"rules": [1]}), "rules").len(), 1);
        assert!(items(&json!({"other": [1]}), "rules").is_empty());
        assert!(items(&json!("text"), "rules").is_empty());
    }

    #[test]
    fn rule_id_accepts_string_or_number() {
        assert_eq!(rule_id_of(&json!({"rule_id": "r1"})).as_deref(), Some("r1"));
        assert_eq!(rule_id_of(&json!({"id": 7})).as_deref(), Some("7"));
        assert_eq!(rule_id_of(&json!({})), None);
    }

    #[test]
    fn body_falls_back_to_text() {
        assert_eq!(parse_body(""), Value::Null);
        assert_eq!(parse_body("{\"a\":1}"), json!({"a": 1}));
        assert_eq!(parse_body("oops"), json!("oops"));
    }

    #[test]
    fn user_ids_are_path_encoded() {
        assert_eq!(encode("eval/a b"), "eval%2Fa%20b");
    }
}
