#!/usr/bin/env python3
"""Regenerate the fuzzing report and three fuzz summary rows from a Go fuzz log.

Run from the repository root, or pass --log and --report explicitly. The first
run recognizes the existing report's section 3 and installs generation markers.
Subsequent runs replace only that marked section and the three fuzz summary
rows. Production sections are preserved byte-for-byte. The transcript is the
source of truth; failed or unfinished campaigns are not reported as passes.
No third-party packages are required.
"""
from __future__ import annotations

import argparse
from collections import defaultdict
from dataclasses import dataclass, field
from decimal import Decimal
import math
import os
from pathlib import Path
from sync_readme import sync_readme
import re
import shlex
import stat
import sys
import tempfile
from urllib.parse import quote


LOG = Path("docs/validation/logs/logs-fuzzing.log")
REPORT = Path("docs/validation/Production Performance and Validation Report.md")
BEGIN = "<!-- BEGIN GENERATED FUZZ RESULTS -->"
END = "<!-- END GENERATED FUZZ RESULTS -->"

TOKEN = r"[A-Za-z0-9._+/-]+"
STAMP = r"(?:\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)|unknown)"
VERSION_LINE = re.compile(
    rf"fbs-interlock-gateway version=({TOKEN}) commit=({TOKEN}) date=({STAMP})"
)
START_LINE = re.compile(
    rf"fuzz_started=({STAMP}) fuzztime=({TOKEN}) workers=([1-9]\d*)"
)
GO_LINE = re.compile(rf"go version ({TOKEN}) ([A-Za-z0-9_]+/[A-Za-z0-9_]+)")
FINISH_LINE = re.compile(rf"fuzz_finished=({STAMP}) exit_status=(\d+)")
BASELINE = re.compile(r"fuzz: elapsed: \S+, gathering baseline coverage: (\d+)/(\d+) completed(?:,.*)?")
PROGRESS = re.compile(
    r"fuzz: elapsed: \S+, execs: (\d+) \(\d+/sec\), new interesting: (\d+) \(total: (\d+)\)"
)
PKG_OK = re.compile(r"ok\s+(\S+)\s+(\d+(?:\.\d+)?)s(?:\s+.*)?")
PKG_FAIL = re.compile(r"FAIL\s+(\S+)(?:\s+(.*))?")
GO_PACKAGE = re.compile(r"\./([A-Za-z0-9_./-]+)")
FUZZ_TARGET = re.compile(r"Fuzz[A-Za-z0-9_]+")
GO_TIME = re.compile(r"(?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+")


@dataclass
class Target:
    package: str
    name: str
    fuzztime: str | None
    workers: int | None
    baseline: int | None = None
    baseline_complete: bool = False
    progress: tuple[int, int, int] | None = None
    passed: bool = False
    package_ok: bool = False
    failed: bool = False
    duration: Decimal | None = None

    @property
    def result(self) -> str:
        if self.failed:
            return "FAIL"
        if self.passed and self.package_ok and self.baseline_complete and self.progress is not None:
            return "PASS"
        return "INCOMPLETE"


@dataclass
class Campaign:
    version: str = "Not recorded"
    commit: str = "Not recorded"
    commit_date: str = "Not recorded"
    started: str = "Not recorded"
    finished: str = "Not recorded"
    go_version: str = "Not recorded"
    platform: str = "Not recorded"
    fuzztime: str | None = None
    workers: int | None = None
    exit_status: int | None = None
    targets: list[Target] = field(default_factory=list)

    @property
    def status(self) -> str:
        if self.exit_status is not None and self.exit_status != 0:
            return f"FAILED (exit {self.exit_status})"
        if any(t.result == "FAIL" for t in self.targets):
            return "FAILED"
        if self.exit_status is None:
            return "INCOMPLETE" if any(t.result == "INCOMPLETE" for t in self.targets) else "UNVERIFIED (no completion marker)"
        if not self.targets or any(t.result != "PASS" for t in self.targets):
            return "INCOMPLETE (inconsistent completion marker)"
        return "PASS"


