// Unit tests for the pure rule helpers: node --test app/web/test
import assert from "node:assert/strict";
import { test } from "node:test";

import {
  canBacktest, describeCondition, describeValueKey, newIndicator, ruleMode,
} from "../static/js/condition.js";
import { RULE_MODE } from "../static/js/config.js";

const price = { price: {} };
const rsi5m = { indicator: { name: "rsi", interval: "5min", time_period: 14 } };
const sma1d = { indicator: { name: "sma", interval: "1day", time_period: 50 } };

test("describes nested groups as one sentence", () => {
  const condition = {
    all: [
      { left: price, op: "crosses_above", right: { value: 1.085 } },
      { any: [
        { left: rsi5m, op: "lt", right: { value: 40 } },
        { left: { field: "statistics.valuations_metrics.trailing_pe" }, op: "lte", right: { value: 15 } },
      ] },
    ],
  };
  assert.equal(
    describeCondition(condition),
    "price crosses above 1.085 and (RSI(14) on 5min is below 40 or trailing P/E is at or below 15)",
  );
});

test("a group of one needs no parentheses", () => {
  assert.equal(describeCondition({ any: [{ any: [{ left: price, op: "gt", right: { value: 2 } }] }] }), "price is above 2");
});

test("describes multi-output indicators by series", () => {
  const bands = { indicator: { name: "bbands", interval: "1h", time_period: 20, output: "upper_band" } };
  assert.equal(describeCondition({ left: price, op: "crosses_above", right: bands }), "price crosses above Bollinger Bands upper band(20) on 1h");
});

test("rule mode follows the engine: daily indicators and fundamentals are daily", () => {
  assert.equal(ruleMode({ left: price, op: "gt", right: { value: 1 } }), RULE_MODE.live);
  assert.equal(ruleMode({ left: rsi5m, op: "gt", right: { value: 1 } }), RULE_MODE.live);
  assert.equal(ruleMode({ all: [{ left: sma1d, op: "gt", right: price }] }), RULE_MODE.daily);
  assert.equal(ruleMode({ left: { field: "earnings.earnings.0.surprise_prc" }, op: "gt", right: { value: 0 } }), RULE_MODE.daily);
});

test("only intraday indicators block a daily backtest", () => {
  assert.equal(canBacktest({ left: price, op: "gt", right: { value: 1 } }), true);
  assert.equal(canBacktest({ left: sma1d, op: "gt", right: price }), true);
  assert.equal(canBacktest({ any: [{ left: rsi5m, op: "lt", right: { value: 30 } }] }), false);
});

test("daily-only indicators are forced onto 1day and get default parameters", () => {
  assert.deepEqual(newIndicator("atr", "5min"), { name: "atr", interval: "1day", time_period: 14 });
  assert.deepEqual(newIndicator("macd", "1h"), {
    name: "macd", interval: "1h", fast_period: 12, slow_period: 26, signal_period: 9, output: "macd",
  });
});

test("alert value keys read like the rule", () => {
  assert.equal(describeValueKey("price"), "price");
  assert.equal(describeValueKey("indicator:rsi:5min:time_period=14"), "RSI(14) on 5min");
  assert.equal(describeValueKey("indicator:macd:1h:time_period=9:output=macd_signal"), "MACD signal(9) on 1h");
  assert.equal(describeValueKey("field:statistics.valuations_metrics.trailing_pe"), "trailing P/E");
  assert.equal(describeValueKey("field:income_statement.income_statement.0.sales"), "income_statement.income_statement.0.sales");
});
