// Every constant the UI depends on: API paths, timings and the vocabulary of
// the rule schema (operators, operands, indicators). Nothing else in the UI
// spells these strings.

export const BACKTEST_DAYS = 30;
export const ALERT_POLL_MS = 5000;
export const ALERT_POLL_HIDDEN_MS = 30000; // background tabs poll less often
export const ALERT_POLL_MAX_MS = 60000; // ceiling of the backoff after errors
export const ALERT_HISTORY_MS = 7 * 24 * 60 * 60 * 1000;
export const ALERT_FEED_LIMIT = 200;
export const USER_ID_MAX_LENGTH = 128;

export const STORAGE_KEYS = Object.freeze({
  userId: "alertengine.userId",
  recentSymbols: "alertengine.recentSymbols",
});

export const api = Object.freeze({
  rules: (user) => `/users/${encodeURIComponent(user)}/rules`,
  rule: (user, rule) => `/users/${encodeURIComponent(user)}/rules/${encodeURIComponent(rule)}`,
  alerts: (user, since) =>
    `/users/${encodeURIComponent(user)}/alerts?since=${encodeURIComponent(since)}`,
  backtest: (user, rule) =>
    `/users/${encodeURIComponent(user)}/rules/${encodeURIComponent(rule)}/backtest?days=${BACKTEST_DAYS}`,
  evalTicks: "/eval/ticks",
  symbols: (query, limit) => `/symbols?q=${encodeURIComponent(query)}&limit=${limit}`,
  openapi: "/openapi.json",
});

// The symbol picker: a search-as-you-type combobox over GET /symbols.
export const SYMBOL_PICKER = Object.freeze({
  searchDelayMs: 150, // typing pause before a search, so each keystroke doesn't call the API
  resultLimit: 8,
  recentMax: 6,
  evalPrefix: "EVAL:",
  groups: Object.freeze({ recent: "Recent", popular: "Popular" }),
  kindLabels: Object.freeze({ stock: "Stock", forex: "Forex", crypto: "Crypto" }),
  typedLabel: "Use as typed",
  hint: "Search by ticker or company. Enter adds the highlighted symbol, or what you typed (EVAL: symbols too).",
});

// Demo alerts that fire within seconds, for showing the engine live.
// EVAL: symbols get ticks only from POST /eval/ticks, through the same path
// as the WebSocket, so the UI can push a price across a level on demand.
export const DEMO = Object.freeze({
  evalSymbol: "EVAL:DEMO",
  evalLevel: 100,
  evalStep: 0.5, // ticks land this far below, then above, the level
  tickGapMs: 100,
  liveSymbol: "BTC/USD",
  moveFraction: 0.0001, // fires when the price moves this fraction either way from the last known price
  priceDecimals: 2,
  namePrefix: "Demo: ",
});

// Groups of conditions.
export const GROUP = Object.freeze({ all: "all", any: "any" });
export const GROUP_LABELS = Object.freeze({
  [GROUP.all]: { option: "all of", joiner: "and" },
  [GROUP.any]: { option: "any of", joiner: "or" },
});

// Comparison operators, in the order the form offers them.
export const OPERATORS = Object.freeze([
  { op: "crosses_above", label: "crosses above" },
  { op: "crosses_below", label: "crosses below" },
  { op: "gt", label: "is above" },
  { op: "gte", label: "is at or above" },
  { op: "lt", label: "is below" },
  { op: "lte", label: "is at or below" },
]);

// Operand kinds: the single key of an operand object.
export const OPERAND = Object.freeze({
  price: "price",
  value: "value",
  indicator: "indicator",
  field: "field",
});
export const OPERAND_LABELS = Object.freeze({
  [OPERAND.price]: "Price",
  [OPERAND.indicator]: "Indicator",
  [OPERAND.value]: "Number",
  [OPERAND.field]: "Fundamental",
});

export const DAILY_INTERVAL = "1day";
export const INTERVALS = Object.freeze(["1min", "5min", "15min", "30min", "1h", DAILY_INTERVAL]);
export const DEFAULT_INTRADAY_INTERVAL = "5min";

// Indicators the form offers. `stream: true` means the engine computes it on
// live ticks; the others run on daily candles only. Any other Twelve Data
// indicator still works through the API.
export const INDICATORS = Object.freeze([
  { name: "rsi", label: "RSI", stream: true, params: { time_period: 14 } },
  { name: "sma", label: "SMA", stream: true, params: { time_period: 20 } },
  { name: "ema", label: "EMA", stream: true, params: { time_period: 20 } },
  {
    name: "macd", label: "MACD", stream: true,
    params: { fast_period: 12, slow_period: 26, signal_period: 9 },
    outputs: ["macd", "macd_signal", "macd_hist"],
  },
  {
    name: "bbands", label: "Bollinger Bands", stream: true,
    params: { time_period: 20 },
    outputs: ["upper_band", "middle_band", "lower_band"],
  },
  { name: "roc", label: "ROC", stream: true, params: { time_period: 10 } },
  { name: "atr", label: "ATR", stream: false, params: { time_period: 14 } },
  { name: "adx", label: "ADX", stream: false, params: { time_period: 14 } },
  { name: "cci", label: "CCI", stream: false, params: { time_period: 20 } },
  { name: "willr", label: "Williams %R", stream: false, params: { time_period: 14 } },
]);

export const PARAM_LABELS = Object.freeze({
  time_period: "period",
  fast_period: "fast",
  slow_period: "slow",
  signal_period: "signal",
});

export const OUTPUT_LABELS = Object.freeze({
  macd_signal: "signal",
  macd_hist: "histogram",
  upper_band: "upper band",
  middle_band: "middle band",
  lower_band: "lower band",
});

// Fundamentals suggested in the form. Any endpoint path works.
export const FIELDS = Object.freeze([
  { path: "statistics.valuations_metrics.trailing_pe", label: "trailing P/E" },
  { path: "statistics.valuations_metrics.forward_pe", label: "forward P/E" },
  { path: "statistics.valuations_metrics.price_to_book_mrq", label: "price to book" },
  { path: "statistics.valuations_metrics.market_capitalization", label: "market cap" },
  { path: "statistics.dividends_and_splits.forward_annual_dividend_yield", label: "dividend yield" },
  { path: "earnings.earnings.0.surprise_prc", label: "latest earnings surprise %" },
  { path: "earnings.earnings.0.eps_actual", label: "latest EPS" },
]);

// Where a rule runs, decided by its operands.
export const RULE_MODE = Object.freeze({
  live: { badge: "Live", hint: "Checked on every tick of the live stream." },
  daily: { badge: "Daily", hint: "Checked on closed daily candles." },
});

export const MIXED_RULE_WARNING = "This mixes intraday indicators with daily data (1day indicators or fundamentals). The engine runs a rule on one or the other, so pick one.";

export const BACKTEST_UNAVAILABLE = "Couldn't load past daily candles for these symbols right now. Try again in a minute.";
export const TICKS_UNAVAILABLE = "The engine didn't take the test ticks. Try again in a moment.";
export const BACKTEST_SEEDED_NOTE = "A condition that was already true before the window started counts as still on, so it isn't a new alert. Live, a new alert fires on its first true tick.";

export const FIRING_POLICY = "Fires each time the condition becomes true, then re-arms once it is false again.";
