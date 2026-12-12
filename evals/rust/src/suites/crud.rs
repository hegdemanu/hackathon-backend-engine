use super::other_user;
use crate::client::{rule_ids_in as rule_ids, Api};
use crate::report::{Report, Section};
use serde_json::json;

const HTTP_CREATED: u16 = 201;
/// A threshold no real price reaches, so the CRUD rule never fires.
const UNREACHABLE_PRICE: f64 = 1e9;
const CRUD_SYMBOL: &str = "EUR/USD";

/// Create, list, delete; users don't see each other's rules.
pub fn run(api: &Api, user: &str, report: &mut Report) {
    report.section("CRUD");
    let rule = json!({
        "name": "crud",
        "symbols": [CRUD_SYMBOL],
        "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": UNREACHABLE_PRICE}},
    });
    let created = api.create_rule(user, &rule);
    let new_id = created.rule_id();
    report.add(
        Section::Crud,
        "C01",
        created.status == HTTP_CREATED && new_id.is_some(),
        format!("create returns 201 with rule_id (got {})", created.status),
        created.elapsed,
    );
    let Some(new_id) = new_id else { return };

    let listed = api.list_rules(user);
    let ids = rule_ids(&listed.body);
    report.add(
        Section::Crud,
        "C02",
        ids.contains(&new_id),
        "new rule appears in the list",
        listed.elapsed,
    );

    let deleted = api.delete_rule(user, &new_id);
    let is_success = (200..300).contains(&deleted.status);
    report.add(
        Section::Crud,
        "C03",
        is_success,
        format!("delete returns 2xx (got {})", deleted.status),
        deleted.elapsed,
    );

    let after = api.list_rules(user);
    let gone = !rule_ids(&after.body).contains(&new_id);
    report.add(
        Section::Crud,
        "C04",
        gone,
        "deleted rule is gone from the list",
        after.elapsed,
    );

    let other = api.list_rules(&other_user(user));
    let isolated = rule_ids(&other.body).is_empty();
    report.add(
        Section::Crud,
        "C05",
        isolated,
        "another user does not see these rules",
        other.elapsed,
    );
}
