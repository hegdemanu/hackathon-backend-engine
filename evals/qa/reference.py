"""Reference evaluator for stream rules on eval ticks. Standard library only.

It implements the brief's semantics and nothing else, so expected alerts can be
computed for any rule and tick sequence:

- price is the tick's price; a constant is its value; an indicator is computed on
  closed candles of its interval and is undefined until it has enough of them.
- A candle closes when the first tick of the next interval arrives; that tick
  then sees the indicator updated with the closed candle.
- gt/gte/lt/lte compare current values; any undefined side makes them false.
- crosses_above: previous tick left <= right, this tick left > right (and the
  mirror for crosses_below). No previous tick, or an undefined side on either
  tick, is not a crossing.
- A rule fires for a symbol when its condition goes from false to true, and
  re-arms only after it has been false. State is per (rule, symbol).

Indicators come in variants (EMA seeding, RSI smoothing) because the brief only
asks for values within 0.5% of the API. A generated case is kept only if every
variant yields the same alerts, so no case depends on an implementation detail.
"""
from collections import deque
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone

INTERVALS = {"1min": 60, "5min": 300, "15min": 900, "30min": 1800, "1h": 3600}
COMPARISONS = ("gt", "gte", "lt", "lte")
CROSSINGS = ("crosses_above", "crosses_below")
OPERATORS = COMPARISONS + CROSSINGS
VARIANTS = ("a", "b")


# ---------- indicators ----------

class SMA:
    def __init__(self, n, variant):
        self.n, self.window = n, deque(maxlen=n)

    def update(self, close):
        self.window.append(close)

    def value(self):
        return sum(self.window) / self.n if len(self.window) == self.n else None


class EMA:
    """a: seeded with the SMA of the first n closes. b: seeded with the first close."""

    def __init__(self, n, variant):
        self.n, self.variant, self.alpha = n, variant, 2 / (n + 1)
        self.count, self.seed, self.ema = 0, 0.0, None

    def update(self, close):
        self.count += 1
        if self.variant == "b":
            self.ema = close if self.ema is None else self.alpha * close + (1 - self.alpha) * self.ema
        elif self.count < self.n:
            self.seed += close
        elif self.count == self.n:
            self.ema = (self.seed + close) / self.n
        else:
            self.ema = self.alpha * close + (1 - self.alpha) * self.ema

    def value(self):
        return self.ema if self.count >= self.n else None


class RSI:
    """a: Wilder smoothing seeded with simple averages. b: simple averages over the last n changes."""

    def __init__(self, n, variant):
        self.n, self.variant = n, variant
        self.prev, self.changes = None, deque(maxlen=n)
        self.count, self.avg_gain, self.avg_loss = 0, 0.0, 0.0

    def update(self, close):
        if self.prev is not None:
            change = close - self.prev
            gain, loss = max(change, 0.0), max(-change, 0.0)
            self.changes.append((gain, loss))
            self.count += 1
            if self.count == self.n:
                self.avg_gain = sum(g for g, _ in self.changes) / self.n
                self.avg_loss = sum(l for _, l in self.changes) / self.n
            elif self.count > self.n:
                self.avg_gain = (self.avg_gain * (self.n - 1) + gain) / self.n
                self.avg_loss = (self.avg_loss * (self.n - 1) + loss) / self.n
        self.prev = close

    def value(self):
        if self.count < self.n:
            return None
        if self.variant == "b":
            gain = sum(g for g, _ in self.changes) / self.n
            loss = sum(l for _, l in self.changes) / self.n
        else:
            gain, loss = self.avg_gain, self.avg_loss
        if loss == 0:
            return 100.0
        return 100 - 100 / (1 + gain / loss)


class ROC:
    def __init__(self, n, variant):
        self.window = deque(maxlen=n + 1)

    def update(self, close):
        self.window.append(close)

    def value(self):
        if len(self.window) < self.window.maxlen or self.window[0] == 0:
            return None
        return (self.window[-1] - self.window[0]) / self.window[0] * 100


INDICATORS = {"sma": SMA, "ema": EMA, "rsi": RSI, "roc": ROC}

BBANDS_PERIOD = 20
BBANDS_DEVIATIONS = 2
MACD_FAST, MACD_SLOW, MACD_SIGNAL = 12, 26, 9


class BBANDS:
    """Bollinger bands on an SMA, 2 standard deviations wide.
    a: population deviation. b: sample deviation."""

    LINES = ("upper_band", "middle_band", "lower_band")

    def __init__(self, n, variant, output):
        self.n, self.variant, self.output = n, variant, output
        self.window = deque(maxlen=n)

    def update(self, close):
        self.window.append(close)

    def value(self):
        if len(self.window) < self.n:
            return None
        mean = sum(self.window) / self.n
        dof = self.n if self.variant == "a" else self.n - 1
        width = BBANDS_DEVIATIONS * (sum((x - mean) ** 2 for x in self.window) / dof) ** 0.5
        return {"upper_band": mean + width, "middle_band": mean, "lower_band": mean - width}[self.output]


class MACD:
    """EMA(12) - EMA(26), its EMA(9) signal and their difference; the EMAs use the variant's seeding."""

    LINES = ("macd", "macd_signal", "macd_hist")

    def __init__(self, n, variant, output):
        self.output, self.variant = output, variant
        self.fast, self.slow = EMA(MACD_FAST, variant), EMA(MACD_SLOW, variant)
        self.signal = EMA(MACD_SIGNAL, variant)
        self.line = None

    def update(self, close):
        self.fast.update(close)
        self.slow.update(close)
        if self.slow.value() is not None:
            self.line = self.fast.value() - self.slow.value()
            self.signal.update(self.line)

    def value(self):
        sig = self.signal.value()
        if self.line is None or sig is None:
            return None
        return {"macd": self.line, "macd_signal": sig, "macd_hist": self.line - sig}[self.output]


