#!/usr/bin/env python3
"""Verifier for the stockhold Go microservice bug-fixing task.

What it does
------------
1. Copies the initial workspace to a scratch directory.
2. Restores the protected files (go.mod, clock, public tests) from the initial
   workspace so a submission cannot pass by weakening tests or the clock.
3. Applies the submission (a directory tree that mirrors the workspace).
4. Injects the hidden verifier tests into the two test packages.
5. Runs `go vet ./...` and `go test -race -count=1 -json ./...`.
6. Reports PASS only when vet is clean, every public test passes and every
   hidden test passes. Partial fixes and empty submissions FAIL.

Usage
-----
  python verify.py --workspace ../workspace --submission ../solution
  python verify.py --self-test
"""
import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent

HIDDEN_TESTS = [
    ("inventory/hidden_verify_test.go", "internal/inventory/hidden_verify_test.go"),
    ("httpapi/hidden_verify_test.go", "internal/httpapi/hidden_verify_test.go"),
]
PROTECTED = [
    "go.mod",
    "internal/clock/clock.go",
    "internal/inventory/service_test.go",
    "internal/httpapi/server_test.go",
]
HIDDEN_INVENTORY = [
    "TestHidden_ConcurrentReserveNoOversell",
    "TestHidden_IdempotentReplayReturnsSameReservation",
    "TestHidden_IdempotencyMismatch",
    "TestHidden_IdempotencyAfterFailedReserve",
    "TestHidden_ConfirmExpiredFails",
    "TestHidden_SweepExpiresOnlyOverdueHolds",
    "TestHidden_ReleaseOnlyOnce",
    "TestHidden_ConfirmOnlyOnce",
    "TestHidden_SweeperStopsOnCancel",
    "TestHidden_StockInvariantsMixedWorkload",
]
HIDDEN_HTTPAPI = [
    "TestHiddenHTTP_ReserveReplayAndMismatch",
    "TestHiddenHTTP_ExpiredConfirmIsGone",
    "TestHiddenHTTP_ReleaseTwiceConflict",
    "TestHiddenHTTP_ValidationAndNotFound",
    "TestHiddenHTTP_ConcurrentNoOversell",
    "TestHiddenHTTP_MetricsEndpoint",
]
HIDDEN_ALL = HIDDEN_INVENTORY + HIDDEN_HTTPAPI
PUBLIC_ALL = [
    "TestSetStockAndStock",
    "TestReserveConfirmHappyPath",
    "TestReserveRejectsInvalidInput",
    "TestReserveConflictWhenInsufficient",
    "TestReleaseHappyPath",
    "TestIdempotentReplaySameReservation",
    "TestHealthz",
    "TestReserveConfirmReleaseFlow",
    "TestValidationAndNotFound",
]
SKIP_NAMES = {"patch.diff", "README.md", "NOTES.md", "TASK.md"}


def find_go(explicit=None):
    candidates = []
    if explicit:
        candidates.append(explicit)
    if os.environ.get("GO_BIN"):
        candidates.append(os.environ["GO_BIN"])
    candidates.append(shutil.which("go") or "")
    candidates.append(r"D:\CapyAgent\work\clawhunt\go\go\bin\go.exe")
    candidates.append(str(Path.home() / "go" / "bin" / "go.exe"))
    for c in candidates:
        if c and Path(c).exists():
            return str(c)
    raise SystemExit("go toolchain not found; pass --go <path to go binary> or set GO_BIN")


def find_gcc(explicit=None):
    candidates = []
    if explicit:
        candidates.append(explicit)
    if os.environ.get("GCC_BIN"):
        candidates.append(os.environ["GCC_BIN"])
    candidates.append(shutil.which("gcc") or "")
    candidates.append(shutil.which("cc") or "")
    candidates.append(r"D:\CapyAgent\work\clawhunt\w64devkit\w64devkit\bin\gcc.exe")
    candidates.append(r"D:\CapyAgent\work\clawhunt\w64devkit\bin\gcc.exe")
    candidates.append(r"C:\msys64\ucrt64\bin\gcc.exe")
    for c in candidates:
        if c and Path(c).exists():
            return str(c)
    return None


