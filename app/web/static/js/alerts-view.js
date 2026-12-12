// The alerts feed: polls GET /alerts?since= with the latest detected_at it has
// seen, so each poll returns only new alerts. `since` is inclusive, so alerts
// are de-duplicated by id. Polling slows down in background tabs and backs off
// after errors.

import { listAlerts } from "./api.js";
import {
  ALERT_FEED_LIMIT, ALERT_HISTORY_MS, ALERT_POLL_HIDDEN_MS, ALERT_POLL_MAX_MS, ALERT_POLL_MS, OPERAND,
} from "./config.js";
import { describeValueKey, isConstantKey } from "./condition.js";
import { clear, h } from "./dom.js";
import { formatAgo, formatDateTime, formatNumber, formatTime } from "./format.js";

const FRESH_CLASS = "fresh";
const SKELETON_ROWS = 2;
const STAMP_TEXT = "Fired";

export class AlertFeed {
  constructor(root, { onAlerts }) {
    this.list = root.querySelector("#alerts-list");
    this.status = root.querySelector("#alerts-status");
    this.notifyButton = root.querySelector("#alerts-notify");
    this.onAlerts = onAlerts;
    this.timer = null;
    this.generation = 0; // bumps on user switch so stale responses are dropped
    this.notifyButton.addEventListener("click", () => this.enableNotifications());
    this.notifyButton.hidden = !("Notification" in window) || Notification.permission === "granted";
    document.addEventListener("visibilitychange", () => this.user && this.schedule(this.interval()));
  }

  start(user) {
    this.user = user;
    this.generation += 1;
    this.seen = new Set();
    this.prices = new Map(); // symbol -> price at its latest alert
    this.alerts = [];
    this.since = new Date(Date.now() - ALERT_HISTORY_MS).toISOString();
    this.errors = 0;
    this.loading = true;
    this.render();
    this.poll(true);
  }

  interval() {
    if (this.errors) return Math.min(ALERT_POLL_MS * 2 ** this.errors, ALERT_POLL_MAX_MS);
    return document.hidden ? ALERT_POLL_HIDDEN_MS : ALERT_POLL_MS;
  }

  schedule(ms) {
    clearTimeout(this.timer);
    this.timer = setTimeout(() => this.poll(false), ms);
  }

  async poll(initial) {
    const generation = this.generation;
    try {
      const fresh = (await listAlerts(this.user, this.since)).filter((a) => !this.seen.has(a.alert_id));
      if (generation !== this.generation) return;
      this.errors = 0;
      if (this.loading) {
        this.loading = false;
        this.render();
      }
      this.add(fresh, !initial);
      this.status.textContent = `Updated ${new Date().toLocaleTimeString()}`;
      this.status.classList.remove("error");
    } catch (err) {
      if (generation !== this.generation) return;
      this.errors += 1;
      this.status.textContent = `Can't reach the engine (${err.message}), retrying`;
      this.status.classList.add("error");
    }
    this.schedule(this.interval());
  }

  add(alerts, announce) {
    if (!alerts.length) return;
    for (const a of alerts) {
      this.seen.add(a.alert_id);
      if (a.detected_at > this.since) this.since = a.detected_at;
      if (OPERAND.price in (a.values ?? {})) this.prices.set(a.symbol, a.values[OPERAND.price]);
    }
    this.alerts = [...[...alerts].reverse(), ...this.alerts].slice(0, ALERT_FEED_LIMIT);
    this.render(announce ? alerts.length : 0);
    this.onAlerts(alerts);
    if (announce) this.notify(alerts);
  }

  latestPrice(symbol) {
    return this.prices.get(symbol);
  }

  render(freshCount = 0) {
    clear(this.list);
    this.list.toggleAttribute("aria-busy", this.loading);
    if (this.loading) {
      this.list.append(...Array.from({ length: SKELETON_ROWS }, () => h("li", { class: "skeleton" })));
      return;
    }
    if (!this.alerts.length) {
      this.list.append(h("li", { class: "empty" }, "Nothing has fired yet. New alerts appear here within seconds."));
      return;
    }
    this.list.append(...this.alerts.map((a, i) => alertItem(a, i < freshCount, i === 0)));
  }

  async enableNotifications() {
    const permission = await Notification.requestPermission();
    this.notifyButton.hidden = permission === "granted";
  }

  notify(alerts) {
    if (!("Notification" in window) || Notification.permission !== "granted" || !document.hidden) return;
    for (const a of alerts) new Notification(`${a.symbol}: ${a.rule_name || "alert"}`, { body: valuesText(a.values), tag: a.alert_id });
  }
}

function alertItem(alert, fresh, latest) {
  return h("li", { class: `entry alert ${fresh ? FRESH_CLASS : ""}` },
    h("div", { class: "entry-head" },
      h("span", { class: "symbol" }, alert.symbol),
      h("strong", {}, alert.rule_name || alert.rule_id),
      h("time", { datetime: alert.triggered_at, title: formatDateTime(alert.triggered_at) }, formatAgo(alert.triggered_at))),
    h("p", { class: "alert-values" }, valueParts(alert.values).map(([label, value], i) =>
      [i > 0 && ", ", `${label} `, h("span", { class: "fig" }, value)])),
    h("p", { class: "quiet" }, `Tick ${formatTime(alert.triggered_at)}, detected ${formatTime(alert.detected_at)}`),
    latest && h("span", { class: "stamp", "aria-hidden": "true" }, STAMP_TEXT));
}

function valueParts(values = {}) {
  return Object.entries(values)
    .filter(([key]) => !isConstantKey(key))
    .map(([key, value]) => [describeValueKey(key), formatNumber(value)]);
}

function valuesText(values) {
  return valueParts(values).map(([label, value]) => `${label} ${value}`).join(", ");
}
