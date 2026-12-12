#!/usr/bin/env python3
"""Generates qa_cases.json: hand-written semantic cases plus seeded random ones.

  python3 gen_cases.py            # writes qa_cases.json next to this file
  python3 gen_cases.py --seed 7 --random 60

Every expected alert comes from reference.py. Random cases are kept only when all
indicator variants agree, so no case hinges on EMA seeding or RSI smoothing.
Placeholders: "$A".."$C" become fresh EVAL: symbols per run, "u1".."u3" fresh users.
"""
import argparse
import json
import random
from pathlib import Path

import reference

HERE = Path(__file__).resolve().parent
DEFAULT_SEED = 20261212
DEFAULT_RANDOM_CASES = 48
MAX_ATTEMPTS_PER_CASE = 200
TICK_SPACING_S = 20  # three ticks per 1min candle
MAX_BATCH = 40
MAX_DEPTH = 4

# Strict gates, read by both runners. Latency budgets are engine time: the
# runners subtract the round trip measured on a cheap request first.
GATES = {
    "eval_ticks_batch_p99_ms": 250,
    "eval_ticks_single_p99_ms": 50,
    "create_rule_p99_ms": 100,
    "list_alerts_p99_ms": 100,
    # Over a slower link, network jitter swamps engine time: latency is not judged.
    "latency_max_rtt_ms": 25,
    "min_error_reason_chars": 10,
    # Extra engine time per probe tick once the unrelated rules exist, judged on the
    # fastest probe batch (fsync jitter only ever adds time). A per-tick scan over
    # 2000 rules costs far more than this; an index lookup costs nothing measurable.
    "scale_other_symbols_max_extra_us_per_tick": 10,
    "scale_same_symbol_max_extra_us_per_tick": 10,
    "scale_fanout_users": 300,
    "scale_noise_rules": 2000,
    "scale_noise_symbols": 200,
    "scale_threshold_rules": 2000,
    "scale_probe_batches": 10,
    "scale_probe_batch_size": 1000,
    "scale_create_concurrency": 32,
    "restart_live_within_s": 30,
}


def leaf(left, op, right):
    return {"left": left, "op": op, "right": right}


PRICE = {"price": {}}


def value(v):
    return {"value": v}


def ind(name, period, interval="1min"):
    return {"indicator": {"name": name, "interval": interval, "time_period": period}}


def ticks(sym, prices, start=0, spacing=TICK_SPACING_S):
    return [{"symbol": sym, "price": p, "t": start + i * spacing} for i, p in enumerate(prices)]


def rule(key, cond, symbols=("$A",), user="u1", name=None):
    return {"key": key, "user": user, "rule": {"name": name or key, "symbols": list(symbols), "condition": cond}}


def case(cid, category, description, rules, steps):
    c = {"id": cid, "category": category, "description": description, "rules": rules, "steps": steps}
    agree, want = reference.variants_agree(c)
    assert agree, f"{cid}: indicator variants disagree; make the case robust"
    c["expected"] = want
    return c


def line(name, output=None, period=None, interval="1min"):
    """A multi-line indicator operand; output None leaves the line to the default."""
    spec = {"name": name, "interval": interval}
    if period is not None:
        spec["time_period"] = period
    if output is not None:
        spec["output"] = output
    return {"indicator": spec}


def same_alerts(c, *groups):
    """Pins that rules in each group fire identically, and that each group fires at all."""
    for keys in groups:
        first = c["expected"][keys[0]]
        assert first, f"{c['id']}: {keys[0]} never fires; the case proves nothing"
        for k in keys[1:]:
            assert c["expected"][k] == first, f"{c['id']}: {k} differs from {keys[0]}"
    return c


def post(tick_list, status=200):
    return {"post": tick_list, "expect_status": status}


