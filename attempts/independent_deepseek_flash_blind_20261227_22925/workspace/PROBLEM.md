# RustBucket — make a userspace network transport toolkit fast without changing its contract

**Domain:** network protocol stack · **Type:** performance optimization · **Difficulty:** expert  
**Language/toolchain:** Go 1.24, standard library only

## Scenario

`rustbucket` is a small userspace transport toolkit. It contains three pieces that a reliable
byte-stream sender/receiver uses:

* a **wire codec** (`ParseSegment`, `ParseSegmentInto`, `AppendSegment`, `AppendPaddedACK`,
  `PaddedACKSize`);
* a sender **SACK scoreboard** (`LeadScoreboard`: `OnSend`, `OnSACK`, `OnRetransmit`, `OnLost`,
  `Outstanding`, `DeliveryRate`, `Retransmitted`, `Lost`);
* a receiver **reassembly bucket** (`Reassembler`: `Store`, `Deliver`, `ReceiveNext`,
  `BufferedBytes`, `ContiguousBytes`, `Expired`).

The starter in `starter/` is functionally correct and its public tests pass. It is deliberately
straightforward: the codec decodes headers through `encoding/binary` reflection and allocates a
`bytes.Reader`/`bytes.Buffer` per call; the scoreboard updates and scans one bit per byte and
rescans the whole in-flight window on `Outstanding`; the reassembler stores one byte per map entry
and walks the whole pending map for timer updates, FIN checks and every delivered byte.

Your job is to replace these naive paths with efficient algorithms and representations while
preserving **all** observable behaviour. This is not a "rename the obvious loop" exercise:
the hidden grader uses workloads large enough that the starter is dominated by its quadratic /
per-byte work, including out-of-order reassembly, overlap conflicts, SACK reordering, partially
delivered ranges and 64-bit- exact delivery-rate arithmetic.

## Workspace (clean starter)

```
go.mod                      module/version — frozen, do not change
types.go                    public constants and error values
codec.go                    wire codec implementation
scoreboard.go               sender scoreboard implementation
reasm.go                    receiver reassembly implementation
rustbucket_test.go          public smoke tests — frozen, do not change
cmd/rbbench/main.go         public benchmark driver — frozen, do not change
README_FOR_SOLVER.md        how to work locally
```

You may edit, replace, split or add implementation `.go` files in the module root. Additional
helper subpackages under the module root are allowed. The grader compiles every non-test `.go`
file **outside `cmd/`** from your returned module against frozen copies of `go.mod`,
`rustbucket_test.go` and its own hidden tests/benchmark driver. It ignores any edits inside
`cmd/`, ignores your tests, and rejects changes to the frozen files.

Rules:

* Use only the Go standard library; no modules, `go.sum`, cgo, assembly, `unsafe`,
  `go:linkname`, `os`, `os/exec`, `syscall`, `plugin`, or network packages in implementation code.
* Keep all exported types, fields, methods, constants, error values and documented panic
  behaviour compatible. Do not change the public API.
* No concurrent use is required; the types are not safe for concurrent use. Deterministic
  single-goroutine behaviour is what is graded.
* The hidden grader is black-box/oracle based. Special-casing the public seeds, public benchmark
  sizes, test names or digests is not a solution.

## Behaviour contract (authoritative details are in the starter source comments)

### Wire codec

All multi-byte integers are little-endian. Header size is 16 bytes:

| offset | size | meaning |
|---|---|---|
| 0 | 1 | type: `SegData=0`, `SegAck=1` |
| 1 | 1 | flags: `FlagSYN=1`, `FlagFIN=2`, `FlagSACK=4` |
| 2 | 2 | window (receiver free buffer bytes) |
| 4 | 4 | DATA: sequence number; ACK: cumulative ack |
| 8 | 4 | DATA: opaque timestamp echo returned in `Segment.Ack`; ACK: SACK block count |
| 12 | 2 | DATA payload length (≤ `MaxPayload=1200`), 0 for ACK |
| 14 | 2 | reserved, must be zero |
| 16 | … | DATA payload, or SACK blocks (each `u32 start, u32 end`) |