MULTI_LINE = {"bbands": BBANDS, "macd": MACD}
DEFAULT_PERIODS = {"bbands": BBANDS_PERIOD}
DEFAULT_PERIOD = 14


def output_of(spec):
    """The line a spec reads: its output, else the first line, as the brief says."""
    cls = MULTI_LINE.get(spec["name"])
    return spec.get("output") or (cls.LINES[0] if cls else None)


def make_indicator(spec, variant):
    name = spec["name"]
    period = spec.get("time_period", DEFAULT_PERIODS.get(name, DEFAULT_PERIOD))
    if name in MULTI_LINE:
        return MULTI_LINE[name](period, variant, output_of(spec))
    return INDICATORS[name](period, variant)


# ---------- candles and per-symbol state ----------

class Series:
    """Candles of one interval built from ticks, feeding a set of indicators."""

    def __init__(self, seconds):
        self.seconds, self.open_start, self.open_close = seconds, None, None
        self.calcs = {}

    def add(self, key, calc):
        self.calcs.setdefault(key, calc)

    def on_tick(self, ts, price):
        start = int(ts.timestamp()) // self.seconds
        if self.open_start is not None and start > self.open_start:
            for calc in self.calcs.values():
                calc.update(self.open_close)
        if self.open_start is None or start > self.open_start:
            self.open_start = start
        self.open_close = price


def indicator_key(spec):
    return (spec["name"], spec["interval"], spec.get("time_period"), output_of(spec))


def walk_operands(cond):
    if "all" in cond or "any" in cond:
        for child in cond.get("all", cond.get("any")):
            yield from walk_operands(child)
    else:
        yield cond["left"]
        yield cond["right"]


@dataclass
class SymbolState:
    series: dict = field(default_factory=dict)
    prev: dict = field(default_factory=dict)  # rule key -> operand values at the previous tick
    active: dict = field(default_factory=dict)  # rule key -> condition true at the last tick


class Engine:
    def __init__(self, variant="a"):
        self.variant = variant
        self.rules = {}  # key -> rule body
        self.symbols = {}

    def add_rule(self, key, rule):
        self.rules[key] = rule
        for sym in rule["symbols"]:
            st = self.symbols.setdefault(sym, SymbolState())
            for op in walk_operands(rule["condition"]):
                spec = op.get("indicator")
                if spec:
                    series = st.series.setdefault(spec["interval"], Series(INTERVALS[spec["interval"]]))
                    series.add(indicator_key(spec), make_indicator(spec, self.variant))

    def delete_rule(self, key):
        self.rules.pop(key, None)

    def tick(self, sym, price, ts):
        """Applies one tick; returns [(rule key, symbol, ts)] for every rule that fired."""
        st = self.symbols.setdefault(sym, SymbolState())
        for series in st.series.values():
            series.on_tick(ts, price)
        fired = []
        for key, rule in self.rules.items():
            if sym not in rule["symbols"]:
                continue
            values = {}
            ok = evaluate(rule["condition"], st, price, st.prev.get(key), values, path="c")
            if ok and not st.active.get(key, False):
                fired.append((key, sym, ts))
            st.active[key] = ok
            st.prev[key] = values
        return fired


def operand_value(op, st, price):
    if "value" in op:
        return float(op["value"])
    if "price" in op:
        return price
    spec = op["indicator"]
    return st.series[spec["interval"]].calcs[indicator_key(spec)].value()


def evaluate(cond, st, price, prev, values, path):
    """Evaluates every node (no short-circuit) so previous values exist for every crossing."""
    if "all" in cond or "any" in cond:
        children = cond.get("all", cond.get("any"))
        results = [evaluate(c, st, price, prev, values, f"{path}.{i}") for i, c in enumerate(children)]
        return all(results) if "all" in cond else any(results)
    left, right = operand_value(cond["left"], st, price), operand_value(cond["right"], st, price)
    values[path] = (left, right)
    if left is None or right is None:
        return False
    op = cond["op"]
    if op == "gt":
        return left > right
    if op == "gte":
        return left >= right
    if op == "lt":
        return left < right
    if op == "lte":
        return left <= right
    before = prev.get(path) if prev else None
    if before is None or before[0] is None or before[1] is None:
        return False
    if op == "crosses_above":
        return before[0] <= before[1] and left > right
    return before[0] >= before[1] and left < right


# ---------- running a case ----------

def base_time(now=None):
    """Tick times start a day back, at a whole hour, so every interval's candles align."""
    now = now or datetime.now(timezone.utc)
    return (now - timedelta(days=1)).replace(minute=0, second=0, microsecond=0)


def expected_alerts(case, variant="a"):
    """Alerts the case should produce: {rule key: sorted [(symbol, offset seconds)]}."""
    eng = Engine(variant)
    t0 = datetime(2000, 1, 1, tzinfo=timezone.utc)
    out = {r["key"]: [] for r in case["rules"]}
    for r in case["rules"]:
        eng.add_rule(r["key"], r["rule"])
    for step in case["steps"]:
        if "delete" in step:
            eng.delete_rule(step["delete"])
            continue
        if step.get("expect_status", 200) != 200:
            continue  # a rejected batch applies nothing
        for t in step["post"]:
            for key, sym, _ in eng.tick(t["symbol"], t["price"], t0 + timedelta(seconds=t["t"])):
                out[key].append([sym, t["t"]])
    return {k: sorted(v) for k, v in out.items()}


def variants_agree(case):
    results = [expected_alerts(case, v) for v in VARIANTS]
    return all(r == results[0] for r in results), results[0]