def parse_command(line: str) -> Target:
    try:
        args = shlex.split(line)
    except ValueError:
        raise ValueError("malformed go test command") from None
    if len(args) < 4 or args[:2] != ["go", "test"]:
        raise ValueError("unexpected go test command")
    pkg = GO_PACKAGE.fullmatch(args[2])
    if not pkg or any(p in ("", ".", "..") for p in pkg[1].split("/")):
        raise ValueError("unsupported Go test package path")
    opts = {}
    for arg in args[3:]:
        if arg.startswith("-") and "=" in arg:
            k, v = arg.split("=", 1)
            if k in opts:
                raise ValueError("duplicate go test option")
            opts[k] = v
    name = opts.get("-fuzz")
    if not name or not FUZZ_TARGET.fullmatch(name):
        raise ValueError("missing or unsupported exact fuzz target")
    fuzztime = opts.get("-fuzztime")
    workers = opts.get("-parallel")
    if fuzztime and not GO_TIME.fullmatch(fuzztime):
        raise ValueError("unsupported fuzz duration")
    if workers and not re.fullmatch(r"[1-9]\d*", workers):
        raise ValueError("invalid worker count")
    return Target(pkg[1], name, fuzztime, int(workers) if workers else None)


def same_package(current: Target, module_path: str) -> bool:
    return module_path == current.package or module_path.endswith("/" + current.package)


def parse_log(log: str) -> Campaign:
    c = Campaign()
    target: Target | None = None
    metadata = set()
    seen = set()
    footer = False
    for lineno, line in enumerate(log.splitlines(), 1):
        try:
            for label, pattern in (
                ("version", VERSION_LINE), ("started", START_LINE),
                ("go", GO_LINE), ("finished", FINISH_LINE),
            ):
                prefix = {"version": "fbs-interlock-gateway version=",
                          "started": "fuzz_started=", "go": "go version ",
                          "finished": "fuzz_finished="}[label]
                if not line.startswith(prefix):
                    continue
                m = pattern.fullmatch(line)
                if not m or label in metadata or (label != "finished" and target is not None):
                    raise ValueError(f"malformed or misplaced {label} metadata")
                metadata.add(label)
                if label == "version":
                    c.version, c.commit, c.commit_date = m.groups()
                elif label == "started":
                    c.started, c.fuzztime, workers = m.groups()
                    c.workers = int(workers)
                elif label == "go":
                    c.go_version, c.platform = m.groups()
                else:
                    c.finished, status = m.groups()
                    c.exit_status, footer = int(status), True
                break
            else:
                if footer and line.strip():
                    raise ValueError("unexpected content after campaign completion")
                if line.startswith("go test "):
                    target = parse_command(line)
                    key = (target.package, target.name)
                    if key in seen:
                        raise ValueError("duplicate target in one campaign")
                    seen.add(key)
                    if c.fuzztime and target.fuzztime != c.fuzztime:
                        raise ValueError("target fuzz time differs from campaign header")
                    if c.workers is not None and target.workers != c.workers:
                        raise ValueError("target worker count differs from campaign header")
                    c.targets.append(target)
                elif target is not None:
                    if m := BASELINE.fullmatch(line):
                        done, total = map(int, m.groups())
                        if done > total or (target.baseline is not None and target.baseline != total):
                            raise ValueError("invalid or inconsistent baseline counter")
                        target.baseline = total
                        target.baseline_complete |= done == total
                    elif m := PROGRESS.fullmatch(line):
                        values = tuple(map(int, m.groups()))
                        if target.progress is not None and any(x < y for x, y in zip(values, target.progress)):
                            raise ValueError("fuzz progress counters decreased")
                        target.progress = values
                    elif line.startswith("fuzz:") and ("execs:" in line or "gathering baseline coverage:" in line):
                        raise ValueError("unrecognized fuzz progress format")
                    elif line == "PASS":
                        target.passed = True
                    elif m := PKG_OK.fullmatch(line):
                        if not same_package(target, m[1]):
                            raise ValueError("Go test result does not match its package")
                        target.package_ok = True
                        target.duration = Decimal(m[2])
                    elif line == "FAIL" or line.startswith(("--- FAIL:", "panic:", "fatal error:")):
                        target.failed = True
                    elif m := PKG_FAIL.fullmatch(line):
                        if not same_package(target, m[1]):
                            raise ValueError("Go test failure does not match its package")
                        target.failed = True
                        if m[2] and (duration := re.match(r"(\d+(?:\.\d+)?)s\b", m[2])):
                            target.duration = Decimal(duration[1])
                    # Do not publish arbitrary diagnostics or fuzz-generated input.
                elif line.strip() and not metadata:
                    raise ValueError("unrecognized log before first test command")
        except ValueError as exc:
            raise ValueError(f"log line {lineno}: {exc}") from None
    if not c.targets and not metadata:
        raise ValueError("log is empty or contains no recognizable fuzzing evidence")
    return c