def copy_tree(src, dst):
    for root, dirs, files in os.walk(src):
        rel = os.path.relpath(root, src)
        if rel.startswith(".git") or f"{os.sep}.git" in rel:
            continue
        target_dir = dst if rel == "." else dst / rel
        target_dir.mkdir(parents=True, exist_ok=True)
        for f in files:
            if f in SKIP_NAMES or f.endswith(".md") or f.endswith(".diff") or f.endswith(".json"):
                continue
            shutil.copy2(Path(root) / f, target_dir / f)


def prepare(workspace: Path, submission: Path | None, scratch: Path):
    work = scratch / "work"
    shutil.copytree(workspace, work)
    if submission is not None:
        if not submission.exists():
            raise SystemExit(f"submission path does not exist: {submission}")
        copy_tree(submission, work)
    for rel in PROTECTED:
        src = workspace / rel
        if src.exists():
            shutil.copy2(src, work / rel)
    for rel_src, rel_dst in HIDDEN_TESTS:
        src = HERE / "hidden_tests" / rel_src
        dst = work / rel_dst
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(src, dst)
    return work


def parse_go_test_json(stdout: str):
    results = {}
    pkg_fail = set()
    for line in stdout.splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            ev = json.loads(line)
        except Exception:
            continue
        action = ev.get("Action")
        test = ev.get("Test")
        pkg = ev.get("Package", "")
        if test:
            if action in ("pass", "fail", "skip"):
                results[test] = action
        elif action == "fail":
            pkg_fail.add(pkg)
    return results, pkg_fail


def run_verify(go_bin, gcc_bin, workspace, submission, timeout=240):
    scratch = Path(tempfile.mkdtemp(prefix="stockhold-verify-"))
    started = time.time()
    try:
        work = prepare(workspace, submission, scratch)
        env = dict(os.environ)
        shared_cache = Path(tempfile.gettempdir()) / "stockhold-verify-gocache"
        shared_cache.mkdir(parents=True, exist_ok=True)
        env.update({
            "GOCACHE": str(shared_cache),
            "GOPATH": str(scratch / "gopath"),
            "GOMODCACHE": str(scratch / "gomodcache"),
            "GOTMPDIR": str(scratch / "gotmp"),
            "GOTOOLCHAIN": "local",
            "GO111MODULE": "on",
            "GOFLAGS": "-mod=mod",
            "CGO_ENABLED": "1",
        })
        if gcc_bin:
            env["PATH"] = str(Path(gcc_bin).parent) + os.pathsep + env.get("PATH", "")
            env["CC"] = gcc_bin
        for d in ("gocache", "gopath", "gomodcache", "gotmp"):
            (scratch / d).mkdir(parents=True, exist_ok=True)
        vet_code, vet_out, vet_err, _ = run_cmd([go_bin, "vet", "./..."], work, env, timeout)
        vet_ok = vet_code == 0
        race_flags = ["-race"] if gcc_bin else []
        test_code, test_out, test_err, test_secs = run_cmd([go_bin, "test"] + race_flags + ["-count=1", "-json", "./..."], work, env, timeout)
        results, pkg_fail = parse_go_test_json(test_out)
        hidden = {t: results.get(t, "missing") for t in HIDDEN_ALL}
        public = {t: results.get(t, "missing") for t in PUBLIC_ALL}
        hidden_passed = sum(1 for v in hidden.values() if v == "pass")
        public_passed = sum(1 for v in public.values() if v == "pass")
        build_failed = bool(pkg_fail) and not results
        race_detected = "DATA RACE" in test_out or "DATA RACE" in test_err
        blocking_ok = vet_ok and hidden_passed == len(HIDDEN_ALL) and public_passed == len(PUBLIC_ALL) and not build_failed
        passed = blocking_ok
        score = round(100.0 * hidden_passed / len(HIDDEN_ALL), 1)
        if not vet_ok or not public_passed == len(PUBLIC_ALL):
            score = min(score, 50.0)
        return {
            "pass": passed,
            "score": score,
            "vet_ok": vet_ok,
            "vet_output": (vet_out + vet_err).strip()[:2000] if not vet_ok else "",
            "build_failed": build_failed,
            "race_enabled": bool(gcc_bin),
            "race_detected": race_detected,
            "hidden_passed": hidden_passed,
            "hidden_total": len(HIDDEN_ALL),
            "public_passed": public_passed,
            "public_total": len(PUBLIC_ALL),
            "hidden": hidden,
            "public": public,
            "failed_tests": sorted([t for t, v in {**hidden, **public}.items() if v != "pass"]),
            "test_exit_code": test_code,
            "test_seconds": round(test_secs, 1),
            "total_seconds": round(time.time() - started, 1),
            "error_tail": (test_err or "").strip()[-800:],
        }
    finally:
        shutil.rmtree(scratch, ignore_errors=True)


