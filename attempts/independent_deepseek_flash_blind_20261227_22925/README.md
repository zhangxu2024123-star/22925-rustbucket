# Independent blind DeepSeek-solver attempt for 22925

A fresh DSH **deepseek-flash** subagent solved this task from a separate extracted solver-only package. It was not the authoring agent and received no reference, hidden tests, rubric, or prior attempt history. It read TASK/README and edited only the pristine `starter/` in its own attempt workspace. This is a genuine independent blind model solve; the model label is harness-reported and is not a third-party API receipt. It is NOT a WorkBuddy GLM or Codex attempt. A Codex CLI/gpt-6.3-astra attempt was separately launched from the same clean package but terminated on an upstream `monthly usage limit exceeded` 401; that failed launch is not counted as a model solution.

Official grader (separate main-agent process, Go 1.24.2): **PASS; 19/19 correctness tests PASS; all criteria/static/scope/digest/integrity PASS; official median speedups codec 16.30x, reasm 18332.64x, scoreboard 63.97x; geometric mean 267.38x; blocking_failures=[]; min-round 15.68x/18239.17x/61.21x.**

Files: `workspace/` solver-edited workspace; `score_logs/verify_blind_deepseek.json` unedited official report; `score_logs/verify_blind_deepseek_console.txt`; raw verifier logs where present. Full original benchmark archive contents retain original hashes; this addendum/attempt directory is additive and documented in root `ATTEMPT_EVIDENCE_ADDENDUM.md`.