`ParseSegment` accepts exactly one valid segment. DATA rules: flags are only SYN/FIN (SACK is
invalid); payload length equals `len(b)-16` and ≤ 1200; empty payload only with SYN or FIN;
reserved zero; the timestamp is opaque and preserved. ACK rules: length field zero; only FlagSACK
allowed; reserved zero; without FlagSACK the ack field must be zero and the datagram must be
exactly 16 bytes; with FlagSACK the ack field is the block count `1..8`, the datagram is either
`16+8*n` bytes or zero-padded to `PaddedACKSize(n)` bytes, and blocks are strictly above `Seq`,
sorted, `Start < End`, with each next `Start` strictly greater than the previous `End`
(non-overlapping, non-adjacent). Every malformed input returns `ErrBadSegment`;
`ParseSegment` never modifies its input. `ParseSegmentInto` is DATA-only, copies payload into
`dst`, returns `ErrShortBuffer` (leaving `dst` untouched) if `dst` is too short, and returns a
payload aliasing `dst[:len]`.

`AppendSegment` appends the canonical unpadded encoding to `dst`; it panics for invalid segments
exactly where the starter contract says. DATA writes ack field 0. Plain ACK ignores `SACK` and
`SACKCount`. `AppendPaddedACK` appends an ACK padded with zero bytes to `PaddedACKSize(n)` and
validates blocks the same way. `PaddedACKSize(n)` rounds `16+8*n` up to a 16-byte boundary for
`0..8`; invalid counts panic.

### Sender scoreboard

Sequence numbers are absolute `uint32` offsets in the half-open domain
`[iss, iss+2^31)`; the stream does not wrap and callers do not use numbers outside that domain.
The scoreboard keeps sent bits and delivered bits, cumulative ACK, high-water mark, counters
and an outstanding count.

* `OnSend(seq,length)`: `length==0` changes nothing. If `seq` is below the current high-water
  mark, one retransmission event is counted (even for a straddling / fully-acknowledged range).
  Every byte in `[seq,seq+length)` becomes sent; high-water becomes the larger endpoint.
* `OnSACK(ack,blocks)`: a larger cumulative `ack` acknowledges every byte below it;
  regressing acks change nothing. Blocks may arrive in any order and overlap; each valid block
  acknowledges its bytes individually, clipped at the current cumulative ack. Blocks are not
  required to be below high-water: SACKing never-sent bytes still makes them delivered. Blocks
  with `Start>=End` or wholly at/below the cumulative ack add nothing. The return value is the
  number of payload bytes newly acknowledged (counting each byte once over the scoreboard's
  lifetime; SACKed bytes are not counted again when the cumulative ack later covers them).
* `OnRetransmit` / `OnLost(lostBytes)` update their counters. `Lost` does not remove bytes from
  flight.
* `Outstanding()` = sent, not delivered, at offsets `>= cumAck` and `< highWater`.
* `DeliveryRate(elapsedNs)` = exact
  `floor(ackedBytes * 1_000_000_000 / elapsedNs)` (or 0 if elapsed is 0 or acked is 0),
  where `ackedBytes` is the sum of all `OnSACK` return values. It must be exact for `uint64`
  inputs; a float64 implementation is not acceptable. If the quotient is larger than `uint64`,
  return `math.MaxUint64`.

### Reassembly bucket

The stream begins at `iss`; sequence numbers used by one receiver lie in `[iss, iss+2^31)` and
do not wrap at 2^32 in the logical domain. `NF = ReceiveNext()` is the next byte the application
needs. Capacity is the receive window in bytes.

* `Store(seg, now)` accepts only structurally valid DATA segments (SYN and/or FIN allowed; SACK
  or unknown flags rejected). Payload length ≤ 1200; empty payload only with SYN/FIN. A payload
  is inside the window iff the whole payload lies in `[NF, NF+capacity]` (zero-length segments
  use `seq` as the point). Bytes below NF are old and only count as duplicates. A segment with
  any byte beyond the window is rejected entirely. Rejected segments change no state.
