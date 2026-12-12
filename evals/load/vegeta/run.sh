#!/usr/bin/env bash
# vegeta load test: stepped constant-rate attacks per endpoint group.
#
#   evals/load/vegeta/run.sh            # all groups
#   evals/load/vegeta/run.sh ticks      # one group: reads | ticks | create
#
# Each group climbs through VEGETA_RATES (requests per second), STEP_DURATION
# per step, and stops early once a step crosses MAX_ERROR_RATE or MAX_P99_MS.
# Reports land in evals/load/results/vegeta-<group>-<rate>.json.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/../config.env"

readonly TOOL=vegeta
readonly USER_COUNT=8           # users that own the standing rules
readonly SYMBOL_COUNT=64        # one standing rule per symbol, ticked round robin
readonly CREATE_USER_INDEX=$USER_COUNT # rules made by the create group go here
: "${VEGETA_RATES:=25 50 100 200}"
: "${VEGETA_CREATE_RATE:=10}"   # stays well under the 1000 rules/user limit
: "${STEP_DURATION:=30s}"
readonly results="$here/../results"
readonly work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$results"

user() { echo "${LOAD_USER_PREFIX}-${TOOL}-$1"; }
symbol() { echo "${LOAD_SYMBOL_PREFIX}VEG$1"; }

rule_body() {
  jq -nc --arg s "$1" --argjson v "$RULE_THRESHOLD" \
    '{name: "vegeta load rule", symbols: [$s], condition: {left: {price: {}}, op: "gt", right: {value: $v}}}'
}

create_standing_rules() {
  for n in $(seq 0 $((SYMBOL_COUNT - 1))); do
    curl -fsS -o /dev/null -X POST "$BASE_URL/users/$(user $((n % USER_COUNT)))/rules" \
      -H 'Content-Type: application/json' -d "$(rule_body "$(symbol "$n")")"
  done
}

write_read_targets() {
  sed -e '/^#/d' -e "s|{{BASE_URL}}|$BASE_URL|g" -e "s|{{USER}}|$(user 0)|g" \
    "$here/targets-reads.http" >"$work/reads.http"
}

write_create_targets() {
  rule_body "$(symbol 0)" >"$work/rule.json"
  printf 'POST %s/users/%s/rules\nContent-Type: application/json\n@%s\n' \
    "$BASE_URL" "$(user "$CREATE_USER_INDEX")" "$work/rule.json" >"$work/create.http"
}

# targets prints the request stream of one group.
targets() {
  case $1 in
    ticks) python3 "$here/tick_targets.py" "$BASE_URL" "${LOAD_SYMBOL_PREFIX}VEG" "$SYMBOL_COUNT" "$PRICE_BELOW" "$PRICE_ABOVE" ;;
    *) cat "$work/$1.http" ;;
  esac
}

# attack runs one step and prints whether it stayed inside the safety limits.
attack() {
  local group=$1 rate=$2 report="$results/$TOOL-$1-$2.json"
  # Ticks are an endless stream read as needed; files are cycled.
  local stream=(-format=http)
  [ "$group" = ticks ] && stream=(-format=json -lazy)
  targets "$group" | vegeta attack "${stream[@]}" -rate="$rate" -duration="$STEP_DURATION" -timeout=10s \
    | vegeta report -type=json >"$report"
  jq -r --arg g "$group" --argjson r "$rate" \
    '"\($g) @\($r)/s: \(.throughput|floor) ok/s, p50 \(.latencies["50th"]/1e6|floor) ms, p95 \(.latencies["95th"]/1e6|floor) ms, p99 \(.latencies["99th"]/1e6|floor) ms, success \(.success*100|floor)%, codes \(.status_codes)"' \
    "$report"
  jq -e --argjson e "$MAX_ERROR_RATE" --argjson p "$MAX_P99_MS" \
    '(1 - .success) <= $e and .latencies["99th"] / 1e6 <= $p' "$report" >/dev/null
}

run_group() {
  local group=$1
  for rate in $VEGETA_RATES; do
    attack "$group" "$rate" || { echo "$group: stopped at $rate/s, safety limit crossed"; return 0; }
  done
}

main() {
  local groups=("${@:-reads ticks create}")
  read -r -a groups <<<"${groups[*]}"
  create_standing_rules
  write_read_targets
  write_create_targets
  for group in "${groups[@]}"; do
    case $group in
      create) attack create "$VEGETA_CREATE_RATE" || true ;;
      *) run_group "$group" ;;
    esac
  done
  "$here/../cleanup.sh" "$TOOL"
}

main "$@"
