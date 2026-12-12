# Load test results, 2026-12-12 (14:00-14:14 UTC)

**Target:** https://buoyant-pebble-180.fly.dev, one Fly `shared-cpu-1x`
machine with 256 MB, region fra, build v20. **Client:** a cloud container
going through an HTTPS proxy, about 120 ms round trip, so a p50 of ~120 ms
is almost all network. These are a small shared box's numbers measured over
the internet. They are not the engine's ceiling and are not extrapolated;
`go run . loadtest` measures the in-process tick path.

Rates were kept low on purpose: the app serves the demo, other threads
were running evals, and every run stops at 5% errors or a 2 s p99.

## vegeta: stepped constant rate, 30 s per step

| group | rate | requests | p50 ms | p95 ms | p99 ms | errors |
|---|---:|---:|---:|---:|---:|---:|
| reads (healthz, rules, alerts) | 25/s | 750 | 119 | 125 | 168 | 0% |
| reads | 50/s | 1500 | 122 | 136 | 152 | 0% |
| reads | 100/s | 3000 | 123 | 130 | 168 | 0% |
| reads | 200/s | 6000 | 121 | 131 | 158 | 0% |
| POST /eval/ticks (2 ticks, fires 1 alert) | 25/s | 750 | 122 | 129 | 147 | 0% |
| POST /eval/ticks | 50/s | 1500 | 120 | 132 | 174 | 0% |
| POST /eval/ticks | 100/s | 3000 | 125 | 2631 | 3807 | 6.8% (400) |
| POST /users/{id}/rules | 10/s | 300 | 124 | 129 | 136 | 0% |

The 100/s tick step overlapped a machine stop requested from outside the
test at 14:06:30 (Fly event log: `requested_stop=true`, `oom_killed=false`,
exit 0, back at 14:06:32). Requests queued during the stop make the tail
latency, and ticks that arrived out of order afterwards got 400. That step
does not show a load limit, and it was not re-run so the box stayed quiet.

## k6: three scenarios together, 30 s ramp steps x3 then 60 s hold (2.5 min)

Peak arrival rates: ticks 25/s, reads 6/s (3 requests each), CRUD 2/s
(3 requests each), about 49 req/s at peak. Average over the whole run, ramp
included: 35.9 req/s, 5771 requests.

| endpoint | requests | p50 ms | p95 ms | p99 ms | errors |
|---|---:|---:|---:|---:|---:|
| POST /eval/ticks | 2669 | 121 | 131 | 152 | 0.04% (1) |
| GET /healthz | 645 | 120 | 129 | 139 | 0% |
| GET /users/{id}/rules | 645 | 120 | 128 | 143 | 0% |
| GET /users/{id}/alerts | 645 | 138 | 152 | 190 | 0% |
| POST /users/{id}/rules | 255 | 121 | 136 | 152 | 0% |
| GET /users/{id}/rules/{rule_id} | 255 | 119 | 138 | 151 | 0% |
| DELETE /users/{id}/rules/{rule_id} | 255 | 120 | 131 | 141 | 0% |

The one failure was the client-side proxy resetting the connection after
the engine had already applied the ticks (see the alert count below).

## JMeter: 20 threads, 60 s ramp, 150 s, capped at 50 req/s

6909 samples at 46 req/s on average, 0 errors.

| endpoint | requests | p50 ms | p95 ms | p99 ms | errors |
|---|---:|---:|---:|---:|---:|
| POST /eval/ticks | 992 | 122 | 128 | 158 | 0% |
| GET /healthz | 993 | 121 | 128 | 154 | 0% |
| GET /users/{id}/rules | 986 | 121 | 127 | 146 | 0% |
| GET /users/{id}/alerts | 982 | 124 | 155 | 178 | 0% |
| POST /users/{id}/rules | 981 | 121 | 128 | 151 | 0% |
| GET /users/{id}/rules/{rule_id} | 978 | 121 | 126 | 152 | 0% |
| DELETE /users/{id}/rules/{rule_id} | 977 | 121 | 127 | 154 | 0% |

A second outside stop and restart happened at about 14:11:35, during this
run. JMeter saw no errors, only one 4.9 s request while the engine came back.

## Exactly once under load and across restarts

Every tick request sends a price below and then above the rule's threshold,
so each request that is applied must produce exactly one alert.

| run | tick requests the engine applied | alerts stored | duplicates |
|---|---:|---:|---:|
| vegeta ticks (spans the 14:06:30 restart) | 5045 (HTTP 200) | 5045 | 0 |
| k6 | 2669 (2668 got 200, 1 response lost in the client proxy) | 2669 | 0 |
| JMeter (spans the 14:11:35 restart) | 992 | 992 | 0 |

Duplicates were checked as unique (rule_id, triggered_at) pairs. All load
rules were deleted afterwards. /healthz returned 200 in about 0.2 s.
