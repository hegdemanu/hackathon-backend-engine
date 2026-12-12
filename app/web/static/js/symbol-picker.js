// The symbol picker: chosen symbols as removable chips, and an input that
// searches the engine's symbol catalog as you type. It follows the WAI-ARIA
// combobox pattern: the input owns a listbox, arrows move the highlight,
// Enter picks, Escape closes, Backspace on an empty input removes the last chip.

import { searchSymbols } from "./api.js";
import { STORAGE_KEYS, SYMBOL_PICKER } from "./config.js";
import { clear, h } from "./dom.js";
import { addRecent, defaultSuggestions, describeRow, LIST_SEPARATOR, normalizeTyped, splitTyped, withTypedOption } from "./symbols.js";

const NO_ACTIVE = -1;
const OPTION_ID_PREFIX = "symbol-option-";
// COMMIT_KEY finishes a typed symbol, like Enter. Space doesn't: company
// names have spaces.
const COMMIT_KEY = ",";

export class SymbolPicker {
  // root holds the chips, the input and the listbox; onChange runs after
  // every change to the chosen symbols.
  constructor(root, onChange) {
    this.onChange = onChange;
    this.chips = root.querySelector("[data-picker-chips]");
    this.input = root.querySelector("[role=combobox]");
    this.list = root.querySelector("[role=listbox]");
    this.status = root.querySelector("[data-picker-status]");
    this.chosen = [];
    this.options = [];
    this.active = NO_ACTIVE;
    this.popular = [];
    this.recent = readRecent();
    this.timer = null;
    this.inflight = null;

    this.input.addEventListener("input", () => this.typed());
    this.input.addEventListener("keydown", (e) => this.key(e));
    this.input.addEventListener("focus", () => this.search());
    this.input.addEventListener("blur", () => this.close());
    // Keep focus in the input while a row is clicked, so blur doesn't close
    // the list before the click lands.
    this.list.addEventListener("mousedown", (e) => e.preventDefault());
    root.addEventListener("click", (e) => { if (e.target === root) this.input.focus(); });
  }

  get values() {
    return [...this.chosen];
  }

  // set replaces the chosen symbols, as when a template loads.
  set(symbols) {
    this.chosen = [...new Set(symbols)];
    this.input.value = "";
    this.renderChips();
  }

  add(symbols) {
    const fresh = symbols.filter((s) => s && !this.chosen.includes(s));
    if (!fresh.length) return;
    this.chosen.push(...fresh);
    for (const s of fresh) this.recent = addRecent(this.recent, s);
    writeRecent(this.recent);
    this.renderChips();
    this.onChange();
  }

  remove(symbol) {
    this.chosen = this.chosen.filter((s) => s !== symbol);
    this.renderChips();
    this.onChange();
  }

  // typed handles input: pasted lists become chips at once, anything else is
  // searched after a short pause.
  typed() {
    const text = this.input.value;
    if (LIST_SEPARATOR.test(text)) {
      this.input.value = "";
      this.add(splitTyped(text));
    }
    clearTimeout(this.timer);
    this.timer = setTimeout(() => this.search(), SYMBOL_PICKER.searchDelayMs);
  }

  key(e) {
    const open = !this.list.hidden && this.options.length > 0;
    const text = this.input.value.trim();
    switch (true) {
      case e.key === "ArrowDown" || e.key === "ArrowUp":
        e.preventDefault();
        if (!open) return this.search();
        return this.highlight(this.step(e.key === "ArrowDown" ? 1 : -1));
      case e.key === "Enter" && open && this.active !== NO_ACTIVE:
        e.preventDefault();
        return this.pick(this.options[this.active]);
      case (e.key === "Enter" || e.key === COMMIT_KEY) && text !== "":
        e.preventDefault();
        return this.commitTyped();
      case e.key === "Tab" && text !== "":
        return this.commitTyped(); // focus moves on, with the symbol kept
      case e.key === "Escape" && open:
        e.preventDefault();
        return this.close();
      case e.key === "Backspace" && text === "" && this.chosen.length > 0:
        return this.remove(this.chosen.at(-1));
      default:
        return undefined;
    }
  }

  step(delta) {
    const n = this.options.length;
    return this.active === NO_ACTIVE ? (delta > 0 ? 0 : n - 1) : (this.active + delta + n) % n;
  }

