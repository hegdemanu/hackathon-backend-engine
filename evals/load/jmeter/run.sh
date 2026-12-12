#!/usr/bin/env bash
# Runs the JMeter plan headless (-n) and writes evals/load/results/jmeter.jtl
# plus an HTML dashboard in evals/load/results/jmeter-report/.
#
#   evals/load/jmeter/run.sh                      # 20 threads, 60 req/s cap
#   JMETER_THREADS=40 JMETER_RATE_PER_MIN=6000 evals/load/jmeter/run.sh
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/../config.env"

: "${JMETER_THREADS:=20}"
: "${JMETER_RAMP_SECONDS:=60}"
: "${JMETER_DURATION_SECONDS:=150}"
: "${JMETER_RATE_PER_MIN:=3600}"
readonly results="$here/../results"
mkdir -p "$results"
rm -rf "$results/jmeter.jtl" "$results/jmeter-report"

# BASE_URL is split into the plan's protocol/host/port properties.
proto="${BASE_URL%%://*}"
hostport="${BASE_URL#*://}"
host="${hostport%%:*}"
default_port=$([ "$proto" = https ] && echo 443 || echo 80)
port=$([ "$hostport" = "$host" ] && echo "$default_port" || echo "${hostport#*:}")

jmeter -n -t "$here/alertengine.jmx" -j "$results/jmeter.log" -l "$results/jmeter.jtl" -e -o "$results/jmeter-report" \
  -Jprotocol="$proto" -Jhost="$host" -Jport="$port" \
  -JuserPrefix="$LOAD_USER_PREFIX" -JsymbolPrefix="$LOAD_SYMBOL_PREFIX" \
  -JruleThreshold="$RULE_THRESHOLD" -JpriceBelow="$PRICE_BELOW" -JpriceAbove="$PRICE_ABOVE" \
  -Jthreads="$JMETER_THREADS" -JrampSeconds="$JMETER_RAMP_SECONDS" \
  -JdurationSeconds="$JMETER_DURATION_SECONDS" -JsamplesPerMinute="$JMETER_RATE_PER_MIN"

python3 "$here/../summarize.py" jmeter "$results/jmeter.jtl"
"$here/../cleanup.sh" jmeter
