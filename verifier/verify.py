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
import re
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
    "TestHidden_ConcurrentSameKeyCreatesOnce",
    "TestHidden_ConcurrentTerminalTransitions",
    "TestHidden_ExpiryExactBoundary",
    "TestHidden_UsesInjectedClockNotWallClock",
    "TestHidden_SetStockBelowHeldConflicts",
    "TestHidden_TerminalStateGuards",
    "TestHidden_ReleaseOverdueHeldAllowed",
]
HIDDEN_HTTPAPI = [
    "TestHiddenHTTP_ReserveReplayAndMismatch",
    "TestHiddenHTTP_ExpiredConfirmIsGone",
    "TestHiddenHTTP_ReleaseTwiceConflict",
    "TestHiddenHTTP_ValidationAndNotFound",
    "TestHiddenHTTP_ConcurrentNoOversell",
    "TestHiddenHTTP_MetricsEndpoint",
    "TestHiddenHTTP_ReleaseConfirmedConflict",
    "TestHiddenHTTP_ConcurrentSameKey",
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


def _clean_patch_path(raw: str) -> str:
    p = raw.strip().split("\t", 1)[0].strip()
    if len(p) >= 2 and p[0] == '"' and p[-1] == '"':
        p = p[1:-1]
    if p == "/dev/null":
        return "/dev/null"
    if p.startswith("a/") or p.startswith("b/"):
        p = p[2:]
    p = p.replace("\\", "/")
    while p.startswith("./"):
        p = p[2:]
    if p.startswith("/") or (len(p) > 1 and p[1] == ":"):
        raise SystemExit(f"absolute path in patch: {raw!r}")
    parts = [seg for seg in p.split("/") if seg not in ("", ".")]
    if not parts or any(seg == ".." for seg in parts):
        raise SystemExit(f"unsafe path in patch: {raw!r}")
    return "/".join(parts)


def apply_patch(work: Path, patch_path: Path) -> int:
    """Apply a unified diff (git-style a/ b/ prefixes allowed) to work in place."""
    lines = patch_path.read_text(encoding="utf-8", errors="replace").splitlines(keepends=True)
    i = 0
    files_applied = 0
    while i < len(lines):
        line = lines[i]
        if not line.startswith("--- "):
            i += 1
            continue
        old_path = _clean_patch_path(line[4:])
        if i + 1 >= len(lines) or not lines[i + 1].startswith("+++ "):
            raise SystemExit(f"malformed patch near line {i + 1}: missing +++ header")
        new_path = _clean_patch_path(lines[i + 1][4:])
        i += 2
        target = new_path if new_path != "/dev/null" else old_path
        if target == "/dev/null":
            raise SystemExit("malformed patch: both sides are /dev/null")
        dst = work / target
        if old_path == "/dev/null":
            orig = []
        else:
            if not dst.exists():
                raise SystemExit(f"patch target missing: {target}")
            orig = dst.read_text(encoding="utf-8", errors="replace").splitlines(keepends=True)
        out = []
        pos = 0
        hunks = 0
        while i < len(lines) and lines[i].startswith("@@ "):
            m = re.match(r"@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@", lines[i])
            if not m:
                raise SystemExit(f"malformed hunk header: {lines[i]!r}")
            old_start = int(m.group(1))
            old_len = int(m.group(2)) if m.group(2) is not None else 1
            new_len = int(m.group(4)) if m.group(4) is not None else 1
            i += 1
            start_idx = old_start - 1 if old_len > 0 else old_start
            if start_idx < pos or start_idx > len(orig):
                raise SystemExit(f"hunk out of range in {target}")
            out.extend(orig[pos:start_idx])
            pos = start_idx
            seen_old = 0
            seen_new = 0
            while i < len(lines) and (seen_old < old_len or seen_new < new_len):
                l = lines[i]
                if l.startswith("\\ No newline"):
                    i += 1
                    continue
                tag = l[:1]
                body = l[1:]
                if l.rstrip("\r\n") == "":
                    tag, body = " ", ""
                if tag == " ":
                    if pos >= len(orig) or orig[pos].rstrip("\r\n") != body.rstrip("\r\n"):
                        raise SystemExit(f"context mismatch in {target} at old line {pos + 1}")
                    out.append(orig[pos])
                    pos += 1
                    seen_old += 1
                    seen_new += 1
                elif tag == "-":
                    if pos >= len(orig) or orig[pos].rstrip("\r\n") != body.rstrip("\r\n"):
                        raise SystemExit(f"delete mismatch in {target} at old line {pos + 1}")
                    pos += 1
                    seen_old += 1
                elif tag == "+":
                    out.append(body if body.endswith("\n") else body + "\n")
                    seen_new += 1
                else:
                    raise SystemExit(f"unexpected patch line in {target}: {l!r}")
                i += 1
            if seen_old != old_len or seen_new != new_len:
                raise SystemExit(f"hunk length mismatch in {target}")
            hunks += 1
        if hunks == 0:
            raise SystemExit(f"no hunks for {target} in {patch_path}")
        out.extend(orig[pos:])
        if new_path == "/dev/null":
            dst.unlink(missing_ok=True)
        else:
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_text("".join(out), encoding="utf-8", newline="")
        files_applied += 1
    if files_applied == 0:
        raise SystemExit(f"no file hunks found in patch: {patch_path}")
    return files_applied


def prepare(workspace: Path, submission: Path | None, scratch: Path):
    work = scratch / "work"
    shutil.copytree(workspace, work)
    patch_file = None
    if submission is not None:
        if not submission.exists():
            raise SystemExit(f"submission path does not exist: {submission}")
        if submission.is_file():
            patch_file = submission
        else:
            copy_tree(submission, work)
            for name in ("patch.diff", "solution.diff", "changes.diff", "patch.patch"):
                cand = submission / name
                if cand.is_file():
                    patch_file = cand
                    break
    if patch_file is not None:
        apply_patch(work, patch_file)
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
        gofmt_bin = Path(go_bin).with_name("gofmt.exe" if go_bin.lower().endswith(".exe") else "gofmt")
        gofmt_ok = None
        gofmt_output = ""
        if gofmt_bin.exists():
            fmt_code, fmt_out, fmt_err, _ = run_cmd([str(gofmt_bin), "-l", "."], work, env, timeout)
            gofmt_output = (fmt_out + fmt_err).strip()[:1000]
            gofmt_ok = fmt_code == 0 and not fmt_out.strip()
        race_enabled = bool(gcc_bin)
        race_flags = ["-race"] if race_enabled else []
        test_code, test_out, test_err, test_secs = run_cmd([go_bin, "test"] + race_flags + ["-count=1", "-json", "./..."], work, env, timeout)
        results, pkg_fail = parse_go_test_json(test_out)
        hidden = {t: results.get(t, "missing") for t in HIDDEN_ALL}
        public = {t: results.get(t, "missing") for t in PUBLIC_ALL}
        hidden_passed = sum(1 for v in hidden.values() if v == "pass")
        public_passed = sum(1 for v in public.values() if v == "pass")
        build_failed = bool(pkg_fail) and not results
        race_detected = "DATA RACE" in test_out or "DATA RACE" in test_err
        blocking_ok = (
            vet_ok
            and hidden_passed == len(HIDDEN_ALL)
            and public_passed == len(PUBLIC_ALL)
            and not build_failed
            and race_enabled
            and not race_detected
        )
        passed = blocking_ok
        score = round(100.0 * hidden_passed / len(HIDDEN_ALL), 1)
        functional_points = round(60.0 * hidden_passed / len(HIDDEN_ALL), 1)
        if not vet_ok or not public_passed == len(PUBLIC_ALL):
            score = min(score, 50.0)
            functional_points = min(functional_points, 30.0)
        error = ""
        if not race_enabled:
            error = "gcc not found: -race is required to verify B2; install gcc or pass --gcc <path>"
        return {
            "pass": passed,
            "score": score,
            "functional_points": functional_points,
            "error": error,
            "gofmt_ok": gofmt_ok,
            "gofmt_output": gofmt_output,
            "vet_ok": vet_ok,
            "vet_output": (vet_out + vet_err).strip()[:2000] if not vet_ok else "",
            "build_failed": build_failed,
            "race_enabled": race_enabled,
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
    fmt = "ok" if res.get("gofmt_ok") else ("FAIL" if res.get("gofmt_ok") is False else "n/a")
    print(f"== {label}: {'PASS' if res['pass'] else 'FAIL'} | hidden {res['hidden_passed']}/{res['hidden_total']} | public {res['public_passed']}/{res['public_total']} | vet {'ok' if res['vet_ok'] else 'FAIL'} | gofmt {fmt} | race {'on' if res.get('race_enabled') else 'off'} | score {res['score']} | {res['total_seconds']}s")
    if res["failed_tests"]:
        print("   failed:", ", ".join(res["failed_tests"][:24]))
    if res["race_detected"]:
        print("   data race detected under -race")
    if res["vet_output"]:
        print("   vet:", res["vet_output"][:400])
    if res.get("gofmt_output"):
        print("   gofmt:", res["gofmt_output"][:400])
    if res.get("error"):
        print("   error:", res["error"])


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
            ("alternative correct implementation (expect PASS)", HERE.parent / "workspace", HERE / "alt_solution", True),
            ("patch.diff submission (expect PASS)", HERE.parent / "workspace", HERE / "patch_example.diff", True),
            ("tampered protected files (expect FAIL)", HERE.parent / "workspace", HERE / "cheat_examples" / "tamper_protected", False),
            ("wall-clock bypass (expect FAIL)", HERE.parent / "workspace", HERE / "cheat_examples" / "time_now", False),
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
