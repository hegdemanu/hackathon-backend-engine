#!/usr/bin/env python3
"""Profile gate: where does the engine saturate? Standard library plus the Go toolchain.

  python3 profile_gate.py --engine-dir ../..          # the repo root with go.mod
  python3 profile_gate.py --engine-dir ../.. --cores 1,2,4,8 --users 50000

Runs the engine's own `loadtest` mode (in-process engine, same Submit path as the
WebSocket feed, real bbolt writes) several times and checks that the bottleneck is
the Go runtime, the OS or the hardware, never the design:

  G-CORES        throughput grows near-linearly with cores (no global lock)
  G-SYMBOLS      4x users on 4x symbols (same rules per symbol) keeps per-tick cost flat:
                 a tick only touches its own symbol's rules
  G-SYMBOLS-EVAL the same with flat prices (nothing fires): the tick path alone, without alert writes
  G-MEMORY       bytes per rule stay constant as rules grow 4x (memory is linear, bounded)
  G-TARGET       the brief's scale target: millions of users on thousands of symbols, ticks at
                 a whole-market rate, p99 tick-to-alert-saved under 1 s, bounded memory per rule
  G-HOT          10% of all rules on one hot symbol: p99 still under 1 s, other symbols unharmed
  G-STORM        100k users crossing one threshold on one tick: every alert saved exactly once,
                 that tick's p99 under 1 s
  G-RESTART      a database with a million rules: serve is up with every rule loaded within 30 s
  G-PROFILE      in the CPU profile no single engine function dominates, and lock
                 waiting stays small; time goes to runtime, syscalls and storage

Exit code 1 if any gate fails. The Rust suite has no mirror of this: it drives Go tooling.
"""
import argparse
import json
import os
import socket
import time
import urllib.request
import re
import subprocess
import sys
import tempfile
from pathlib import Path

DEFAULT_CORES = "1,2,4"
DEFAULT_USERS = 20_000
DEFAULT_RULES_PER_USER = 5
DEFAULT_SYMBOLS = 2_000
DEFAULT_TICKS = 200_000
SCALE_FACTOR = 4
MIN_CORE_EFFICIENCY = 0.60          # speedup / cores at the largest core count
MIN_SYMBOL_SCALE_RATIO = 0.75       # ticks/s at 4x users and 4x symbols vs 1x
MAX_BYTES_PER_RULE_GROWTH = 1.50
MAX_SINGLE_APP_FUNCTION_PCT = 25.0
MAX_LOCK_WAIT_PCT = 15.0
# Target scenario: millions of users, per-symbol lookup, bounded memory, < 1 s.
TARGET_USERS = 1_000_000
TARGET_RULES_PER_USER = 1
TARGET_SYMBOLS = 5_000
TARGET_RATE = 5_000            # ticks/s offered: every symbol ticking once a second
TARGET_TICKS = 100_000         # 20 s at the target rate
TARGET_P99_S = 1.0
MAX_BYTES_PER_RULE = 2_048
DURATION_UNITS = {"ns": 1e-9, "µs": 1e-6, "us": 1e-6, "ms": 1e-3, "s": 1.0, "m": 60.0, "h": 3600.0}
DURATION_PART_RE = re.compile(r"([\d.]+)(ns|µs|us|ms|s|m|h)")
HOT_SHARE = 0.10
STORM_USERS = 100_000
STORM_P99_S = 1.0
RESTART_RULES = 1_000_000
RESTART_DEADLINE_S = 30.0
RESTART_POLL_S = 0.25
HEALTH_TIMEOUT_S = 2
PPROF_NODES = 60
LOADTEST_TIMEOUT_S = 900

TPS_RE = re.compile(r"ticks: \d+ in \S+ = ([\d.]+) ticks/s")
BPR_RE = re.compile(r"([\d.]+) bytes per rule")
LAT_RE = re.compile(r"p50 (\S+), p99 (\S+), max (\S+)")
TOP_RE = re.compile(r"^\s*([\d.]+)(\w+)\s+([\d.]+)%\s+[\d.]+%\s+([\d.]+)\w+\s+([\d.]+)%\s+(.+)$")
LOCK_FUNCS = ("sync.(*Mutex).lockSlow", "sync.(*RWMutex).RLock", "sync.(*RWMutex).Lock", "runtime.lock2",
              "runtime.semacquire1", "sync.runtime_SemacquireMutex", "runtime.futex", "runtime.pthread_cond_wait")


