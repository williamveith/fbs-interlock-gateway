"""Rebuild the validation summary from its text log."""
import argparse
from collections import Counter, defaultdict
import os
from pathlib import Path
import re
import sys
import tempfile

from sync_readme import sync_readme
from update_fuzz_report import atomic_replace, table

ROOT = Path(__file__).resolve().parents[2]
DOCS = ROOT / "docs/validation"
BEGIN = "<!-- BEGIN GENERATED MUTATION RESULTS -->"
END = "<!-- END GENERATED MUTATION RESULTS -->"
LABELS = ("Killed", "Lived", "Not covered", "Timed out", "Run timed out",
          "Not viable", "Skipped", "Errored")
ROW = re.compile(r"^ *(.*?) +([A-Z_]+) at ([\w./-]+\.go):(\d+):(\d+)")
SCORE = r"(\d+\.\d+)% \((\d+)/(\d+)\)"


def field(log, pattern):
    matches = list(re.finditer("^" + pattern + "$", log, re.M))
    if len(matches) != 1:
        raise ValueError(f"expected one Gremlins record matching {pattern}")
    return matches[0].groups()


def parse(log):
    log = re.sub(r"\x1b\[[0-9;]*m", "", log).replace("\r", "")
    duration, = field(log, r"Mutation testing completed in ([0-9a-z .µ]+)")
    totals = {}
    for labels in (LABELS[:3], LABELS[3:]):
        values = field(log, ", ".join(label + r": (\d+)" for label in labels))
        totals.update(zip(labels, map(int, values)))

    survivors = []
    packages = defaultdict(Counter)
    operators = defaultdict(Counter)
    for line in log.splitlines():
        match = ROW.match(line)
        if match:
            verdict, operator, path, line_no, column = match.groups()
            if verdict == "LIVED":
                survivors.append([f"`{path}:{line_no}:{column}`", f"`{operator}`"])
            label = verdict.capitalize()
            if label not in totals:
                raise ValueError(f"unknown verdict: {verdict}")
            packages[str(Path(path).parent)][label] += 1
            operators[operator][label] += 1
    if not packages or any(sum(p[key] for p in packages.values()) != count
                           for key, count in totals.items()):
        raise ValueError("mutation details disagree with Gremlins totals")

    summary = {}
    for metric in ("Test efficacy", "Mutator coverage"):
        percent, n, d = field(log, metric + ": " + SCORE)
        if not 0 <= int(n) <= int(d) or not int(d) or abs(float(percent) - 100 * int(n) / int(d)) > 0.00501:
            raise ValueError(f"invalid {metric}")
        summary["Mutation test efficacy" if metric == "Test efficacy" else metric] = f"{n} / {d} ({percent}%)"

    rows = [["Duration", duration], ["Packages", len(packages)]]
    metadata = re.search(r"^mutation_started=([0-9TZ:-]+)(?: commit=([a-f0-9]+|unknown))?$", log, re.M)
    if metadata:
        rows.append(["Started (UTC)", metadata[1]])
        if metadata[2]:  # Original Python runner
            rows.append(["Commit", metadata[2]])
        else:
            version, commit, date = field(log, r"\S+ version=([^|\s]+) commit=([^|\s]+) date=([^|\s]+)")
            finished, status = field(log, r"mutation_finished=([0-9TZ:-]+) exit_status=(\d+)")
            if status != "0":
                raise ValueError("mutation command failed")
            rows.extend([["Finished (UTC)", finished], ["Exit status", status],
                         ["Version", version], ["Commit", commit], ["Commit date", date]])
            go = re.search(r"^go version ([^|\n]+)$", log, re.M)
            if go:
                rows.append(["Go version", go[1]])
    rows.extend(summary.items())
    rows.extend(totals.items())
    sections = ["### 4.1 Mutation testing results", table(["Metric", "Result"], rows, (1,))]
    for title, groups, name in (("4.2 Results by package", packages, "Package"),
                                ("4.3 Results by mutation operator", operators, "Operator")):
        columns = list(LABELS[:3]) + [k for k in LABELS[3:] if totals[k]]
        detail = [[f"`{key}`", *(counts[k] for k in columns)]
                  for key, counts in sorted(groups.items())]
        detail.append(["**Total**", *(totals[k] for k in columns)])
        sections.extend(["### " + title, table([name] + columns, detail, range(1, len(columns)+1))])
    sections.append("### 4.4 Surviving mutations")
    sections.append(table(["Source (file:line:column)", "Operator"], sorted(survivors))
                    if survivors else "No mutations survived.")
    return summary, "\n\n".join(sections)


def update(original, log):
    summary, body = parse(log)
    newline = "\r\n" if "\r\n" in original else "\n"
    text = original.replace("\r\n", "\n")
    if text.count(BEGIN) != 1 or text.count(END) != 1 or text.index(END) < text.index(BEGIN):
        raise ValueError("invalid mutation markers")
    before, after = text.split(BEGIN)
    for key, value in summary.items():
        before, count = re.subn(r"^\| " + key + r" \| [^|\n]* \|$", f"| {key} | {value} |", before, flags=re.M)
        if count != 1:
            raise ValueError(f"expected one summary row for {key}")
    return (before + BEGIN + "\n\n" + body + "\n\n" + END + after.split(END)[1]).replace("\n", newline)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--log", type=Path, default=DOCS / "logs/logs-mutation.log")
    parser.add_argument("--report", type=Path, default=DOCS / "Production Performance and Validation Report.md")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--check", action="store_true")
    mode.add_argument("--publish", type=Path, help="validate and save a staged log")
    args = parser.parse_args()
    log = (args.publish or args.log).read_text(encoding="utf-8")
    original = args.report.read_bytes()
    result = update(original.decode(), log).encode()
    if args.check and result != original:
        raise ValueError("mutation report is out of date")
    if args.publish:
        args.log.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=args.log.parent) as tmp:
            staged = Path(tmp) / args.log.name
            staged.write_text(log, encoding="utf-8")
            os.replace(staged, args.log)
    if result != original:
        atomic_replace(args.report, original, result)
    sync_readme(args.report, check=args.check)
    print(f"Mutation results synchronized with {args.report}")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError) as error:
        sys.exit(f"Mutation report: {error}")
