use super::random_hex;
use crate::client::Api;
use crate::report::{Report, Section};

const PROBE_ID_BYTES: usize = 4;
const HTTP_OK: u16 = 200;

/// The engine is reachable if listing rules for a fresh user returns 200.
pub fn run(api: &Api, report: &mut Report) -> bool {
    report.section("Reachability");
    let probe_user = format!("eval-probe-{}", random_hex(PROBE_ID_BYTES));
    let resp = api.list_rules(&probe_user);
    let ok = resp.status == HTTP_OK;
    report.add(
        Section::Reachability,
        "reachable",
        ok,
        format!("GET /users/{{id}}/rules returned {}", resp.status),
        resp.elapsed,
    );
    ok
}
