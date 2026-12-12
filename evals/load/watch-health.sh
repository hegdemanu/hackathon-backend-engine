#!/usr/bin/env bash
# Polls GET /healthz while a load test runs and logs its latency, so a slow
# or failing engine is visible next to the load numbers. Ctrl-C to stop.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/config.env"
readonly POLL_SECONDS=5
readonly TIMEOUT_SECONDS=5
while true; do
  printf '%s ' "$(date -u +%H:%M:%S)"
  curl -sS -m "$TIMEOUT_SECONDS" -o /dev/null -w '%{http_code} %{time_total}s\n' "$BASE_URL/healthz" || echo "unreachable"
  sleep "$POLL_SECONDS"
done
