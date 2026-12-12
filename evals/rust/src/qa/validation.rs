use super::{is_error_body, preview, Gates};
use crate::cases::ValidationCase;
use crate::client::Api;
use crate::report::{Report, Section};

const HTTP_BAD_REQUEST: u16 = 400;
const HTTP_CREATED: u16 = 201;
const PREVIEW_CHARS: usize = 90;

/// A bad rule gets 400 with exactly `{"error": reason}`; a good one 201 with a string `rule_id`.
pub fn run(api: &Api, user: &str, cases: &[ValidationCase], gates: &Gates, report: &mut Report) {
    report.section("QA validation gates (status and exact error shape)");
    for c in cases {
        let resp = match (&c.raw_body, &c.body) {
            (Some(raw), _) => api.create_rule_raw(user, raw),
            (None, Some(body)) => api.create_rule(user, body),
            (None, None) => continue,
        };
        let ok = if c.expect_status == HTTP_BAD_REQUEST {
            resp.status == HTTP_BAD_REQUEST
                && is_error_body(&resp.body, gates.min_error_reason_chars)
        } else {
            resp.status == HTTP_CREATED
                && resp
                    .body
                    .get("rule_id")
                    .and_then(|v| v.as_str())
                    .is_some_and(|s| !s.is_empty())
        };
        let detail = format!(
            "{}: got {} {}",
            c.description,
            resp.status,
            preview(&resp.body, PREVIEW_CHARS)
        );
        report.add(Section::QaValidation, &c.id, ok, detail, resp.elapsed);
    }
}
