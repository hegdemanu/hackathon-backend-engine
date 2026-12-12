// The alerts feed: polls GET /alerts?since= with the latest detected_at it has
// seen, so each poll returns only new alerts. `since` is inclusive, so alerts
// are de-duplicated by id. Polling slows down in background tabs and backs off
// after errors.

import { listAlerts } from "./api.js";
import {
  ALERT_FEED_LIMIT, ALERT_HISTORY_MS, ALERT_POLL_HIDDEN_MS, ALERT_POLL_MAX_MS, ALERT_POLL_MS,
} from "./config.js";
import { describeValueKey, isConstantKey } from "./condition.js";
import { clear, h } from "./dom.js";
import { formatAgo, formatDateTime, formatLatency, formatNumber } from "./format.js";

const FRESH_CLASS = "fresh";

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
    this.alerts = [];
    this.since = new Date(Date.now() - ALERT_HISTORY_MS).toISOString();
    this.errors = 0;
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
    }
    this.alerts = [...[...alerts].reverse(), ...this.alerts].slice(0, ALERT_FEED_LIMIT);
    this.render(announce ? alerts.length : 0);
    this.onAlerts(alerts);
    if (announce) this.notify(alerts);
  }

  render(freshCount = 0) {
    clear(this.list);
    if (!this.alerts.length) {
      this.list.append(h("li", { class: "empty" }, "Nothing has fired yet. New alerts appear here within seconds."));
      return;
    }
    this.list.append(...this.alerts.map((a, i) => alertItem(a, i < freshCount)));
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

function alertItem(alert, fresh) {
  return h("li", { class: `alert ${fresh ? FRESH_CLASS : ""}` },
    h("div", { class: "alert-head" },
      h("span", { class: "symbol" }, alert.symbol),
      h("strong", {}, alert.rule_name || alert.rule_id),
      h("time", { datetime: alert.triggered_at, title: formatDateTime(alert.triggered_at) }, formatAgo(alert.triggered_at))),
    h("div", { class: "alert-values" }, valuesText(alert.values)),
    h("div", { class: "muted small" }, `Triggered ${formatDateTime(alert.triggered_at)}, detected after ${formatLatency(alert.triggered_at, alert.detected_at)}`));
}

function valuesText(values = {}) {
  return Object.entries(values)
    .filter(([key]) => !isConstantKey(key))
    .map(([key, value]) => `${describeValueKey(key)} ${formatNumber(value)}`)
    .join(" · ");
}