def hand_cases():
    """Each one pins a sentence of the brief."""
    up_down = [99, 101, 102, 99, 101]
    cases = [
        case("Q-OP-01", "operators", "crosses_above fires at each upward crossing, not while it stays above",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))], [post(ticks("$A", up_down))]),
        case("Q-OP-02", "operators", "crosses_below mirrors crosses_above",
             [rule("r", leaf(PRICE, "crosses_below", value(100)))], [post(ticks("$A", [101, 99, 98, 101, 99]))]),
        case("Q-OP-03", "operators", "crosses_above from exactly equal counts (previous left <= right)",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))], [post(ticks("$A", [100, 100.5]))]),
        case("Q-OP-04", "operators", "crosses_above to exactly equal does not count (needs left > right)",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))], [post(ticks("$A", [99, 100, 99]))]),
        case("Q-OP-05", "operators", "gte fires at equality, gt does not",
             [rule("gte", leaf(PRICE, "gte", value(100))), rule("gt", leaf(PRICE, "gt", value(100)))],
             [post(ticks("$A", [99, 100, 99]))]),
        case("Q-OP-06", "operators", "lt and lte at equality",
             [rule("lte", leaf(PRICE, "lte", value(100))), rule("lt", leaf(PRICE, "lt", value(100)))],
             [post(ticks("$A", [101, 100, 101]))]),
        case("Q-OP-07", "operators", "first tick above the level is not a crossing, but gt fires on it",
             [rule("x", leaf(PRICE, "crosses_above", value(100))), rule("gt", leaf(PRICE, "gt", value(100)))],
             [post(ticks("$A", [105, 106]))]),
        case("Q-OP-08", "operators", "constant on the left, price on the right",
             [rule("r", leaf(value(100), "crosses_above", PRICE))], [post(ticks("$A", [101, 99, 101, 98]))]),
        case("Q-ARM-01", "re-arm", "fires again only after being false: true, true, false, true = 2 alerts",
             [rule("r", leaf(PRICE, "gt", value(100)))], [post(ticks("$A", [101, 102, 99, 103]))]),
        case("Q-ARM-02", "re-arm", "a long true run is one alert",
             [rule("r", leaf(PRICE, "gt", value(100)))], [post(ticks("$A", [101 + i * 0.01 for i in range(60)]))]),
        case("Q-ARM-03", "re-arm", "flapping 99.9 / 100.1 fifty times: every upward crossing is one alert (25)",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))],
             [post(ticks("$A", [99.9 if i % 2 == 0 else 100.1 for i in range(50)], spacing=1))]),
        case("Q-ORD-03", "ordering", "ticks sharing one timestamp (Twelve Data has whole seconds) apply in arrival order",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))],
             [post([{"symbol": "$A", "price": p, "t": 10} for p in (99, 101, 99, 101)])]),
        case("Q-LOGIC-01", "logic", "all needs every branch on the same tick",
             [rule("r", {"all": [leaf(PRICE, "gt", value(100)), leaf(PRICE, "lt", value(102))]})],
             [post(ticks("$A", [99, 101, 103, 101, 99]))]),
        case("Q-LOGIC-02", "logic", "any fires once when a second branch turns true while the first still is",
             [rule("r", {"any": [leaf(PRICE, "gt", value(100)), leaf(PRICE, "gt", value(101))]})],
             [post(ticks("$A", [99, 100.5, 101.5, 99]))]),
        case("Q-LOGIC-03", "logic", "depth 4: all > any > all > comparison",
             [rule("r", {"all": [
                 leaf(PRICE, "gt", value(90)),
                 {"any": [
                     {"all": [leaf(PRICE, "gt", value(100)), {"any": [leaf(PRICE, "lt", value(101)),
                                                                     leaf(PRICE, "gt", value(105))]}]},
                     leaf(PRICE, "lt", value(95)),
                 ]},
             ]})],
             [post(ticks("$A", [99, 100.5, 102, 106, 102, 94, 89, 94]))]),
        case("Q-LOGIC-04", "logic", "a crossing inside all fires only on the crossing tick",
             [rule("r", {"all": [leaf(PRICE, "crosses_above", value(100)), leaf(PRICE, "lt", value(110))]})],
             [post(ticks("$A", [99, 101, 102, 99, 111]))]),
        case("Q-SYM-01", "symbols", "one rule on two symbols keeps separate state per symbol",
             [rule("r", leaf(PRICE, "crosses_above", value(100)), symbols=("$A", "$B"))],
             [post(ticks("$A", [99, 101, 99, 101]) + ticks("$B", [101, 99, 101], start=5))]),
        case("Q-SYM-02", "symbols", "a tick on another symbol does not change this symbol's crossing state",
             [rule("r", leaf(PRICE, "crosses_above", value(100)), symbols=("$A",))],
             [post(ticks("$A", [99]) + ticks("$B", [150, 50], start=5) + ticks("$A", [101], start=60))]),
        case("Q-USER-01", "isolation", "two users with the same rule each get exactly one alert",
             [rule("a", leaf(PRICE, "gt", value(100)), user="u1"), rule("b", leaf(PRICE, "gt", value(100)), user="u2")],
             [post(ticks("$A", [99, 101]))]),
        case("Q-DEL-01", "lifecycle", "a deleted rule never fires again",
             [rule("r", leaf(PRICE, "gt", value(100)))],
             [post(ticks("$A", [99, 101, 99])), {"delete": "r"}, post(ticks("$A", [101, 99, 101], start=60))]),
        case("Q-ORD-01", "ordering", "an out-of-order tick rejects the whole batch with 400; nothing applies",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))],
             [post(ticks("$A", [99])),
              post([{"symbol": "$A", "price": 101, "t": 40}, {"symbol": "$A", "price": 99, "t": 30}], status=400),
              post(ticks("$A", [101], start=40))]),
        case("Q-ORD-02", "ordering", "an older tick in a later batch is rejected; state is unchanged",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))],
             [post(ticks("$A", [99, 99.5], start=100)), post(ticks("$A", [101], start=50), status=400),
              post(ticks("$A", [101], start=160))]),
        case("Q-BATCH-01", "batching", "1000 ticks in one batch, exact alerts",
             [rule("r", leaf(PRICE, "crosses_above", value(100)))],
             [post(ticks("$A", [99 + 2 * (i % 2) for i in range(1000)], spacing=1))]),
        case("Q-IND-01", "indicators", "sma(3) on 1min candles is undefined until 3 closed candles, then compares",
             [rule("r", leaf(ind("sma", 3), "gt", value(100)))],
             [post(ticks("$A", [101] * 3 + [102] * 3 + [103] * 3 + [104] * 3 + [104]))]),
        case("Q-IND-02", "indicators", "price crosses above sma(3): candle closes on the first tick of the next minute",
             [rule("r", leaf(PRICE, "crosses_above", ind("sma", 3)))],
             [post(ticks("$A", [100, 100, 100, 100, 100, 100, 100, 100, 100, 99, 99, 99, 105, 105, 99, 106]))]),
        case("Q-IND-03", "indicators", "rsi(14) high after a steady rise, crosses below 30 on a crash (any smoothing)",
             [rule("hi", leaf(ind("rsi", 14), "gt", value(70))), rule("lo", leaf(ind("rsi", 14), "crosses_below", value(30)))],
             [post(ticks("$A", [100 + i * 0.1 for i in range(60)] + [50, 50, 50, 50]))]),
        case("Q-IND-04", "indicators", "roc(2) above 5%: percentage change over two closed candles",
             [rule("r", leaf(ind("roc", 2), "gt", value(5)))],
             [post(ticks("$A", [100] * 9 + [110] * 6 + [110]))]),
        case("Q-IND-05", "indicators", "ema(3) and sma(3) agree on a flat series and both cross on a jump",
             [rule("ema", leaf(PRICE, "crosses_above", ind("ema", 3))), rule("sma", leaf(PRICE, "crosses_above", ind("sma", 3)))],
             [post(ticks("$A", [100] * 12 + [120, 120]))]),
        case("Q-IND-06", "indicators", "5min candles: sma(2) on 5min ignores 1min boundaries",
             [rule("r", leaf(ind("sma", 2, "5min"), "gt", value(100)))],
             [post(ticks("$A", [99] * 15 + [102] * 15 + [102] * 15 + [102], spacing=20))]),
        case("Q-IND-07", "indicators", "indicator vs indicator: sma(2) crosses above sma(4)",
             [rule("r", leaf(ind("sma", 2), "crosses_above", ind("sma", 4)))],
             [post(ticks("$A", [100] * 12 + [90] * 6 + [110] * 9 + [110]))]),
    ]
    return cases + output_cases() + faq_cases()