def category(fn, app_module):
    if fn.startswith(app_module):
        return "engine code"
    if fn.startswith("go.etcd.io/bbolt"):
        return "storage (bbolt)"
    if fn.startswith(("syscall.", "internal/poll", "os.", "runtime.syscall", "runtime.pthread", "runtime.kevent",
                      "runtime.usleep", "runtime.madvise", "runtime.write", "runtime.read")):
        return "OS / syscalls"
    if fn.startswith(("runtime.", "sync.", "internal/")):
        return "Go runtime (GC, scheduler, alloc, locks)"
    return "libraries / std"


def go_duration(text):
    """Parses Go's Duration.String(), e.g. 1m2.5s, 350ms, 12.3µs, into seconds."""
    return sum(float(n) * DURATION_UNITS[u] for n, u in DURATION_PART_RE.findall(text))


def run_loadtest(binary, cores, users, symbols, ticks, rules_per_user, profile, rate=0, extra=()):
    env = dict(os.environ, GOMAXPROCS=str(cores))
    cmd = [binary, "loadtest", "--users", str(users), "--symbols", str(symbols), "--ticks", str(ticks),
           "--rules-per-user", str(rules_per_user), "--producers", str(cores), "--cpuprofile", profile,
           "--rate", str(rate), *extra]
    out = subprocess.run(cmd, env=env, capture_output=True, text=True, timeout=LOADTEST_TIMEOUT_S)
    if out.returncode != 0:
        raise RuntimeError(f"loadtest failed ({out.returncode}): {out.stderr[-500:]}")
    text = out.stdout
    tps, bpr, lat = TPS_RE.search(text), BPR_RE.search(text), LAT_RE.search(text)
    if not (tps and bpr):
        raise RuntimeError(f"could not parse loadtest output:\n{text}")
    return {"tps": float(tps.group(1)), "bytes_per_rule": float(bpr.group(1)),
            "latency": lat.groups() if lat else ("?", "?", "?"), "raw": text}


def has_flag(binary, command, flag):
    out = subprocess.run([binary, command, "--help"], capture_output=True, text=True)
    return out.returncode == 0 and flag in out.stdout


