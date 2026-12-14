"""Compare v1 and v2 fact annotations on the same saved responses, offline."""
import hashlib
import json
from pathlib import Path
import sys

from evaluation import load_cases, score_answer


def compare(results):
    root = Path(__file__).resolve().parents[1] / "testdata"
    paths = [root / "rag-eval-v1.json", root / "rag-eval.json"]
    versions = [{case["id"]: case for case in load_cases(path)} for path in paths]
    totals = [0, 0]
    changes, errors, seen = [], [], set()
    expected = 0
    for line in results.read_text(encoding="utf-8").splitlines():
        row = json.loads(line)
        cid = row["id"]
        old, new = (v[cid] for v in versions)
        if cid in seen or old["documents"] != new["documents"] or row["annotations"]["expected_facts"] != old["expected_facts"]:
            raise ValueError(f"Incompatible input for {cid}")
        seen.add(cid)
        if row["errors"]:
            errors.append(cid)
        if "result" not in row:
            continue
        hits = [score_answer(c, row["result"], row["document_ids"])["fact_hits"] for c in (old, new)]
        if hits[0] != row["answer_score"]["fact_hits"]:
            raise ValueError(f"Original score mismatch for {cid}")
        expected += len(old["expected_facts"])
        for i, group in enumerate(hits):
            totals[i] += len(group)
        if hits[0] != hits[1]:
            changes.append(dict(id=cid, before=hits[0], after=hits[1], reason="Russian unit inflection"))
    return {"sha256": {p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in paths + [results]},
            "cases": len(seen), "errors": errors, "expected": expected,
            "v1_hits": totals[0], "v2_hits": totals[1], "changes": changes}


if __name__ == "__main__":
    print(json.dumps(compare(Path(sys.argv[1])), indent=2))