MINUTE = 60


def faq_cases():
    """The organisers' FAQ answers of Dec 12."""
    # (3) An interval without ticks makes no candle, as for a real symbol: minutes 2 and 3 are
    # empty, so the tick at minute 4 closes minute 1 (110) and sma(2) is 105, not 110.
    gap = [{"symbol": "$A", "price": p, "t": m * MINUTE} for m, p in ((0, 100), (1, 110), (4, 90), (5, 90))]
    # (5) sma(2) crosses 100 when the minute-3 candle closes, on the first tick of minute 4.
    cross = [99] * 6 + [102] * 3 + [104, 106, 106] + [106] * 3
    return [
        case("Q-FAQ-GAP-01", "faq", "a minute with no ticks makes no candle: sma(2) skips the gap",
             [rule("above", leaf(ind("sma", 2), "gt", value(107))), rule("below", leaf(ind("sma", 2), "lt", value(106)))],
             [post(gap)]),
        case("Q-FAQ-WARM-01", "faq", "every comparison with an indicator is false until it has enough candles",
             [rule("pos", leaf(ind("sma", 3), "gt", value(0))), rule("neg", leaf(ind("sma", 3), "lt", value(0))),
              rule("price", leaf(PRICE, "gt", ind("sma", 3)))],
             [post(ticks("$A", [100] * 9 + [101] * 3))]),
        case("Q-FAQ-CROSS-01", "faq", "an indicator crossing inside all is true only on the tick that closes the candle",
             [rule("any_price", {"all": [leaf(ind("sma", 2), "crosses_above", value(100)), leaf(PRICE, "gt", value(0))]}),
              rule("later_price", {"all": [leaf(ind("sma", 2), "crosses_above", value(100)), leaf(PRICE, "gt", value(105))]})],
             [post(ticks("$A", cross))]),
    ]


