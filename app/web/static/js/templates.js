// Starting points for common alerts. Each returns fresh objects so the builder
// can edit them freely.

import { DAILY_INTERVAL } from "./config.js";

export const TEMPLATES = Object.freeze([
  {
    label: "Price crosses a level",
    build: () => ({
      name: "EUR/USD breaks 1.085",
      symbols: ["EUR/USD"],
      condition: { left: { price: {} }, op: "crosses_above", right: { value: 1.085 } },
    }),
  },
  {
    label: "RSI oversold",
    build: () => ({
      name: "BTC oversold on 5min",
      symbols: ["BTC/USD"],
      condition: { left: { indicator: { name: "rsi", interval: "5min", time_period: 14 } }, op: "crosses_below", right: { value: 30 } },
    }),
  },
  {
    label: "Golden cross",
    build: () => ({
      name: "AAPL golden cross",
      symbols: ["AAPL"],
      condition: {
        left: { indicator: { name: "sma", interval: DAILY_INTERVAL, time_period: 50 } },
        op: "crosses_above",
        right: { indicator: { name: "sma", interval: DAILY_INTERVAL, time_period: 200 } },
      },
    }),
  },
  {
    label: "Breakout with momentum",
    build: () => ({
      name: "ETH breakout with momentum",
      symbols: ["ETH/USD"],
      condition: {
        all: [
          { left: { price: {} }, op: "crosses_above", right: { indicator: { name: "bbands", interval: "1h", time_period: 20, output: "upper_band" } } },
          {
            any: [
              { left: { indicator: { name: "rsi", interval: "1h", time_period: 14 } }, op: "gt", right: { value: 60 } },
              { left: { indicator: { name: "roc", interval: "1h", time_period: 10 } }, op: "gt", right: { value: 2 } },
            ],
          },
        ],
      },
    }),
  },
  {
    label: "Cheap stock",
    build: () => ({
      name: "Value: P/E under 15",
      symbols: ["AAPL", "MSFT"],
      condition: { left: { field: "statistics.valuations_metrics.trailing_pe" }, op: "lt", right: { value: 15 } },
    }),
  },
]);
