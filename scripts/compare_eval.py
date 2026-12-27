"""Compare complete RAG evaluations without rerunning models."""
import argparse
import json
import math
from pathlib import Path

from evaluation import summarize


def read_run(directory):
    meta = json.loads((directory / "manifest.json").read_text(encoding="utf-8"))
    # The evaluator writes its manifest before the runner shuts down the stack.
    # Complete rows alone do not prove the run or its cleanup succeeded.
    try:
        env = json.loads((directory / "environment.json").read_text(encoding="utf-8-sig"))
        cleanup = json.loads((directory / "cleanup.json").read_text(encoding="utf-8"))
    except FileNotFoundError as error:
        raise ValueError(f"Missing final run reports: {directory}") from error
    if (env.get("project") != meta["run_id"] or env.get("exit_code") != 0
            or env.get("resource_cleanup") is not True
            or cleanup.get("errors") != [] or cleanup.get("remaining") != []):
        raise ValueError(f"Failed run or incomplete cleanup: {directory}")
    rows = [json.loads(line) for line in (directory / "results.jsonl").read_text(encoding="utf-8").splitlines()]
    ids = [row["id"] for row in rows]
    if (not rows or len(set(ids)) != len(rows) or ids != meta["case_ids"]
            or meta["completed_cases"] != len(rows) or meta["fatal_error"] or meta.get("usage_error")
            or any(row["errors"] or row["status"] not in ("pass", "fail", "manual_review")
                   or "retrieval" not in row or "answer_score" not in row for row in rows)):
        raise ValueError(f"Incomplete or invalid run: {directory}")
    return meta, {row["id"]: row for row in rows}


def metrics(meta, rows):
    result = summarize(list(rows.values()))
    for split, group in [("all", result["all"]), *result["splits"].items()]:
        selected = [r for r in rows.values() if split == "all" or r["split"] == split]
        for stage in ("search_cli", "answer_api"):
            times = sorted(r[stage + "_seconds"] for r in selected)
            if any(not math.isfinite(t) or t < 0 for t in times):
                raise ValueError("Invalid duration")
            for p in (50, 95):
                group[f"{stage}_p{p}_seconds"] = times[math.ceil(p * len(times) / 100) - 1] if times else None
    result.update(run_id=meta["run_id"], settings=meta["settings"], usage=meta["usage"])
    return result


def compare(before, after):
    left, a = read_run(before)
    right, b = read_run(after)
    if left["dataset_sha256"] != right["dataset_sha256"] or a.keys() != b.keys():
        raise ValueError("Different dataset or missing pairs")
    changes = {"improved": [], "regressed": [], "both_pass": [], "both_not_passing": []}
    rank_changes = {}
    for cid, row in a.items():
        if any(row[k] != b[cid][k] for k in ("question", "expected_behavior", "annotations", "split")):
            raise ValueError(f"Different input or labels: {cid}")
        old = row["retrieval"]["gold_ranks"]
        new = b[cid]["retrieval"]["gold_ranks"]
        if old != new:
            rank_changes[cid] = {"before": old, "after": new}
        was, now = row["status"] == "pass", b[cid]["status"] == "pass"
        if was == now:
            changes["both_pass" if now else "both_not_passing"].append(cid)
        else:
            changes["improved" if now else "regressed"].append(cid)
    return dict(pairs=len(a), dataset_sha256=left["dataset_sha256"], changes=changes, rank_changes=rank_changes,
                before=metrics(left, a), after=metrics(right, b))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("before", type=Path)
    parser.add_argument("after", type=Path)
    args = parser.parse_args()
    print(json.dumps(compare(args.before, args.after), indent=2, ensure_ascii=False))
