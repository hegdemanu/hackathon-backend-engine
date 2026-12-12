# QA gates

Strict gates for the alert engine, in Python (`run_qa.py`, stdlib only) and Rust
(`../rust`, `--qa`). Both read `qa_cases.json`, which `gen_cases.py` writes from the reference
evaluator in `reference.py`. `profile_gate.py` runs the engine's Go loadtest across core counts
and reads the CPU profile.

```bash
python3 run_qa.py --url https://YOUR-ENGINE                     # validation, contract, ticks, latency
python3 run_qa.py --url http://localhost:8080 --only scale       # design gates, local engine only
python3 profile_gate.py --engine-dir ../..                       # where the engine saturates
python3 gen_cases.py                                             # regenerate cases (seeded)
```

What every gate means and the latest results: [`docs/QA_GATES.md`](../../docs/QA_GATES.md).
