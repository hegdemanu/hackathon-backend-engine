// Demo alerts: one click creates a rule that fires within seconds, so the
// engine can be shown live even when stock markets are closed.

import { sendTicks } from "./api.js";
import { DEMO, OPERAND } from "./config.js";

const isEvalSymbol = (symbol) => symbol.startsWith("EVAL:");
export const usesEvalSymbols = (rule) => rule.symbols.some(isEvalSymbol);
export const isDemoRule = (rule) => rule.name.startsWith(DEMO.namePrefix);

// crossLevel pushes each EVAL: symbol of the rule just below, then just above
// the demo level: the first tick re-arms a crosses_above rule, the second fires it.
export function crossLevel(rule) {
  const start = Date.now();
  const ticks = rule.symbols.filter(isEvalSymbol).flatMap((symbol) => [
    { symbol, price: DEMO.evalLevel - DEMO.evalStep, timestamp: new Date(start).toISOString() },
    { symbol, price: DEMO.evalLevel + DEMO.evalStep, timestamp: new Date(start + DEMO.tickGapMs).toISOString() },
  ]);
  return sendTicks(ticks);
}

const round = (n) => Number(n.toFixed(DEMO.priceDecimals));
const PERCENT = 100;
const movePercent = `${DEMO.moveFraction * PERCENT}%`;
const price = { [OPERAND.price]: {} };

// DEMOS build a rule from what the page knows: latestPrice(symbol) is the last
// price seen in this trader's fired alerts, or undefined.
export const DEMOS = Object.freeze([
  {
    label: "Next BTC tick",
    hint: `Fires on the next live ${DEMO.liveSymbol} tick, usually within a second or two.`,
    build: () => ({
      name: `${DEMO.namePrefix}BTC is trading`,
      symbols: [DEMO.liveSymbol],
      condition: { left: price, op: "gt", right: { value: 0 } },
    }),
  },
  {
    label: `BTC moves ${movePercent}`,
    hint: `Fires when ${DEMO.liveSymbol} moves ${movePercent} either way from its last price. Needs one BTC alert first, for the price.`,
    build: ({ latestPrice }) => {
      const last = latestPrice(DEMO.liveSymbol);
      if (last === undefined) throw new Error(`Run "Next BTC tick" first so the page knows the live ${DEMO.liveSymbol} price.`);
      return {
        name: `${DEMO.namePrefix}BTC moves ${movePercent}`,
        symbols: [DEMO.liveSymbol],
        condition: {
          any: [
            { left: price, op: "crosses_above", right: { value: round(last * (1 + DEMO.moveFraction)) } },
            { left: price, op: "crosses_below", right: { value: round(last * (1 - DEMO.moveFraction)) } },
          ],
        },
      };
    },
  },
  {
    label: "Test ticks",
    hint: `Sends ${DEMO.evalSymbol} across ${DEMO.evalLevel} through the engine's eval endpoint. Fires once per crossing, every time.`,
    build: () => ({
      name: `${DEMO.namePrefix}${DEMO.evalSymbol} crosses ${DEMO.evalLevel}`,
      symbols: [DEMO.evalSymbol],
      condition: { left: price, op: "crosses_above", right: { value: DEMO.evalLevel } },
    }),
  },
]);
