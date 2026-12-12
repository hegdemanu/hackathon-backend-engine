// The list of a trader's active rules, each with its sentence, where it runs,
// when it last fired, a 30-day backtest preview and delete.

import { backtest, deleteRule } from "./api.js";
import { BACKTEST_DAYS, BACKTEST_SEEDED_NOTE, BACKTEST_UNAVAILABLE, TICKS_UNAVAILABLE } from "./config.js";
import { canBacktest, describeCondition, ruleMode } from "./condition.js";
import { crossLevel, usesEvalSymbols } from "./demo.js";
import { clear, h } from "./dom.js";
import { formatAgo, formatDate, formatDateTime } from "./format.js";

const DELETE_CONFIRM_MS = 3000;
const SKELETON_ROWS = 3;

export class RulesView {
  constructor(root, { getUser }) {
    this.list = root.querySelector("#rules-list");
    this.count = root.querySelector("#rules-count");
    this.getUser = getUser;
    this.rules = [];
    this.lastFired = new Map(); // rule_id -> triggered_at of its latest alert
    this.previews = new Map(); // rule_id -> element showing its backtest
  }

  setLoading() {
    clear(this.list);
    this.list.setAttribute("aria-busy", "true");
    this.list.append(...Array.from({ length: SKELETON_ROWS }, () => h("li", { class: "skeleton" })));
  }

  setRules(rules) {
    this.rules = [...rules].sort((a, b) => b.created_at.localeCompare(a.created_at));
    this.previews.clear();
    this.render();
  }

  // add shows a new rule. A rule on EVAL: symbols gets its test ticks right
  // away; otherwise, unless it is a live demo, its backtest runs when daily
  // candles can replay it, so the trader sees how often it would fire.
  add(rule, { demo = false } = {}) {
    this.rules.unshift(rule);
    this.render();
    const panel = this.previews.get(rule.rule_id);
    if (usesEvalSymbols(rule)) this.sendTicks(rule, panel);
    else if (!demo && canBacktest(rule.condition)) this.preview(rule, panel);
  }

  // deleteWhere deletes every rule that matches, on the engine and here.
  async deleteWhere(matches) {
    const doomed = this.rules.filter(matches);
    await Promise.all(doomed.map((r) => deleteRule(this.getUser(), r.rule_id)));
    const ids = new Set(doomed.map((r) => r.rule_id));
    this.rules = this.rules.filter((r) => !ids.has(r.rule_id));
    this.render();
    return doomed.length;
  }

  noteAlerts(alerts) {
    for (const a of alerts) {
      const prev = this.lastFired.get(a.rule_id);
      if (!prev || a.triggered_at > prev) this.lastFired.set(a.rule_id, a.triggered_at);
    }
    this.render();
  }

  render() {
    this.count.textContent = String(this.rules.length);
    this.list.removeAttribute("aria-busy");
    clear(this.list);
    if (!this.rules.length) {
      this.list.append(h("li", { class: "empty" }, "No alerts yet. Pick a starting point under New alert, adjust it, and create it."));
      return;
    }
    this.list.append(...this.rules.map((rule) => this.card(rule)));
  }

  card(rule) {
    const mode = ruleMode(rule.condition);
    const fired = this.lastFired.get(rule.rule_id);
    const preview = this.previews.get(rule.rule_id) ?? h("div", { class: "backtest" });
    this.previews.set(rule.rule_id, preview);
    return h("li", { class: "entry" },
      h("div", { class: "entry-head" },
        h("strong", {}, rule.name || rule.symbols.join(", ")),
        h("span", { class: "tag", "data-mode": mode.badge.toLowerCase(), title: mode.hint }, mode.badge)),
      h("p", { class: "entry-sentence" }, describeCondition(rule.condition)),
      h("div", { class: "entry-meta" },
        h("span", { class: "symbols" }, rule.symbols.map((s) => h("span", { class: "symbol" }, s))),
        h("span", { title: fired ? formatDateTime(fired) : "" }, fired ? `Last fired ${formatAgo(fired)}` : "Not fired yet")),
      h("div", { class: "entry-actions" },
        backtestAction(rule, () => this.preview(rule, preview)),
        usesEvalSymbols(rule) && h("button", { type: "button", class: "link", onclick: () => this.sendTicks(rule, preview) }, "Send test ticks"),
        this.deleteButton(rule)),
      preview);
  }

  async preview(rule, el) {
    el.replaceChildren(h("span", { class: "quiet" }, "Replaying daily candles…"));
    try {
      const alerts = await backtest(this.getUser(), rule.rule_id);
      el.replaceChildren(backtestSummary(alerts));
    } catch (err) {
      el.replaceChildren(h("span", { class: "error", title: err.message }, err.upstream ? BACKTEST_UNAVAILABLE : err.message));
    }
  }

  // sendTicks pushes the rule's EVAL: symbols across the demo level.
  async sendTicks(rule, el) {
    try {
      const { accepted } = await crossLevel(rule);
      el.replaceChildren(h("span", { class: "quiet" }, `Sent ${accepted} ticks. The alert appears under Fired within seconds.`));
    } catch (err) {
      el.replaceChildren(h("span", { class: "error", title: err.message }, err.upstream ? TICKS_UNAVAILABLE : err.message));
    }
  }

  deleteButton(rule) {
    let armed = null;
    const button = h("button", { type: "button", class: "link danger-text" }, "Delete");
    button.addEventListener("click", async () => {
      if (!armed) {
        button.textContent = "Click again to delete";
        armed = setTimeout(() => { armed = null; button.textContent = "Delete"; }, DELETE_CONFIRM_MS);
        return;
      }
      clearTimeout(armed);
      button.disabled = true;
      try {
        await deleteRule(this.getUser(), rule.rule_id);
        this.rules = this.rules.filter((r) => r.rule_id !== rule.rule_id);
        this.render();
      } catch (err) {
        button.disabled = false;
        button.textContent = err.message;
      }
    });
    return button;
  }
}

// backtestAction offers the 30-day preview, or says why a rule has none: test
// symbols have no history and intraday indicators can't be replayed on daily candles.
function backtestAction(rule, onclick) {
  if (usesEvalSymbols(rule)) return h("span", { class: "quiet" }, "Test symbols have no history to replay");
  if (!canBacktest(rule.condition)) return h("span", { class: "quiet" }, "Intraday indicators have no daily backtest");
  return h("button", { type: "button", class: "link", onclick }, `Preview last ${BACKTEST_DAYS} days`);
}

// backtestSummary counts the days the condition turned true, which is what
// fires an alert; a condition true all along never turns true in the window.
function backtestSummary(alerts) {
  const times = alerts.length === 1 ? "once" : `${alerts.length} times`;
  const headline = alerts.length
    ? `Turned true ${times} in the last ${BACKTEST_DAYS} trading days, so it would have fired ${times}.`
    : `Didn't turn true in the last ${BACKTEST_DAYS} trading days, so it wouldn't have fired.`;
  return h("div", {},
    h("p", { class: "backtest-headline" }, headline),
    alerts.length === 0 && h("p", { class: "quiet" }, BACKTEST_SEEDED_NOTE),
    alerts.length > 0 && h("ul", { class: "hits" }, alerts.map((a) =>
      h("li", {}, `${a.symbol} ${formatDate(a.triggered_at)}`))));
}
