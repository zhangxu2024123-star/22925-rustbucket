# RIGHTS, SOURCES AND TRACEABILITY — order 22925 (RustBucket)

## Summary

All code, tests, benchmark drivers, hidden oracles, documents and logs in this deliverable
were authored from scratch for order **22925** (B6 Performance Optimization · network protocol
stack · expert). No pre-existing repository, article, paid dataset, generated production data,
customer data or third-party asset was copied into the package.

* **Starter implementation + public tests** in `starter/` and the frozen baseline in
  `verifier/baseline/`: original code for this task. The starter was carried over from the
  earlier attempt on this same order and was repaired inside this order (see `CHANGES.md`:
  geometric bitset growth and corrected public-test assertions). No other order, repository
  or external content was used.
* **Reference solution** in `reference/`: original optimized Go written for this task
  (manual little-endian codec, word-level scoreboard with incremental outstanding count,
  interval-treap reassembler). No external library or copied algorithm source.
* **Hidden verifier/oracle tests and benchmark** in `verifier/`: original, independent
  black-box models of the documented contract; only the Go standard library.
* **Solver-only release** in `solver_release/` and
  `../22925_rustbucket_solver_only_v1.zip`: derived only from the public parts
  (`TASK.md`, `README_FOR_SOLVER.md`, `starter/`), with no verifier, hidden test, reference,
  expected output, rubric or attempt.
* **Evidence**: raw logs/reports produced locally by running the delivered verifier in this
  order directory. They contain machine paths and timing values, not personal data or
  credentials. No token, account, credential or private key was read or included.

## Licences / permission

This is an original work product commissioned for the buyer of order 22925. No third-party
licence is required for any included file. The ordering party and its designees may use,
copy, modify, redistribute, and use the material for AI model training and evaluation,
including offline execution in evaluation harnesses, subject to the platform's own terms.
No warranty is made about fitness for a particular purpose; the measured evidence and its
limitations are recorded in `evidence/` and `README_HANDOFF.md`.

If any future redistribution adds external material, its source and licence must be added
to this file before release. No such material is present as delivered.

## Prohibited / excluded content

* No real production data, packet captures, customer identifiers or personal information.
* No valid credentials, API keys, tokens, cookies, or network endpoints.
* No proprietary third-party source, model weights, fonts, audio or other copyrighted assets.
* No ClawHunt/GitHub/Feishu/network content was used for this order; verification was purely
  local.

## Traceability checklist

| Artifact | Origin | How to verify |
|---|---|---|
| `starter/*.go`, `starter/go.mod`, `starter/rustbucket_test.go` | original for order 22925; public test repaired in this order | `SHA256SUMS.txt`; `CHANGES.md` |
| `starter/cmd/rbbench/main.go` | original public benchmark driver | hash in `SHA256SUMS.txt`; `verifier/public_bench_main.go` must match |
| `verifier/baseline/*.go` | frozen copy of repaired starter implementation | `verifier/frozen_manifest.json` hashes |
| `verifier/tests/hidden_test.go` | original independent oracle tests | hash in manifest; code review |
| `verifier/bench/main.go` | original hidden benchmark driver | hash in manifest; code review |
| `reference/*.go`, `reference/extra_test.go` | original optimized reference | `SHA256SUMS.txt`; evidence `reference_verify.json` |
| `tests/variants/*` | original negative/alternative controls derived from this package | `evidence/*_verify.json` |
| `evidence/*` | raw local outputs of real verifier runs | file timestamps/hashes; report JSON contains durations/timings |

No external URLs or licence-bearing material are referenced by the deliverable.
