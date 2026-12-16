"""Compare v1 and current fact annotations on the same saved responses, offline."""
import hashlib
import json
from pathlib import Path
import sys

from evaluation import load_cases, score_answer


def compare(results):
    root = Path(__file__).resolve().parents[1] / "testdata"
    paths = [root / "rag-eval-v1.json", root / "rag-eval.json"]
    versions = [{case["id"]: case for case in load_cases(path)} for path in paths]
    totals = [0, 0, 0, 0]
    changes, errors, seen = [], [], set()
    expected = 0
    for line in results.read_text(encoding="utf-8").splitlines():
        row = json.loads(line)
        cid = row["id"]
        old, new = (v[cid] for v in versions)
        # v2 updated only units. Its comparison markers were still those of v1.
        original = {f["id"]: f for f in old["expected_facts"]}
        v3 = [dict(f) for f in new["expected_facts"]]
        for fact in v3:
            fact.pop("source", None)
        v2 = dict(new, expected_facts=[
            original[f["id"]] if f.get("rule") == "affirmed_conflict" else f
            for f in v3])
        # Keep the original evidence fixed while varying only the fact rules.
        annotations = row["annotations"]
        base = next((c for c in (old, new) if all(
            c[key] == annotations.get(key)
            for key in ("gold_fragments", "selected_documents", "forbidden_claims")
        )), None)
        recorded = annotations["expected_facts"]
        rules = [old["expected_facts"], v2["expected_facts"], v3, new["expected_facts"]]
        if cid in seen or base is None or recorded not in rules:
            raise ValueError(f"Incompatible input for {cid}")
        seen.add(cid)
        if row["errors"]:
            errors.append(cid)
        if "result" not in row:
            continue
        variants = [dict(base, expected_facts=facts) for facts in rules]
        hits = [score_answer(c, row["result"], row["document_ids"])["fact_hits"] for c in variants]
        if next(h for c, h in zip(variants, hits) if c["expected_facts"] == recorded) != row["answer_score"]["fact_hits"]:
            raise ValueError(f"Original score mismatch for {cid}")
        expected += len(old["expected_facts"])
        for i, group in enumerate(hits):
            totals[i] += len(group)
        for i, reason in enumerate(("Russian unit inflection", "Conflict assertion", "Source attribution")):
            if hits[i] != hits[i + 1]:
                changes.append(dict(id=cid, before=hits[i], after=hits[i + 1], reason=reason))
    return {"sha256": {p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in paths + [results]},
            "cases": len(seen), "errors": errors, "expected": expected,
            "v1_hits": totals[0], "v2_hits": totals[1], "v3_hits": totals[2], "v4_hits": totals[3], "changes": changes}


if __name__ == "__main__":
    print(json.dumps(compare(Path(sys.argv[1])), indent=2))
