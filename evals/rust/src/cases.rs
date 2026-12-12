//! The shape of `evals/public_cases.json` (and of the hidden set, which uses the same kinds).

use serde::Deserialize;
use serde_json::Value;

#[derive(Debug, Deserialize)]
pub struct Cases {
    pub valid_until: Option<String>,
    pub valid_note: Option<String>,
    pub validation: Vec<ValidationCase>,
    pub daily: Vec<BacktestCase>,
    #[serde(default)]
    pub fundamentals: Vec<BacktestCase>,
    pub stream: Vec<StreamCase>,
}

#[derive(Debug, Deserialize)]
pub struct ValidationCase {
    pub id: String,
    pub description: String,
    /// A JSON rule body, or ...
    pub body: Option<Value>,
    /// ... a raw string sent as-is (for malformed JSON).
    pub raw_body: Option<String>,
    pub expect_status: u16,
}

#[derive(Debug, Deserialize)]
pub struct BacktestCase {
    pub id: String,
    pub description: String,
    pub rule: Value,
    pub days: u32,
    pub expected: Vec<ExpectedAlert>,
}

#[derive(Debug, Deserialize)]
pub struct ExpectedAlert {
    pub symbol: String,
    pub date: String,
}

#[derive(Debug, Deserialize)]
pub struct StreamCase {
    pub id: String,
    pub description: String,
    pub rule: Value,
    pub expected_count: usize,
}

impl Cases {
    pub fn load(path: &std::path::Path) -> anyhow::Result<Self> {
        let text = std::fs::read_to_string(path)
            .map_err(|e| anyhow::anyhow!("reading cases file {}: {e}", path.display()))?;
        Ok(serde_json::from_str(&text)?)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn public_cases_parse() {
        let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../public_cases.json");
        let cases = Cases::load(&path).expect("public_cases.json parses");
        assert!(!cases.validation.is_empty());
        assert!(!cases.daily.is_empty());
        assert!(!cases.stream.is_empty());
        assert!(cases
            .validation
            .iter()
            .all(|c| c.body.is_some() || c.raw_body.is_some()));
    }
}
