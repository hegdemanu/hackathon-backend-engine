// Symbol helpers the picker builds on: how typed text becomes symbols, the
// recent list, and the default suggestions. No DOM, so node tests cover them.

import { SYMBOL_PICKER } from "./config.js";

// TYPED_SEPARATOR splits a pasted list into symbols. LIST_SEPARATOR marks
// text as a list rather than a search: a comma or a line break, not a space,
// which names contain.
export const TYPED_SEPARATOR = /[\s,]+/;
export const LIST_SEPARATOR = /[,\n]/;

// normalizeTyped spells a typed symbol as the engine will: trimmed and upper
// case, except EVAL: symbols, which are kept as typed. The engine has the last
// word (it knows the provider's spelling of the odd mixed-case symbol).
export function normalizeTyped(text) {
  const sym = text.trim();
  return sym.startsWith(SYMBOL_PICKER.evalPrefix) ? sym : sym.toUpperCase();
}

// splitTyped returns the symbols in text, in order, without blanks or repeats.
export function splitTyped(text) {
  return [...new Set(text.split(TYPED_SEPARATOR).filter(Boolean).map(normalizeTyped))];
}

// addRecent puts sym first in a recent list of at most max entries.
export function addRecent(recent, sym, max = SYMBOL_PICKER.recentMax) {
  return [sym, ...recent.filter((s) => s !== sym)].slice(0, max);
}

// defaultSuggestions are shown before anything is typed: recent symbols
// first, then popular ones not already listed. Recent symbols may have no
// details, so they are bare {symbol} rows unless popular knows them.
export function defaultSuggestions(recent, popular) {
  const known = new Map(popular.map((p) => [p.symbol, p]));
  const recentRows = recent.map((symbol) => ({ ...(known.get(symbol) ?? { symbol }), group: SYMBOL_PICKER.groups.recent }));
  const shown = new Set(recent);
  const popularRows = popular.filter((p) => !shown.has(p.symbol)).map((p) => ({ ...p, group: SYMBOL_PICKER.groups.popular }));
  return [...recentRows, ...popularRows];
}

// withTypedOption offers the query itself as a choice when no result is that
// exact symbol, so EVAL: symbols and instruments the catalog lacks still go
// in. An EVAL: query puts it first, as no search result can be one.
export function withTypedOption(query, results) {
  const sym = normalizeTyped(query);
  if (!sym || results.some((r) => r.symbol.toUpperCase() === sym.toUpperCase())) return results;
  const typed = { symbol: sym, typed: true };
  return sym.startsWith(SYMBOL_PICKER.evalPrefix) ? [typed, ...results] : [...results, typed];
}

// describeRow is the secondary line of a result: exchange and type, when known.
export function describeRow(row) {
  return [row.exchange, row.type].filter(Boolean).join(" · ");
}
