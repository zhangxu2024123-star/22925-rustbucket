#!/usr/bin/env python3
"""Independent verifier for order 22925: rustbucket performance optimization.

Usage (from any directory):
    python verifier/verify.py --submission <module-root> \
        --json report.json --log-dir logs --rounds 5

Exit code 0 iff all blocking criteria pass.  Only the Python standard library
and a local Go toolchain are used.  The script never imports candidate code;
it copies candidate .go files into a fresh module, adds frozen public tests,
hidden oracle tests and its own benchmark driver, then builds and runs them.

Blocking criteria:
  * frozen verifier inputs are intact (when frozen_manifest.json is present);
  * provided go.mod / rustbucket_test.go / cmd/rbbench/main.go are unchanged;
  * implementation imports no forbidden package and uses no go:linkname;
  * the module builds and all frozen public + hidden oracle tests pass;
  * benchmark digests equal the frozen baseline digest;
  * median speedup gates (codec/reassembly/scoreboard/aggregate) pass, and no
    workload's worst sampled round falls below 0.6 x its threshold.
"""
from __future__ import print_function

import argparse
import datetime
import hashlib
import json
import math
import os
import platform
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
GO = os.environ.get("GO_BIN", "go")
GOFMT = os.environ.get("GOFMT_BIN", "gofmt")

THRESHOLDS = {"codec": 4.0, "reasm": 8.0, "scoreboard": 4.0}
AGGREGATE_THRESHOLD = 5.0
WORST_ROUND_FRACTION = 0.6
WORKLOADS = ("codec", "reasm", "scoreboard")
FORBIDDEN_IMPORTS = {
    "unsafe", "os", "os/exec", "syscall", "plugin", "net", "net/http",
    "runtime/cgo", "testing", "C",
}
FORBIDDEN_MARKERS = ("//go:linkname",)
FROZEN_PROVIDED = ("go.mod", "rustbucket_test.go", "cmd/rbbench/main.go")


def sha256_file(path):
    h = hashlib.sha256()
    with open(str(path), "rb") as f:
        while True:
            chunk = f.read(1 << 20)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def read_text(path):
    with open(str(path), "r", encoding="utf-8", errors="replace") as f:
        return f.read()


def write_log(log_dir, name, text):
    if not log_dir:
        return
    p = Path(log_dir) / name
    p.parent.mkdir(parents=True, exist_ok=True)
    with open(str(p), "w", encoding="utf-8", newline="\n") as f:
        f.write(text)


def run_process(cmd, cwd, env, timeout, log_dir=None, log_name=None):
    started = time.time()
    try:
        p = subprocess.run(
            [str(x) for x in cmd], cwd=str(cwd), env=env,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=timeout,
        )
        out = p.stdout.decode("utf-8", "replace")
        rc = p.returncode
    except subprocess.TimeoutExpired as exc:
        raw = exc.stdout
        if raw is None:
            raw = b""
        if not isinstance(raw, bytes):
            raw = str(raw).encode("utf-8", "replace")
        out = raw.decode("utf-8", "replace") + "\n[TIMEOUT after %s seconds]\n" % timeout
        rc = -9
    elapsed = time.time() - started
    if log_name:
        write_log(log_dir, log_name, out)
    return {"rc": rc, "out": out, "seconds": elapsed}


def parse_bench_output(text):
    rows = {}
    errors = []
    for line in text.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            obj = json.loads(line)
        except Exception:
            errors.append(line)
            continue
        if not isinstance(obj, dict) or "workload" not in obj:
            errors.append(line)
            continue
        rows[obj["workload"]] = obj
    ok = not errors and all(w in rows for w in WORKLOADS)
    return rows, errors, ok


def resolve_submission(arg):
    p = Path(arg).resolve()
    candidates = [
        p,
        p / "starter",
        p / "workspace",
        p / "workspace" / "starter",
        p / "solver_release" / "starter",
    ]
    for c in candidates:
        if (c / "go.mod").is_file() and any(c.glob("*.go")):
            if c != p or (c / "codec.go").is_file() or any(c.glob("*.go")):
                return c
    raise SystemExit("verify: cannot find a Go module root at %s (or its starter/ subdir)" % p)


