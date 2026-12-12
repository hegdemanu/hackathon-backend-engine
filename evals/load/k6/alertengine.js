// k6 load test for the alert engine's public HTTP API.
//
//   . evals/load/config.env && k6 run evals/load/k6/alertengine.js
//
// Three scenarios run side by side, each at its own arrival rate:
//   ticks - POST /eval/ticks, the same path as the WebSocket stream
//   reads - GET /healthz, a user's rules and a user's alerts
//   crud  - create, read and delete one rule
// Only EVAL:LOAD* symbols are used, so no Twelve Data credits are spent.
// Every rule this script creates is deleted again (crud per iteration,
// setup rules in teardown).

import http from 'k6/http';
import { check } from 'k6';
import { Counter, Rate, Trend } from 'k6/metrics';

const BASE_URL = __ENV.BASE_URL || 'https://buoyant-pebble-180.fly.dev';
const USER_PREFIX = `${__ENV.LOAD_USER_PREFIX || 'loadtest'}-k6`;
const SYMBOL_PREFIX = `${__ENV.LOAD_SYMBOL_PREFIX || 'EVAL:LOAD'}K6`;
const RULE_THRESHOLD = Number(__ENV.RULE_THRESHOLD || 100);
const PRICE_BELOW = Number(__ENV.PRICE_BELOW || 99);
const PRICE_ABOVE = Number(__ENV.PRICE_ABOVE || 101);
const MAX_ERROR_RATE = Number(__ENV.MAX_ERROR_RATE || 0.05);
const MAX_P99_MS = Number(__ENV.MAX_P99_MS || 2000);

// Peak arrival rates (iterations per second) reached after the ramp.
const PEAK_TICK_RATE = Number(__ENV.K6_PEAK_TICK_RATE || 60);
const PEAK_READ_RATE = Number(__ENV.K6_PEAK_READ_RATE || 30);
const PEAK_CRUD_RATE = Number(__ENV.K6_PEAK_CRUD_RATE || 5);

const SETUP_USERS = 16; // users that own the standing rules
const MAX_VUS = 200;
// One standing rule per possible VU: each tick VU feeds only its own symbol,
// so its ticks reach the engine in order (/eval/ticks answers 400 otherwise).
const SETUP_SYMBOLS = MAX_VUS + 1;
const SETUP_BATCH = 20; // parallel requests while creating and deleting them
const TICKS_PER_REQUEST = 2; // one below, one above the threshold
const RAMP_STEP = __ENV.K6_RAMP_STEP || '30s';
const HOLD = __ENV.K6_HOLD || '60s';
const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' } };

const ENDPOINTS = ['healthz', 'rules_list', 'alerts_list', 'ticks', 'rule_create', 'rule_get', 'rule_delete'];
const latency = {};
const errors = {};
const requests = {};
for (const name of ENDPOINTS) {
  latency[name] = new Trend(`lat_${name}`, true);
  errors[name] = new Rate(`err_${name}`);
  requests[name] = new Counter(`req_${name}`);
}

// rampTo climbs to a peak rate in three equal steps, then holds it.
function rampTo(peak, exec) {
  return {
    executor: 'ramping-arrival-rate',
    exec,
    startRate: 1,
    timeUnit: '1s',
    preAllocatedVUs: Math.ceil(peak / 2) + 1,
    maxVUs: MAX_VUS,
    stages: [
      { target: Math.ceil(peak / 3), duration: RAMP_STEP },
      { target: Math.ceil((2 * peak) / 3), duration: RAMP_STEP },
      { target: peak, duration: RAMP_STEP },
      { target: peak, duration: HOLD },
    ],
  };
}

export const options = {
  scenarios: {
    ticks: rampTo(PEAK_TICK_RATE, 'ticks'),
    reads: rampTo(PEAK_READ_RATE, 'reads'),
    crud: rampTo(PEAK_CRUD_RATE, 'crud'),
  },
  thresholds: {
    http_req_failed: [{ threshold: `rate<${MAX_ERROR_RATE}`, abortOnFail: true, delayAbortEval: '10s' }],
    http_req_duration: [{ threshold: `p(99)<${MAX_P99_MS}`, abortOnFail: true, delayAbortEval: '20s' }],
  },
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max'],
};