def run_cmd(cmd, cwd, env, timeout):
    t0 = time.time()
    try:
        p = subprocess.run(cmd, cwd=str(cwd), env=env, capture_output=True, text=True,
                           encoding="utf-8", errors="replace", timeout=timeout)
        return p.returncode, p.stdout, p.stderr, time.time() - t0
    except subprocess.TimeoutExpired as e:
        out = e.stdout.decode("utf-8", "replace") if isinstance(e.stdout, bytes) else (e.stdout or "")
        err = e.stderr.decode("utf-8", "replace") if isinstance(e.stderr, bytes) else (e.stderr or "")
        return 124, out, err, time.time() - t0


def print_summary(label, res):
    print(f"== {label}: {'PASS' if res['pass'] else 'FAIL'} | hidden {res['hidden_passed']}/{res['hidden_total']} | public {res['public_passed']}/{res['public_total']} | vet {'ok' if res['vet_ok'] else 'FAIL'} | race {'on' if res.get('race_enabled') else 'off'} | score {res['score']} | {res['total_seconds']}s")
    if res["failed_tests"]:
        print("   failed:", ", ".join(res["failed_tests"][:24]))
    if res["race_detected"]:
        print("   data race detected under -race")
    if res["vet_output"]:
        print("   vet:", res["vet_output"][:400])


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--workspace", default=str(HERE.parent / "workspace"))
    ap.add_argument("--submission", default=str(HERE.parent / "solution"))
    ap.add_argument("--go", default=None)
    ap.add_argument("--gcc", default=None)
    ap.add_argument("--out", default=None)
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args()
    go_bin = find_go(args.go)
    gcc_bin = find_gcc(args.gcc)
    print(f"go: {go_bin}")
    print(f"gcc: {gcc_bin or 'not found (-race disabled)'}")
    if args.self_test:
        cases = [
            ("initial workspace (expect FAIL)", HERE.parent / "workspace", None, False),
            ("reference solution (expect PASS)", HERE.parent / "workspace", HERE.parent / "solution", True),
            ("partial example (expect FAIL)", HERE.parent / "workspace", HERE / "partial_example", False),
        ]
        all_ok = True
        report = {}
        for label, ws, sub, expect in cases:
            res = run_verify(go_bin, gcc_bin, ws, sub)
            print_summary(label, res)
            report[label] = res
            if res["pass"] != expect:
                all_ok = False
                print(f"   !! expectation not met: expected {'PASS' if expect else 'FAIL'}")
        if args.out:
            Path(args.out).write_text(json.dumps(report, indent=1, ensure_ascii=False), encoding="utf-8")
        print("SELF_TEST", "OK" if all_ok else "FAILED")
        sys.exit(0 if all_ok else 1)
    res = run_verify(go_bin, gcc_bin, Path(args.workspace), Path(args.submission) if args.submission else None)
    print_summary("submission", res)
    if args.out:
        Path(args.out).write_text(json.dumps(res, indent=1, ensure_ascii=False), encoding="utf-8")
    sys.exit(0 if res["pass"] else 1)


if __name__ == "__main__":
    main()
