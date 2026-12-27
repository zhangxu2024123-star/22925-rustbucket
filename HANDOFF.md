# HANDOFF quick card — order 22925 (RustBucket performance optimization)

**Read `README_HANDOFF.md` first for the full package map and limitations.**
This card is only the operator's shortest path.

## Deliverables

* Full internal deliverable: this folder (`b2_20261228/22925/`), zipped as
  `../22925_rustbucket_v1.zip`; the sibling `../22925_rustbucket_v1.zip.sha256.txt` holds its
  size/SHA-256 (the docs inside the zip refer to that sidecar so the zip hash stays stable).
* Clean solver-only package for an external model run:
  `../22925_rustbucket_solver_only_v1.zip` — **31,556 bytes**, SHA-256
  `7fb20dd8bf432c26ac8f2919fc92051925396ead74ae400f4db6bb33b8e231d3`.
  Root `22925_solver_only/` contains only `TASK.md`, `PROBLEM.md`, `README_FOR_SOLVER.md`
  and pristine `starter/` (public tests + public benchmark). No verifier, hidden tests,
  reference, expected outputs, rubric, attempts or caches.
* Reference: `reference/` (optimized codec, scoreboard, interval-treap reassembler; plus
  `extra_test.go`).
* Verifier: `verifier/verify.py` + hidden tests/bench/baseline/manifest.
* Evidence: `evidence/*.json` and `evidence/*_verify_logs/` from real local 5-round runs;
  summary in `evidence/summary.json`; machine snapshot in `evidence/MACHINE.txt`.

## Run the official checks (Windows, from this folder)

```powershell
py -3 verifier\verify.py --submission reference --rounds 5 `
    --json evidence\reference_verify.json --log-dir evidence\reference_verify_logs
# exit 0, passed=true, all criteria true

py -3 verifier\verify.py --submission starter --rounds 5 `
    --json evidence\starter_verify.json --log-dir evidence\starter_verify_logs
# exit 1: 19 tests pass, digest match, performance gates fail (~1x)

py -3 verifier\verify.py --submission tests\variants\alternative_correct_sorted_slice --rounds 5 `
    --json evidence\alternative_correct_verify.json --log-dir evidence\alternative_correct_verify_logs
# exit 0 (different correct representation; expected)

py -3 verifier\verify.py --submission tests\variants\partial_codec_scoreboard --rounds 5 `
    --json evidence\partial_codec_scoreboard_verify.json --log-dir evidence\partial_codec_scoreboard_verify_logs
# exit 1 on reassembly performance gate (incomplete solution)

py -3 verifier\verify.py --submission tests\variants\fast_wrong_scoreboard_clip --rounds 5 `
    --json evidence\fast_wrong_scoreboard_clip_verify.json --log-dir evidence\fast_wrong_scoreboard_clip_verify_logs
# exit 1: passes all perf gates and public tests but fails 2 hidden scoreboard oracle tests
```

On Linux/macOS use `python3` and `/` separators. Python 3.7+ is enough; Go 1.24.x required.
`--rounds 1` is a quick smoke; official evidence uses 5. Add `--seed <n>` to reproduce a
different hidden seed (default 2026122802); the report records the seed, thresholds, every raw
round and all medians.

## Grade the external solver result

1. Extract/receive the external workspace. Locate its module root: the directory with `go.mod`
   and the solver's `.go` files (or pass the parent if it contains `starter/`).
2. Run:
   ```powershell
   py -3 verifier\verify.py --submission <returned-module-root> --rounds 5 `
       --json evidence\external_<model>_verify.json --log-dir evidence\external_<model>_verify_logs
   ```
3. Read `report["passed"]` and `report["criteria"]`; any blocking failure ⇒ **0/100**. If it
   passes, apply `RUBRIC.md` to `report["implementation_files"]` and the candidate's tests.
   Do not alter the solver result or copy it into `reference/` or `solver_release/`.
4. Archive the untouched returned workspace/zip, the report and raw logs under
   `attempts/<model-id>/` (currently only `attempts/README.md` exists — no external trial has
   been performed for this order yet).

## Current evidence in one line

`evidence/summary.json`: 5 internal verifier runs, **2 pass, 3 fail as designed**;
**0 external model trials**. Reference medians ~15.56× codec, ~18,474× reassembly,
~51.64× scoreboard, geomean ~245.7× vs frozen starter on this machine; starter ~1.0× all,
19/19 correctness tests. Alternative correct passes ~15.30× / ~2,630× / ~51.05×; partial fails
reassembly gate; fast-but-wrong fails hidden oracle tests. All numbers are internal local
evidence, not an external model result.

## Caveats

* Verification was run only natively on Windows 10 with Go 1.24.2 and Python 3.7.7/3.12.5;
  no VM/Linux/Docker run was performed (`environment/Dockerfile` is untested convenience).
* **No ClawHunt/GitHub/Feishu call and no platform submission was made by this agent.** The
  solver-only zip was messaged to the lead for a real WorkBuddy/GLM trial; that external
  result is still pending. Do not claim an external model trial from the internal variants.
* Speedups are machine/load dependent; gates always A/B the frozen baseline in the same
  invocation (5 alternating rounds, median + worst-round floor), raw samples in the reports.