def collect_impl_files(sub):
    files = []
    for f in sorted(sub.rglob("*.go")):
        rel = f.relative_to(sub).as_posix()
        if rel.endswith("_test.go"):
            continue
        if rel.startswith("cmd/"):
            continue
        if rel.startswith(".") or "/." in rel:
            continue
        files.append((rel, f))
    return files


def median_int(values):
    return int(round(statistics.median(values)))


def gm(values):
    acc = 0.0
    for v in values:
        acc += math.log(v)
    return math.exp(acc / len(values))


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--submission", required=True, help="module root (or a directory containing starter/)")
    ap.add_argument("--json", default=None, help="write the full JSON report to this path")
    ap.add_argument("--log-dir", default=None, help="write raw command logs here")
    ap.add_argument("--rounds", type=int, default=5, help="A/B benchmark rounds (default 5)")
    ap.add_argument("--seed", type=int, default=2026122802, help="hidden benchmark seed")
    args = ap.parse_args()
    if args.rounds < 1:
        raise SystemExit("verify: --rounds must be >= 1")
    if args.log_dir:
        Path(args.log_dir).mkdir(parents=True, exist_ok=True)

    submission = resolve_submission(args.submission)
    report = {
        "verifier": "rustbucket_22925_verify_v1",
        "order": 22925,
        "generated_at": datetime.datetime.now().astimezone().isoformat(),
        "submission": str(submission),
        "python": sys.version.split()[0],
        "platform": platform.platform(),
        "go_version": "",
        "rounds_requested": args.rounds,
        "seed": args.seed,
        "criteria": {},
        "blocking_failures": [],
    }
    blocking = report["blocking_failures"]

    # ---- verifier input integrity ----------------------------------------
    integrity_ok = True
    manifest_path = HERE / "frozen_manifest.json"
    integrity_errors = []
    if manifest_path.is_file():
        try:
            manifest = json.loads(read_text(manifest_path))
            for rel, expected in manifest.get("files", {}).items():
                fp = HERE / rel
                if not fp.is_file():
                    integrity_ok = False
                    integrity_errors.append("missing verifier file: " + rel)
                elif sha256_file(fp) != expected:
                    integrity_ok = False
                    integrity_errors.append("sha256 mismatch: " + rel)
        except Exception as exc:
            integrity_ok = False
            integrity_errors.append("manifest unreadable: %r" % (exc,))
    else:
        integrity_errors.append("frozen_manifest.json absent (integrity check skipped)")
    report["verifier_integrity"] = {"ok": integrity_ok, "errors": integrity_errors}
    if not integrity_ok:
        blocking.append("verifier inputs failed the frozen manifest integrity check")

    # ---- environment ------------------------------------------------------
    env = os.environ.copy()
    env["GOTOOLCHAIN"] = "local"
    env["GOWORK"] = "off"
    env["GO111MODULE"] = "on"
    env["CGO_ENABLED"] = "0"
    env.pop("GOFLAGS", None)
    benv = env.copy()
    benv["GOMAXPROCS"] = "1"
    benv["GOGC"] = "100"
    if not shutil.which(GO):
        raise SystemExit("verify: go executable not found (%s)" % GO)
    gv = run_process([GO, "version"], Path.cwd(), env, 60, args.log_dir, "go_version.txt")
    report["go_version"] = gv["out"].strip()
    report["go_version_exit"] = gv["rc"]

    # ---- submission scope checks -----------------------------------------
    scope_errors = []
    sub_hashes = {}
    for rel in FROZEN_PROVIDED:
        p = submission / rel
        if not p.is_file():
            scope_errors.append("provided file missing: " + rel)
        else:
            h = sha256_file(p)
            sub_hashes[rel] = h
    if "go.mod" in sub_hashes:
        if (submission / "go.mod").read_bytes() != (HERE / "baseline" / "go.mod").read_bytes():
            scope_errors.append("go.mod differs from the frozen module file")
    if "rustbucket_test.go" in sub_hashes and sub_hashes["rustbucket_test.go"] != sha256_file(HERE / "public_test.go"):
        scope_errors.append("provided rustbucket_test.go was modified")
    if "cmd/rbbench/main.go" in sub_hashes and sub_hashes["cmd/rbbench/main.go"] != sha256_file(HERE / "public_bench_main.go"):
        scope_errors.append("provided cmd/rbbench/main.go was modified")
    symlinks = []
    for p in submission.rglob("*"):
        try:
            if p.is_symlink():
                symlinks.append(p.relative_to(submission).as_posix())
        except OSError:
            pass
    if symlinks:
        scope_errors.append("symlinks in submission: %s" % ", ".join(symlinks[:8]))
    impl_files = collect_impl_files(submission)
    if not impl_files:
        scope_errors.append("no implementation .go files found")
    report["provided_files_sha256"] = sub_hashes
    report["scope"] = {"ok": not scope_errors, "errors": scope_errors}
    if scope_errors:
        blocking.extend(scope_errors)
    scope_ok = not scope_errors

    # ---- fresh candidate workspace ---------------------------------------
    tmp_root = Path(tempfile.mkdtemp(prefix="rb22925_verify_"))
    cand_dir = tmp_root / "candidate"
    cand_dir.mkdir()
    impl_hashes = {}
    for rel, src in impl_files:
        dst = cand_dir / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(str(src), str(dst))
        impl_hashes[rel] = sha256_file(src)
    report["implementation_files"] = impl_hashes
    shutil.copyfile(str(HERE / "baseline" / "go.mod"), str(cand_dir / "go.mod"))
    shutil.copyfile(str(HERE / "public_test.go"), str(cand_dir / "rustbucket_test.go"))
    shutil.copyfile(str(HERE / "tests" / "hidden_test.go"), str(cand_dir / "hidden_oracle_test.go"))

    # ---- static import / directive checks --------------------------------
    static_violations = []
    for rel, src in impl_files:
        text = read_text(src)
        for marker in FORBIDDEN_MARKERS:
            if marker in text:
                static_violations.append("%s contains %s" % (rel, marker))
    try:
        static_ok = True
        # go list of direct imports for every package copied from the candidate
        gl = run_process([GO, "list", "-e", "-f", "{{.ImportPath}}|{{join .Imports \",\"}}", "./..."],
                         cand_dir, env, 120, args.log_dir, "go_list_imports.log")
        if gl["rc"] != 0:
            static_ok = False
            static_violations.append("go list failed (rc=%s)" % gl["rc"])
        for line in gl["out"].splitlines():
            if "|" not in line:
                continue
            ip, imports = line.split("|", 1)
            if not ip.startswith("rustbucket"):
                continue
            for imp in imports.split(","):
                imp = imp.strip()
                if imp in FORBIDDEN_IMPORTS:
                    static_violations.append("%s imports forbidden package %s" % (ip, imp))
    except Exception as exc:
        static_ok = False
        static_violations.append("static check exception: %r" % (exc,))
    if static_violations:
        static_ok = False
    report["static"] = {"ok": static_ok, "violations": static_violations}
    if static_violations:
        blocking.append("static policy violations: " + "; ".join(static_violations))

    # ---- build + hidden tests ---------------------------------------------
    test_res = run_process([GO, "test", "-count=1", "-timeout=180s", "-json", "."],
                           cand_dir, env, 260, args.log_dir, "go_test.jsonl")
    write_log(args.log_dir, "go_test.console.txt", test_res["out"])
    tests_passed_names = []
    tests_failed_names = []
    tests_skipped_names = []
    for line in test_res["out"].splitlines():
        try:
            ev = json.loads(line)
        except Exception:
            continue
        nm = ev.get("Test")
        act = ev.get("Action")
        if not nm or "/" in nm:
            continue
        if act == "pass":
            tests_passed_names.append(nm)
        elif act == "fail":
            tests_failed_names.append(nm)
        elif act == "skip":
            tests_skipped_names.append(nm)
    tests_ok = test_res["rc"] == 0 and not tests_failed_names
    report["tests"] = {
        "ok": tests_ok,
        "exit_code": test_res["rc"],
        "seconds": round(test_res["seconds"], 3),
        "passed": sorted(tests_passed_names),
        "failed": sorted(tests_failed_names),
        "skipped": sorted(tests_skipped_names),
        "passed_count": len(tests_passed_names),
    }
    if not tests_ok:
        blocking.append("public or hidden oracle tests failed (exit=%s, failed=%s)" % (test_res["rc"], sorted(tests_failed_names)))

    vet_res = run_process([GO, "vet", "."], cand_dir, env, 180, args.log_dir, "go_vet.log")
    report["vet_ok"] = vet_res["rc"] == 0
    gofmt_paths = [str(cand_dir / rel) for rel, _ in impl_files]
    if gofmt_paths:
        gf_res = run_process([GOFMT, "-l"] + gofmt_paths, cand_dir, env, 120, args.log_dir, "gofmt.log")
        report["gofmt_clean"] = gf_res["rc"] == 0 and not gf_res["out"].strip()
    else:
        report["gofmt_clean"] = False

    # ---- build benchmark binaries -----------------------------------------
    (cand_dir / "cmd" / "rbbench").mkdir(parents=True, exist_ok=True)
    shutil.copyfile(str(HERE / "bench" / "main.go"), str(cand_dir / "cmd" / "rbbench" / "main.go"))
    base_dir = tmp_root / "baseline"
    base_dir.mkdir()
    for src in sorted((HERE / "baseline").glob("*.go")):
        shutil.copyfile(str(src), str(base_dir / src.name))
    shutil.copyfile(str(HERE / "baseline" / "go.mod"), str(base_dir / "go.mod"))
    (base_dir / "cmd" / "rbbench").mkdir(parents=True, exist_ok=True)
    shutil.copyfile(str(HERE / "bench" / "main.go"), str(base_dir / "cmd" / "rbbench" / "main.go"))

    cand_bin = tmp_root / ("candbench.exe" if os.name == "nt" else "candbench")
    base_bin = tmp_root / ("basebench.exe" if os.name == "nt" else "basebench")
    cb = run_process([GO, "build", "-o", str(cand_bin), "./cmd/rbbench"], cand_dir, env, 180,
                     args.log_dir, "build_candidate.log")
    bb = run_process([GO, "build", "-o", str(base_bin), "./cmd/rbbench"], base_dir, env, 180,
                     args.log_dir, "build_baseline.log")
    report["candidate_build_exit"] = cb["rc"]
    report["baseline_build_exit"] = bb["rc"]
    if cb["rc"] != 0:
        blocking.append("candidate benchmark build failed (rc=%s)" % cb["rc"])
    if bb["rc"] != 0:
        blocking.append("frozen baseline benchmark build failed (rc=%s) - environment problem" % bb["rc"])

    # ---- benchmark A/B ----------------------------------------------------
    bench = {
        "seed": args.seed,
        "thresholds": dict(THRESHOLDS),
        "aggregate_threshold": AGGREGATE_THRESHOLD,
        "worst_round_fraction": WORST_ROUND_FRACTION,
        "baseline_warmup": {},
        "candidate_probe": {},
        "candidate_reps": 1,
        "rounds": [],
        "baseline_median_ns": {},
        "candidate_median_ns": {},
        "speedup_median": {},
        "speedup_min_round": {},
        "speedup_max_round": {},
        "digest_match": False,
        "digests": {},
        "errors": [],
        "performance_ok": False,
        "workload_pass": {},
        "aggregate_speedup": 0.0,
    }
    report["benchmark"] = bench
    base_ok = base_bin.is_file() and bb["rc"] == 0
    cand_ok = cand_bin.is_file() and cb["rc"] == 0
    seed_s = str(args.seed)

    def run_bench(binary, reps, name):
        res = run_process([str(binary), "-workload", "all", "-seed", seed_s, "-reps", str(reps)],
                          tmp_root, benv, 420 if reps == 1 else 600,
                          args.log_dir, name)
        rows, errs, ok = parse_bench_output(res["out"])
        if res["rc"] != 0 or not ok:
            bench["errors"].append("%s: rc=%s parse_ok=%s errs=%r" % (name, res["rc"], ok, errs[:2]))
        return res, rows, ok

    expected_digest = {}
    cand_reps = 1
    if base_ok and cand_ok:
        _, bw_rows, bw_ok = run_bench(base_bin, 1, "bench_baseline_warmup.log")
        report["_baseline_warmup_ok"] = bw_ok
        if bw_ok:
            expected_digest = {w: bw_rows[w].get("digest") for w in WORKLOADS}
            bench["baseline_warmup"] = {w: {"ns": int(bw_rows[w].get("ns", 0)), "digest": bw_rows[w].get("digest")} for w in WORKLOADS}
        else:
            bench["errors"].append("baseline warmup benchmark output invalid")
        _, cp_rows, cp_ok = run_bench(cand_bin, 1, "bench_candidate_probe.log")
        if cp_ok:
            bench["candidate_probe"] = {w: {"ns": int(cp_rows[w].get("ns", 0)), "digest": cp_rows[w].get("digest")} for w in WORKLOADS}
            # choose an inner repetition count for the fast candidate so its
            # average time is above the timer noise floor, without repeating
            # the slow baseline.
            reps = 1
            for w in WORKLOADS:
                ns = int(cp_rows[w].get("ns", 0))
                if ns < 4_000_000:
                    need = int(math.ceil(4_000_000.0 / float(max(ns, 1))))
                    reps = max(reps, min(20, need))
            cand_reps = reps
        else:
            bench["errors"].append("candidate probe benchmark output invalid")
        bench["candidate_reps"] = cand_reps

    if not bench["errors"]:
        for r in range(args.rounds):
            order = [("baseline", base_bin, 1), ("candidate", cand_bin, cand_reps)]
            if r % 2 == 1:
                order.reverse()
            entry = {"round": r + 1, "baseline": {}, "candidate": {}}
            for label, binary, reps in order:
                nm = "bench_round_%02d_%s.log" % (r + 1, label)
                _, rows, ok = run_bench(binary, reps, nm)
                if not ok:
                    bench["errors"].append("round %d %s benchmark invalid" % (r + 1, label))
                    continue
                for w in WORKLOADS:
                    entry[label][w] = int(rows[w].get("ns", 0))
                    d = rows[w].get("digest")
                    if label == "candidate" and expected_digest and d != expected_digest[w]:
                        bench["errors"].append("round %d candidate digest mismatch on %s: %s != %s" % (r + 1, w, d, expected_digest[w]))
            bench["rounds"].append(entry)
            if len(bench["errors"]) > 6:
                break

    if not bench["errors"] and len(bench["rounds"]) == args.rounds:
        okround = [e for e in bench["rounds"] if all(w in e["baseline"] and w in e["candidate"] for w in WORKLOADS)]
        if len(okround) == args.rounds:
            for w in WORKLOADS:
                bvals = [e["baseline"][w] for e in okround]
                cvals = [e["candidate"][w] for e in okround]
                bmed = median_int(bvals)
                cmed = median_int(cvals)
                bench["baseline_median_ns"][w] = bmed
                bench["candidate_median_ns"][w] = cmed
                ratios = [b / float(max(c, 1)) for b, c in zip(bvals, cvals)]
                bench["speedup_median"][w] = round(float(bmed) / float(max(cmed, 1)), 3)
                bench["speedup_min_round"][w] = round(min(ratios), 3)
                bench["speedup_max_round"][w] = round(max(ratios), 3)
                bench["workload_pass"][w] = bool(
                    bench["speedup_median"][w] >= THRESHOLDS[w]
                    and bench["speedup_min_round"][w] >= WORST_ROUND_FRACTION * THRESHOLDS[w]
                )
            bench["aggregate_speedup"] = round(gm([bench["speedup_median"][w] for w in WORKLOADS]), 3)
            bench["digest_match"] = all(
                e["candidate"].get(w) is not None for e in okround for w in WORKLOADS
            )
            bench["performance_ok"] = bool(
                all(bench["workload_pass"].get(w, False) for w in WORKLOADS)
                and bench["aggregate_speedup"] >= AGGREGATE_THRESHOLD
            )
    else:
        if not bench["errors"]:
            bench["errors"].append("benchmark rounds incomplete")

    # digest_match is true only when the probe matched AND no round mismatch was recorded
    digest_bad = any("digest mismatch" in e for e in bench["errors"])
    probe_ok = bool(bench["candidate_probe"]) and all(
        bench["candidate_probe"].get(w, {}).get("digest") == expected_digest.get(w) for w in WORKLOADS
    )
    bench["digest_match"] = bool(probe_ok and expected_digest and not digest_bad)
    if bench["errors"] or not bench["digest_match"]:
        bench["performance_ok"] = False
        if bench["errors"]:
            blocking.append("benchmark error: " + "; ".join(bench["errors"][:4]))
        if expected_digest and not bench["digest_match"]:
            blocking.append("candidate benchmark digest differs from the frozen baseline")
    if base_ok and cand_ok and not bench["performance_ok"] and not bench["errors"]:
        failed_gates = []
        for w in WORKLOADS:
            if not bench["workload_pass"].get(w, False):
                failed_gates.append("%s speedup %.2fx < %.1fx (or worst round below %.1fx)" % (
                    w, bench["speedup_median"].get(w, 0.0), THRESHOLDS[w], WORST_ROUND_FRACTION * THRESHOLDS[w]))
        if bench["aggregate_speedup"] < AGGREGATE_THRESHOLD:
            failed_gates.append("aggregate geomean %.2fx < %.1fx" % (bench["aggregate_speedup"], AGGREGATE_THRESHOLD))
        blocking.append("performance gates failed: " + "; ".join(failed_gates))

    # ---- final result -----------------------------------------------------
    criteria = {
        "verifier_integrity": integrity_ok,
        "scope_and_frozen_files": scope_ok,
        "static_policy": static_ok,
        "correctness_tests": tests_ok,
        "benchmark_digest": bool(bench["digest_match"]),
        "performance_gates": bool(bench["performance_ok"]),
    }
    # Recalculate blocking from the final criteria (the list already contains the detailed reasons).
    if not tests_ok or not static_ok or not integrity_ok or not scope_ok:
        # detailed entries were appended above; nothing more to add here
        pass
    report["criteria"] = criteria
    report["passed"] = bool(all(criteria.values()))
    report["quality"] = {
        "vet_ok": report.get("vet_ok", False),
        "gofmt_clean": report.get("gofmt_clean", False),
        "note": "vet/gofmt are report-only quality signals, not blocking gates",
    }
    if report["passed"]:
        blocking.clear()
    report["blocking_failures"] = blocking

    if args.json:
        out_path = Path(args.json)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        with open(str(out_path), "w", encoding="utf-8", newline="\n") as f:
            json.dump(report, f, indent=2, sort_keys=True, ensure_ascii=False)
            f.write("\n")

    print("order 22925 rustbucket verification: %s" % ("PASS" if report["passed"] else "FAIL"))
    print("  tests=%s (%d passed, %d failed)  scope=%s  static=%s  digest=%s" % (
        "PASS" if tests_ok else "FAIL", len(tests_passed_names), len(tests_failed_names),
        "PASS" if scope_ok else "FAIL", "PASS" if static_ok else "FAIL",
        "PASS" if bench["digest_match"] else "FAIL"))
    for w in WORKLOADS:
        if w in bench["speedup_median"]:
            print("  %-10s speedup median=%6.2fx min-round=%6.2fx threshold=%.1fx -> %s" % (
                w, bench["speedup_median"][w], bench["speedup_min_round"][w], THRESHOLDS[w],
                "PASS" if bench["workload_pass"].get(w) else "FAIL"))
        else:
            print("  %-10s (no valid timing)" % w)
    print("  aggregate geomean=%.2fx (threshold %.1fx)" % (bench["aggregate_speedup"], AGGREGATE_THRESHOLD))
    if blocking:
        print("  blocking failures:")
        for b in blocking:
            print("    - " + b)
    if args.json:
        print("  report: %s" % args.json)

    # Clean up the temporary module. Logs/report preserve all evidence.
    try:
        shutil.rmtree(str(tmp_root), ignore_errors=True)
    except Exception:
        pass
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
