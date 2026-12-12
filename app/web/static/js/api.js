// The engine's HTTP API. Every call returns parsed JSON or throws ApiError
// carrying the engine's {"error"} reason, which says what to fix.

import { api } from "./config.js";

const SERVER_ERROR_STATUS = 500;

export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }

  // upstream tells failures of the engine or its data provider, whose raw text
  // means nothing to a trader, from 4xx reasons that say what to fix.
  get upstream() {
    return this.status >= SERVER_ERROR_STATUS;
  }
}

async function request(path, options = {}) {
  const res = await fetch(path, {
    ...options,
    headers: { "Content-Type": "application/json", Accept: "application/json" },
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, body.error ?? `${res.status} ${res.statusText}`);
  return body;
}

export const listRules = async (user) => (await request(api.rules(user))).rules ?? [];
export const createRule = (user, rule) => request(api.rules(user), { method: "POST", body: JSON.stringify(rule) });
export const deleteRule = (user, ruleId) => request(api.rule(user, ruleId), { method: "DELETE" });
export const listAlerts = async (user, since) => (await request(api.alerts(user, since))).alerts ?? [];
export const backtest = async (user, ruleId) => (await request(api.backtest(user, ruleId))).alerts ?? [];
export const searchSymbols = (query, limit, signal) => request(api.symbols(query, limit), { signal });
export const sendTicks = (ticks) => request(api.evalTicks, { method: "POST", body: JSON.stringify({ ticks }) });
