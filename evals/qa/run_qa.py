#!/usr/bin/env python3
"""Strict QA gates for the alert engine. Standard library only, Python 3.8+.

  python3 run_qa.py --url https://your-engine.example.com
  python3 run_qa.py --url http://localhost:8080 --only scale     # design gates; run on a local engine
  python3 run_qa.py --url ... --only ticks --json-out qa.json

Sections: validation, contract, ticks, latency, scale (scale is opt-in: it creates
thousands of rules, then deletes them). Every check is a gate: the run exits 1 if
any gate fails. Gate thresholds live in qa_cases.json ("gates"); see docs/QA_GATES.md.
The Rust suite (evals/rust, --only qa-...) runs the same cases and gates.
"""
import argparse
import json
import secrets
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from pathlib import Path

import reference

HERE = Path(__file__).resolve().parent
DEFAULT_SECTIONS = ("validation", "contract", "ticks", "latency")
ALL_SECTIONS = DEFAULT_SECTIONS + ("scale",)
ALERT_FIELDS = ("alert_id", "rule_id", "symbol", "triggered_at", "detected_at", "values")
RULE_FIELDS = ("rule_id", "name", "symbols", "condition")
TIMEOUT_S = 60
RTT_PROBES = 10
SINGLE_TICK_PROBES = 20
OPENAPI_PATHS = ("/openapi.json", "/openapi.yaml", "/docs/openapi.json")
MS = 1000.0
DAILY_SYMBOL = "AAPL"
BACKTEST_DAYS = 30
BBANDS_DAILY_PERIOD = 20
# Price crossing a short daily SMA happens several times a month, which gives the
# band operand alerts to show its value in; a band alone rarely has an edge.
CROSS_SMA_PERIOD = 3
EVAL_PREFIX = "EVAL:"
P99 = 0.99


# ---------- HTTP ----------

class Http:
    def __init__(self, base):
        self.base = base.rstrip("/")
        self.timings = defaultdict(list)  # endpoint label -> [ms]

    def call(self, label, method, path, body=None, raw=None):
        data = raw.encode() if raw is not None else (json.dumps(body).encode() if body is not None else None)
        req = urllib.request.Request(self.base + path, data=data, method=method)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        started = time.perf_counter()
        try:
            with urllib.request.urlopen(req, timeout=TIMEOUT_S) as r:
                status, text = r.status, r.read().decode()
        except urllib.error.HTTPError as e:
            status, text = e.code, e.read().decode()
        except (urllib.error.URLError, TimeoutError, OSError) as e:
            status, text = 0, json.dumps({"error": str(e)})
        elapsed = (time.perf_counter() - started) * MS
        self.timings[label].append(elapsed)
        try:
            payload = json.loads(text) if text else None
        except ValueError:
            payload = text
        return status, payload, elapsed

    def user(self, user, path=""):
        return f"/users/{urllib.parse.quote(user, safe='')}{path}"

    def create(self, user, rule):
        return self.call("create_rule", "POST", self.user(user, "/rules"), body=rule)

    def delete(self, user, rule_id):
        return self.call("delete_rule", "DELETE", self.user(user, f"/rules/{urllib.parse.quote(rule_id, safe='')}"))

    def rules(self, user):
        return self.call("list_rules", "GET", self.user(user, "/rules"))

    def alerts(self, user, since):
        q = urllib.parse.urlencode({"since": since})
        return self.call("list_alerts", "GET", self.user(user, f"/alerts?{q}"))

    def ticks(self, ticks, label="eval_ticks"):
        return self.call(label, "POST", "/eval/ticks", body={"ticks": ticks})


