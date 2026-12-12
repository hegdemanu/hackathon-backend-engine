// The condition builder: nested "all of / any of" groups of comparisons that
// edit the rule JSON in place. Structural edits re-render; typing in a field
// only refreshes the preview so focus stays put.

import {
  DAILY_INTERVAL, FIELDS, GROUP, GROUP_LABELS, INDICATORS, INTERVALS, OPERAND,
  OPERAND_LABELS, OPERATORS, OUTPUT_LABELS,
} from "./config.js";
import {
  groupKind, indicatorSpec, newComparison, newGroup, newIndicator, newOperand,
  operandKind, paramLabel,
} from "./condition.js";
import { clear, h, select } from "./dom.js";

const FIELD_LIST_ID = "field-suggestions";

const GROUP_OPTIONS = Object.values(GROUP).map((g) => ({ value: g, label: GROUP_LABELS[g].option }));
const OPERATOR_OPTIONS = OPERATORS.map(({ op, label }) => ({ value: op, label }));
const OPERAND_OPTIONS = Object.entries(OPERAND_LABELS).map(([value, label]) => ({ value, label }));
const INDICATOR_OPTIONS = INDICATORS.map(({ name, label }) => ({ value: name, label }));

export class ConditionBuilder {
  // root is always a group so conditions can be added next to the first one.
  constructor(container, onChange) {
    this.container = container;
    this.onChange = onChange;
    this.root = newGroup();
  }

  reset(root = newGroup()) {
    this.root = groupKind(root) ? root : { [GROUP.all]: [root] };
    this.render();
  }

  // condition returns what the API receives: a lone comparison is unwrapped.
  condition() {
    const children = this.root[groupKind(this.root)];
    return children.length === 1 && !groupKind(children[0]) ? children[0] : this.root;
  }

  render() {
    clear(this.container);
    this.container.append(this.group(this.root, null), fieldSuggestions());
    this.onChange();
  }

  edited = () => this.onChange();
  restructured = () => this.render();

  group(node, removeSelf) {
    const kind = groupKind(node);
    const children = node[kind];
    const switchKind = (next) => {
      node[next] = children;
      delete node[kind];
      this.restructured();
    };
    return h("div", { class: `group group-${kind}` },
      h("div", { class: "group-head" },
        h("span", {}, "Match"),
        select(GROUP_OPTIONS, kind, switchKind, { "aria-label": "Match all or any" }),
        h("span", {}, "of these"),
        removeSelf && removeButton(removeSelf, "Remove group")),
      h("ul", { class: "group-items" }, children.map((child, i) => {
        const remove = children.length > 1 ? () => { children.splice(i, 1); this.restructured(); } : null;
        return h("li", {}, groupKind(child) ? this.group(child, remove) : this.comparison(child, remove));
      })),
      h("div", { class: "group-actions" },
        h("button", { type: "button", class: "link", onclick: () => { children.push(newComparison()); this.restructured(); } }, "+ condition"),
        h("button", { type: "button", class: "link", onclick: () => { children.push(newGroup(GROUP.any)); this.restructured(); } }, "+ group")));
  }

  comparison(node, remove) {
    return h("div", { class: "comparison" },
      this.operand(node, "left"),
      select(OPERATOR_OPTIONS, node.op, (op) => { node.op = op; this.edited(); }, { "aria-label": "Operator" }),
      this.operand(node, "right"),
      remove && removeButton(remove, "Remove condition"));
  }

  operand(parent, side) {
    const operand = parent[side];
    const kind = operandKind(operand);
    const changeKind = (next) => { parent[side] = newOperand(next); this.restructured(); };
    return h("span", { class: "operand" },
      select(OPERAND_OPTIONS, kind, changeKind, { "aria-label": `${side} operand` }),
      this.operandInputs(operand, kind));
  }

  operandInputs(operand, kind) {
    switch (kind) {
      case OPERAND.value:
        return numberInput(operand.value, (v) => { operand.value = v; this.edited(); }, "Value");
      case OPERAND.field:
        return h("input", {
          class: "field-path", value: operand.field, list: FIELD_LIST_ID, "aria-label": "Fundamental path",
          oninput: (e) => { operand.field = e.target.value.trim(); this.edited(); },
        });
      case OPERAND.indicator:
        return this.indicatorInputs(operand);
      default:
        return null;
    }
  }

  indicatorInputs(operand) {
    const ind = operand.indicator;
    const spec = indicatorSpec(ind.name);
    const names = spec ? INDICATOR_OPTIONS : [...INDICATOR_OPTIONS, { value: ind.name, label: ind.name }];
    const intervals = spec && !spec.stream ? [DAILY_INTERVAL] : INTERVALS;
    const params = Object.keys(ind).filter((k) => !["name", "interval", "output"].includes(k));
    return [
      select(names, ind.name, (name) => { operand.indicator = newIndicator(name, ind.interval); this.restructured(); }, { "aria-label": "Indicator" }),
      spec?.outputs && select(
        spec.outputs.map((o) => ({ value: o, label: OUTPUT_LABELS[o] ?? o })),
        ind.output ?? spec.outputs[0],
        (o) => { ind.output = o; this.edited(); },
        { "aria-label": "Series" }),
      params.map((p) => h("label", { class: "param" }, paramLabel(p),
        numberInput(ind[p], (v) => { ind[p] = v; this.edited(); }, paramLabel(p), "1"))),
      h("label", { class: "param" }, "on",
        select(intervals.map((i) => ({ value: i, label: i })), ind.interval, (i) => { ind.interval = i; this.edited(); }, { "aria-label": "Interval" })),
    ];
  }
}

function numberInput(value, onValue, label, step = "any") {
  return h("input", {
    type: "number", step, value, required: true, "aria-label": label,
    oninput: (e) => { if (e.target.value !== "") onValue(Number(e.target.value)); },
  });
}

function removeButton(onclick, label) {
  return h("button", { type: "button", class: "icon", title: label, "aria-label": label, onclick }, "×");
}

function fieldSuggestions() {
  return h("datalist", { id: FIELD_LIST_ID }, FIELDS.map((f) => h("option", { value: f.path }, f.label)));
}
