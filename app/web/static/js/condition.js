// Pure functions over the rule JSON schema. The builder edits these objects
// directly, so what the trader sees is exactly what the API receives.

import {
  DAILY_INTERVAL, DEFAULT_INTRADAY_INTERVAL, FIELDS, GROUP, GROUP_LABELS, INDICATORS,
  OPERAND, OPERATORS, OUTPUT_LABELS, PARAM_LABELS, RULE_MODE,
} from "./config.js";

const INDICATOR_BY_NAME = new Map(INDICATORS.map((i) => [i.name, i]));
const OPERATOR_LABEL = new Map(OPERATORS.map((o) => [o.op, o.label]));
const FIELD_LABEL = new Map(FIELDS.map((f) => [f.path, f.label]));

export const groupKind = (node) => Object.values(GROUP).find((g) => Array.isArray(node[g]));
export const operandKind = (operand) => Object.values(OPERAND).find((k) => k in operand);
export const indicatorSpec = (name) => INDICATOR_BY_NAME.get(name);

export function newOperand(kind) {
  switch (kind) {
    case OPERAND.price: return { price: {} };
    case OPERAND.value: return { value: 0 };
    case OPERAND.field: return { field: FIELDS[0].path };
    case OPERAND.indicator: return { indicator: newIndicator(INDICATORS[0].name, DEFAULT_INTRADAY_INTERVAL) };
    default: throw new Error(`unknown operand kind ${kind}`);
  }
}

export function newIndicator(name, interval) {
  const spec = indicatorSpec(name);
  const usable = spec && !spec.stream ? DAILY_INTERVAL : interval;
  const output = spec?.outputs ? { output: spec.outputs[0] } : {};
  return { name, interval: usable, ...(spec?.params ?? {}), ...output };
}

export const newComparison = () => ({ left: newOperand(OPERAND.price), op: OPERATORS[0].op, right: newOperand(OPERAND.value) });
export const newGroup = (kind = GROUP.all) => ({ [kind]: [newComparison()] });

// forEachOperand calls fn for every operand in the tree.
export function forEachOperand(node, fn) {
  const kind = groupKind(node);
  if (kind) {
    node[kind].forEach((child) => forEachOperand(child, fn));
    return;
  }
  fn(node.left);
  fn(node.right);
}

// ruleMode tells whether a condition runs on daily candles or the live stream,
// mirroring the engine: a 1day indicator or a fundamental makes it daily.
export function ruleMode(condition) {
  let daily = false;
  forEachOperand(condition, (operand) => {
    const kind = operandKind(operand);
    daily ||= kind === OPERAND.field || (kind === OPERAND.indicator && operand.indicator.interval === DAILY_INTERVAL);
  });
  return daily ? RULE_MODE.daily : RULE_MODE.live;
}

// canBacktest tells whether daily candles can replay a condition: intraday
// indicators cannot, while price-only rules run both live and in backtests.
export function canBacktest(condition) {
  let intraday = false;
  forEachOperand(condition, (operand) => {
    intraday ||= operandKind(operand) === OPERAND.indicator && operand.indicator.interval !== DAILY_INTERVAL;
  });
  return !intraday;
}

export function describeOperand(operand) {
  switch (operandKind(operand)) {
    case OPERAND.price: return "price";
    case OPERAND.value: return String(operand.value);
    case OPERAND.field: return FIELD_LABEL.get(operand.field) ?? operand.field;
    case OPERAND.indicator: return describeIndicator(operand.indicator);
    default: return "?";
  }
}

function describeIndicator({ name, interval, output, ...params }) {
  const label = indicatorSpec(name)?.label ?? name.toUpperCase();
  const args = Object.values(params).join(", ");
  const series = output && output !== name ? ` ${OUTPUT_LABELS[output] ?? output}` : "";
  return `${label}${series}${args ? `(${args})` : ""} on ${interval}`;
}

// describeCondition renders a condition as one sentence, with nested groups in
// parentheses: "price crosses above 1.085 and (RSI(14) on 5min is below 40 or ...)".
export function describeCondition(node, nested = false) {
  const kind = groupKind(node);
  if (!kind) {
    return `${describeOperand(node.left)} ${OPERATOR_LABEL.get(node.op) ?? node.op} ${describeOperand(node.right)}`;
  }
  const parts = node[kind].map((child) => describeCondition(child, true));
  const sentence = parts.join(` ${GROUP_LABELS[kind].joiner} `);
  return nested && parts.length > 1 ? `(${sentence})` : sentence;
}

export const describeRule = (rule) => `${rule.symbols.join(", ")}: ${describeCondition(rule.condition)}`;

// describeValueKey turns an alert value key such as
// "indicator:rsi:5min:time_period=14" into "RSI(14) on 5min".
export function describeValueKey(key) {
  const [kind, name, interval, ...rest] = key.split(":");
  if (kind === OPERAND.field) {
    const path = key.slice(kind.length + 1);
    return FIELD_LABEL.get(path) ?? path;
  }
  if (kind !== OPERAND.indicator || !name || !interval) {
    return key;
  }
  const indicator = { name, interval };
  for (const pair of rest) {
    const [param, value] = pair.split("=");
    indicator[param === "output" ? "output" : param] = value;
  }
  return describeIndicator(indicator);
}

// isConstantKey tells alert values that only repeat a number from the rule.
export const isConstantKey = (key) => key.startsWith(`${OPERAND.value}:`);

export const paramLabel = (param) => PARAM_LABELS[param] ?? param.replaceAll("_", " ");
