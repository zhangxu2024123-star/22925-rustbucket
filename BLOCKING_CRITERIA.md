# BLOCKING CRITERIA — order 22925 (rustbucket performance optimization)

All items in this file are **blocking**. If any one fails, the submission score is **0 / 100**
regardless of partial credit elsewhere. `verifier/verify.py` computes every item and writes
`report["passed"]`, `report["criteria"]` and `report["blocking_failures"]`; exit code 0 means
all blocking criteria pass.

Official command (run from the order root):

```powershell
py -3 verifier\verify.py --submission <module-root> --rounds 5 `
  --json <report.json> --log-dir <log-dir>
```

`<module-root>` is the directory containing `go.mod` and the solver's implementation `.go`
files. If a returned workspace has a `starter/` subdirectory, pass either the starter directory
or its parent; the verifier resolves `path`, `path/starter`, `path/workspace`,
`path/workspace/starter`, `path/solver_release/starter` in that order.

## B1 — Verifier integrity
`verifier/frozen_manifest.json` must exist and every listed verifier/baseline/public-test/bench
file must match its SHA-256. The manifest check is skipped only if the manifest is absent
(development mode); the delivered package includes it. A tampered verifier/baseline is an
environment failure, not a candidate failure.

## B2 — Scope and frozen files
The candidate module root must contain **unmodified**:

* `go.mod` — byte-identical to `verifier/baseline/go.mod` (`module rustbucket`, `go 1.24`);
* `rustbucket_test.go` — SHA-256 equal to `verifier/public_test.go`;
* `cmd/rbbench/main.go` — SHA-256 equal to `verifier/public_bench_main.go`.

No symlinks anywhere in the submission tree. At least one implementation `.go` file must exist.
Only non-test `.go` files outside `cmd/` are copied into the grader's fresh module; all other
files are ignored. Candidate tests are ignored for grading, so adding your own `*_test.go` is
allowed and encouraged, but editing the provided test file is not.

**Why blocking:** the hidden verifier always uses its own frozen copies of the module, tests
and benchmark, so a changed public test cannot buy points; the check enforces the stated
"do not weaken tests" contract.

## B3 — Static policy
Every package copied into the fresh module (import path beginning `rustbucket`) must import
only allowed standard-library packages. Forbidden direct imports:
`unsafe`, `os`, `os/exec`, `syscall`, `plugin`, `net`, `net/http`, `runtime/cgo`, `testing`, `C`.
Source must not contain `//go:linkname`. (No third-party modules are possible: the verifier
replaces `go.mod` with the frozen one; `CGO_ENABLED=0` is forced.) Import detection uses
`go list -e -f '{{.ImportPath}}|{{join .Imports ","}}' ./...`, so comments cannot trigger a
false positive.

## B4 — Build and all frozen correctness tests
`go test -count=1 -timeout=180s -json .` in the fresh module (candidate implementation +
frozen `go.mod` + frozen public test + `verifier/tests/hidden_test.go`) must exit 0 with no
failed top-level tests. The delivered suite has **19** top-level tests:

* 11 frozen public tests: `TestAppendPaddedACKBytes`, `TestAppendPanicsOnInvalid`,
  `TestParseRejectsMalformed`, `TestParseRoundTripData`, `TestParseSegmentIntoDetaches`,
  `TestReassemblerFINWithData`, `TestReassemblerReorderAndFIN`,
  `TestReassemblerWindowAndFinRules`, `TestScoreboardBasic`, `TestScoreboardRateIsExact`,
  `TestScoreboardUnsignedRange`;
* 8 hidden oracle tests: `TestHiddenCodecValidOracle`, `TestHiddenCodecMalformedOracle`,
  `TestHiddenCodecPanicsOracle`, `TestHiddenScoreboardDifferentialOracle`,
  `TestHiddenScoreboardLargeExactOracle`, `TestHiddenReassemblerDifferentialOracle`,
  `TestHiddenReassemblerWraparound`, `TestHiddenReassemblerFinBoundaries`.

The hidden tests are independent models (wire bytes built without the package; a per-byte
`map` scoreboard oracle with `math/big` rates; a per-byte reassembler oracle) plus directed
boundary/wraparound/FIN/timer cases. Any failed hidden oracle test blocks even if the public
tests pass. Build failure or test timeout blocks.

## B5 — Benchmark digest matches the frozen baseline
The verifier builds its own frozen benchmark driver (`verifier/bench/main.go`, a different
shape/seed from the public driver) against (a) the frozen baseline implementation in
`verifier/baseline/` and (b) the candidate implementation. It runs a warm baseline probe and a
candidate probe, then alternating rounds with the same hidden seed. Every workload digest
(`codec`, `reasm`, `scoreboard`) must equal the baseline digest for that seed in every sampled
run. A digest mismatch means a behavioural divergence in a timed path even if the unit tests
missed it. Different seeds, output visible in the report, must also match.

Digests cover the full observable checksums of the workloads: parse/encode fields, timestamp
echo, copied payload bytes, `Store` status/new-byte counts, delivered bytes, `Delivered` and
`Buffered` counts, FIN flags, `OnSACK` return values, `Outstanding`, `Retransmitted`, `Lost`
and `DeliveryRate` results.

## B6 — Performance gates (same-session A/B)
Timing is measured inside the driver after `GOMAXPROCS(1)`; the verifier runs 5 rounds by default
and alternates baseline→candidate and candidate→baseline order. Candidate workload timing uses
an adaptive inner repetition count (chosen from the candidate probe, capped at 20, never applied
to the baseline) so the fast candidate's average is above the Windows timer noise floor.
`median_ns` is the median over rounds. Baseline values are re-measured in the same session;
absolute numbers vary by machine.

Blocking conditions, for `w ∈ {codec, reasm, scoreboard}`:

```
speedup_median[w] = median_ns(baseline[w]) / max(median_ns(candidate[w]), 1)
```

| workload | `speedup_median` | worst single-round speedup must be ≥ |
|---|---:|---:|
| codec | **≥ 4.0×** | **2.4×** (0.6 × gate) |
| reasm | **≥ 8.0×** | **4.8×** (0.6 × gate) |
| scoreboard | **≥ 4.0×** | **2.4×** (0.6 × gate) |
| aggregate geometric mean | **≥ 5.0×** | (per-workload min-round rule applies) |

The geometric mean is taken over the three `speedup_median` values. Failure of any workload
gate, the aggregate gate, or the worst-round floor blocks. Borderline ratios come from real
noise; the verifier reports every raw per-round `ns` in the JSON (`benchmark.rounds`) so a
reviewer can reproduce or re-run. A solution that only optimizes one of the three pieces
fails the other workload gates (see `tests/variants/partial_codec_scoreboard` evidence).

**Why blocking:** these thresholds are the point of the task; a correct but naive starter or a
partial micro-optimization does not deliver the requested performance-optimization artifact.

## Non-blocking quality signals (see RUBRIC.md for points)
`go vet .` and `gofmt -l <copied implementation files>` are recorded in the report as
`vet_ok` / `gofmt_clean`; they are quality signals only and never change a blocking result.
The reference passes both. Added candidate tests are not copied/run by the grader; they are
assessed for the Test quality rubric category from the submission source.
