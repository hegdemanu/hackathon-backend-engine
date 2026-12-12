//! Pass/fail results, the level score (same table as `run_evals.py`) and the timing report.

use crate::timing::{as_millis, Endpoint, LatencyStats, Timings};
use clap::ValueEnum;
use serde::Serialize;
use std::collections::BTreeMap;
use std::time::Duration;

/// A group of checks. Selectable ones can be passed to `--only`.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, ValueEnum, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Section {
    #[value(skip)]
    Reachability,
    Validation,
    Crud,
    Daily,
    Fundamentals,
    Stream,
    /// `POST /eval/ticks` correctness and throughput. Not in the Python script.
    Ticks,
    #[value(skip)]
    Restart,
    /// Strict QA: validation bodies and exact error shape.
    QaValidation,
    /// Strict QA: API contract (shapes, since, ownership, 404s, OpenAPI).
    QaContract,
    /// Strict QA: exact alert sets on generated eval tick cases.
    QaTicks,
    /// Strict QA: engine-time latency budgets.
    QaLatency,
    /// Strict QA: design gates at scale. Creates thousands of rules; use a local engine.
    QaScale,
}

impl Section {
    pub fn name(self) -> &'static str {
        match self {
            Self::Reachability => "reachability",
            Self::Validation => "validation",
            Self::Crud => "crud",
            Self::Daily => "daily",
            Self::Fundamentals => "fundamentals",
            Self::Stream => "stream",
            Self::Ticks => "ticks",
            Self::Restart => "restart",
            Self::QaValidation => "qa-validation",
            Self::QaContract => "qa-contract",
            Self::QaTicks => "qa-ticks",
            Self::QaLatency => "qa-latency",
            Self::QaScale => "qa-scale",
        }
    }
}

/// Sections that must fully pass for a level to count, and its points (from `run_evals.py`).
struct Level {
    number: u8,
    name: &'static str,
    points: u32,
    needs: &'static [Section],
}

const LEVELS: [Level; 3] = [
    Level {
        number: 1,
        name: "Daily data",
        points: 10,
        needs: &[
            Section::Reachability,
            Section::Validation,
            Section::Crud,
            Section::Daily,
        ],
    },
    Level {
        number: 2,
        name: "Stream",
        points: 15,
        needs: &[
            Section::Reachability,
            Section::Validation,
            Section::Crud,
            Section::Stream,
        ],
    },
    Level {
        number: 3,
        name: "Restart",
        points: 15,
        needs: &[Section::Reachability, Section::Restart],
    },
];

#[derive(Debug, Serialize)]
pub struct CaseResult {
    pub section: Section,
    pub id: String,
    pub ok: bool,
    pub detail: String,
    /// Wall time of the check itself (its requests and any waiting it does).
    pub elapsed_ms: f64,
}

#[derive(Debug, Serialize)]
pub struct LevelResult {
    pub level: u8,
    pub name: &'static str,
    pub passed: bool,
    pub points: u32,
    pub max: u32,
}

#[derive(Debug, Serialize)]
pub struct Tally {
    pub passed: usize,
    pub total: usize,
}

#[derive(Debug, Serialize)]
pub struct Summary {
    pub sections: BTreeMap<&'static str, Tally>,
    pub levels: Vec<LevelResult>,
    pub score: u32,
    pub max_score: u32,
    pub all_passed: bool,
}

#[derive(Debug, Serialize)]
pub struct EndpointTiming {
    pub endpoint: Endpoint,
    #[serde(flatten)]
    pub stats: LatencyStats,
}

/// Everything `--json-out` writes.
#[derive(Debug, Serialize)]
pub struct JsonReport<'a> {
    pub summary: Summary,
    pub results: &'a [CaseResult],
    pub notes: &'a [String],
    pub endpoint_latency: Vec<EndpointTiming>,
    pub named_latency: &'a BTreeMap<String, LatencyStats>,
}

#[derive(Debug, Default)]
pub struct Report {
    results: Vec<CaseResult>,
    notes: Vec<String>,
    /// Latency series that are not single requests, such as stream detection lag.
    named_latency: BTreeMap<String, LatencyStats>,
}

impl Report {
    pub fn section(&self, title: &str) {
        println!("\n{title}");
    }

