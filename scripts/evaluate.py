"""Evaluate only the owned, offline Compose stack started by evaluate.ps1."""
import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import platform
import signal
import subprocess
import time
import urllib.error
import urllib.request
import uuid

from evaluation import evidence_metrics, load_cases, score_answer, summarize, write_summary


def utc_now():
    return datetime.now(timezone.utc).isoformat()


class Client:
    def __init__(self, base):
        self.base = base
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def call(self, method, path, body=None, content="application/json"):
        req = urllib.request.Request(self.base + path, data=body, method=method, headers={"Content-Type": content})
        try:
            with self.opener.open(req, timeout=30) as response:
                raw = response.read(2 << 20)
                return json.loads(raw) if raw else None
        except urllib.error.HTTPError as error:
            raise RuntimeError(f"HTTP {error.code} at {method} {path.split('?')[0]}") from None

    def documents(self):
        items, offset = [], 0
        while True:
            batch = self.call("GET", f"/api/v1/documents?limit=100&offset={offset}")["items"]
            items.extend(batch)
            if len(batch) < 100:
                return items
            offset += 100

    def upload(self, name, text):
        boundary = uuid.uuid4().hex
        data = (f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\n'
                f"Content-Type: text/plain\r\n\r\n{text}\r\n--{boundary}--\r\n").encode()
        return self.call("POST", "/api/v1/documents", data, "multipart/form-data; boundary=" + boundary)


def cleanup(client, prefix):
    """Recover even uploads with lost responses; delete owned names only."""
    errors, deleted = [], []
    try:
        owned = [d for d in client.documents() if d["original_name"].startswith(prefix)]
    except Exception as error:
        return {"deleted": [], "errors": [str(error)], "remaining": None}
    for document in owned:
        try:
            client.call("DELETE", "/api/v1/documents/" + document["id"])
            deleted.append(document["id"])
        except Exception as error:
            errors.append(str(error))
    try:
        remaining = [d["id"] for d in client.documents() if d["original_name"].startswith(prefix)]
    except Exception as error:
        remaining = None
        errors.append(str(error))
    return {"deleted": deleted, "errors": errors, "remaining": remaining}


def evaluate_case(case, client, search, prefix, timeout=60):
    row = {"id": case["id"], "family": case["family"], "split": case["split"], "question": case["question"],
           "expected_behavior": "refusal" if case["refuse"] else "answer",
           "annotations": {k: case[k] for k in ("gold_fragments", "expected_facts", "forbidden_claims", "selected_documents")},
           "started_at": utc_now(), "errors": [], "status": "error", "human_checks": case.get("human_checks", [])}
    started = time.monotonic()
    ids, stage = [], "upload"
    try:
        for i, text in enumerate(case["documents"]):
            name = prefix + str(i) + ".txt"
            document = client.upload(name, text)
            stored = client.call("GET", "/api/v1/documents/" + document["id"])
            if stored["original_name"] != name:
                raise RuntimeError("Upload returned a document not owned by this case")
            ids.append(document["id"])
        row["document_ids"] = ids
        selected = [ids[i] for i in case["selected_documents"]]
        row["selected_document_ids"] = selected
        stage, deadline = "index", time.monotonic() + timeout
        for did in ids:
            while True:
                document = client.call("GET", "/api/v1/documents/" + did)
                if document["status"] == "ready":
                    break
                if document["status"] == "failed" or time.monotonic() > deadline:
                    raise RuntimeError("Index did not become ready")
                time.sleep(0.1)
        # A CLI error must not suppress the independent API measurement.
        for stage in ("search_cli", "answer_api"):
            tick = time.monotonic()
            try:
                if stage == "search_cli":
                    matches = search(case["question"], selected)
                    row["retrieved"] = matches
                    row["retrieval"] = evidence_metrics(case, matches, ids)
                    row["retrieval_issues"] = []
                    if row["retrieval"]["hits"] < row["retrieval"]["expected"]:
                        row["retrieval_issues"].append("missing_cli_evidence")
                    if row["retrieval"]["out_of_scope"]:
                        row["retrieval_issues"].append("cli_sources_out_of_scope")
                else:
                    row["result"] = client.call("POST", "/api/v1/questions", json.dumps({"question": case["question"], "document_ids": selected}).encode())
                    row["answer_score"] = score_answer(case, row["result"], ids)
            except Exception as error:
                row["errors"].append({"stage": stage, "message": str(error)[:500]})
            row[stage + "_seconds"] = round(time.monotonic() - tick, 6)
    except Exception as error:
        row["errors"].append({"stage": stage, "message": str(error)[:500]})
    finally:
        row["cleanup"] = cleanup(client, prefix)
        if row["cleanup"]["errors"] or row["cleanup"]["remaining"]:
            row["errors"].append({"stage": "cleanup", "message": "Owned document cleanup incomplete"})
        row["finished_at"] = utc_now()
        row["elapsed_seconds"] = round(time.monotonic() - started, 6)
    if not row["errors"]:
        score = row["answer_score"]
        retrieval_failed = row["retrieval"]["hits"] < row["retrieval"]["expected"] or row["retrieval"]["out_of_scope"]
        row["status"] = "manual_review" if score["behavior"] == "manual_review" else "fail" if score["issues"] or retrieval_failed else "pass"
    return row