def iso(t):
    return t.astimezone(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def parse_iso(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00"))


def percentile(samples, q):
    s = sorted(samples)
    rank = max(1, min(len(s), int(-(-q * len(s) // 1))))
    return s[rank - 1]


def is_error_body(payload, min_chars):
    """The brief's shape exactly: {"error": "<reason>"}."""
    return (isinstance(payload, dict) and set(payload) == {"error"} and isinstance(payload["error"], str)
            and len(payload["error"].strip()) >= min_chars)


# ---------- report ----------

class Report:
    def __init__(self):
        self.results, self.notes = [], []

    def section(self, title):
        print(f"\n{title}")

    def gate(self, section, gid, ok, detail, ms=0.0):
        self.results.append({"section": section, "id": gid, "ok": bool(ok), "detail": detail, "ms": round(ms, 2)})
        print(f"  [{'PASS' if ok else 'FAIL'}] {gid:<14} {ms:>9.1f} ms  {detail}", flush=True)

    def note(self, text):
        self.notes.append(text)
        print(f"  [INFO] {text}")

    def summary(self):
        by = defaultdict(lambda: [0, 0])
        for r in self.results:
            by[r["section"]][0] += r["ok"]
            by[r["section"]][1] += 1
        print("\nGates")
        for s, (p, t) in by.items():
            print(f"  {s:<11} {p}/{t}")
        failed = [r["id"] for r in self.results if not r["ok"]]
        print(f"  {'ALL GATES PASS' if not failed else 'FAILED: ' + ', '.join(failed)}")
        return not failed and bool(self.results)


# ---------- sections ----------

def run_validation(http, cases, gates, rep, user):
    rep.section("Validation gates (status and exact error shape)")
    for c in cases:
        if "raw_body" in c:
            st, body, ms = http.call("create_rule", "POST", http.user(user, "/rules"), raw=c["raw_body"])
        else:
            st, body, ms = http.create(user, c["body"])
        if c["expect_status"] == 400:
            ok = st == 400 and is_error_body(body, gates["min_error_reason_chars"])
            detail = f"{c['description']}: got {st} {json.dumps(body)[:90]}"
        else:
            ok = st == 201 and isinstance(body, dict) and isinstance(body.get("rule_id"), str) and body["rule_id"]
            detail = f"{c['description']}: got {st}" + ("" if ok else f" {json.dumps(body)[:90]}")
        rep.gate("validation", c["id"], ok, detail, ms)


def run_contract(http, gates, rep, run_id):
    rep.section("API contract gates")
    user, other = f"qa-{run_id}-contract", f"qa-{run_id}-contract-other"
    sym = f"EVAL:QA{run_id.upper()}K"
    rule_body = {"name": "contract", "symbols": [sym],
                 "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 100}}}
    st, body, ms = http.create(user, rule_body)
    rid = body.get("rule_id") if isinstance(body, dict) else None
    rep.gate("contract", "K-CREATE", st == 201 and isinstance(rid, str) and bool(rid),
             f"create returns 201 {{\"rule_id\": string}} (got {st})", ms)
    if not rid:
        return
    st, body, ms = http.rules(user)
    listed = body.get("rules") if isinstance(body, dict) else None
    mine = [r for r in (listed or []) if r.get("rule_id") == rid]
    shape_ok = st == 200 and isinstance(listed, list) and len(mine) == 1 and all(f in mine[0] for f in RULE_FIELDS)
    rep.gate("contract", "K-LIST-SHAPE", shape_ok, f"GET rules is {{\"rules\": [...]}} with {list(RULE_FIELDS)}", ms)
    round_trip = shape_ok and mine[0]["condition"] == rule_body["condition"] and mine[0]["symbols"] == [sym]
    rep.gate("contract", "K-ROUNDTRIP", round_trip, "listed condition and symbols equal what was posted")

    base = reference.base_time()
    since0 = iso(datetime.now(timezone.utc))
    http.ticks([{"symbol": sym, "price": 99, "timestamp": iso(base)}, {"symbol": sym, "price": 101, "timestamp": iso(base + timedelta(seconds=1))}])
    mid = iso(datetime.now(timezone.utc))
    time.sleep(0.01)
    http.ticks([{"symbol": sym, "price": 99, "timestamp": iso(base + timedelta(seconds=2))}, {"symbol": sym, "price": 101, "timestamp": iso(base + timedelta(seconds=3))}])
    st, body, ms = http.alerts(user, since0)
    alerts = body.get("alerts") if isinstance(body, dict) else None
    rep.gate("contract", "K-ALERTS-SHAPE", st == 200 and isinstance(alerts, list) and len(alerts) == 2
             and all(all(f in a for f in ALERT_FIELDS) for a in alerts),
             f"GET alerts is {{\"alerts\": [...]}}, every field present (got {st}, {len(alerts or [])} alerts)", ms)
    alerts = alerts or []
    times_ok = all(isinstance(a.get(k), str) and a[k].endswith("Z") for a in alerts for k in ("triggered_at", "detected_at"))
    rep.gate("contract", "K-TIME-FORMAT", times_ok and bool(alerts), "triggered_at and detected_at are RFC 3339 UTC strings ending in Z")
    try:
        ordered = [parse_iso(a["detected_at"]) for a in alerts] == sorted(parse_iso(a["detected_at"]) for a in alerts)
        exact = sorted(parse_iso(a["triggered_at"]) for a in alerts) == [base + timedelta(seconds=1), base + timedelta(seconds=3)]
    except (KeyError, ValueError, TypeError):
        ordered = exact = False
    rep.gate("contract", "K-ORDER", ordered and bool(alerts), "alerts are oldest first by detected_at")
    rep.gate("contract", "K-TRIGGERED-EXACT", exact, "triggered_at equals the firing tick's timestamp to the millisecond")
    st, body, ms = http.alerts(user, mid)
    later = body.get("alerts") if isinstance(body, dict) else []
    rep.gate("contract", "K-SINCE", st == 200 and len(later or []) == 1,
             f"since filters by detected_at: only the second alert is at or after the mid point (got {len(later or [])})", ms)
    st, body, ms = http.alerts(user, "yesterday")
    rep.gate("contract", "K-SINCE-BAD", st == 400 and is_error_body(body, gates["min_error_reason_chars"]),
             f"an unparseable since returns 400 with a reason (got {st})", ms)

    st, body, ms = http.delete(other, rid)
    still = any(r.get("rule_id") == rid for r in (http.rules(user)[1] or {}).get("rules", []))
    rep.gate("contract", "K-DEL-OTHER", st == 404 and still, f"another user cannot delete the rule: 404, rule kept (got {st})", ms)
    st, body, ms = http.delete(user, "r_does_not_exist")
    rep.gate("contract", "K-DEL-404", st == 404 and is_error_body(body, gates["min_error_reason_chars"]),
             f"deleting an unknown rule returns 404 with a reason (got {st})", ms)
    st, body, ms = http.call("backtest", "GET", http.user(user, "/rules/r_does_not_exist/backtest?days=30"))
    rep.gate("contract", "K-BT-404", st == 404, f"backtest of an unknown rule returns 404 (got {st})", ms)

    bad_ticks = [
        ("K-TICK-JSON", None, "not json"),
        ("K-TICK-PRICE", {"ticks": [{"symbol": sym, "price": "abc", "timestamp": iso(base + timedelta(seconds=9))}]}, None),
        ("K-TICK-NOPRICE", {"ticks": [{"symbol": sym, "timestamp": iso(base + timedelta(seconds=9))}]}, None),
        ("K-TICK-TIME", {"ticks": [{"symbol": sym, "price": 1, "timestamp": "noon"}]}, None),
        ("K-TICK-NOSYM", {"ticks": [{"price": 1, "timestamp": iso(base + timedelta(seconds=9))}]}, None),
    ]
    for gid, body_obj, raw in bad_ticks:
        st, body, ms = http.call("eval_ticks", "POST", "/eval/ticks", body=body_obj, raw=raw)
        rep.gate("contract", gid, st == 400 and is_error_body(body, gates["min_error_reason_chars"]),
                 f"malformed eval ticks return 400 {{\"error\": ...}} (got {st} {json.dumps(body)[:60]})", ms)

    st, body, ms = http.delete(user, rid)
    rep.gate("contract", "K-DELETE", 200 <= st < 300, f"delete own rule returns 2xx (got {st})", ms)
    found = None
    for path in OPENAPI_PATHS:
        st, body, ms = http.call("openapi", "GET", path)
        if st == 200 and isinstance(body, dict) and "openapi" in body and "paths" in body:
            found = path
            break
    rep.gate("contract", "K-OPENAPI", bool(found), f"a machine-readable OpenAPI document is served ({found or 'none of ' + ', '.join(OPENAPI_PATHS)})")
    run_eval_case(http, rep, run_id)
    run_daily_outputs(http, rep, run_id)


def numbers(node):
    """Every number inside an alert's values, whatever shape the engine gives them."""
    if isinstance(node, bool):
        return []
    if isinstance(node, (int, float)):
        return [float(node)]
    if isinstance(node, dict):
        return [x for v in node.values() for x in numbers(v)]
    if isinstance(node, list):
        return [x for v in node for x in numbers(v)]
    return []


def daily_band_alerts(http, user, output):
    """Backtest of `price crosses sma(3) and bbands(1day) > 0`: [(triggered_at, numbers)] or None."""
    spec = {"name": "bbands", "interval": "1day", "time_period": BBANDS_DAILY_PERIOD}
    if output:
        spec["output"] = output
    st, body, _ = http.create(user, {"name": f"bands-{output or 'default'}", "symbols": [DAILY_SYMBOL],
                                     "condition": {"all": [
                                         {"left": {"price": {}}, "op": "crosses_above",
                                          "right": {"indicator": {"name": "sma", "interval": "1day", "time_period": CROSS_SMA_PERIOD}}},
                                         {"left": {"indicator": spec}, "op": "gt", "right": {"value": 0}}]}})
    rid = body.get("rule_id") if isinstance(body, dict) else None
    if st != 201 or not rid:
        return None
    st, body, _ = http.call("backtest", "GET", http.user(user, f"/rules/{rid}/backtest?days={BACKTEST_DAYS}"))
    http.delete(user, rid)
    alerts = body.get("alerts") if st == 200 and isinstance(body, dict) else None
    if not isinstance(alerts, list):
        return None
    return [(a.get("triggered_at"), sorted(numbers(a.get("values")))) for a in alerts]


def run_eval_case(http, rep, run_id):
    """EVAL: symbols exist only in the caller's ticks, so the engine must keep their spelling:
    a rule on EVAL:QaMixed lists it as sent and hears ticks for exactly that symbol."""
    user = f"qa-{run_id}-evalcase"
    sym = f"{EVAL_PREFIX}Qa{run_id}Mixed"
    shouted = EVAL_PREFIX + sym[len(EVAL_PREFIX):].upper()
    st, body, _ = http.create(user, {"name": "eval case", "symbols": [sym],
                                     "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 100}}})
    rid = body.get("rule_id") if isinstance(body, dict) else None
    listed = [r.get("symbols") for r in (http.rules(user)[1] or {}).get("rules", []) if r.get("rule_id") == rid]
    base = reference.base_time()
    since = iso(datetime.now(timezone.utc))
    http.ticks([{"symbol": shouted, "price": p, "timestamp": iso(base + timedelta(seconds=i))} for i, p in enumerate((99, 101))])
    http.ticks([{"symbol": sym, "price": p, "timestamp": iso(base + timedelta(seconds=i))} for i, p in enumerate((99, 101))])
    alerts = (http.alerts(user, since)[1] or {}).get("alerts", [])
    ok = st == 201 and listed == [[sym]] and [a.get("symbol") for a in alerts] == [sym]
    rep.gate("contract", "K-EVAL-CASE", ok,
             f"EVAL: symbols keep their exact spelling: listed {listed}, alerts on {[a.get('symbol') for a in alerts]} "
             f"(want [[{sym!r}]] and one alert on it, none from {shouted!r})")
    if rid:
        http.delete(user, rid)


def run_daily_outputs(http, rep, run_id):
    """The brief: without output a multi-line indicator reads its first line, upper_band for bbands."""
    user = f"qa-{run_id}-outputs"
    default, upper, middle = (daily_band_alerts(http, user, o) for o in (None, "upper_band", "middle_band"))
    ok = bool(default) and default == upper
    rep.gate("contract", "K-OUTPUT-DAILY", ok,
             f"backtest of bbands(1day) without output equals output upper_band on {DAILY_SYMBOL} "
             f"({len(default or [])} vs {len(upper or [])} alerts)")
    honoured = bool(middle) and bool(default) and [n for _, n in middle] != [n for _, n in default]
    rep.gate("contract", "K-OUTPUT-HONOURED", honoured,
             "output middle_band reads a different line than the default (values differ)")


def materialise(case, run_id, base):
    """Fresh symbols and users for this run; returns (symbol map, user map, rules, steps)."""
    tag = f"{run_id}{case['id'].replace('-', '')}".upper()
    syms = {p: f"EVAL:{tag}{p[1:]}" for p in ("$A", "$B", "$C")}
    users = {r["user"]: f"qa-{run_id}-{case['id'].lower()}-{r['user']}" for r in case["rules"]}

    def sub_rule(rule):
        out = dict(rule)
        out["symbols"] = [syms[s] for s in rule["symbols"]]
        return out

    def sub_ticks(ticks):
        return [{"symbol": syms[t["symbol"]], "price": t["price"], "timestamp": iso(base + timedelta(seconds=t["t"]))} for t in ticks]

    rules = [(r["key"], users[r["user"]], sub_rule(r["rule"])) for r in case["rules"]]
    steps = [dict(s, post=sub_ticks(s["post"])) if "post" in s else s for s in case["steps"]]
    return syms, users, rules, steps


def run_ticks(http, cases, gates, rep, run_id):
    rep.section(f"Eval tick gates ({len(cases)} cases: exact alert sets, no duplicates, no misses)")
    base = reference.base_time()
    min_chars = gates["min_error_reason_chars"]
    for case in cases:
        since = iso(datetime.now(timezone.utc))
        syms, users, rules, steps = materialise(case, run_id, base)
        back = {v: k for k, v in syms.items()}
        problems, ids, spent = [], {}, 0.0
        for key, user, body in rules:
            st, resp, ms = http.create(user, body)
            spent += ms
            if st != 201 or not isinstance(resp, dict) or not resp.get("rule_id"):
                problems.append(f"create {key}: {st} {json.dumps(resp)[:80]}")
            else:
                ids[key] = (user, resp["rule_id"])
        for i, step in enumerate(steps):
            if "delete" in step:
                user, rid = ids.get(step["delete"], (None, None))
                if rid:
                    st, _, ms = http.delete(user, rid)
                    spent += ms
                    if not 200 <= st < 300:
                        problems.append(f"step {i} delete: {st}")
                continue
            st, resp, ms = http.ticks(step["post"])
            spent += ms
            want = step["expect_status"]
            if st != want:
                problems.append(f"step {i}: expected {want}, got {st} {json.dumps(resp)[:80]}")
            elif want == 200 and resp != {"accepted": len(step["post"])}:
                problems.append(f"step {i}: body {json.dumps(resp)[:60]} is not {{\"accepted\": {len(step['post'])}}}")
            elif want == 400 and not is_error_body(resp, min_chars):
                problems.append(f"step {i}: 400 body {json.dumps(resp)[:60]} is not {{\"error\": reason}}")
        got = {k: [] for k in case["expected"]}
        by_rule = {rid: key for key, (_, rid) in ids.items()}
        seen_ids = Counter()
        for user in set(users.values()):
            st, resp, ms = http.alerts(user, since)
            spent += ms
            for a in (resp or {}).get("alerts", []) if isinstance(resp, dict) else []:
                key = by_rule.get(a.get("rule_id"))
                if key is None:
                    continue
                seen_ids[a.get("alert_id")] += 1
                try:
                    trig, det = parse_iso(a["triggered_at"]), parse_iso(a["detected_at"])
                    offset = round((trig - base).total_seconds(), 3)
                    got[key].append([back.get(a["symbol"], a["symbol"]), int(offset) if offset == int(offset) else offset])
                    if det < trig:
                        problems.append(f"alert {a.get('alert_id')}: detected_at before triggered_at")
                    if not all(f in a for f in ALERT_FIELDS):
                        problems.append(f"alert {a.get('alert_id')}: missing fields")
                except (KeyError, ValueError, TypeError):
                    problems.append(f"unparseable alert {json.dumps(a)[:80]}")
        got = {k: sorted(v) for k, v in got.items()}
        if any(n > 1 for n in seen_ids.values()):
            problems.append("duplicate alert_id")
        for key in case["expected"]:
            want_c, got_c = Counter(map(tuple, case["expected"][key])), Counter(map(tuple, got[key]))
            missing, extra = sorted((want_c - got_c).elements()), sorted((got_c - want_c).elements())
            if missing:
                problems.append(f"{key} missing {missing[:4]}{'...' if len(missing) > 4 else ''}")
            if extra:
                problems.append(f"{key} extra/duplicate {extra[:4]}{'...' if len(extra) > 4 else ''}")
        n_alerts = sum(len(v) for v in case["expected"].values())
        detail = f"[{case['category']}] {case['description']} ({n_alerts} expected)"
        if problems:
            detail += " | " + "; ".join(problems[:4])
        rep.gate("ticks", case["id"], not problems, detail, spent)


def rtt_baseline(http, run_id):
    probe = f"qa-{run_id}-rtt"
    return min(http.rules(probe)[2] for _ in range(RTT_PROBES))


def run_latency(http, gates, rep, run_id, rtt):
    rep.section(f"Latency gates (engine time = measured - round trip {rtt:.1f} ms)")
    if rtt > gates["latency_max_rtt_ms"]:
        rep.note(f"NOT JUDGED: round trip {rtt:.0f} ms > {gates['latency_max_rtt_ms']} ms, network jitter would swamp "
                 "engine time. Run against a local engine or from the engine's region.")
        return
    user, sym = f"qa-{run_id}-lat", f"EVAL:QA{run_id.upper()}LAT"
    http.create(user, {"name": "lat", "symbols": [sym], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 1e12}}})
    base = reference.base_time()
    for i in range(SINGLE_TICK_PROBES):
        http.ticks([{"symbol": sym, "price": 1.0, "timestamp": iso(base + timedelta(seconds=i))}], label="eval_ticks_single")
    checks = [
        ("L-TICK-1", "eval_ticks_single", "eval_ticks_single_p99_ms", "single-tick POST /eval/ticks"),
        ("L-TICK-BATCH", "eval_ticks", "eval_ticks_batch_p99_ms", "POST /eval/ticks batches from the tick cases"),
        ("L-CREATE", "create_rule", "create_rule_p99_ms", "POST /users/{id}/rules"),
        ("L-ALERTS", "list_alerts", "list_alerts_p99_ms", "GET /users/{id}/alerts"),
    ]
    for gid, label, budget_key, what in checks:
        samples = http.timings.get(label, [])
        if not samples:
            rep.gate("latency", gid, False, f"{what}: no samples (run the ticks section too)")
            continue
        p99 = percentile(samples, P99) - rtt
        budget = gates[budget_key]
        rep.gate("latency", gid, p99 <= budget, f"{what}: p99 engine time {p99:.1f} ms <= {budget} ms (n={len(samples)})", p99)


# ---------- scale: design gates ----------

def parallel(fn, items, workers):
    with ThreadPoolExecutor(max_workers=workers) as pool:
        return list(pool.map(fn, items))


def probe_latency(http, sym, base, start, gates):
    """Fastest round trip of batches of ticks on sym that fire nothing (jitter only adds)."""
    size, out = gates["scale_probe_batch_size"], []
    for b in range(gates["scale_probe_batches"]):
        batch = [{"symbol": sym, "price": 1.0 + 0.001 * ((b * size + i) % 7), "timestamp": iso(base + timedelta(milliseconds=10 * (start + b * size + i)))}
                 for i in range(size)]
        st, _, ms = http.ticks(batch, label="scale_probe")
        if st != 200:
            return None, start
        out.append(ms)
    return min(out), start + gates["scale_probe_batches"] * size


def run_scale(http, gates, rep, run_id):
    rep.section("Scale gates (a tick's cost must not depend on rules it cannot fire)")
    conc = gates["scale_create_concurrency"]
    base = reference.base_time()
    target = f"EVAL:QA{run_id.upper()}HOT"
    owner = f"qa-{run_id}-scale"
    created = []

    def create(args):
        user, body = args
        st, resp, _ = http.create(user, body)
        return (user, resp.get("rule_id")) if st == 201 and isinstance(resp, dict) else None

    http.create(owner, {"name": "probe", "symbols": [target], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 1e12}}})
    before, cursor = probe_latency(http, target, base, 0, gates)
    if before is None:
        rep.gate("scale", "G-PROBE", False, "probe batches were rejected")
        return

    n_noise, n_syms = gates["scale_noise_rules"], gates["scale_noise_symbols"]
    noise = [(f"qa-{run_id}-noise-{i % 200}", {"name": "noise", "symbols": [f"EVAL:QA{run_id.upper()}N{i % n_syms}"],
              "condition": {"all": [{"left": {"price": {}}, "op": "crosses_above", "right": {"value": 50 + i % 50}},
                                    {"left": {"indicator": {"name": "sma", "interval": "1min", "time_period": 5}}, "op": "lt", "right": {"value": 1e9}}]}})
             for i in range(n_noise)]
    t = time.perf_counter()
    made = [r for r in parallel(create, noise, conc) if r]
    created += made
    rep.note(f"created {len(made)}/{n_noise} rules on {n_syms} other symbols in {time.perf_counter() - t:.1f} s")
    after_other, cursor = probe_latency(http, target, base, cursor, gates)
    size = gates["scale_probe_batch_size"]
    limit = gates["scale_other_symbols_max_extra_us_per_tick"]
    extra = (after_other - before) * MS / size if after_other else float("inf")
    rep.gate("scale", "G-OTHER-SYMBOLS", len(made) == n_noise and extra <= limit,
             f"{n_noise} rules on other symbols: fastest {size}-tick batch {before:.1f} -> {after_other or 0:.1f} ms, "
             f"{extra:+.1f} us per tick <= {limit} us")

    n_thr = gates["scale_threshold_rules"]
    thresholds = [(f"qa-{run_id}-thr-{i % 200}", {"name": "far", "symbols": [target],
                   "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 1000 + i}}}) for i in range(n_thr)]
    made = [r for r in parallel(create, thresholds, conc) if r]
    created += made
    after_same, cursor = probe_latency(http, target, base, cursor, gates)
    limit = gates["scale_same_symbol_max_extra_us_per_tick"]
    extra = (after_same - after_other) * MS / size if after_same and after_other else float("inf")
    rep.gate("scale", "G-SAME-SYMBOL", len(made) == n_thr and extra <= limit,
             f"{n_thr} untouched price thresholds on the ticking symbol: {after_other or 0:.1f} -> {after_same or 0:.1f} ms, "
             f"{extra:+.1f} us per tick <= {limit} us")

    n_fan = gates["scale_fanout_users"]
    fan_sym = f"EVAL:QA{run_id.upper()}FAN"
    fan = [(f"qa-{run_id}-fan-{i}", {"name": "fan", "symbols": [fan_sym], "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 100}}})
           for i in range(n_fan)]
    made = [r for r in parallel(create, fan, conc) if r]
    created += made
    since = iso(datetime.now(timezone.utc))
    http.ticks([{"symbol": fan_sym, "price": 99, "timestamp": iso(base)}])
    st, _, fire_ms = http.ticks([{"symbol": fan_sym, "price": 101, "timestamp": iso(base + timedelta(seconds=1))}], label="scale_fanout")
    counts = parallel(lambda u: len((http.alerts(u, since)[1] or {}).get("alerts", [])), [u for u, _ in made], conc)
    exact = st == 200 and len(made) == n_fan and all(c == 1 for c in counts)
    rep.gate("scale", "G-FANOUT", exact,
             f"one crossing tick fans out to {n_fan} users, exactly one alert each, all saved before 200 "
             f"(tick took {fire_ms:.1f} ms; users with !=1 alert: {sum(c != 1 for c in counts)})", fire_ms)

    t = time.perf_counter()
    deleted = parallel(lambda ur: 200 <= http.delete(*ur)[0] < 300, created, conc)
    rep.note(f"cleanup: deleted {sum(deleted)}/{len(created)} rules in {time.perf_counter() - t:.1f} s")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--url", required=True)
    ap.add_argument("--cases", default=str(HERE / "qa_cases.json"))
    ap.add_argument("--only", default=",".join(DEFAULT_SECTIONS), help=f"comma separated: {', '.join(ALL_SECTIONS)}")
    ap.add_argument("--json-out", default=None)
    args = ap.parse_args()
    only = set(args.only.split(","))
    unknown = only - set(ALL_SECTIONS)
    if unknown:
        ap.error(f"unknown sections {sorted(unknown)}; choose from {', '.join(ALL_SECTIONS)}")
    doc = json.loads(Path(args.cases).read_text())
    gates, run_id = doc["gates"], secrets.token_hex(3)
    http, rep = Http(args.url), Report()
    rtt = rtt_baseline(http, run_id)
    rep.note(f"run {run_id}, round trip baseline {rtt:.1f} ms (min of {RTT_PROBES} GETs)")
    if "validation" in only:
        run_validation(http, doc["validation"], gates, rep, f"qa-{run_id}-validation")
    if "contract" in only:
        run_contract(http, gates, rep, run_id)
    if "ticks" in only:
        run_ticks(http, doc["ticks"], gates, rep, run_id)
    if "latency" in only:
        run_latency(http, gates, rep, run_id, rtt)
    if "scale" in only:
        run_scale(http, gates, rep, run_id)
    ok = rep.summary()
    if args.json_out:
        Path(args.json_out).write_text(json.dumps({"rtt_ms": rtt, "gates": gates, "results": rep.results, "notes": rep.notes}, indent=2))
    sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
