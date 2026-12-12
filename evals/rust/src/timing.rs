//! Latency samples and percentile summaries.

use serde::Serialize;
use std::collections::BTreeMap;
use std::fmt;
use std::time::Duration;

const MILLIS_PER_SECOND: f64 = 1_000.0;
const P50: f64 = 0.50;
const P95: f64 = 0.95;
const P99: f64 = 0.99;

/// The engine endpoint a request went to, so timings can be grouped per endpoint.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Endpoint {
    CreateRule,
    ListRules,
    DeleteRule,
    ListAlerts,
    Backtest,
    EvalTicks,
    EvalTicksSingle,
    ScaleProbe,
    OpenApi,
}

impl Endpoint {
    pub fn label(self) -> &'static str {
        match self {
            Self::CreateRule => "POST   /users/{id}/rules",
            Self::ListRules => "GET    /users/{id}/rules",
            Self::DeleteRule => "DELETE /users/{id}/rules/{rule_id}",
            Self::ListAlerts => "GET    /users/{id}/alerts",
            Self::Backtest => "GET    /users/{id}/rules/{rule_id}/backtest",
            Self::EvalTicks => "POST   /eval/ticks",
            Self::EvalTicksSingle => "POST   /eval/ticks (single tick)",
            Self::ScaleProbe => "POST   /eval/ticks (scale probe)",
            Self::OpenApi => "GET    OpenAPI document",
        }
    }
}

/// Every request duration seen in a run, grouped by endpoint.
#[derive(Debug, Default)]
pub struct Timings {
    samples: BTreeMap<Endpoint, Vec<Duration>>,
}

impl Timings {
    pub fn record(&mut self, endpoint: Endpoint, elapsed: Duration) {
        self.samples.entry(endpoint).or_default().push(elapsed);
    }

    /// Samples of one endpoint in milliseconds.
    pub fn millis(&self, endpoint: Endpoint) -> Vec<f64> {
        self.samples
            .get(&endpoint)
            .map(|s| s.iter().map(|d| as_millis(*d)).collect())
            .unwrap_or_default()
    }

    pub fn summaries(&self) -> Vec<(Endpoint, LatencyStats)> {
        self.samples
            .iter()
            .filter_map(|(endpoint, samples)| {
                let millis: Vec<f64> = samples.iter().map(|d| as_millis(*d)).collect();
                LatencyStats::from_millis(&millis).map(|s| (*endpoint, s))
            })
            .collect()
    }
}

pub fn as_millis(d: Duration) -> f64 {
    d.as_secs_f64() * MILLIS_PER_SECOND
}

/// Count, extremes, mean and nearest-rank percentiles, all in milliseconds.
/// Values may be negative (detection lag measured across two clocks can be).
#[derive(Debug, Clone, Copy, PartialEq, Serialize)]
pub struct LatencyStats {
    pub count: usize,
    pub min_ms: f64,
    pub mean_ms: f64,
    pub p50_ms: f64,
    pub p95_ms: f64,
    pub p99_ms: f64,
    pub max_ms: f64,
}

impl LatencyStats {
    pub fn from_millis(samples: &[f64]) -> Option<Self> {
        if samples.is_empty() {
            return None;
        }
        let mut sorted = samples.to_vec();
        sorted.sort_by(f64::total_cmp);
        let count = sorted.len();
        Some(Self {
            count,
            min_ms: sorted[0],
            mean_ms: sorted.iter().sum::<f64>() / count as f64,
            p50_ms: nearest_rank(&sorted, P50),
            p95_ms: nearest_rank(&sorted, P95),
            p99_ms: nearest_rank(&sorted, P99),
            max_ms: sorted[count - 1],
        })
    }
}

impl fmt::Display for LatencyStats {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(
            f,
            "n={:<4} min {:>9.2}  p50 {:>9.2}  p95 {:>9.2}  p99 {:>9.2}  max {:>9.2}  mean {:>9.2} ms",
            self.count, self.min_ms, self.p50_ms, self.p95_ms, self.p99_ms, self.max_ms, self.mean_ms
        )
    }
}

/// Nearest-rank percentile: the smallest sample with at least `q` of the samples at or below it.
fn nearest_rank(sorted: &[f64], q: f64) -> f64 {
    let rank = (q * sorted.len() as f64).ceil() as usize;
    sorted[rank.clamp(1, sorted.len()) - 1]
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn percentiles_use_nearest_rank() {
        let samples: Vec<f64> = (1..=100).map(f64::from).collect();
        let s = LatencyStats::from_millis(&samples).unwrap();
        assert_eq!(
            (s.min_ms, s.p50_ms, s.p95_ms, s.p99_ms, s.max_ms),
            (1.0, 50.0, 95.0, 99.0, 100.0)
        );
        assert_eq!(s.mean_ms, 50.5);
    }

    #[test]
    fn single_sample_is_every_percentile() {
        let s = LatencyStats::from_millis(&[7.0]).unwrap();
        assert_eq!((s.p50_ms, s.p99_ms), (7.0, 7.0));
    }

    #[test]
    fn empty_has_no_stats() {
        assert_eq!(LatencyStats::from_millis(&[]), None);
    }

    #[test]
    fn timings_group_by_endpoint() {
        let mut t = Timings::default();
        t.record(Endpoint::Backtest, Duration::from_millis(10));
        t.record(Endpoint::Backtest, Duration::from_millis(30));
        t.record(Endpoint::CreateRule, Duration::from_millis(2));
        let s = t.summaries();
        assert_eq!(s.len(), 2);
        assert_eq!(s[0].0, Endpoint::CreateRule);
        assert_eq!(s[1].1.count, 2);
    }
}
