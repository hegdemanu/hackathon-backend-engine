# Architecture

How a tick becomes exactly one alert, and how a daily rule becomes a backtest. The diagrams are
Mermaid, which GitHub renders inline; the main one is also in [`architecture.mmd`](architecture.mmd).

> Source of truth for names and numbers is the engine's own README and code. Numbers here (shard
> count, credit budget, warm-up length) are copied from the engine README. Items marked
> *(assumed)* were not in that README and should be checked against the code.

## Components and data flow

```mermaid
flowchart LR
    %% ---------- outside ----------
    subgraph EXT["Outside the engine"]
        TRADER["Traders, agents, UI"]
        EVAL["Eval harness<br/>run_evals.py · alert-evals (Rust)"]
        TDWS["Twelve Data<br/>WebSocket prices"]
        TDREST["Twelve Data REST<br/>/time_series · indicators · fundamentals"]
    end

    %% ---------- API ----------
    subgraph API["HTTP API · gin.New() + explicit middleware · log/slog"]
        RULEAPI["app/rule controller<br/>POST/GET/DELETE /users/{id}/rules"]
        ALERTAPI["app/alert controller<br/>GET /users/{id}/alerts?since="]
        BTAPI["app/backtest controller<br/>GET .../backtest?days=N"]
        TICKAPI["app/stream controller<br/>POST /eval/ticks (public)"]
        DOCS["app/docs<br/>OpenAPI spec (path assumed)"]
    end

    %% ---------- rule domain ----------
    subgraph RULE["app/rule"]
        PARSE["schema + validation<br/>400 with a reason"]
        OPS["operators registry<br/>(condition.go)"]
        OPERANDS["operand parsers<br/>value · price · indicator · field<br/>(operand.go)"]
        EVALUATOR["evaluator<br/>all / any / left op right, any depth"]
    end

    %% ---------- stream domain ----------
    subgraph STREAM["app/stream"]
        FEED["WebSocket feed<br/>reconnect ≤ 5 s"]
        ROUTER["router<br/>hash(symbol) mod TICK_SHARDS"]
        SHARDS["TICK_SHARDS = 64 workers<br/>bounded queues, one symbol → one worker"]
        SYMSTATE["per-symbol state (own lock)<br/>last price · candles per interval"]
        INDEX["threshold index<br/>rules sorted by constant,<br/>binary search over [prev, price]"]
        GENERIC["other rules for the symbol<br/>(indicators, nested logic)"]
    end

    subgraph IND["app/indicator"]
        INC["incremental sma · ema · rsi<br/>macd · bbands · roc"]
        WARM["warm-up: 500 candles<br/>from /time_series"]
    end

    subgraph BT["app/backtest"]
        REPLAY["daily replay over N trading days<br/>same evaluator as the stream"]
    end

    subgraph TD["internal/twelvedata"]
        LIMIT["credit limiter<br/>CREDITS_PER_MINUTE = 610<br/>429 → wait for next minute"]
        CACHE["10-min response cache<br/>+ singleflight"]
    end

    subgraph STORE["bbolt (DB_PATH, persistent volume)"]
        RULES[("rules")]
        ACTIVE[("per (rule, symbol)<br/>active flag")]
        ALERTS[("alerts")]
        CANDLES[("EVAL: candles + state")]
    end

    %% ---------- flows ----------
    TRADER --> RULEAPI & ALERTAPI & BTAPI & DOCS
    EVAL --> RULEAPI & ALERTAPI & BTAPI & TICKAPI

    RULEAPI --> PARSE --> OPS & OPERANDS
    PARSE -->|"201 rule_id"| RULES
    PARSE -->|"register"| INDEX & GENERIC

    TDWS --> FEED --> ROUTER
    TICKAPI -->|"same path as WebSocket"| ROUTER
    ROUTER --> SHARDS --> SYMSTATE
    SYMSTATE --> INC
    SYMSTATE --> INDEX & GENERIC
    INDEX & GENERIC --> EVALUATOR
    EVALUATOR -->|"false → true edge only"| ACTIVE
    EVALUATOR -->|"one tx: alert + active flag"| ALERTS

    WARM --> INC
    BTAPI --> REPLAY --> EVALUATOR
    REPLAY --> CACHE
    WARM --> CACHE
    OPERANDS -.->|"field: fundamentals"| CACHE
    CACHE --> LIMIT --> TDREST

    ALERTAPI --> ALERTS
    TICKAPI -.->|"200 only after commit"| CANDLES
```