function record(name, res, expectedStatus) {
  const ok = check(res, { [`${name} ${expectedStatus}`]: (r) => r.status === expectedStatus });
  latency[name].add(res.timings.duration);
  errors[name].add(!ok);
  requests[name].add(1);
  return ok;
}

function userName(n) {
  return `${USER_PREFIX}-${n}`;
}

function symbolName(n) {
  return `${SYMBOL_PREFIX}${n}`;
}

function ruleBody(symbol) {
  return JSON.stringify({
    name: 'k6 load rule',
    symbols: [symbol],
    condition: { left: { price: {} }, op: 'gt', right: { value: RULE_THRESHOLD } },
  });
}

// inBatches sends requests SETUP_BATCH at a time and returns the responses.
function inBatches(requests) {
  const responses = [];
  for (let i = 0; i < requests.length; i += SETUP_BATCH) {
    responses.push(...http.batch(requests.slice(i, i + SETUP_BATCH)));
  }
  return responses;
}

export function setup() {
  const owners = [];
  const creates = [];
  for (let n = 0; n < SETUP_SYMBOLS; n++) {
    owners.push(userName(n % SETUP_USERS));
    creates.push(['POST', `${BASE_URL}/users/${owners[n]}/rules`, ruleBody(symbolName(n)), JSON_HEADERS]);
  }
  const rules = inBatches(creates).map((res, n) => {
    if (res.status !== 201) throw new Error(`setup: create rule returned ${res.status}: ${res.body}`);
    return { user: owners[n], id: res.json('rule_id') };
  });
  return { rules };
}

// lastTickMs keeps each VU's tick times strictly increasing: the engine drops
// a tick older than the symbol's last one.
let lastTickMs = 0;

function nextTickTime() {
  lastTickMs = Math.max(Date.now(), lastTickMs + 1);
  return new Date(lastTickMs).toISOString();
}

export function ticks() {
  const symbol = symbolName(__VU % SETUP_SYMBOLS);
  const body = JSON.stringify({
    ticks: [
      { symbol, price: PRICE_BELOW, timestamp: nextTickTime() },
      { symbol, price: PRICE_ABOVE, timestamp: nextTickTime() },
    ],
  });
  const res = http.post(`${BASE_URL}/eval/ticks`, body, { ...JSON_HEADERS, tags: { endpoint: 'ticks' } });
  record('ticks', res, 200);
  check(res, { 'ticks accepted': (r) => r.status === 200 && r.json('accepted') === TICKS_PER_REQUEST });
}

export function reads() {
  const user = userName(__ITER % SETUP_USERS);
  record('healthz', http.get(`${BASE_URL}/healthz`, { tags: { endpoint: 'healthz' } }), 200);
  record('rules_list', http.get(`${BASE_URL}/users/${user}/rules`, { tags: { endpoint: 'rules_list' } }), 200);
  record('alerts_list', http.get(`${BASE_URL}/users/${user}/alerts`, { tags: { endpoint: 'alerts_list' } }), 200);
}

export function crud() {
  const user = userName(SETUP_USERS + (__VU % SETUP_USERS));
  const created = http.post(`${BASE_URL}/users/${user}/rules`, ruleBody(symbolName(__VU % SETUP_USERS)), {
    ...JSON_HEADERS,
    tags: { endpoint: 'rule_create' },
  });
  if (!record('rule_create', created, 201)) return;
  const url = `${BASE_URL}/users/${user}/rules/${created.json('rule_id')}`;
  record('rule_get', http.get(url, { tags: { endpoint: 'rule_get' } }), 200);
  record('rule_delete', http.del(url, null, { tags: { endpoint: 'rule_delete' } }), 200);
}

export function teardown(data) {
  inBatches(data.rules.map(({ user, id }) => ['DELETE', `${BASE_URL}/users/${user}/rules/${id}`]));
}
