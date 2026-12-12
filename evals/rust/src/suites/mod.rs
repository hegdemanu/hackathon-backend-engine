//! One module per section of checks. Each mirrors the matching function in `run_evals.py`;
//! `ticks` is an addition that only this suite has.

pub mod backtest;
pub mod crud;
pub mod health;
pub mod restart;
pub mod stream;
pub mod ticks;
pub mod validation;

use serde_json::Value;

/// Suffix for the second user in isolation checks, as in the Python script.
const OTHER_USER_SUFFIX: &str = "-other";

pub fn other_user(user: &str) -> String {
    format!("{user}{OTHER_USER_SUFFIX}")
}

/// An alert's `rule_id` as a string, whether the engine sent a string or a number.
pub fn alert_rule_id(alert: &Value) -> String {
    match alert.get("rule_id") {
        Some(Value::String(s)) => s.clone(),
        Some(Value::Number(n)) => n.to_string(),
        _ => String::new(),
    }
}

/// A random lowercase hex id, for fresh users and symbols on every run.
pub fn random_hex(bytes: usize) -> String {
    use rand::RngCore;
    let mut buf = vec![0u8; bytes];
    rand::thread_rng().fill_bytes(&mut buf);
    buf.iter().map(|b| format!("{b:02x}")).collect()
}
