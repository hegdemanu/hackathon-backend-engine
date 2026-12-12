// A tiny element builder so views read as markup, without a framework.

// h creates an element: h("button", { class: "x", onclick: fn }, "text", child).
export function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === undefined || value === null || value === false) continue;
    if (key.startsWith("on")) el.addEventListener(key.slice(2), value);
    else if (key in el && key !== "list") el[key] = value;
    else el.setAttribute(key, value === true ? "" : value);
  }
  el.append(...children.flat(Infinity).filter((c) => c !== null && c !== undefined && c !== false));
  return el;
}

// select builds a <select> from [{value, label}] and reports changes.
export function select(options, selected, onchange, props = {}) {
  return h("select", { ...props, onchange: (e) => onchange(e.target.value) },
    options.map(({ value, label }) => h("option", { value, selected: value === selected }, label)));
}

export const clear = (el) => el.replaceChildren();
