"""Summarize matched RK-Agent evaluation runs from their JSONL files."""
import argparse
import json
import statistics
from pathlib import Path


def read_run(path):
    rows = {}
    for line in path.read_text().splitlines():
        row = json.loads(line)
        key = (row["case"], row["attempt"])
        if key in rows:
            raise ValueError(f"{path} 有重复用例 {key}")
        rows[key] = row
    if not rows:
        raise ValueError(f"{path} 没有评测记录")
    return rows


def cell(rows):
    passed = [row["seconds"] for row in rows if row["passed"]]
    median = f"{statistics.median(passed):.2f}s" if passed else "—"
    return f"{len(passed)}/{len(rows)} · {median}"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("runs", nargs="+", metavar="JSONL", type=Path)
    args = parser.parse_args()
    try:
        runs = [read_run(path) for path in args.runs]
        if any(run.keys() != runs[0].keys() for run in runs[1:]):
            raise ValueError("各文件需要使用相同用例和重复次数")
    except (OSError, ValueError, KeyError, TypeError) as exc:
        parser.error(str(exc))
    labels = [next(iter(run.values())).get("label", path.stem) for run, path in zip(runs, args.runs)]
    print("| 用例 | " + " | ".join(label.replace("|", "/") for label in labels) + " |")
    print("|" + " --- |" * (len(labels) + 1))
    for case in dict.fromkeys(key[0] for key in runs[0]):
        results = [cell([row for key, row in run.items() if key[0] == case]) for run in runs]
        print("| " + " | ".join([case, *results]) + " |")
    print("| " + " | ".join(["合计", *[cell(list(run.values())) for run in runs]]) + " |")
    for label, run in zip(labels, runs):
        for (case, attempt), row in run.items():
            if row["passed"]:
                continue
            steps = ", ".join(f"{name}={state}" for name, state in row.get("steps", {}).items())
            checks = ", ".join(name for name, value in row.get("checks", {}).items() if not value)
            print(f"- {label} / {case} #{attempt}: {steps or row.get('failure', '')}. {checks}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
