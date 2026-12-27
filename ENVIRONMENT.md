# ENVIRONMENT — order 22925 (RustBucket)

## What is required

* **Go 1.24.x** (`go.mod` says `go 1.24`). Tested locally with `go1.24.2 windows/amd64`.
* **Python 3.7+** for `verifier/verify.py` (stdlib only). Tested with Python 3.7.7 and
  Python 3.12.5 on Windows.
* No network access, third-party Go modules, database, container or special hardware.
  The module is pure Go standard library (`module rustbucket`).

The verifier sets `GOTOOLCHAIN=local`, `GOWORK=off`, `GO111MODULE=on`, `CGO_ENABLED=0` and
clears `GOFLAGS` for its subprocesses, so a local toolchain is used and no downloads occur.
It also sets `GOMAXPROCS=1` and `GOGC=100` for the benchmark child processes only.

## What was actually exercised for this order

| Item | Result |
|---|---|
| OS | Microsoft Windows NT 10.0.19045.0 (Windows 10), Intel i5-10400F, 12 logical CPUs, 34 GB RAM |
| Go | `go version go1.24.2 windows/amd64` |
| Python | `Python 3.7.7` (bare `python`) and `Python 3.12.5` (`py -3`), same verifier script |
| Compiler mode | `CGO_ENABLED=0`, pure Go |
| Verification | native Windows; final 5-round reports for 5 variants, see `evidence/` |
| Linux VM / Docker | **not run** for this order (no Docker or Linux run claim is made) |

`evidence/MACHINE.txt` is the raw machine snapshot. All verification was local; no platform
submission, external network call, model trial or purchase was made by the finishing agent.

## Exact commands

From this order directory (`b2_20261228/22925`):

```powershell
# required public checks in a solver workspace (or in starter/)
cd starter
go test -count=1 ./...
go run ./cmd/rbbench -workload all -seed 2026122801

# full official verifier
cd ..
py -3 verifier\verify.py --submission reference --rounds 5 `
    --json evidence\reference_verify.json --log-dir evidence\reference_verify_logs
# exit 0 = PASS; starter/reference/alternative_correct should be 0/1 as in evidence/summary.json

# negative controls
py -3 verifier\verify.py --submission starter --rounds 5 --json evidence\starter_verify.json --log-dir evidence\starter_verify_logs
py -3 verifier\verify.py --submission tests\variants\partial_codec_scoreboard --rounds 5 --json evidence\partial_codec_scoreboard_verify.json --log-dir evidence\partial_codec_scoreboard_verify_logs
py -3 verifier\verify.py --submission tests\variants\fast_wrong_scoreboard_clip --rounds 5 --json evidence\fast_wrong_scoreboard_clip_verify.json --log-dir evidence\fast_wrong_scoreboard_clip_verify_logs
```

On Linux/macOS replace `py -3` with `python3` and backslashes with `/`. `--rounds 1` works for
a quick smoke but official results use 5 rounds. A full 5-variant local run took roughly
one minute on the tested machine; the slow starter baseline dominates.

## Resource/time expectations

With Go 1.24 on the tested machine, a single hidden benchmark run of the frozen baseline was
about 1.1 s (`codec` ~100 ms, `reasm` ~0.9 s, `scoreboard` ~0.13 s) and the reference solution
about 9 ms. The verifier runs the baseline once for a warm-up, a candidate probe, and five
alternating A/B rounds; typical full run is 10–30 s per variant. A slower machine simply
scales both sides; the baseline is re-timed in the same invocation. `go test` runs 19 tests in
about 1 s on the reference/starter. There is no sleep or wall-clock dependence in the library
code; `now` is a logical `int64` clock supplied by the caller.

## Optional Dockerfile

`environment/Dockerfile` is a convenience recipe (`golang:1.24-bookworm` + `python3`). It was
**not built or run** here because Docker was not available on the finishing machine; native
Windows is the evidence-producing environment. A host with Docker can use:

```sh
docker build -t rustbucket22925 -f environment/Dockerfile .
docker run --rm -v "$PWD":/work -w /work rustbucket22925 \
  python3 verifier/verify.py --submission reference --rounds 5 --json /tmp/ref.json
```

The verifier itself never needs Docker or the internet.

## File hygiene

The final zip must contain no Go build cache, `__pycache__`, temporary reports, compiled
`.exe` or logs outside `evidence/`. `SHA256SUMS.txt` lists all delivered files with relative
paths. Raw verifier logs retain absolute temp module paths from the run; those are ephemeral
and not needed to reproduce, because the report includes the seed, thresholds and every
sampled timing.