* Overlapping bytes keep the **first-written** value; newly covered bytes are appended.
  `StoreResult.NewBytes` counts only newly buffered payload bytes. `StoreAccepted` if at least
  one new payload byte or if a FIN position is recorded for the first time;
  `StoreDuplicate` if valid inside the window but contributing neither; otherwise rejected.
* A FIN marks end-of-stream at `seq+len(payload)`. It cannot contradict already buffered bytes
  at/above that position; later data extending beyond a recorded FIN is rejected. FIN is
  delivered (`FlagFIN`) exactly once, on the `Deliver` call where all bytes below it have been
  delivered; after that no more bytes are delivered and stores are rejected.
* `Deliver(dst,maxBytes,now)` advances the contiguous prefix by at most
  `min(maxBytes,len(dst))`, writes into `dst[:n]`, returns `(n, flags)`. Negative/zero limits
  deliver nothing but may still recognize a FIN at the frontier.
* Stall timer: blocked when buffered data (or a recorded undelivered FIN) lies above NF while
  the byte/FIN at NF itself is missing. The timer starts at the `now` of the call first creating
  the block. Duplicate/redundant calls and new out-of-order bytes that do not advance NF do not
  extend it. When NF advances and the receiver is still blocked (another gap remains), the timer
  restarts from the `now` of that call. `Expired(now)` is true iff armed for at least `rtoTicks`.
* Counters: `ReceiveNext`, `BufferedBytes` (currently buffered undelivered bytes),
  `ContiguousBytes` (total delivered bytes since construction).

The hidden oracle exhaustively exercises malformed/valid codec encodings, randomized scoreboard
operation streams, and randomized reassembly streams (overlaps, duplicates, FINs, window edges,
wraparound sequence numbers and timer queries) against a frozen independent model.

## Performance target (same-machine A/B)

The verifier builds the frozen starter and your submission with the same Go toolchain and runs
the same hidden checksummed workloads, alternating order across rounds. Typical shapes are:

* **codec**: many DATA encode → parse → timestamp-echo → `ParseSegmentInto` cycles plus padded
  SACK ACK encode/parse cycles;
* **reassembly**: reversed out-of-order chunks filling a capacity window, then bulk and partial
  `Deliver` calls, followed by FIN handling;
* **scoreboard**: a multi-megabyte sent window, retransmissions, cumulative ACKs with
  overlapping/out-of-order SACK batches, and `Outstanding`/`DeliveryRate` queries.

Blocking performance gates use the median speedup against the frozen starter measured in the
same session:

| workload | median speedup required |
|---|---:|
| codec | **≥ 4×** |
| reassembly | **≥ 8×** |
| scoreboard | **≥ 4×** |
| geometric mean of the three | **≥ 5×** |

Each workload's worst sampled round must also be at least **0.6× its threshold**. A fast
implementation whose benchmark digest differs from the frozen baseline, or that fails any hidden
correctness test, is rejected regardless of speed.

## Local commands

```sh
go test -count=1 ./...
go run ./cmd/rbbench -workload all -seed 2026122801
go run ./cmd/rbbench -workload codec -reps 20
```

Before editing, keep a copy of the pristine starter somewhere to measure baseline timings on
the same machine. `cmd/rbbench` prints one JSON object per workload with `ns` and a checksum
`digest`; the hidden grader uses different seeds, sizes and block layouts, so your speedups
should not depend on those constants. Go 1.24 is required (the module says `go 1.24`).

## Submission

Return the final module root (the directory containing `go.mod` and your implementation
`.go` files). The grader copies your implementation files into a fresh module with frozen
`go.mod`, public tests, hidden tests and a hidden benchmark driver. It does not use your
tests or `cmd/`. Keep the provided `rustbucket_test.go`, `go.mod` and
`cmd/rbbench/main.go` byte-for-byte unchanged. Failing a blocking criterion gives a zero score.