BB_PERIOD = 5
# Calm 1min candles around 100, then spikes well outside 2 deviations, so every
# deviation variant agrees on when price leaves the bands.
BB_PATH = ([99.5, 100.5] * 5 + [108, 100, 99.5, 100.5, 99.5, 100.5, 99.5, 91, 100.5, 99.5, 100.5, 99.5, 112, 100])
# One tick per minute: a flat lead-in longer than 26 + 9 candles makes every EMA
# seeding agree, then long swings give clean zero and signal crossings.
MACD_PATH = ([100] * 40 + [100 - 1.0 * i for i in range(30)] + [70 + 1.5 * i for i in range(30)]
             + [115 - 1.5 * i for i in range(30)] + [70 + 1.5 * i for i in range(30)])


def output_cases():
    """The brief's multi-line indicators: output picks the line, no output means the first line."""
    bb_ticks = [post(ticks("$A", [p for p in BB_PATH for _ in range(3)]))]
    macd_ticks = [post(ticks("$A", MACD_PATH, spacing=60))]
    return [
        same_alerts(case("Q-OUT-01", "outputs", "bbands without output is the upper band",
                         [rule("default", leaf(PRICE, "gt", line("bbands", period=BB_PERIOD))),
                          rule("upper", leaf(PRICE, "gt", line("bbands", "upper_band", BB_PERIOD)))],
                         bb_ticks), ("default", "upper")),
        same_alerts(case("Q-OUT-02", "outputs", "bbands middle_band is sma of the same period; lower_band is honoured",
                         [rule("middle", leaf(PRICE, "crosses_above", line("bbands", "middle_band", BB_PERIOD))),
                          rule("sma", leaf(PRICE, "crosses_above", ind("sma", BB_PERIOD))),
                          rule("lower", leaf(PRICE, "lt", line("bbands", "lower_band", BB_PERIOD)))],
                         bb_ticks), ("middle", "sma"), ("lower",)),
        same_alerts(case("Q-OUT-03", "outputs", "macd without output is the macd line; hist crossing 0 is macd crossing signal",
                         [rule("default", leaf(line("macd"), "crosses_above", value(0))),
                          rule("named", leaf(line("macd", "macd"), "crosses_above", value(0))),
                          rule("hist", leaf(line("macd", "macd_hist"), "crosses_above", value(0))),
                          rule("signal", leaf(line("macd"), "crosses_above", line("macd", "macd_signal")))],
                         macd_ticks), ("default", "named"), ("hist", "signal")),
    ]


# ---------- random cases ----------

def random_operand(rng, around, allow_price=True):
    roll = rng.random()
    if allow_price and roll < 0.45:
        return PRICE
    if roll < 0.75:
        name = rng.choice(list(reference.INDICATORS))
        period = rng.choice([2, 3, 4, 5]) if name != "rsi" else rng.choice([3, 5, 7])
        return ind(name, period)
    return None  # caller picks a constant fitting the other side


def random_leaf(rng, around):
    left = random_operand(rng, around) or PRICE
    op = rng.choice(reference.OPERATORS)
    right = random_operand(rng, around, allow_price=left is not PRICE)
    if right is None or right == left:
        spec = left.get("indicator") if isinstance(left, dict) else None
        if spec and spec["name"] == "rsi":
            right = value(rng.choice([30, 40, 50, 60, 70]))
        elif spec and spec["name"] == "roc":
            right = value(round(rng.uniform(-1.5, 1.5), 2))
        else:
            right = value(round(around + rng.uniform(-2, 2), 2))
    return leaf(left, op, right)


