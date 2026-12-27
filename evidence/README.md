# Evidence — order 22925 (RustBucket)

All files here were produced by actually running the delivered verifier on the delivered
sources in this workspace on **2026-12-27**, native Windows 10, Go 1.24.2, hidden seed
2026122802, `--rounds 5`. They are internal local runs, **not external model trials**.

## Layout

For each submission below there is one final JSON report and one raw-log directory:

| submission | report | raw logs |
|---|---|---|
| starter (naive baseline) | `starter_verify.json` | `starter_verify_logs/` |
| reference (optimized) | `reference_verify.json` | `reference_verify_logs/` |
| alternative correct (sorted-slice reassembler) | `alternative_correct_verify.json` | `alternative_correct_verify_logs/` |
| partial (only codec+scoreboard optimized) | `partial_codec_scoreboard_verify.json` | `partial_codec_scoreboard_verify_logs/` |
| fast-but-wrong scoreboard clip | `fast_wrong_scoreboard_clip_verify.json` | `fast_wrong_scoreboard_clip_verify_logs/` |

Each raw log directory contains the command outputs from that single verification:
`go_version.txt`, `go_test.jsonl`, `go_test.console.txt`, `go_list_imports.log`, `go_vet.log`,
`gofmt.log`, `build_candidate.log`, `build_baseline.log`, `bench_baseline_warmup.log`,
`bench_candidate_probe.log`, and `bench_round_01_baseline.log` …
`bench_round_05_candidate.log` (plus first `go list` output). All are plain text/JSONL.

Other files:

* `summary.json` — compact machine-readable results for all 5 runs, counts and limitations.
* `MACHINE.txt` — actual OS/CPU/RAM/Go/Python snapshot taken on the evidence machine.

## Result table (medians over 5 alternating rounds)

| submission | passed | tests | codec | reasm | scoreboard | geomean | blocking reason |
|---|---:|---:|---:|---:|---:|---:|---|
| starter | false | 19 pass | 1.04× | 1.00× | 1.00× | 1.015× | all perf gates fail |
| reference | **true** | 19 pass | 15.56× | 18,474× | 51.64× | 245.7× | — |
| alternative correct | **true** | 19 pass | 15.30× | 2,630× | 51.05× | 127.1× | — |
| partial codec+scoreboard | false | 19 pass | 15.57× | 1.01× | 42.75× | 8.77× | reassembly gate only |
| fast-wrong scoreboard clip | false | 17 pass, 2 hidden fail | 16.07× | 18,842.5× | 54.39× | 254.4× | hidden oracle correctness |

Reference raw medians: codec 6,436,215 ns vs baseline 100,133,200 ns; reasm 49,880 ns vs
921,472,200 ns; scoreboard 2,444,890 ns vs 126,242,300 ns. Worst-round reference speedups:
14.813× / 18,188.011× / 49.838×. `candidate_reps=20` for reference (adaptive inner repeats;
baseline always reps=1). `vet_ok=true`, `gofmt_clean=true` for all five.

The full per-round raw `ns`, base/candidate medians, all digest strings, seed, test names,
source file hashes and thresholds are in each JSON. The `blocking_failures` list is empty iff
`passed` is true. Reports also show `criteria` booleans (verifier integrity, scope, static
policy, correctness tests, benchmark digest, performance gates).

## Reproduce any row

From the order root (`b2_20261228/22925`):

```powershell
py -3 verifier\verify.py --submission reference --rounds 5 `
    --json evidence\reference_verify.json --log-dir evidence\reference_verify_logs
py -3 verifier\verify.py --submission starter --rounds 5 `
    --json evidence\starter_verify.json --log-dir evidence\starter_verify_logs
py -3 verifier\verify.py --submission tests\variants\alternative_correct_sorted_slice --rounds 5 `
    --json evidence\alternative_correct_verify.json --log-dir evidence\alternative_correct_verify_logs
py -3 verifier\verify.py --submission tests\variants\partial_codec_scoreboard --rounds 5 `
    --json evidence\partial_codec_scoreboard_verify.json --log-dir evidence\partial_codec_scoreboard_verify_logs
py -3 verifier\verify.py --submission tests\variants\fast_wrong_scoreboard_clip --rounds 5 `
    --json evidence\fast_wrong_scoreboard_clip_verify.json --log-dir evidence\fast_wrong_scoreboard_clip_verify_logs
```

The default hidden seed is 2026122802; pass `--seed <report seed>` to reproduce. The verifier
replaces `go.mod` with the frozen one, forces `CGO_ENABLED=0`, and re-measures the frozen
baseline in the same invocation. Timing values will naturally differ on another machine/load;
the gates are defined relative to that same-session baseline. Python used for these runs:
`py -3` = 3.12.5 (and a one-round smoke with `python` 3.7.7 also passed and was removed from
evidence).

## What is NOT here

* No external model / GLM / WorkBuddy trial result (see `../attempts/README.md`). The
  internal reference and alternative-correct results must not be presented as external model
  attempts.
* No platform API, GitHub, Feishu or ClawHunt call was made for this order.
* No Linux VM or Docker run was performed; `../environment/Dockerfile` is untested convenience.
