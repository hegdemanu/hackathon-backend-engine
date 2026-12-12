"""Exactly once across kill -9 on a local engine: acknowledged alerts survive, none repeat.

  go build -o /tmp/alertengine . && python3 evals/qa/kill9.py /tmp/alertengine /tmp/k9/db

Starts `serve` on a fresh database, posts 200 crossing eval ticks, kills -9 right after the
200, restarts, and checks every acknowledged alert is there once, nothing repeats, re-arming
still works, and a second kill -9 changes nothing.
"""
import json, os, signal, subprocess, sys, time, urllib.request
from datetime import datetime, timedelta, timezone
BIN, DB, PORT = sys.argv[1], sys.argv[2], "18082"
U = f"http://127.0.0.1:{PORT}"
env = dict(os.environ, PORT=PORT, DB_PATH=DB, ADMIN_PORT="18092")
env.pop("TWELVEDATA_API_KEY", None)
def start():
    p = subprocess.Popen([BIN, "serve"], env=env, stdout=open(DB + ".log", "a"), stderr=subprocess.STDOUT)
    t0 = time.time()
    while time.time() - t0 < 30:
        try:
            urllib.request.urlopen(U + "/healthz", timeout=1); return p, time.time() - t0
        except Exception: time.sleep(0.05)
    raise SystemExit("engine did not start")
def call(m, path, body=None):
    req = urllib.request.Request(U + path, data=json.dumps(body).encode() if body is not None else None, method=m,
                                 headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=30) as r: return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e: return e.code, json.loads(e.read() or b"null")
def alerts():
    return call("GET", "/users/k9/alerts?since=2000-01-01T00:00:00Z")[1]["alerts"]
base = (datetime.now(timezone.utc) - timedelta(days=1)).replace(minute=0, second=0, microsecond=0)
ts = lambda s: (base + timedelta(seconds=s)).isoformat().replace("+00:00", "Z")
p, _ = start()
cond = lambda op: {"left": {"price": {}}, "op": op, "right": {"value": 100}}
r1 = call("POST", "/users/k9/rules", {"name": "x", "symbols": ["EVAL:K9"], "condition": cond("crosses_above")})[1]["rule_id"]
r2 = call("POST", "/users/k9/rules", {"name": "g", "symbols": ["EVAL:K9"], "condition": cond("gt")})[1]["rule_id"]
N = 100
st, _ = call("POST", "/eval/ticks", {"ticks": [{"symbol": "EVAL:K9", "price": 99 if i % 2 == 0 else 101, "timestamp": ts(i)} for i in range(2 * N)]})
os.kill(p.pid, signal.SIGKILL); p.wait()
results = []
def check(name, ok, detail): results.append(ok); print(("PASS " if ok else "FAIL ") + name + ": " + detail)
p, up = start()
a = alerts()
count = lambda rid: sum(1 for x in a if x["rule_id"] == rid)
ids = [x["alert_id"] for x in a]
check("K9-ACKED", st == 200 and count(r1) == N and count(r2) == N, f"after kill -9 right after a 200: crosses {count(r1)}, gt {count(r2)} (want {N} each); back up in {up:.2f} s")
check("K9-UNIQUE", len(set(ids)) == len(ids), f"{len(ids)} alerts, {len(set(ids))} unique ids")
call("POST", "/eval/ticks", {"ticks": [{"symbol": "EVAL:K9", "price": 101.5, "timestamp": ts(2 * N)}]})
a = alerts()
check("K9-NO-REPEAT", count(r1) == N and count(r2) == N, f"a tick still above after restart fires nothing: crosses {count(r1)}, gt {count(r2)}")
call("POST", "/eval/ticks", {"ticks": [{"symbol": "EVAL:K9", "price": pr, "timestamp": ts(2 * N + 1 + i)} for i, pr in enumerate((99, 101))]})
a = alerts()
check("K9-REARM", count(r1) == N + 1 and count(r2) == N + 1, f"down and up again fires once more: crosses {count(r1)}, gt {count(r2)}")
before = sorted(x["alert_id"] for x in a)
os.kill(p.pid, signal.SIGKILL); p.wait()
p, up = start()
a = alerts()
check("K9-STABLE", sorted(x["alert_id"] for x in a) == before, f"second kill -9: the same {len(before)} alerts, none lost or added; up in {up:.2f} s")
p.terminate(); p.wait()
sys.exit(0 if all(results) else 1)