def random_condition(rng, around, depth):
    if depth >= MAX_DEPTH or rng.random() < 0.35:
        return random_leaf(rng, around)
    kind = rng.choice(["all", "any"])
    return {kind: [random_condition(rng, around, depth + 1) for _ in range(rng.choice([2, 2, 3]))]}


def random_path(rng, n, start=100.0):
    prices, p = [], start
    for _ in range(n):
        p = round(max(1.0, p + rng.uniform(-0.9, 0.9)), 4)
        prices.append(p)
    return prices


def random_case(rng, index):
    for _ in range(MAX_ATTEMPTS_PER_CASE):
        symbols = ["$A", "$B", "$C"][: rng.choice([1, 1, 2, 3])]
        n = rng.randint(40, 140)
        tick_list = []
        for k, sym in enumerate(symbols):
            tick_list += ticks(sym, random_path(rng, n), start=k)  # offset so symbols interleave
        tick_list.sort(key=lambda t: (t["t"], t["symbol"]))
        cond = random_condition(rng, 100.0, 1)
        rules = [rule("r", cond, symbols=symbols)]
        steps, i = [], 0
        while i < len(tick_list):
            size = rng.randint(1, MAX_BATCH)
            steps.append(post(tick_list[i:i + size]))
            i += size
        c = {"id": f"Q-RND-{index:03d}", "category": "random", "rules": rules, "steps": steps,
             "description": f"seeded random: {len(symbols)} symbol(s), {len(tick_list)} ticks, nested depth <= {MAX_DEPTH}"}
        agree, want = reference.variants_agree(c)
        total = sum(len(v) for v in want.values())
        if agree and (total > 0 or rng.random() < 0.15):
            c["expected"] = want
            return c
    raise RuntimeError(f"could not build random case {index}")


# ---------- validation ----------

