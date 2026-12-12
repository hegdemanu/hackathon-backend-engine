use crate::cases::ValidationCase;
use crate::client::Api;
use crate::report::{Report, Section};

const HTTP_BAD_REQUEST: u16 = 400;
const REASON_PREVIEW_CHARS: usize = 80;

/// `400` with a reason for bad rules, `201` with a `rule_id` for good ones.
pub fn run(api: &Api, user: &str, cases: &[ValidationCase], report: &mut Report) {
    report.section("Validation");
    for c in cases {
        let resp = match (&c.raw_body, &c.body) {
            (Some(raw), _) => api.create_rule_raw(user, raw),
            (None, Some(body)) => api.create_rule(user, body),
            (None, None) => {
                report.add(
                    Section::Validation,
                    &c.id,
                    false,
                    "case has neither body nor raw_body",
                    Default::default(),
                );
                continue;
            }
        };
        let (ok, detail) = if resp.status != c.expect_status {
            (
                false,
                format!("expected {}, got {}", c.expect_status, resp.status),
            )
        } else if resp.status == HTTP_BAD_REQUEST {
            if resp.has_reason() {
                let reason: String = resp
                    .body
                    .to_string()
                    .chars()
                    .take(REASON_PREVIEW_CHARS)
                    .collect();
                (true, format!("400, reason: {reason}"))
            } else {
                (false, "400 but no reason in the body".to_owned())
            }
        } else if resp.rule_id().is_some() {
            (true, format!("{} with rule_id", resp.status))
        } else {
            (false, format!("{} but no rule_id in the body", resp.status))
        };
        report.add(
            Section::Validation,
            &c.id,
            ok,
            format!("{}: {detail}", c.description),
            resp.elapsed,
        );
    }
}