def fmt(n: int | None) -> str:
    return f"{n:,}" if n is not None else "—"


def stats(targets: list[Target]) -> dict:
    return {
        "passed": sum(t.result == "PASS" for t in targets),
        "failed": sum(t.result == "FAIL" for t in targets),
        "incomplete": sum(t.result == "INCOMPLETE" for t in targets),
        "execs": sum(t.progress[0] for t in targets if t.progress is not None),
        "new": sum(t.progress[1] for t in targets if t.progress is not None),
        "final": sum(t.progress[2] for t in targets if t.progress is not None),
        "baseline": sum(t.baseline for t in targets if t.baseline is not None),
        "reported": sum(t.progress is not None for t in targets),
        "baselines": sum(t.baseline is not None for t in targets),
        "duration": sum((t.duration for t in targets if t.duration is not None), Decimal(0)),
        "durations": sum(t.duration is not None for t in targets),
    }


def table(headers, rows, numeric=()) -> str:
    return ("| " + " | ".join(headers) + " |\n| "
            + " | ".join("---:" if i in numeric else "---" for i in range(len(headers))) + " |\n"
            + "\n".join("| " + " | ".join(map(str, row)) + " |" for row in rows))


def elapsed(seconds: Decimal) -> str:
    mins, secs = divmod(seconds, Decimal(60))
    return f"{int(mins)} min {secs:.3f} s" if mins else f"{secs:.3f} s"


def parameter_value(header, values) -> str:
    if header is not None:
        return str(header)
    unique = {str(x) for x in values if x is not None}
    return next(iter(unique)) if len(unique) == 1 else "Mixed or not recorded"