## One tick, step by step

```mermaid
sequenceDiagram
    autonumber
    participant Src as WebSocket or POST /eval/ticks
    participant R as Router (hash of symbol)
    participant W as Shard worker
    participant S as Symbol state
    participant I as Threshold index + other rules
    participant E as Evaluator
    participant DB as bbolt

    Src->>R: tick {symbol, price, timestamp}
    R->>W: enqueue on worker hash(symbol) mod 64
    W->>S: update last price, roll candles (a candle closes on the first tick of the next interval)
    S->>S: closed candle → update indicators incrementally
    W->>I: rules whose constant lies between previous and current price, plus this symbol's other rules
    I->>E: evaluate each candidate condition
    E->>E: was (rule, symbol) already active? (in memory or bbolt: assumed)
    alt became true (false → true)
        E->>DB: one transaction: insert alert (triggered_at = tick time) + set active
    else became false
        E->>DB: clear active (re-arms the rule)
    else unchanged
        E-->>W: nothing to write
    end
    Note over Src,DB: /eval/ticks validates the whole batch first (order, symbols),<br/>then commits alerts, state and candles in one transaction and only then answers 200.
```

## Why each piece is there

| Concern | Mechanism | Level it serves |
| --- | --- | --- |
| A tick only checks its own symbol's rules | router by symbol hash → shard worker → per-symbol rule set; price-vs-constant rules found by binary search in a sorted threshold index | 5 |
| Exactly one alert per firing, also after `kill -9` | the alert and the per-(rule, symbol) active flag are written in the same bbolt transaction; a rule fires only on a false → true edge | 2, 3 |
| Alert writes stay flat as users and symbols grow | alerts append to one log bucket keyed by a global sequence (bbolt appends cost about a tenth of random-key puts, and the cost does not grow with the tree; see `docs/QA_GATES.md`, boltbench). `GET /alerts?since=` reads an in-memory per-user index of (detected_at, seq), 16 bytes per alert, rebuilt from the log's record headers at startup; active flags are keyed by (symbol, rule) so one tick's flags share pages | 5 |
| `/eval/ticks` is not a separate code path | it enters the same router as WebSocket ticks; only the time source differs (tick timestamps instead of the wall clock) | 2, 4 |
| Stream recovers within 30 s | WebSocket reconnect within 5 s; rules and state are loaded from bbolt at start | 3 |
| Indicators match the API | candles built from ticks, indicators updated incrementally, warmed up from 500 `/time_series` candles | 4 |
| Daily rules and backtests agree with the stream | backtest replays daily candles through the same evaluator | 1, 6 |
| Stay within 610 credits per minute | one limiter for every REST call, per wall-clock minute; on `429` wait for the next minute; a 10-minute cache with singleflight collapses duplicate requests | 7 |
| Adding an operand or operator touches one place | operator registry (`condition.go`), operand parser registry (`operand.go`), indicator constructor registry | code quality |

## Deploy

```mermaid
flowchart LR
    GH["Repository"] -->|"fly deploy (assumed from fly.toml)"| IMG["Docker image<br/>(Go binary, cobra: serve)"]
    IMG --> VM["Fly.io machine<br/>public HTTPS"]
    VM --- VOL[("Fly volume<br/>bbolt DB_PATH")]
    VM <-->|"WebSocket + REST,<br/>API key from Fly secrets (assumed)"| TD["Twelve Data"]
    USERS["Traders · evals"] -->|"HTTPS"| VM
```

The Twelve Data key comes from Fly secrets or the environment and is never in the
repository.

## Rendering a static image

GitHub shows the Mermaid above as a diagram. For a PNG or SVG (slides, the README), run the Mermaid CLI:

```bash
npx -y @mermaid-js/mermaid-cli -i docs/architecture.mmd -o docs/architecture.svg -b white
```