def validation_cases():
    ok_leaf = leaf(PRICE, "gt", value(1))

    def body(cond, symbols=("EVAL:QAVALID",), name="qa"):
        return {"name": name, "symbols": list(symbols), "condition": cond}

    bad = [
        ("QV01", "unknown indicator name", body(leaf(ind("vibes", 14), "gt", value(1)))),
        ("QV02", "indicator without interval", body(leaf({"indicator": {"name": "sma", "time_period": 3}}, "gt", value(1)))),
        ("QV03", "unsupported stream interval 13min", body(leaf(ind("sma", 3, "13min"), "gt", value(1)))),
        ("QV04", "time_period zero", body(leaf(ind("sma", 0), "gt", value(1)))),
        ("QV05", "time_period negative", body(leaf(ind("sma", -3), "gt", value(1)))),
        ("QV06", "time_period not a number", body(leaf({"indicator": {"name": "sma", "interval": "1min", "time_period": "x"}}, "gt", value(1)))),
        ("QV07", "constant is a string", body(leaf(PRICE, "gt", {"value": "1.08"}))),
        ("QV08", "missing op", body({"left": PRICE, "right": value(1)})),
        ("QV09", "missing left", body({"op": "gt", "right": value(1)})),
        ("QV10", "empty condition object", body({})),
        ("QV11", "empty all", body({"all": []})),
        ("QV12", "empty any", body({"any": []})),
        ("QV13", "invalid leaf four levels deep", body({"all": [ok_leaf, {"any": [ok_leaf, {"all": [ok_leaf, {"any": [leaf(PRICE, "between", value(1))]}]}]}]})),
        ("QV14", "symbols is a string", {"name": "qa", "symbols": "EUR/USD", "condition": ok_leaf}),
        ("QV15", "symbols contains a non-string", {"name": "qa", "symbols": [42], "condition": ok_leaf}),
        ("QV16", "symbols missing", {"name": "qa", "condition": ok_leaf}),
        ("QV17", "condition missing", {"name": "qa", "symbols": ["EUR/USD"]}),
        ("QV18", "operand with two kinds", body(leaf({"price": {}, "value": 1}, "gt", value(1)))),
        ("QV19", "all and any in one node", body({"all": [ok_leaf], "any": [ok_leaf]})),
        ("QV20", "condition is an array", body([ok_leaf])),
        ("QV21", "unknown operator case-variant GT", body(leaf(PRICE, "GT", value(1)))),
        ("QV22", "field with an empty path", body(leaf({"field": ""}, "gt", value(1)))),
        ("QV23", "macd output macd_line on 1day (lines are macd, macd_signal, macd_hist)",
         body(leaf(line("macd", "macd_line", interval="1day"), "gt", value(0)), symbols=("AAPL",))),
        ("QV24", "macd output macd_line on 5min", body(leaf(line("macd", "macd_line", interval="5min"), "gt", value(0)))),
        ("QV25", "bbands output that is not a band", body(leaf(line("bbands", "top", 20), "gt", value(0)))),
        ("QV26", "ema 1h mixed with sma 1day", body({"all": [leaf(ind("ema", 9, "1h"), "gt", ind("sma", 20, "1day"))]},
                                                   symbols=("AAPL",))),
        ("QV27", "stream indicator mixed with a field", body({"all": [leaf(ind("sma", 5), "gt", value(1)),
                                                                     leaf({"field": "statistics.valuations_metrics.trailing_pe"}, "lt", value(30))]},
                                                            symbols=("AAPL",))),
    ]
    raw = [
        ("QV30", "body is not JSON", "not json"),
        ("QV31", "body is a JSON array", "[]"),
        ("QV32", "truncated JSON", '{"name": "qa", "symbols": ["EUR/USD"], "condition": {"left"'),
        ("QV33", "empty body", ""),
    ]
    good = [
        ("QV50", "depth-5 nesting is accepted", body({"all": [ok_leaf, {"any": [ok_leaf, {"all": [ok_leaf, {"any": [ok_leaf, {"all": [ok_leaf]}]}]}]}]})),
        ("QV51", "every operator is accepted", body({"all": [leaf(PRICE, op, value(1)) for op in reference.OPERATORS]})),
        ("QV52", "every stream indicator on every tested interval",
         body({"all": [leaf(ind(n, 5, iv), "gt", value(1)) for n in reference.INDICATORS for iv in ("1min", "5min", "1h")]})),
        ("QV53", "macd and bbands are accepted", body({"all": [leaf({"indicator": {"name": "macd", "interval": "1min"}}, "gt", value(0)),
                                                         leaf({"indicator": {"name": "bbands", "interval": "1min", "time_period": 20}}, "gt", value(0))]})),
        ("QV54", "daily rule on several stocks", body(leaf(PRICE, "gt", value(1)), symbols=("AAPL", "MSFT"))),
        ("QV56", "macd output macd_signal on 1day", body(leaf(line("macd", "macd_signal", interval="1day"), "gt", value(-1e9)),
                                                         symbols=("AAPL",))),
        ("QV57", "bbands output lower_band on 5min", body(leaf(PRICE, "lt", line("bbands", "lower_band", 20, "5min")))),
        ("QV58", "price mixes with a 1day indicator", body(leaf(PRICE, "gt", ind("sma", 20, "1day")), symbols=("AAPL",))),
        ("QV59", "price mixes with a 1h indicator", body(leaf(PRICE, "gt", ind("ema", 9, "1h")))),
        ("QV55", "field operand", body(leaf({"field": "statistics.valuations_metrics.trailing_pe"}, "lt", value(30)), symbols=("AAPL",))),
    ]
    out = [{"id": i, "description": d, "body": b, "expect_status": 400} for i, d, b in bad]
    out += [{"id": i, "description": d, "raw_body": r, "expect_status": 400} for i, d, r in raw]
    out += [{"id": i, "description": d, "body": b, "expect_status": 201} for i, d, b in good]
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--seed", type=int, default=DEFAULT_SEED)
    ap.add_argument("--random", type=int, default=DEFAULT_RANDOM_CASES)
    ap.add_argument("--out", default=str(HERE / "qa_cases.json"))
    args = ap.parse_args()
    rng = random.Random(args.seed)
    tick_cases = hand_cases() + [random_case(rng, i + 1) for i in range(args.random)]
    doc = {"seed": args.seed, "gates": GATES, "validation": validation_cases(), "ticks": tick_cases}
    Path(args.out).write_text(json.dumps(doc, indent=1) + "\n")
    alerts = sum(len(v) for c in tick_cases for v in c["expected"].values())
    n_ticks = sum(len(s.get("post", [])) for c in tick_cases for s in c["steps"])
    print(f"wrote {args.out}: {len(doc['validation'])} validation, {len(tick_cases)} tick cases, "
          f"{n_ticks} ticks, {alerts} expected alerts")


if __name__ == "__main__":
    main()