  commitTyped() {
    const sym = normalizeTyped(this.input.value);
    this.input.value = "";
    this.add([sym]);
    this.search();
  }

  pick(row) {
    this.input.value = "";
    this.add([row.symbol]);
    this.search();
  }

  // search shows the defaults for an empty input and catalog results
  // otherwise. A newer search cancels an older one still in flight.
  async search() {
    clearTimeout(this.timer);
    this.inflight?.abort();
    const query = this.input.value.trim();
    const controller = new AbortController();
    this.inflight = controller;
    let rows;
    try {
      const { symbols } = await searchSymbols(query, SYMBOL_PICKER.resultLimit, controller.signal);
      if (query === "") this.popular = symbols;
      rows = query === "" ? defaultSuggestions(this.recent, symbols) : symbols;
    } catch (err) {
      if (err.name === "AbortError") return;
      rows = query === "" ? defaultSuggestions(this.recent, this.popular) : []; // search down: typing still works
    }
    if (controller !== this.inflight || document.activeElement !== this.input) return;
    this.open(withTypedOption(query, rows.filter((r) => !this.chosen.includes(r.symbol))));
  }

  open(rows) {
    this.options = rows;
    this.active = rows.length ? 0 : NO_ACTIVE;
    clear(this.list);
    let group;
    rows.forEach((row, i) => {
      if (row.group && row.group !== group) {
        group = row.group;
        this.list.append(h("li", { role: "presentation", class: "picker-group" }, group));
      }
      this.list.append(this.renderRow(row, i));
    });
    this.list.hidden = rows.length === 0;
    this.input.setAttribute("aria-expanded", String(!this.list.hidden));
    this.status.textContent = rows.length ? `${rows.length} ${rows.length === 1 ? "suggestion" : "suggestions"}` : "";
    this.highlight(this.active);
  }

  close() {
    this.inflight?.abort();
    this.list.hidden = true;
    this.active = NO_ACTIVE;
    this.input.setAttribute("aria-expanded", "false");
    this.input.removeAttribute("aria-activedescendant");
  }

  highlight(i) {
    this.active = i;
    for (const el of this.list.querySelectorAll("[role=option]")) {
      el.setAttribute("aria-selected", String(el.id === OPTION_ID_PREFIX + i));
    }
    if (i === NO_ACTIVE) {
      this.input.removeAttribute("aria-activedescendant");
      return;
    }
    this.input.setAttribute("aria-activedescendant", OPTION_ID_PREFIX + i);
    this.list.querySelector(`#${OPTION_ID_PREFIX}${i}`)?.scrollIntoView({ block: "nearest" });
  }

  renderRow(row, i) {
    const badge = row.typed ? SYMBOL_PICKER.typedLabel : SYMBOL_PICKER.kindLabels[row.kind];
    return h("li", {
      id: OPTION_ID_PREFIX + i, role: "option", class: "picker-option", "aria-selected": "false",
      onclick: () => this.pick(row),
      onmousemove: () => { if (this.active !== i) this.highlight(i); },
    },
    h("span", { class: "picker-symbol fig" }, row.symbol),
    h("span", { class: "picker-name" }, row.name ?? ""),
    h("span", { class: "picker-detail" }, describeRow(row)),
    badge ? h("span", { class: "tag picker-kind", "data-kind": row.kind ?? "typed" }, badge) : null);
  }

  renderChips() {
    clear(this.chips);
    this.chips.append(...this.chosen.map((sym) => h("li", { class: "chip" },
      h("span", { class: "fig" }, sym),
      h("button", { type: "button", class: "chip-remove", "aria-label": `Remove ${sym}`, onclick: () => { this.remove(sym); this.input.focus(); } }, "×"))));
    this.input.required = this.chosen.length === 0;
  }
}

function readRecent() {
  try {
    const stored = JSON.parse(localStorage.getItem(STORAGE_KEYS.recentSymbols) ?? "[]");
    return Array.isArray(stored) ? stored.filter((s) => typeof s === "string").slice(0, SYMBOL_PICKER.recentMax) : [];
  } catch {
    return []; // a corrupt entry only costs the recent list
  }
}

function writeRecent(recent) {
  localStorage.setItem(STORAGE_KEYS.recentSymbols, JSON.stringify(recent));
}
