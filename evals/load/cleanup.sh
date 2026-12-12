#!/usr/bin/env bash
# Deletes every rule owned by the load users of one tool, e.g.
#   evals/load/cleanup.sh k6 vegeta jmeter
# Load users are named ${LOAD_USER_PREFIX}-<tool>-<n>; alerts cannot be
# deleted through the API and stay with those users.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/config.env"

readonly MAX_USERS_PER_TOOL=64

for tool in "$@"; do
  for n in $(seq 0 $((MAX_USERS_PER_TOOL - 1))); do
    user="${LOAD_USER_PREFIX}-${tool}-${n}"
    ids=$(curl -fsS "$BASE_URL/users/$user/rules" | jq -r '.rules[].rule_id')
    for id in $ids; do
      curl -fsS -o /dev/null -X DELETE "$BASE_URL/users/$user/rules/$id"
    done
    [ -n "$ids" ] && echo "deleted $(wc -w <<<"$ids") rules of $user"
  done
done
