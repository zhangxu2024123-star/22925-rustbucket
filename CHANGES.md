# CHANGES — order 22925 (RustBucket) — finishing attempt, 2026-12-27

Starting state: only `starter/{go.mod,types.go,codec.go,reasm.go,scoreboard.go,rustbucket_test.go}`
existed from the quota-interrupted attempt; `reference/`, `verifier/`, `attempts/`,
`benchmarks/`, `environment/`, `evidence/`, `solution/`, `solver_release/`, `tests/` were empty
and there were no docs or zips. Nothing outside `b2_20261228/22925/` (and the requested zips
directly under `b2_20261228/`) was modified.

## 1. Starter repaired (no API change)

* `starter/scoreboard.go`: `bitSet` grew the sent/delivered word slice **one word at a time and
  copied the entire slice on every growth**. Even the public `TestScoreboardRateIsExact` ran
  > 3 minutes and timed out. Growth is now geometric in both length and capacity; all per-bit
  scans and the intentionally naive algorithms remain. This is a bug fix to the starter's
  infrastructure, not an optimization of the graded path.
* `starter/rustbucket_test.go`: corrected assertions that contradicted the starter's own
  documented contract and could never pass:
  * `TestScoreboardBasic` used an ACK block `{90,130}` below `iss=100` (outside the stated
    `[iss,iss+2^31)` caller domain and relying on uint32 wrap); replaced by the in-range
    obsolete block `{100,110}`. Result counts unchanged.
  * `TestScoreboardRateIsExact` used `NewLeadScoreboard(0); OnSend(5,1); OnSACK(6,nil)` and
    expected 1 new byte, but cumulative ACK acknowledges all six bytes below 6 in the
    starter model. Changed the scoreboard initial `iss` to 5 (one byte newly acknowledged),
    and made the exactness check meaningful: `elapsedNs=1` with total > 2^31/… result above
    2^53, so a float64 route loses low bits while big.Int/exact integer math does not. The
    previous assertion `if total <= 1<<31` could never pass (total was 49,506,257).
  * `TestReassemblerWindowAndFinRules` had several expectations that were simply wrong
    (`Store(seq=102,"xhell")` was expected duplicate but contributes the new byte 102; `r`
    was never filled before FIN assertions; an empty SYN at seq 33 was expected accepted
    even though it lies outside the 32-byte window; payload overlap expected overwrite
    instead of first-writer-wins). Rewritten as a coherent test of window edges,
    first-writer-wins, overlap, partial delivery, timer re-arm, FIN at window end,
    data-before/after FIN and empty-DATA validation.
  * `TestReassemblerFINWithData`: corrected the retransmit at seq 512 (bytes 512–513 are
    genuinely new → `StoreAccepted, NewBytes=2`, not duplicate) and the corresponding final
    delivery from `"lmnmnop"` to the correct first-writer-wins `"lnomnop"`.
* Starter public tests now pass in ~0.8 s (`go test -count=1 .`).
* Added `starter/cmd/rbbench/main.go`, the public checksummed benchmark driver
  (`codec`, `reasm`, `scoreboard`, `-seed`, `-reps`); removed the empty `cmd/rb` directory.
* Added `solver_release/README_FOR_SOLVER.md`, `solver_release/TASK.md`,
  `solver_release/PROBLEM.md`; copied the pristine starter into `solver_release/starter/`.
* `go.mod`, all exported types/constants/errors/signatures and `types.go` were left unchanged.

## 2. Reference solution

`reference/` is a complete module: `codec.go`, `scoreboard.go`, `reasm.go` rewritten; `types.go`
and `go.mod` unchanged from starter; frozen public tests and public benchmark copied; plus a
new `extra_test.go` with three independent regression tests.

* **codec**: direct little-endian reads/writes on the wire buffer; one validation pass;
  in-place SACK block decoding; `ParseSegmentInto` validates before copying; `AppendSegment`
  writes a stack header and appends blocks without `bytes.Reader`/`bytes.Buffer`/reflection.
* **scoreboard**: word-level (`uint64`) bitset range set/mark operations with popcounts;
  `outstanding` maintained incrementally in `markSent`/`markDelivered`; removed the per-byte
  loops and the full-window `Outstanding` scan; `DeliveryRate` uses
  `bits.Mul64`/`bits.Div64` with `MaxUint64` saturation.
* **reasm**: disjoint buffered ranges in a randomized treap keyed by offset from `iss`
  (splitmix64 priorities, rotations, merge-delete); `Store` fills only missing gaps and
  copies payload spans (first-writer-wins), `pendingBytes`/delivered counts are incremental,
  `Deliver` drains whole interval prefixes, `updateTimer` is a tree lookup, FIN handling uses
  the interval max end. All original validation/status/panic behaviour preserved.
