# README_HANDOFF — order 22925 (RustBucket · B6 Performance Optimization · network protocol stack · expert)

This is the full handoff for the deliverable. Start with `HANDOFF.md` for the short operator card.
The authoritative task text for a solver is `TASK.md` / `PROBLEM.md` in this folder (same text
is inside the clean solver-only release).

## 1. What this is

RustBucket is a small pure-Go userspace transport toolkit: a wire codec, a sender SACK
scoreboard, and a receiver reassembly bucket. The starter is correct but deliberately naive
(`encoding/binary` reflection per codec call, per-byte bitset loops and full-window
`Outstanding` scans in the scoreboard, per-byte map entries with whole-map scans in the
reassembler). The task is to make it fast without changing its behaviour. The performance
gates are same-machine A/B against the frozen starter:

| workload | median speedup gate | worst-round floor |
|---|---:|---:|
| codec | ≥ 4.0× | ≥ 2.4× |
| reassembly | ≥ 8.0× | ≥ 4.8× |
| scoreboard | ≥ 4.0× | ≥ 2.4× |
| geometric mean | ≥ 5.0× | — |

All blocking criteria are in `BLOCKING_CRITERIA.md`; scoring points for quality, tests, scope
and code norms are in `RUBRIC.md`. The hidden verifier uses an independent oracle and a
checksummed A/B benchmark with its own seed, sizes and SACK layouts. It does not rely on the
public benchmark's constants.

## 2. Package map

| Path | Contents |
|---|---|
| `TASK.md`, `PROBLEM.md` | full solver-facing problem text (contract, scope, gates, local commands); identical copies |
| `README_HANDOFF.md`, `HANDOFF.md` | this detailed handoff and the operator quick card |
| `RUBRIC.md` | 100-point post-blocking rubric covering performance headroom, algorithmic quality, tests, scope/norms, memory behaviour |
| `BLOCKING_CRITERIA.md` | exact blocking criteria B1–B6, thresholds, test list, verifier behaviour |
| `ENVIRONMENT.md` | toolchain, commands, actual machine snapshot and limitations |
| `RIGHTS.md` | originality, traceability, permissions, excluded content |
| `CHANGES.md` | what was repaired/created in this finishing attempt, with numbers |
| `environment/Dockerfile` | optional golang:1.24-bookworm + python3 recipe (**not built/run** here) |
| `starter/` | repaired naive starter module: `go.mod`, `types.go`, `codec.go`, `reasm.go`, `scoreboard.go`, frozen public `rustbucket_test.go`, public `cmd/rbbench/main.go` |
| `reference/` | optimized reference module: rewritten `codec.go`, `scoreboard.go`, `reasm.go`; original `extra_test.go`; copies of public tests/benchmark; same `types.go`/`go.mod` |
| `verifier/verify.py` | independent official verifier (Python 3.7+ stdlib): fresh module copy, scope/static checks, frozen tests, hidden oracle tests, A/B benchmark, JSON report + raw logs |
| `verifier/tests/hidden_test.go` | 8 hidden oracle tests (independent codec byte builders; per-byte scoreboard oracle + `math/big` exact rates; per-byte reassembler oracle + wraparound/FIN/timer directed tests) |
| `verifier/bench/main.go` | hidden checksummed workload driver, different parameters/seed/block layout from public benchmark |
| `verifier/baseline/` | frozen baseline implementation (`go.mod` + 4 `.go` files) used for A/B |
| `verifier/public_test.go`, `verifier/public_bench_main.go` | frozen copies used for scope hash checks |
| `verifier/frozen_manifest.json` | SHA-256 manifest of verifier inputs; validated by `verify.py` when present |
| `tests/variants/alternative_correct_sorted_slice/` | different correct solution: sorted interval slice + binary search reassembler (reference codec/scoreboard), passes |
| `tests/variants/partial_codec_scoreboard/` | incomplete solution: reference codec/scoreboard + starter reassembler; rejected only on reassembly gate |
| `tests/variants/fast_wrong_scoreboard_clip/` | fast-but-wrong: drops SACK blocks that straddle cumulative ACK; passes public tests and perf gates, fails 2 hidden oracle tests |
| `evidence/` | final 5-round reports + raw command logs for all five runs above, `summary.json`, `MACHINE.txt`, evidence README |
| `attempts/README.md` | explicitly says no external model trial exists yet and how to archive a real one |
| `SHA256SUMS.txt` | relative-path SHA-256 manifest of every final internal file |

