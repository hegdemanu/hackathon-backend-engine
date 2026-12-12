# Trader UI

A single page served by the engine at `/`, with no build step: plain HTML, CSS
and ES modules embedded into the binary with `go:embed`. It calls only the
public API on the same origin, so it needs no CORS and works on the one Fly URL.

- **Trader:** pick a user id at the top (also `/?user=<id>`, remembered between visits).
- **Symbols:** a search-as-you-type picker over `GET /symbols` (ticker or company,
  stocks, forex and crypto). Rows show ticker, name, exchange, type and an asset
  badge; before typing it lists your recent symbols, then popular ones. It is an
  ARIA combobox: arrows move, Enter picks, Escape closes, Backspace removes the last
  chip, a comma or Enter adds exactly what you typed (for `EVAL:` symbols or
  instruments the catalog lacks), and a pasted list becomes chips.
- **New alert:** start from a template or build nested "all of / any of" groups of
  comparisons on price, indicators, numbers and fundamentals. The form shows the
  rule as a sentence, whether it runs live or on daily candles, and the exact JSON
  it sends. Engine `400` reasons are shown as they are.
- **Demo, fires in seconds:** one click creates and fires a rule, even when stock
  markets are closed. "Next BTC tick" fires on the next live tick; "BTC moves 0.01%"
  brackets the last BTC price seen in the feed; "Test ticks" creates a rule on
  `EVAL:DEMO` and pushes it across 100 through `POST /eval/ticks`, the same path as
  the WebSocket. "Send test ticks" on that rule fires it again, once per crossing.
- **Active alerts:** each rule as a sentence with its symbols, when it last fired,
  delete (click twice), and "would have fired N times in the last 30 trading days"
  from the backtest endpoint, run automatically right after a daily rule is created.
- **Fired:** a feed that polls `/alerts?since=<latest detected_at>`, so each poll
  returns only new alerts. Background tabs poll less often, errors back off, and
  desktop notifications are opt-in.

**Design.** Calm on purpose: one warm paper, ink type, coral only for focus and the
"Fired" stamp, no red and green boxes and no ticking colour (after Zerodha Kite's
"calm trading" and Robinhood's "simple, clean, clear"). The rule being built is
written out on an index card as you go, so the sentence is the thing you check
before saving. Styles follow the Hallmark design skill (Coral theme, app-screen
scope): every colour and font is a token in `static/css/tokens.css`, and
`app.css` opens with its stamp. Fonts load from Fontshare (General Sans) and
Google Fonts (Geist Mono), falling back to system faces.

| File | Role |
| --- | --- |
| `controller.go` | mounts `/` and `/ui/*` |
| `static/js/config.js` | every constant: API paths, timings, operators, operands, indicators |
| `static/js/condition.js` | pure helpers over the rule JSON: sentences, live or daily, defaults |
| `static/js/builder.js` | the nested condition builder, editing the rule JSON in place |
| `static/js/rule-form.js`, `rules-view.js`, `alerts-view.js` | the three panels |
| `static/js/demo.js` | the one-click demo rules and the eval-tick crossing |
| `static/js/api.js` | fetch wrapper that surfaces the engine's `{"error"}` |
| `static/css/tokens.css`, `base.css`, `app.css` | design tokens, base rules, the screen |

Adding an operator, indicator or fundamental to the form is one entry in `config.js`.

```bash
node --test app/web/test/*.test.mjs   # sentences, rule mode, value keys, demo rules
```