def unsupported(results, gid, what):
    gate(results, gid, False, f"engine does not support {what} yet; add it so this gate can run")


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def restart_gate(binary, work, results):
    """Seeds a database with RESTART_RULES rules, starts serve, times until /healthz shows them all."""
    if not has_flag(binary, "seed", "--rules"):
        unsupported(results, "G-RESTART", "`seed --db PATH --rules N` (write N stream rules into a fresh database)")
        return
    db = work / "restart.db"
    subprocess.run([binary, "seed", "--db", str(db), "--rules", str(RESTART_RULES)], check=True, capture_output=True)
    port = free_port()
    env = dict(os.environ, PORT=str(port), DB_PATH=str(db))
    started = time.perf_counter()
    proc = subprocess.Popen([binary, "serve"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    loaded, elapsed = 0, None
    try:
        while time.perf_counter() - started < RESTART_DEADLINE_S:
            try:
                with urllib.request.urlopen(f"http://127.0.0.1:{port}/healthz", timeout=HEALTH_TIMEOUT_S) as r:
                    loaded = json.loads(r.read()).get("stream_rules", 0)
                if loaded >= RESTART_RULES:
                    elapsed = time.perf_counter() - started
                    break
            except OSError:
                pass
            time.sleep(RESTART_POLL_S)
    finally:
        proc.kill()
        proc.wait()
    gate(results, "G-RESTART", elapsed is not None,
         f"{RESTART_RULES:,} rules: serving with all loaded after "
         f"{f'{elapsed:.1f} s' if elapsed else f'more than {RESTART_DEADLINE_S:.0f} s ({loaded:,} loaded)'} "
         f"<= {RESTART_DEADLINE_S:.0f} s")


def profile_top(binary, profile):
    out = subprocess.run(["go", "tool", "pprof", "-top", f"-nodecount={PPROF_NODES}", binary, profile],
                         capture_output=True, text=True, check=True)
    rows = []
    for line in out.stdout.splitlines():
        m = TOP_RE.match(line)
        if m:
            rows.append((float(m.group(3)), float(m.group(5)), m.group(6).strip()))  # flat%, cum%, function
    return rows


def gate(results, gid, ok, detail):
    results.append(ok)
    print(f"  [{'PASS' if ok else 'FAIL'}] {gid:<11} {detail}")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--engine-dir", required=True, help="directory with the engine's go.mod")
    ap.add_argument("--cores", default=DEFAULT_CORES, help="GOMAXPROCS values to sweep")
    ap.add_argument("--users", type=int, default=DEFAULT_USERS)
    ap.add_argument("--rules-per-user", type=int, default=DEFAULT_RULES_PER_USER)
    ap.add_argument("--symbols", type=int, default=DEFAULT_SYMBOLS)
    ap.add_argument("--ticks", type=int, default=DEFAULT_TICKS)
    args = ap.parse_args()
    engine = Path(args.engine_dir).resolve()
    module = (engine / "go.mod").read_text().split()[1]
    cores = [int(c) for c in args.cores.split(",")]
    work = Path(tempfile.mkdtemp(prefix="profile-gate-"))
    binary = str(work / "alertengine")
    print(f"building {module} from {engine}")
    subprocess.run(["go", "build", "-o", binary, "."], cwd=engine, check=True)
    results = []

    print(f"\nCore sweep ({args.users} users x {args.rules_per_user} rules on {args.symbols} symbols, {args.ticks} ticks)")
    sweep = {}
    for n in cores:
        sweep[n] = run_loadtest(binary, n, args.users, args.symbols, args.ticks, args.rules_per_user, str(work / f"cpu-{n}.pprof"))
        p50, p99, mx = sweep[n]["latency"]
        print(f"  GOMAXPROCS={n:<3} {sweep[n]['tps']:>12,.0f} ticks/s   latency p50 {p50} p99 {p99} max {mx}")
    top = max(cores)
    speedup = sweep[top]["tps"] / sweep[min(cores)]["tps"]
    efficiency = speedup / (top / min(cores))
    gate(results, "G-CORES", efficiency >= MIN_CORE_EFFICIENCY,
         f"{min(cores)} -> {top} cores: x{speedup:.2f} speedup, efficiency {efficiency:.0%} >= {MIN_CORE_EFFICIENCY:.0%}")

    # The same ticks per symbol in both runs, so per-symbol warm-up weighs the same.
    big = run_loadtest(binary, top, args.users * SCALE_FACTOR, args.symbols * SCALE_FACTOR, args.ticks * SCALE_FACTOR,
                       args.rules_per_user, str(work / "cpu-big.pprof"))
    ratio = big["tps"] / sweep[top]["tps"]
    gate(results, "G-SYMBOLS", ratio >= MIN_SYMBOL_SCALE_RATIO,
         f"{SCALE_FACTOR}x users on {SCALE_FACTOR}x symbols, same ticks per symbol: {sweep[top]['tps']:,.0f} -> "
         f"{big['tps']:,.0f} ticks/s (x{ratio:.2f} >= x{MIN_SYMBOL_SCALE_RATIO}); per-tick work follows its own symbol only")
    if has_flag(binary, "loadtest", "--volatility"):
        # Flat prices: nothing fires, so this isolates the tick path (index, indicators,
        # rule programs) from the alert and state writes. G-SYMBOLS failing while this
        # passes puts the loss in the write path.
        flat = ("--volatility", "0")
        small_eval = run_loadtest(binary, top, args.users, args.symbols, args.ticks, args.rules_per_user,
                                  str(work / "cpu-flat.pprof"), extra=flat)
        big_eval = run_loadtest(binary, top, args.users * SCALE_FACTOR, args.symbols * SCALE_FACTOR,
                                args.ticks * SCALE_FACTOR, args.rules_per_user, str(work / "cpu-flat-big.pprof"), extra=flat)
        eval_ratio = big_eval["tps"] / small_eval["tps"]
        gate(results, "G-SYMBOLS-EVAL", eval_ratio >= MIN_SYMBOL_SCALE_RATIO,
             f"tick path only (flat prices, no alerts): {small_eval['tps']:,.0f} -> {big_eval['tps']:,.0f} ticks/s "
             f"(x{eval_ratio:.2f} >= x{MIN_SYMBOL_SCALE_RATIO})")
    else:
        gate(results, "G-SYMBOLS-EVAL", False, "needs `loadtest --volatility` to run flat prices")
    growth = big["bytes_per_rule"] / sweep[top]["bytes_per_rule"]
    gate(results, "G-MEMORY", growth <= MAX_BYTES_PER_RULE_GROWTH,
         f"bytes per rule {sweep[top]['bytes_per_rule']:.0f} -> {big['bytes_per_rule']:.0f} at {SCALE_FACTOR}x rules "
         f"(x{growth:.2f} <= x{MAX_BYTES_PER_RULE_GROWTH})")

    target = run_loadtest(binary, top, TARGET_USERS, TARGET_SYMBOLS, TARGET_TICKS, TARGET_RULES_PER_USER,
                          str(work / "cpu-target.pprof"), rate=TARGET_RATE)
    p50, p99, mx = target["latency"]
    p99_s = go_duration(p99)
    gate(results, "G-TARGET", p99_s < TARGET_P99_S and target["bytes_per_rule"] <= MAX_BYTES_PER_RULE,
         f"{TARGET_USERS:,} users x {TARGET_RULES_PER_USER} rules on {TARGET_SYMBOLS:,} symbols at {TARGET_RATE:,} ticks/s: "
         f"p99 tick-to-alert-saved {p99} < {TARGET_P99_S:.0f} s (p50 {p50}, max {mx}), "
         f"{target['bytes_per_rule']:.0f} bytes per rule <= {MAX_BYTES_PER_RULE}")

    if has_flag(binary, "loadtest", "--hot-share"):
        hot = run_loadtest(binary, top, TARGET_USERS, TARGET_SYMBOLS, TARGET_TICKS, TARGET_RULES_PER_USER,
                           str(work / "cpu-hot.pprof"), rate=TARGET_RATE, extra=["--hot-share", str(HOT_SHARE)])
        p50, p99, mx = hot["latency"]
        gate(results, "G-HOT", go_duration(p99) < TARGET_P99_S,
             f"{HOT_SHARE:.0%} of {TARGET_USERS:,} rules on one symbol at {TARGET_RATE:,} ticks/s: p99 {p99} < {TARGET_P99_S:.0f} s")
    else:
        unsupported(results, "G-HOT", "`loadtest --hot-share F` (put fraction F of all rules on one symbol)")

    if has_flag(binary, "loadtest", "--storm-users"):
        storm = run_loadtest(binary, top, STORM_USERS, TARGET_SYMBOLS, TARGET_TICKS, 1, str(work / "cpu-storm.pprof"),
                             rate=TARGET_RATE, extra=["--storm-users", str(STORM_USERS)])
        p50, p99, mx = storm["latency"]
        exact = f"storm alerts: {STORM_USERS}" in storm["raw"]
        gate(results, "G-STORM", exact and go_duration(p99) < STORM_P99_S,
             f"{STORM_USERS:,} users cross one threshold on one tick: exactly-once {'yes' if exact else 'not reported'}, "
             f"p99 {p99} < {STORM_P99_S:.0f} s (max {mx})")
    else:
        unsupported(results, "G-STORM", "`loadtest --storm-users N` (N users cross one threshold on one tick; print "
                    "'storm alerts: <count saved>')")

    restart_gate(binary, work, results)

    rows = profile_top(binary, str(work / f"cpu-{top}.pprof"))
    by_cat = {}
    for flat, _, fn in rows:
        by_cat[category(fn, module)] = by_cat.get(category(fn, module), 0.0) + flat
    print(f"\nCPU profile at GOMAXPROCS={top} (flat %, top {PPROF_NODES} functions)")
    for cat, pct in sorted(by_cat.items(), key=lambda kv: -kv[1]):
        print(f"  {pct:6.1f}%  {cat}")
    print("  hottest functions:")
    for flat, cum, fn in rows[:12]:
        print(f"    {flat:5.1f}% flat {cum:5.1f}% cum  {fn}")
    app_rows = [(flat, fn) for flat, _, fn in rows if fn.startswith(module)]
    worst_app = max(app_rows, default=(0.0, "none"))
    lock_pct = sum(flat for flat, _, fn in rows if fn in LOCK_FUNCS)
    gate(results, "G-PROFILE", worst_app[0] <= MAX_SINGLE_APP_FUNCTION_PCT and lock_pct <= MAX_LOCK_WAIT_PCT,
         f"hottest engine function {worst_app[0]:.1f}% ({worst_app[1]}) <= {MAX_SINGLE_APP_FUNCTION_PCT}%, "
         f"lock waiting {lock_pct:.1f}% <= {MAX_LOCK_WAIT_PCT}%")
    print(f"\nprofiles kept in {work} (go tool pprof -http=: {binary} {work}/cpu-{top}.pprof)")
    print("ALL PROFILE GATES PASS" if all(results) else "PROFILE GATES FAILED")
    sys.exit(0 if all(results) else 1)


if __name__ == "__main__":
    main()