The solver-only release lives outside this internal folder at
`../22925_rustbucket_solver_only_v1.zip` (and is staged in `solver_release/`). It is
**31,556 bytes**, SHA-256
`7fb20dd8bf432c26ac8f2919fc92051925396ead74ae400f4db6bb33b8e231d3`,
root `22925_solver_only/` with only `TASK.md`, `PROBLEM.md`, `README_FOR_SOLVER.md` and the
pristine `starter/`. It contains no verifier, hidden tests, reference, expected outputs,
RUBRIC, attempts or caches. It was messaged to the lead on 2026-12-27 for a real external
WorkBuddy/GLM trial.

## 3. Actual verification results (internal, local, 5 rounds each)

All runs used `py -3 verifier/verify.py --submission <path> --rounds 5` on Windows 10,
Go 1.24.2, hidden seed 2026122802. Raw reports and logs are in `evidence/`. Compact summary:
`evidence/summary.json` (counts: 5 verifier runs, 2 pass, 3 fail-by-design, 0 external trials).

| submission | tests | codec median | reasm median | scoreboard median | aggregate | verdict |
|---|---:|---:|---:|---:|---:|---|
| `starter` (naive baseline) | 19/19 pass | 1.04× | 1.00× | 1.00× | 1.015× | FAIL perf (as designed) |
| `reference` | 19/19 pass | **15.56×** | **18,474×** | **51.64×** | **245.7×** | PASS |
| `alternative_correct_sorted_slice` | 19/19 pass | 15.30× | 2,630× | 51.05× | 127.1× | PASS (different correct solution) |
| `partial_codec_scoreboard` | 19/19 pass | 15.57× | 1.01× | 42.75× | 8.77× | FAIL (only reassembly gate; incomplete) |
| `fast_wrong_scoreboard_clip` | 17/19 (2 hidden fail) | 16.07× | 18,842.5× | 54.39× | 254.4× | FAIL (hidden oracle; fast but wrong) |

Reference raw medians: codec ~6.44 ms vs ~100.1 ms baseline, reassembly ~0.05 ms vs ~921 ms,
scoreboard ~2.44 ms vs ~126 ms. `speedup_min_round` for reference: 14.81× / 18,188× / 49.84×.
`vet_ok=true`, `gofmt_clean=true` for reference/starter/alternative/partial/wrong. Test count
is 19 top-level = 11 frozen public + 8 hidden oracle. Hidden tests are listed in
`BLOCKING_CRITERIA.md`. The huge reassembly ratio is the starter's per-byte map/whole-map scan
on an 8 KiB window; ratios are machine/load dependent and the verifier always re-measures the
baseline in the same invocation.

Notes on interpretation:

* `starter` is expected to pass all correctness tests and the digest but fail performance.
  This proves the task is not simply "make the tests green".
* `partial_codec_scoreboard` proves optimizing only two components is rejected (the aggregate
  geomean can look > 5× even while one gate fails; the per-workload gate blocks).
* `fast_wrong_scoreboard_clip` proves correct-but-slow is not the only failure mode: an
  implementation can pass public tests and fly through every timing gate yet be rejected by
  the hidden oracle. Its report has `criteria.correctness_tests=false` and
  `criteria.performance_gates=true`.
* The alternative variant passes with a different reassembler representation (sorted slice
  + binary search instead of treap), so the task does not demand one specific data structure.

## 4. How the verifier works (what to expect in the report)

`verifier/verify.py`:

1. validates `verifier/frozen_manifest.json` against the verifier inputs;
2. resolves the submission module root; checks provided `go.mod`, `rustbucket_test.go`,
   `cmd/rbbench/main.go` hashes and symlinks;
3. copies only candidate non-test `.go` files outside `cmd/` into a fresh temp module with
   the frozen `go.mod`, frozen public test, hidden oracle test and hidden benchmark;
4. static policy via `go list` direct imports (forbidden packages) and `go:linkname` markers;
5. runs `go test -json` (19 tests), `go vet`, `gofmt -l`;
6. builds the hidden benchmark against frozen baseline and candidate; runs a baseline
   warm-up, candidate probe, then `--rounds` alternating rounds (baseline first on odd rounds,
   candidate first on even rounds); candidate uses adaptive `-reps` (≤20) so its average
   time is above the timer noise floor, baseline never repeats;
7. compares every digest with the baseline; checks median speedups, worst-round floors and
   aggregate geomean; writes a JSON report with `passed`, `criteria`,
   `blocking_failures`, `benchmark.baseline_median_ns`, `candidate_median_ns`,
   `speedup_median`, `speedup_min_round`, `speedup_max_round`, `candidate_reps`,
   `benchmark.rounds` raw `ns`, test names/results, source hashes, vet/gofmt.