* Reference results (evidence): 19 top-level public+hidden tests pass; 5-round medians
  codec 15.56×, reasm 18,473.8×, scoreboard 51.64× (aggregate geomean 245.7×) against the
  frozen baseline; gofmt/vet clean. The huge rearrangement ratio reflects the starter's
  per-byte map scan on the 8 KiB reassembly window; raw medians are in the report.

## 3. Independent verifier and benchmark

* `verifier/verify.py` (Python 3.7+ stdlib): copies only candidate implementation `.go` files
  outside `cmd/` into a fresh module with frozen `go.mod`, frozen public test, hidden oracle
  test and its own benchmark; checks scope/static policy; builds and runs
  `go test -json`; builds the hidden benchmark against both frozen baseline and candidate;
  runs a baseline warm-up, candidate probe (adaptive `-reps` capped at 20), then 5 alternating
  A/B rounds; reports medians/min-round/aggregate and every raw sample; writes per-command
  logs; enforces B1–B6. Exit 0 iff `passed`.
* `verifier/tests/hidden_test.go`: 8 original hidden oracle tests (codec valid/malformed/panic
  with independently-built wire bytes; scoreboard randomized per-byte oracle with big.Int
  rates and a 10 MiB exactness/boundary test; reassembler randomized per-byte oracle plus
  directed wraparound/FIN/timer cases). 11 public + 8 hidden = 19 top-level tests.
* `verifier/bench/main.go`: hidden workload driver, different parameters/seed/block layout
  from the public `cmd/rbbench`; outputs JSON `ns`/`digest`.
* `verifier/baseline/`: frozen copy of the repaired starter implementation + `go.mod`.
* `verifier/public_test.go`, `verifier/public_bench_main.go`: frozen copies for scope checks.
* `verifier/frozen_manifest.json`: SHA-256 manifest of verifier inputs (written last; the
  verifier validates it when present).
* `environment/Dockerfile`: optional Docker recipe (not built here; Docker was unavailable).

## 4. Variants and real evidence

All were actually run with the delivered verifier (`--rounds 5`) and raw logs kept:

| variant | purpose | result |
|---|---|---|
| `starter` | naive baseline / negative control | 19 tests pass, digest match, fails all perf gates (≈1.0×) |
| `reference` | optimized reference | PASS all gates |
| `tests/variants/alternative_correct_sorted_slice` | different correct solution: sorted interval slice + binary search reassembler | PASS all gates |
| `tests/variants/partial_codec_scoreboard` | incomplete: codec+scoreboard optimized, starter reassembler | FAIL only reasm gate (~1.0×), tests pass |
| `tests/variants/fast_wrong_scoreboard_clip` | fast but wrong: ignores SACK blocks straddling cumulative ACK | passes public tests & all perf gates, FAILS 2 hidden oracle tests → rejected |

Final reports/logs are in `evidence/{starter,reference,alternative_correct,partial_codec_scoreboard,fast_wrong_scoreboard_clip}_verify{,_logs}`.
`evidence/summary.json` holds the compact counts/measurements.

## 5. Zips / hashes / finalization

* Clean solver-only zip prepared early: `b2_20261228/22925_rustbucket_solver_only_v1.zip`
  (31,556 B, SHA-256 `7fb20dd8bf432c26ac8f2919fc92051925396ead74ae400f4db6bb33b8e231d3`), root
  `22925_solver_only/`, contains TASK/PROBLEM/README_FOR_SOLVER + pristine starter only.
* Final internal zip `b2_20261228/22925_rustbucket_v1.zip` is built from this directory after
  all docs/manifests; its size/SHA-256 are in `../22925_rustbucket_v1.zip.sha256.txt` and in
  `README_HANDOFF.md`. It excludes caches/temp files.
* `SHA256SUMS.txt` is regenerated after all files are final.

## 6. Not done / limitations (honest)

* **No external/WorkBuddy GLM trial result** exists in this package yet. The solver-only zip
  was handed to the lead for a real external trial; do not treat the internal reference /
  alternative runs as an external model attempt. `attempts/` is intentionally left without
  fabricated transcripts.
* Verification was run only on native Windows with Go 1.24.2 (Python 3.7.7 and 3.12.5). No
  Linux VM or Docker build was run. `environment/Dockerfile` is unexecuted convenience only.
* Speedups are machine/load dependent; the official gates always re-measure the frozen
  baseline in the same session, and raw timings are recorded.