    pub fn add(
        &mut self,
        section: Section,
        id: &str,
        ok: bool,
        detail: impl Into<String>,
        elapsed: Duration,
    ) {
        let result = CaseResult {
            section,
            id: id.to_owned(),
            ok,
            detail: detail.into(),
            elapsed_ms: as_millis(elapsed),
        };
        println!(
            "  [{}] {:<12} {:>10.2} ms  {}",
            if ok { "PASS" } else { "FAIL" },
            result.id,
            result.elapsed_ms,
            result.detail
        );
        self.results.push(result);
    }

    pub fn note(&mut self, text: impl Into<String>) {
        let text = text.into();
        println!("  [INFO] {text}");
        self.notes.push(text);
    }

    pub fn latency(&mut self, name: &str, samples_ms: &[f64]) {
        if let Some(stats) = LatencyStats::from_millis(samples_ms) {
            println!("  [TIME] {name}: {stats}");
            self.named_latency.insert(name.to_owned(), stats);
        }
    }

    pub fn is_empty(&self) -> bool {
        self.results.is_empty()
    }

    pub fn summary(&self) -> Summary {
        let mut sections: BTreeMap<Section, Tally> = BTreeMap::new();
        for r in &self.results {
            let tally = sections.entry(r.section).or_insert(Tally {
                passed: 0,
                total: 0,
            });
            tally.total += 1;
            tally.passed += usize::from(r.ok);
        }
        let section_passed = |s: &Section| sections.get(s).is_some_and(|t| t.passed == t.total);
        let levels: Vec<LevelResult> = LEVELS
            .iter()
            .filter(|lv| lv.needs.iter().all(|s| sections.contains_key(s)))
            .map(|lv| {
                let passed = lv.needs.iter().all(section_passed);
                LevelResult {
                    level: lv.number,
                    name: lv.name,
                    passed,
                    points: if passed { lv.points } else { 0 },
                    max: lv.points,
                }
            })
            .collect();
        Summary {
            score: levels.iter().map(|l| l.points).sum(),
            max_score: levels.iter().map(|l| l.max).sum(),
            all_passed: self.results.iter().all(|r| r.ok),
            levels,
            sections: sections.into_iter().map(|(s, t)| (s.name(), t)).collect(),
        }
    }

    pub fn print_summary(&self, timings: &Timings) -> Summary {
        let s = self.summary();
        println!("\nSummary");
        for (name, t) in &s.sections {
            println!("  {name:<13} {}/{}", t.passed, t.total);
        }
        for lv in &s.levels {
            let verdict = if lv.passed { "pass" } else { "fail" };
            println!(
                "  Level {} ({}): {verdict}, {}/{}",
                lv.level, lv.name, lv.points, lv.max
            );
        }
        if !s.levels.is_empty() {
            println!(
                "  Score: {}/{} for the levels this run covers",
                s.score, s.max_score
            );
        }
        println!("\nRequest latency by endpoint (send + full body read)");
        for (endpoint, stats) in timings.summaries() {
            println!("  {:<42} {stats}", endpoint.label());
        }
        s
    }

    pub fn to_json(&self, timings: &Timings) -> JsonReport<'_> {
        JsonReport {
            summary: self.summary(),
            results: &self.results,
            notes: &self.notes,
            endpoint_latency: timings
                .summaries()
                .into_iter()
                .map(|(endpoint, stats)| EndpointTiming { endpoint, stats })
                .collect(),
            named_latency: &self.named_latency,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn report_with(results: &[(Section, bool)]) -> Report {
        let mut r = Report::default();
        for (i, (section, ok)) in results.iter().enumerate() {
            r.add(*section, &format!("X{i}"), *ok, "", Duration::ZERO);
        }
        r
    }

    #[test]
    fn level_counts_only_when_every_needed_section_passes() {
        let r = report_with(&[
            (Section::Reachability, true),
            (Section::Validation, true),
            (Section::Crud, true),
            (Section::Daily, true),
            (Section::Stream, false),
        ]);
        let s = r.summary();
        assert_eq!(s.levels.len(), 2, "level 3 is not covered without restart");
        assert!(s.levels[0].passed);
        assert!(!s.levels[1].passed);
        assert_eq!((s.score, s.max_score), (10, 25));
        assert!(!s.all_passed);
    }

    #[test]
    fn restart_alone_scores_level_three() {
        let s = report_with(&[(Section::Reachability, true), (Section::Restart, true)]).summary();
        assert_eq!(s.levels.len(), 1);
        assert_eq!(s.score, 15);
    }
}