Exit code 0 iff `report["passed"]` is true. `--json` writes the full report; `--log-dir` writes
20-ish raw logs per run (`go_test.jsonl`, `go_test.console.txt`, `go_version.txt`,
`go_list_imports.log`, `go_vet.log`, `gofmt.log`, build logs, baseline warm-up/probe and
per-round benchmark logs). `--seed` reproduces a hidden seed (default 2026122802; reports
record it). Python 3.7.7 and 3.12.5 both executed the verifier successfully here.

## 5. Reproduce / grade

From `b2_20261228/22925` on Windows:

```powershell
py -3 verifier\verify.py --submission reference --rounds 5 `
    --json evidence\reference_verify.json --log-dir evidence\reference_verify_logs
py -3 verifier\verify.py --submission starter --rounds 5 `
    --json evidence\starter_verify.json --log-dir evidence\starter_verify_logs
```

For an external solver result, pass its module root:

```powershell
py -3 verifier\verify.py --submission <returned-module-root> --rounds 5 `
    --json evidence\external_<model>_verify.json --log-dir evidence\external_<model>_verify_logs
```

If the returned workspace contains a `starter/` subdirectory, passing either the starter
folder or its parent works. Read `report["passed"]` first; if false, the score is 0 and
`blocking_failures` names the reason. If true, apply `RUBRIC.md` using `implementation_files`
and the candidate's added tests. Archive the untouched external workspace/result under
`attempts/<model-id>/`; never copy external output into `reference/` or `solver_release/`.

On Linux use `python3` and `/`; Go 1.24.x must be on `PATH`. No network is needed. The
optional `environment/Dockerfile` has not been built here.

## 6. What was repaired in the starter and why

The previous attempt left only the starter and no evidence; its public tests did not pass.
See `CHANGES.md` for the detailed list:

* `scoreboard.go` `bitSet` growth was quadratic (one-word growth + full-slice copy each word);
  fixed to geometric growth while keeping the naive per-bit scanning algorithms. Without
  this, the public `TestScoreboardRateIsExact` timed out after minutes.
* Several public test assertions contradicted the starter's own documented contract and were
  corrected (`TestScoreboardBasic` out-of-domain ACK block, single-byte cumulative-ack
  setup, a garbled reassembler window/FIN section, and two wrong reassembly expectations).
  The starter public suite now passes in ~0.8 s.
* Added the public `cmd/rbbench` driver and `solver_release/` task docs; removed the empty
  `cmd/rb` placeholder directory.
* No exported API/type/constant/error/signature and no `go.mod` changed.

## 7. Limitations / still open (read before submitting)

* **External strong-model trial is missing.** The 25-order acceptance asks for at least one
  mainstream strong model's attempt output and grade. The clean solver-only zip was handed to
  the lead for a real WorkBuddy/GLM run; **no external trial result has been received or
  fabricated here**. `attempts/README.md` says how to archive it. Internal reference and
  variants are not external model evidence.
* **Platform submission is not done.** This finishing agent did not call ClawHunt, GitHub,
  Feishu, the platform API, or any external service. The lead owns submission/messaging.
  Follow-up only after the external trial/grade and acceptance.
* **Environment coverage:** native Windows 10 only (Go 1.24.2, Python 3.7.7 & 3.12.5);
  no Linux VM or Docker build/run. `environment/Dockerfile` is untested convenience. The
  verifier is pure stdlib Python and should be portable, but this is not an empirically
  verified Linux claim.
* **Performance numbers are local**: they depend on CPU/load and Go version; gates re-measure
  baseline in the same invocation and raw values are recorded. The reasm ratio is huge because
  the starter's map scan is quadratic-ish on the chosen workload; do not present it as a
  universal speedup.
* **Correctness scope:** the test suite is thorough (random differential oracles, malformed
  codec mutations, overlap/FIN/timer/wrap, large exact-rate) but not a formal proof. The
  grader's hidden tests and seed are fixed in this package; candidates never see them. Any new
  verifier/benchmark edit after finalization invalidates `frozen_manifest.json`; regenerate it,
  rerun all evidence, and rebuild/sha the final zip.
* **Unmodified public files:** the solver must not edit `rustbucket_test.go`,
  `go.mod`, or `cmd/rbbench/main.go`; the verifier checks their hashes and blocks scope
  violations. Candidate-added tests are allowed in source but ignored by the grader module.
