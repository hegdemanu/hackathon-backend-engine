// Unit tests for the symbol picker's helpers: node --test app/web/test
import assert from "node:assert/strict";
import { test } from "node:test";

import { SYMBOL_PICKER } from "../static/js/config.js";
import { addRecent, defaultSuggestions, describeRow, normalizeTyped, splitTyped, withTypedOption } from "../static/js/symbols.js";

test("typed symbols are trimmed and upper-cased, EVAL: ones kept as typed", () => {
  assert.equal(normalizeTyped(" eur/usd "), "EUR/USD");
  assert.equal(normalizeTyped("EVAL:demo"), "EVAL:demo");
});

test("a pasted list becomes distinct symbols in order", () => {
  assert.deepEqual(splitTyped("aapl, msft\nAAPL  btc/usd,"), ["AAPL", "MSFT", "BTC/USD"]);
});

test("recent symbols are most recent first, distinct and bounded", () => {
  let recent = [];
  for (const s of ["A", "B", "A", "C"]) recent = addRecent(recent, s, 2);
  assert.deepEqual(recent, ["C", "A"]);
});

test("defaults list recent symbols first, then popular ones not already shown", () => {
  const popular = [{ symbol: "BTC/USD", name: "Bitcoin / US Dollar", kind: "crypto" }, { symbol: "AAPL", name: "Apple Inc.", kind: "stock" }];
  const rows = defaultSuggestions(["AAPL", "EVAL:X"], popular);
  assert.deepEqual(rows.map((r) => [r.symbol, r.group]), [
    ["AAPL", SYMBOL_PICKER.groups.recent],
    ["EVAL:X", SYMBOL_PICKER.groups.recent],
    ["BTC/USD", SYMBOL_PICKER.groups.popular],
  ]);
  assert.equal(rows[0].name, "Apple Inc.", "a recent popular symbol keeps its details");
});

test("the typed query is offered unless a result is that symbol", () => {
  const results = [{ symbol: "AAPL" }];
  assert.deepEqual(withTypedOption("aapl", results), results);
  assert.deepEqual(withTypedOption("aap", results).map((r) => r.symbol), ["AAPL", "AAP"]);
  assert.deepEqual(withTypedOption("EVAL:demo", results).map((r) => r.symbol), ["EVAL:demo", "AAPL"]);
  assert.deepEqual(withTypedOption("  ", results), results);
});

test("a row's detail line joins what is known", () => {
  assert.equal(describeRow({ exchange: "NASDAQ", type: "Common Stock" }), "NASDAQ · Common Stock");
  assert.equal(describeRow({ symbol: "EVAL:X" }), "");
});
