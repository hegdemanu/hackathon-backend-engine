// The "new alert" form: name, symbols, the condition builder, a plain-language
// preview and the exact JSON that will be sent.

import { createRule } from "./api.js";
import { FIRING_POLICY, MIXED_RULE_WARNING, RULE_MODE } from "./config.js";
import { canBacktest, describeCondition, ruleMode } from "./condition.js";
import { ConditionBuilder } from "./builder.js";
import { h } from "./dom.js";
import { DEMOS } from "./demo.js";
import { TEMPLATES } from "./templates.js";

const SYMBOL_SEPARATOR = /[\s,]+/;

export class RuleForm {
  constructor(root, { getUser, getLatestPrice, onCreated, replaceDemo, clearDemos }) {
    this.getUser = getUser;
    this.getLatestPrice = getLatestPrice;
    this.replaceDemo = replaceDemo;
    this.onCreated = onCreated;
    this.form = root.querySelector("form");
    this.name = root.querySelector("#rule-name");
    this.symbols = root.querySelector("#rule-symbols");
    this.sentence = root.querySelector("#rule-sentence");
    this.mode = root.querySelector("#rule-mode");
    this.json = root.querySelector("#rule-json");
    this.error = root.querySelector("#rule-error");
    this.submit = root.querySelector("#rule-submit");
    this.saved = root.querySelector("#rule-saved");
    root.querySelector("#rule-policy").textContent = FIRING_POLICY;

    this.builder = new ConditionBuilder(root.querySelector("#rule-builder"), () => this.preview());
    root.querySelector("#templates").append(...TEMPLATES.map((t) =>
      h("button", { type: "button", class: "btn btn--card btn--small", onclick: () => this.load(t.build()) }, t.label)));
    root.querySelector("#demos").append(...DEMOS.map((d) =>
      h("button", { type: "button", class: "btn btn--card btn--small", title: d.hint, onclick: () => this.runDemo(d) }, d.label)));
    root.querySelector("#demos-clear").addEventListener("click", () => this.guard(clearDemos));
    this.name.addEventListener("input", () => this.preview());
    this.symbols.addEventListener("input", () => this.preview());
    this.form.addEventListener("submit", (e) => { e.preventDefault(); this.save(); });
    this.builder.render();
  }

  load({ name, symbols, condition }) {
    this.name.value = name;
    this.symbols.value = symbols.join(", ");
    this.builder.reset(condition);
  }

  // runDemo fills the form with a demo rule and creates it in one click,
  // replacing the earlier rule of the same demo so repeats don't pile up.
  async runDemo(demo) {
    let rule;
    try {
      rule = demo.build({ latestPrice: this.getLatestPrice });
    } catch (err) {
      this.showError(err.message);
      return;
    }
    this.load(rule);
    await this.guard(() => this.replaceDemo(rule.name));
    await this.save({ demo: true });
  }

  // guard runs an action and shows its failure in the form.
  async guard(action) {
    try {
      await action();
    } catch (err) {
      this.showError(err.message);
    }
  }

  rule() {
    const symbols = this.symbols.value.split(SYMBOL_SEPARATOR).map((s) => s.trim().toUpperCase()).filter(Boolean);
    return { name: this.name.value.trim(), symbols: [...new Set(symbols)], condition: this.builder.condition() };
  }

  preview() {
    const rule = this.rule();
    const mode = ruleMode(rule.condition);
    const who = rule.symbols.length ? rule.symbols.join(", ") : "your symbols";
    this.sentence.textContent = `${who}: ${describeCondition(rule.condition)}`;
    this.mode.textContent = mode.badge;
    this.mode.title = mode.hint;
    this.mode.dataset.mode = mode.badge.toLowerCase();
    this.json.textContent = JSON.stringify(rule, null, 2);
    const mixed = mode === RULE_MODE.daily && !canBacktest(rule.condition);
    this.showError(mixed ? MIXED_RULE_WARNING : "");
    this.saved.hidden = true;
  }

  flashSaved(rule) {
    this.flash(`Saved “${rule.name || rule.symbols.join(", ")}”. It is active now.`);
  }

  flash(message) {
    this.saved.textContent = message;
    this.saved.hidden = false;
  }

  showError(message) {
    this.error.textContent = message;
    this.error.hidden = !message;
  }

  async save({ demo = false } = {}) {
    this.submit.disabled = true;
    try {
      const { rule } = await createRule(this.getUser(), this.rule());
      this.onCreated(rule, { demo });
    } catch (err) {
      this.showError(err.message);
    } finally {
      this.submit.disabled = false;
    }
  }
}
