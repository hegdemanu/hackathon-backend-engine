#!/usr/bin/env python3
"""Streams vegeta JSON targets for POST /eval/ticks, one per line, forever.

  tick_targets.py BASE_URL SYMBOL_PREFIX SYMBOL_COUNT LOW HIGH | vegeta attack -lazy -format=json ...

/eval/ticks answers 400 to a tick older than its symbol's last one, so a
static targets file cannot be replayed. Each target here is stamped when it
is written, and symbols are used round robin so that consecutive requests
for one symbol are SYMBOL_COUNT requests apart and arrive in order.
"""
import base64
import json
import sys
from datetime import datetime, timedelta, timezone

TICK_SPACING = timedelta(milliseconds=1)  # second tick of a request is later


def iso(t):
    return t.isoformat(timespec="milliseconds").replace("+00:00", "Z")


def main():
    base_url, prefix, count, low, high = sys.argv[1:]
    url = f"{base_url}/eval/ticks"
    header = {"Content-Type": ["application/json"]}
    last = datetime.now(timezone.utc)
    n = 0
    while True:
        # Strictly increasing across all targets, so per symbol too.
        last = max(datetime.now(timezone.utc), last + 2 * TICK_SPACING)
        symbol = f"{prefix}{n % int(count)}"
        body = {"ticks": [
            {"symbol": symbol, "price": float(low), "timestamp": iso(last)},
            {"symbol": symbol, "price": float(high), "timestamp": iso(last + TICK_SPACING)},
        ]}
        target = {"method": "POST", "url": url, "header": header,
                  "body": base64.b64encode(json.dumps(body).encode()).decode()}
        sys.stdout.write(json.dumps(target) + "\n")
        n += 1


if __name__ == "__main__":
    try:
        main()
    except BrokenPipeError:
        pass  # vegeta finished and closed the pipe