def render(c: Campaign, source: str) -> str:
    s = stats(c.targets)
    groups = defaultdict(list)
    for t in c.targets:
        groups[t.package].append(t)
    duration_text = (
        f"{elapsed(s['duration'])} ({s['durations']}/{len(c.targets)} target durations reported)"
        if s["durations"] else "Not recorded"
    )
    note = ("The terminal campaign marker reports successful completion."
            if c.status == "PASS" else
            "**This campaign is not verified as a complete passing run.** "
            "Results below describe only the recorded targets and counters.")
    sections = [
        "### 3.1 Fuzzing campaign record",
        f"**Complete source transcript:** {source}",
        table(["Metadata", "Value"], [
            ["Build", f"`{c.version}`"],
            ["Commit", f"`{c.commit}`"],
            ["Git commit date", c.commit_date],
            ["Fuzz started (UTC)", c.started],
            ["Fuzz finished (UTC)", c.finished],
            ["Go version", c.go_version],
            ["OS / architecture", c.platform],
            ["Configured fuzz time", parameter_value(c.fuzztime, (t.fuzztime for t in c.targets))],
            ["Configured workers per target", parameter_value(c.workers, (t.workers for t in c.targets))],
            ["Campaign outcome", f"**{c.status}**"],
        ]),
        table(["Campaign metric", "Result"], [
            ["Packages represented", len(groups)],
            ["Passed / recorded targets", f"**{s['passed']} / {len(c.targets)}**"],
            ["Failed targets", s["failed"]],
            ["Incomplete targets", s["incomplete"]],
            ["Reported executions", f"**{fmt(s['execs'])}**" if s["reported"] else "Not recorded"],
            ["New interesting inputs", fmt(s["new"]) if s["reported"] else "Not recorded"],
            ["Baseline corpus entries (sum)", fmt(s["baseline"]) if s["baselines"] else "Not recorded"],
            ["Final reported corpus entries (sum)", fmt(s["final"]) if s["reported"] else "Not recorded"],
            ["Targets with progress counters", f"{s['reported']} / {len(c.targets)}"],
            ["Sum of package test durations", duration_text],
        ]),
        note + " Counts are the final reported counters per target, not unique inputs or coverage percentages. "
        "The duration sum is not an independently measured campaign wall time. "
        "A dirty build identifier includes local tracked changes that the commit alone does not identify.",
        "### 3.2 Fuzzing results by package",
    ]
    group_rows = []
    for name, targets in groups.items():
        v = stats(targets)
        group_rows.append([f"`{name}`", f"{v['passed']} / {len(targets)}",
                           v["failed"], v["incomplete"],
                           fmt(v["execs"]) if v["reported"] else "—",
                           fmt(v["new"]) if v["reported"] else "—"])
    group_rows.append(["**Total**", f"**{s['passed']} / {len(c.targets)}**", s["failed"],
                       s["incomplete"], f"**{fmt(s['execs'])}**" if s["reported"] else "—",
                       fmt(s["new"]) if s["reported"] else "—"])
    sections.append(table(["Package", "Passed / recorded", "Failed", "Incomplete",
                           "Executions", "New interesting"], group_rows, (1, 2, 3, 4, 5)))
    if groups and s["reported"]:
        vals = [stats(ts)["execs"] / 1e6 for ts in groups.values()]
        ceiling = max(1, math.ceil(max(vals) * 1.05))
        labels = ", ".join(f'"{p.removeprefix("internal/")}"' for p in groups)
        sections.append(
            '```mermaid\nxychart-beta\n    title "Reported fuzz executions by package"\n'
            f"    x-axis [{labels}]\n"
            f'    y-axis "Executions (millions)" 0 --> {ceiling}\n'
            f"    bar [{', '.join(f'{x:.3f}' for x in vals)}]\n```"
        )
    sections.extend([
        "Execution volume depends on target cost and target count; it is not a package quality ranking.",
        "### 3.3 Fuzzing results by target",
        table(["Package", "Fuzz target", "Baseline corpus", "Executions", "New interesting",
               "Final reported corpus", "Test duration", "Result"],
              [[f"`{t.package}`", f"`{t.name}`", fmt(t.baseline),
                fmt(t.progress[0]) if t.progress else "—",
                fmt(t.progress[1]) if t.progress else "—",
                fmt(t.progress[2]) if t.progress else "—",
                f"{t.duration:.3f} s" if t.duration is not None else "—", t.result]
               for t in c.targets], (2, 3, 4, 5, 6)),
        "PASS requires an explicit PASS, a matching successful package result, completed baseline "
        "coverage gathering and a progress counter. FAIL and INCOMPLETE remain distinct. "
        "This section reflects the latest transcript; it does not certify untested behavior.",
    ])
    return "\n\n".join(sections) + "\n"


