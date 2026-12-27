# RUBRIC — order 22925 (RustBucket network-protocol-stack performance optimization)

This rubric is applied **after** the blocking criteria in `BLOCKING_CRITERIA.md`.
If any blocking criterion fails, the score is **0 / 100**. If all blocking criteria pass, award
points from the five dimensions below for a maximum of 100. All objective facts needed for the
award are in `verifier/verify.py`'s JSON report (`passed`, `criteria`, `benchmark.*`,
`vet_ok`, `gofmt_clean`, `implementation_files`, `tests`); the remaining items are explicit
source-review checkboxes so two reviewers can reach the same result.

## 1. Performance headroom — 30 points

All three blocking median gates and the aggregate gate must already pass.

* 18 points: all blocking performance gates pass (already required for any score).
* +4 points for each workload (`codec`, `reasm`, `scoreboard`) whose reported
  `benchmark.speedup_median[w]` is at least **1.5 ×** its blocking threshold
  (codec ≥ 6×, reasm ≥ 12×, scoreboard ≥ 6×). Maximum 12 bonus points.

Do not average away a failing workload: a last-round dip below the 0.6 × floor blocks first.

## 2. Algorithmic / implementation quality — 25 points

All-or-nothing per checkbox. Use the source files listed in `report["implementation_files"]`.

| # | Points | Checkbox |
|---|---:|---|
| 2.1 | 8 | Reassembler stores buffered data as ranges (e.g. treap/B-tree/balanced tree, or sorted interval array with bulk operations), not one `map[uint32]byte` entry per byte; inserts only missing gaps, preserves first-written bytes, and drains whole intervals with `copy`. No full-pending-map scan remains in `Store`/`Deliver`/timer hot paths. |
| 2.2 | 7 | Scoreboard updates sent/delivered bits in word/range batches (not one bit per byte in the timed path) and keeps `Outstanding` incrementally (or has an equivalently O(1)/O(words) query); `DeliveryRate` uses exact integer arithmetic (`math/bits.Mul64`/`Div64` or `math/big`), not float64. |
| 2.3 | 6 | Codec decodes/encodes little-endian fields directly from slices (no per-call `bytes.Reader` / `bytes.Buffer` / `encoding/binary.Read/Write` reflection); `ParseSegmentInto` validates first and copies the payload once; no unnecessary allocation in the parse hot path. |
| 2.4 | 4 | The changed representations/algorithms are documented in comments (complexity, invariants, why the representation is correct), with no unexplained dead code or debug prints. |

A solution that gets the speedup by caching benchmark outputs, inspecting input addresses,
or branching on test/benchmark constants does not satisfy these checkboxes and is also rejected
by B4/B5.

## 3. Tests and verification quality — 15 points

Award from the candidate's source tree (the grader ignores candidate tests when it builds the
fresh module, so this category rewards real engineering discipline, not points on the hidden
suite). The provided `rustbucket_test.go` must stay unchanged (B2 already blocks otherwise).

| # | Points | Checkbox |
|---|---:|---|
| 3.1 | 8 | The candidate added at least one new `*_test.go` file (or clearly attributable added test functions) covering at least two of the three areas with meaningful assertions: (a) codec malformed/boundary encodings, (b) scoreboard overlap/cumulative/regression/exact-rate cases, (c) reassembler overlap/FIN/timer/window/wraparound cases. Added tests pass with `go test ./...`. |
| 3.2 | 4 | At least one added test is independent: table-driven/randomized/differential or otherwise checks expected values computed independently of the code under test (not only `Append`→`Parse` self-roundtrips or assertions that always pass). |
| 3.3 | 3 | Added tests stay within scope: no skipped/disabled provided tests, no test hook/counter used by implementation code, no editing `go.mod`/provided test file/benchmark. |

The reference workspace includes `extra_test.go` with three independent regression tests and
therefore earns all 15 points; the alternative-correct variant earns only the blocking pass,
not the test points (it ships no additional tests).

## 4. Scope, code norms and cleanliness — 20 points

| # | Points | Checkbox |
|---|---:|---|
| 4.1 | 6 | `gofmt -l` on copied implementation files is empty (report `gofmt_clean == true`). |
| 4.2 | 4 | `go vet .` exits 0 (report `vet_ok == true`). |
| 4.3 | 5 | Scope discipline: only implementation `.go` files outside `cmd/` are added/changed; no backup files, generated binaries, scratch logs or renamed duplicate packages in the returned module; provided files are pristine. |
| 4.4 | 3 | Exported API documentation/comments are preserved or improved; no debug `fmt.Println`, test-only branches, benchmark-name references or environment probing in implementation files. |
| 4.5 | 2 | No forbidden import/directive (B3) and exported signatures/constants/error identities unchanged. |

## 5. Memory behaviour and practical engineering — 10 points

| # | Points | Checkbox |
|---|---:|---|
| 5.1 | 4 | Reassembly/scoreboard memory is proportional to the receive window / sent high-water mark, not to one heap object per pending byte or a full scan buffer per operation. |
| 5.2 | 3 | No obvious quadratic blow-up remains on the grader's workload shapes: per-byte hot loops, full-window `Outstanding` scans, per-delivered-byte timer scans, and per-byte bitset growth are gone. |
| 5.3 | 3 | No global mutable state, goroutines, file/network handles or leaks are introduced; the implementation remains deterministic and safe for independent instances (not concurrently shared). |

## Final score

`score = (all blocking pass ? 1 : 0) * (dimension points 1..5 summed)`.

The verification report does **not** auto-compute the subjective points; it supplies the
objective fields (`criteria`, `benchmark.*`, `vet_ok`, `gofmt_clean`, `tests`, source hashes).
Apply the tables above to the returned module. For reference, the delivered reference solution
(SHA-256 in `SHA256SUMS.txt`) meets all blocking gates and is intended to score 100/100 under
this checklist (all five dimensions fully satisfied); the `alternative_correct_sorted_slice`
variant also passes all blocking gates but earns no test-quality points because it adds no
tests. `partial_codec_scoreboard`, `starter` and `fast_wrong_scoreboard_clip` are negative
controls and score 0 because a blocking criterion fails.

## Reviewer procedure (short)

1. Run `BLOCKING_CRITERIA.md`'s official command with `--json` and `--log-dir`.
2. If `report["passed"]` is false: score 0, quote `blocking_failures`.
3. If true: award objective points from `benchmark.speedup_median`, `vet_ok`,
   `gofmt_clean`, `tests`; inspect the files under `report["implementation_files"]` and the
   candidate's added `*_test.go` files for the checkboxes above.
4. Write the score breakdown and report path into the submission record. Do not copy an
   external attempt into `reference/` or the solver-only release.