def require_isolation(environ):
    run = environ.get("EVAL_RUN_ID", "")
    if not run.startswith("docmind-eval-") or not run[len("docmind-eval-"):].isalnum():
        raise ValueError("Use scripts/evaluate.ps1: owned evaluation environment required")
    expected = {"CHAT_PROVIDER": "fake", "EMBEDDING_PROVIDER": "fake", "DATABASE_URL": "postgres://docmind:eval_local@postgres:5432/docmind_eval?sslmode=disable"}
    if any(environ.get(k) != v for k, v in expected.items()) or any(environ.get(k) for k in ("YANDEX_API_KEY", "YANDEX_FOLDER_ID")):
        raise ValueError("Evaluation requires isolated database and fake providers without keys")
    return run


def source_hash(root):
    digest = hashlib.sha256()
    for path in sorted(root.rglob("*")):
        if path.is_file() and "__pycache__" not in path.parts:
            digest.update(path.relative_to(root).as_posix().encode() + b"\0" + path.read_bytes() + b"\0")
    return digest.hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dataset", type=Path, default=Path("/eval/testdata/rag-eval.json"))
    parser.add_argument("--report-dir", type=Path, default=Path("/report"))
    parser.add_argument("--split", choices=("all", "development", "holdout"), default="all")
    args = parser.parse_args()
    run = require_isolation(os.environ)
    cases = load_cases(args.dataset)
    cases = [c for c in cases if args.split == "all" or c["split"] == args.split]
    out = args.report_dir
    out.mkdir(parents=True, exist_ok=True)
    manifest = {"schema_version": 1, "run_id": run, "started_at": utc_now(), "git_sha": os.environ["EVAL_CODE_SHA"],
                "git_dirty": os.environ["EVAL_CODE_DIRTY"].lower() == "true", "source_sha256": source_hash(Path("/eval/source")),
                "dataset_sha256": hashlib.sha256(args.dataset.read_bytes()).hexdigest(), "case_ids": [c["id"] for c in cases],
                "python_version": platform.python_version(),
                "settings": {"embedding_provider": "fake", "chat_provider": "fake", "embedding_model": "fake-hash-v2-256", "embedding_dimensions": 256,
                             "top_k": 5, "split": args.split, "chunking": "unchanged: 1000/200 runes", "base_url": "http://api:8080"}}
    (out / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding="utf-8")
    client, rows = Client("http://api:8080"), []

    def search(question, ids):
        result = subprocess.run(["/docmind-search", "-question", question, "-documents", ",".join(ids), "-top-k", "5"], capture_output=True, text=True, timeout=40)
        if result.returncode:
            raise RuntimeError("Search CLI exited " + str(result.returncode) + ": " + result.stderr[:300])
        return json.loads(result.stdout)["matches"]

    def interrupted(signum, frame):
        raise InterruptedError("Evaluation interrupted")

    signal.signal(signal.SIGTERM, interrupted)
    fatal = None
    try:
        deadline = time.monotonic() + 60
        while True:
            try:
                client.call("GET", "/readyz")
                break
            except Exception:
                if time.monotonic() > deadline:
                    raise RuntimeError("Evaluation API not ready")
                time.sleep(.2)
        if client.documents():
            raise RuntimeError("Evaluation database is not empty; refusing to modify documents")
        with (out / "results.jsonl").open("x", encoding="utf-8") as report:
            for case in cases:
                row = evaluate_case(case, client, search, "eval-" + run + "-" + case["id"] + "-")
                rows.append(row)
                report.write(json.dumps(row, ensure_ascii=False) + "\n")
                report.flush()
                print(case["id"], row["status"], flush=True)
    except (Exception, KeyboardInterrupt) as error:
        fatal = str(error) or type(error).__name__
    finally:
        final_cleanup = cleanup(client, "eval-" + run + "-")
        (out / "cleanup.json").write_text(json.dumps(final_cleanup, ensure_ascii=False, indent=2), encoding="utf-8")
        manifest.update(finished_at=utc_now(), fatal_error=fatal, completed_cases=len(rows))
        try:
            manifest["usage"] = client.call("GET", "/api/v1/usage")
            if manifest["usage"]["calls"] != 0:
                manifest["fatal_error"] = "Fake evaluation unexpectedly recorded paid attempts"
        except Exception as error:
            manifest["usage_error"] = str(error)
        (out / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding="utf-8")
        summary = summarize(rows)
        summary.update(fatal_error=manifest["fatal_error"], incomplete_cases=len(cases) - len(rows), cleanup=final_cleanup)
        probe = out / "failure-probe.json"
        if probe.exists():
            data = json.loads(probe.read_text(encoding="utf-8"))
            summary["failure_probe"] = {k: data[k] for k in ("status", "errors", "cleanup", "sentinel_preserved")}
        (out / "summary.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
        write_summary(out / "REPORT.md", summary, rows)
    return int(bool(manifest["fatal_error"] or len(rows) != len(cases) or final_cleanup["errors"] or final_cleanup["remaining"] or any(r["errors"] for r in rows)))


if __name__ == "__main__":
    raise SystemExit(main())