def update_markdown(original: str, campaign: Campaign, source: str) -> str:
    # Limit replacements to the report's known summary and fuzzing sections.
    headings = [
        ("summary", "## 1. Summary"), ("production", "## 2. Production machine logs"),
        ("fuzz", "## 3. Automated fuzzing logs"),
        ("boundary", "## 4. Automated mutation testing" if "## 4. Automated mutation testing" in original
         else "## 4. Measurement methodology and limitations"),
    ]
    found = {}
    for name, heading in headings:
        matches = list(re.finditer(r"(?m)^" + re.escape(heading) + r"[ \t]*(?=\r?$)", original))
        if len(matches) != 1:
            raise ValueError(f"expected exactly one report heading: {heading}")
        found[name] = matches[0]
    if not (found["summary"].start() < found["production"].start() <
            found["fuzz"].start() < found["boundary"].start()):
        raise ValueError("unexpected report section order")
    newline = "\r\n" if "\r\n" in original else "\n"
    old_fuzz = original[found["fuzz"].end():found["boundary"].start()]
    if BEGIN in old_fuzz or END in old_fuzz:
        if old_fuzz.count(BEGIN) != 1 or old_fuzz.count(END) != 1 or old_fuzz.index(BEGIN) > old_fuzz.index(END):
            raise ValueError("invalid generated fuzz section markers")
        # Keep handwritten text outside generation markers, if present.
        a = old_fuzz.index(BEGIN) + len(BEGIN)
        b = old_fuzz.index(END)
        new_fuzz = old_fuzz[:a] + newline + newline + render(campaign, source).replace("\n", newline) + newline + old_fuzz[b:]
    else:
        new_fuzz = (newline + newline + BEGIN + newline + newline
                    + render(campaign, source).replace("\n", newline) + newline
                    + END + newline + newline)
    updated = original[:found["fuzz"].end()] + new_fuzz + original[found["boundary"].start():]
    s = stats(campaign.targets)
    summary = updated[found["summary"].end():found["production"].start()]
    rows = {
        "Fuzz targets passed": f"{s['passed']} / {len(campaign.targets)} ({campaign.status})",
        "Reported fuzz executions": fmt(s["execs"]) if s["reported"] else "Not recorded",
        "New interesting fuzz inputs": fmt(s["new"]) if s["reported"] else "Not recorded",
    }
    for key, value in rows.items():
        pattern = r"(?m)^\|[ \t]*" + re.escape(key) + r"[ \t]*\|[^\r\n]*\|[ \t]*(?=\r?$)"
        summary, count = re.subn(pattern, f"| {key} | {value} |", summary)
        if count != 1:
            raise ValueError(f"expected exactly one fuzz summary row: {key}")
    return updated[:found["summary"].end()] + summary + updated[found["production"].start():]


def atomic_replace(path: Path, expected: bytes, content: bytes) -> None:
    # Refuse to replace a symlink or discard an intervening report edit.
    if path.is_symlink():
        raise ValueError("report must not be a symbolic link")
    mode = stat.S_IMODE(path.stat().st_mode)
    tmp = None
    try:
        with tempfile.NamedTemporaryFile(dir=path.parent, prefix=".fuzz-report-",
                                         suffix=".tmp", delete=False) as out:
            tmp = Path(out.name)
            out.write(content)
            out.flush()
            os.fsync(out.fileno())
        os.chmod(tmp, mode)
        if path.is_symlink() or path.read_bytes() != expected:
            raise ValueError("report changed during generation; rerun")
        os.replace(tmp, path)
    finally:
        if tmp is not None:
            tmp.unlink(missing_ok=True)


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--log", type=Path, default=LOG)
    p.add_argument("--report", type=Path, default=REPORT)
    p.add_argument("--check", action="store_true", help="check whether report is current without writing")
    args = p.parse_args()
    try:
        if args.log.resolve() == args.report.resolve():
            raise ValueError("log and report must be different files")
        if args.report.is_symlink():
            raise ValueError("report must not be a symbolic link")
        original = args.report.read_bytes()
        c = parse_log(args.log.read_text(encoding="utf-8"))
        rel = os.path.relpath(args.log.resolve(), args.report.parent.resolve()).replace(os.sep, "/")
        label = args.log.name if re.fullmatch(r"[A-Za-z0-9_.-]+", args.log.name) else "Fuzzing log"
        source = f"[{label}]({quote(rel, safe='/.-_')})"
        content = update_markdown(original.decode("utf-8"), c, source).encode("utf-8")
        if args.check:
            if content != original:
                print("Fuzzing report is out of date.", file=sys.stderr)
                return 1
            sync_readme(args.report, check=True)
            print(f"Fuzzing report is current. Campaign: {c.status}")
            return 0
        if content != original:
            atomic_replace(args.report, original, content)
            print(f"Updated {args.report}. Campaign: {c.status}")
        else:
            print(f"No changes needed. Campaign: {c.status}")
        sync_readme(args.report)
        return 0
    except (OSError, UnicodeError, ValueError) as exc:
        print(f"Cannot update fuzzing report: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
