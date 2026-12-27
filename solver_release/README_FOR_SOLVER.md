# README_FOR_SOLVER — RustBucket

Read `TASK.md` first. This file is just the quick operating guide.

## What you received

```
TASK.md                 full contract, scope and performance gates
README_FOR_SOLVER.md    this file
starter/
  go.mod                frozen
  types.go              public constants / Error
  codec.go              implementation (edit)
  scoreboard.go         implementation (edit)
  reasm.go              implementation (edit)
  rustbucket_test.go    public tests (frozen)
  cmd/rbbench/main.go   public benchmark driver (frozen)
```

The starter passes its public tests; it is just slow. `types.go` contains public types and
constants; you may reorganize non-test `.go` files in the module root, but do not change
exported names, signatures, constants, error values, or documented panic behaviour. Only the
implementation files outside `cmd/` are copied into the grader's fresh module; tests and the
public benchmark driver are not used for grading and must stay unchanged.

## Quick local loop

```sh
# in the starter directory
go test -count=1 ./...
go run ./cmd/rbbench -workload all -seed 2026122801
```

`rbbench` prints one JSON line per workload (`workload`, `ns`, `digest`, `seed`, `reps`).
`ns` is measured inside the process after `GOMAXPROCS(1)`. To compare with the baseline, before
editing copy the pristine `starter/` somewhere (for example `..\starter_orig\`) and run the same
command there. The hidden grader runs its own frozen driver with different seeds, sizes and SACK
layouts, alternates baseline/submission rounds on the same machine, and compares digests.

Useful options:

```sh
go run ./cmd/rbbench -workload codec -reps 20
go run ./cmd/rbbench -workload reasm -reps 20
go run ./cmd/rbbench -workload scoreboard -reps 20
```

`-reps` repeats a workload in one process and reports the average number of nanoseconds; this is
handy for the fast implementation. Do not change the benchmark driver.

You can add your own `*_test.go` files while developing. They are ignored by the grader, so
keep the frozen `rustbucket_test.go` untouched. Check your work with:

```sh
gofmt -l .
go vet ./...
```

## What is graded

Blocking: compiles with the frozen module/tests/benchmark; all public and hidden oracle tests
pass; benchmark digests match the frozen baseline; median A/B speedups satisfy
`codec ≥ 4×`, `reassembly ≥ 8×`, `scoreboard ≥ 4×`, aggregate geometric mean `≥ 5×`, with every
worst sampled round at least `0.6×` its workload threshold; only allowed standard-library
imports; provided files unchanged. Failure of any blocking item means no credit.

Points beyond blocking cover algorithmic quality, representation choices, memory behaviour,
added tests, scope discipline and Go style (the grader's report records vet/gofmt results). A
fast-but-wrong implementation is worthless: the hidden oracle uses independent randomized
models, not just the public tests.

## Ideas, not requirements

The starter's hot spots are per-byte loops, whole-window rescans, per-byte map entries and
`encoding/binary` reflection/allocation in the codec. Word-level bitset operations and an
incrementally maintained `Outstanding` count are natural for the scoreboard. The reassembler
can keep disjoint buffered intervals (for example a treap, another balanced tree, or a sorted
interval array with bulk insert/drain) and copy payload spans, rather than one map entry per
byte. Direct little-endian reads/writes and bulk `copy` help the codec. Any correct design is
fine; the gates are behavioural.

## Toolchain

Go 1.24.x, no network, no third-party modules. Run `go version` to confirm. The environment
must keep `GOTOOLCHAIN=local` if you use a vendored/offline setup. Source is pure Go; do not
use assembly, cgo or `unsafe`.
