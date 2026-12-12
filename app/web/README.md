# Trader UI

A single page served by the engine at `/`, with no build step: plain HTML, CSS
and ES modules embedded into the binary with `go:embed`. It calls only the
public API on the same origin, so it needs no CORS and works on the one Fly URL.

- **Trader:** pick a user id at the top (also `/?user=<id>`, remembered between visits).
- **New alert:** start from a template or build nested "all of / any of" groups of
  comparisons on price, indicators, numbers and fundamentals. The form shows the
  rule as a sentence, whether it runs live or on daily candles, and the exact JSON
  it sends. Engine `400` reasons are shown as they are.
- **Active alerts:** each rule as a sentence with its symbols, when it last fired,
  delete (click twice), and "would have fired N times in the last 30 trading days"
  from the backtest endpoint, run automatically right after a daily rule is created.
- **Fired:** a feed that polls `/alerts?since=<latest detected_at>`, so each poll
  returns only new alerts. Background tabs poll less often, errors back off, and
  desktop notifications are opt-in.

| File | Role |
| --- | --- |
| `controller.go` | mounts `/` and `/ui/*` |
| `static/js/config.js` | every constant: API paths, timings, operators, operands, indicators |
| `static/js/condition.js` | pure helpers over the rule JSON: sentences, live or daily, defaults |
| `static/js/builder.js` | the nested condition builder, editing the rule JSON in place |
| `static/js/rule-form.js`, `rules-view.js`, `alerts-view.js` | the three panels |
| `static/js/api.js` | fetch wrapper that surfaces the engine's `{"error"}` |

Adding an operator, indicator or fundamental to the form is one entry in `config.js`.

```bash
node --test app/web/test/*.test.mjs   # sentence, mode and value-key tests
```
