"""Mirror the validation report's summary table into the repository README."""
import os
from pathlib import Path
import re
import stat
from tempfile import NamedTemporaryFile

START = "<!-- VALIDATION_SUMMARY_START -->"
END = "<!-- VALIDATION_SUMMARY_END -->"


def sync_readme(report: Path, *, check: bool = False) -> None:
    """Sync only repository reports. Leave standalone exports alone."""
    report = report.resolve()
    folder = report.parent
    if folder.name != "validation" or folder.parent.name != "docs":
        return
    readme = folder.parent.parent / "README.md"
    if readme.is_symlink():
        raise ValueError("Refusing to replace a symlinked README")

    source = report.read_bytes()
    sections = re.split(r"(?m)^## 1\. Summary[ \t]*\r?$", source.decode("utf-8"))
    if len(sections) != 2:
        raise ValueError("Expected one '## 1. Summary' heading")
    lines = sections[1].strip().splitlines()
    table = []
    for line in lines:
        if not line.strip():
            break
        if not re.fullmatch(r"\|[^|]+\|[^|]+\|[ \t]*", line):
            raise ValueError("Expected a two-column summary table")
        table.append(line.rstrip())
    if (len(table) < 3 or table[0].replace(" ", "") != "|Evidence|Result|"
            or not re.fullmatch(r"\|:?-{3,}:?\|:?-{3,}:?\|", table[1].replace(" ", ""))
            or any(not cell.strip() for row in table[2:] for cell in row.split("|")[1:3])):
        raise ValueError("Invalid Evidence / Result summary table")

    original = readme.read_bytes()
    text = original.decode("utf-8")
    if text.count(START) != 1 or text.count(END) != 1:
        raise ValueError("Expected one pair of README validation markers")
    block = re.search(r"(?ms)^" + re.escape(START) + r"(\r?\n).*?^" + re.escape(END) + r"(?=\r?$)", text)
    if not block or any(START in row or END in row for row in table):
        raise ValueError("Invalid README validation markers")
    replacement = block[1].join([START, "", *table, "", END])
    updated = (text[:block.start()] + replacement + text[block.end():]).encode("utf-8")
    if updated == original:
        return
    if check:
        raise ValueError("README validation summary is out of date")

    temp = None
    try:
        with NamedTemporaryFile(dir=readme.parent, delete=False) as output:
            temp = Path(output.name)
            output.write(updated)
        temp.chmod(stat.S_IMODE(readme.stat().st_mode))
        if readme.read_bytes() != original or report.read_bytes() != source:
            raise ValueError("README or report changed during sync. Retry.")
        os.replace(temp, readme)
        print(f"Updated {readme}")
    finally:
        if temp is not None:
            temp.unlink(missing_ok=True)


if __name__ == "__main__":
    sync_readme(Path("docs/validation/Production Performance and Validation Report.md"))
