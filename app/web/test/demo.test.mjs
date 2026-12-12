// Unit tests for the demo rules: node --test app/web/test
import assert from "node:assert/strict";
import { test } from "node:test";

import { DEMOS, isDemoRule, usesEvalSymbols } from "../static/js/demo.js";

const byLabel = (prefix) => DEMOS.find((d) => d.label.startsWith(prefix));

test("the move demo needs a known price", () => {
  assert.throws(() => byLabel("BTC moves").build({ latestPrice: () => undefined }), /Next BTC tick/);
});

test("the move demo brackets the last price on both sides", () => {
  const rule = byLabel("BTC moves").build({ latestPrice: () => 50000 });
  const [up, down] = rule.condition.any;
  assert.equal(up.op, "crosses_above");
  assert.equal(down.op, "crosses_below");
  assert.ok(up.right.value > 50000 && down.right.value < 50000);
});

test("only the test-ticks demo uses EVAL: symbols", () => {
  const evalDemos = DEMOS.filter((d) => usesEvalSymbols(d.build({ latestPrice: () => 1 })));
  assert.deepEqual(evalDemos.map((d) => d.label), ["Test ticks"]);
});

test("every demo rule is recognised as a demo, so Clear demo alerts finds it", () => {
  for (const demo of DEMOS) assert.ok(isDemoRule(demo.build({ latestPrice: () => 1 })), demo.label);
  assert.equal(isDemoRule({ name: "EUR/USD breaks 1.085" }), false);
});
