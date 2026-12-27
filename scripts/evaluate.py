"""Evaluate an owned Compose stack; the paid pilot is explicit and bounded."""
import argparse
from datetime import datetime, timezone
from decimal import Decimal
import hashlib
import json
import os
from pathlib import Path
import platform
import re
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
    def __init__(self, base, timeout=30):
        self.timeout = timeout
        self.base = base
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def call(self, method, path, body=None, content="application/json"):
        req = urllib.request.Request(self.base + path, data=body, method=method, headers={"Content-Type": content})
        try:
            with self.opener.open(req, timeout=self.timeout) as response:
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


def evaluate_case(case, client, search, prefix, timeout=60, *, paid_guard=None):
    row = {"id": case["id"], "family": case["family"], "split": case["split"], "question": case["question"],
           "expected_behavior": "refusal" if case["refuse"] else "answer",
           "annotations": {k: case[k] for k in ("gold_fragments", "expected_facts", "forbidden_claims", "selected_documents")},
           "started_at": utc_now(), "errors": [], "status": "error", "human_checks": case.get("human_checks", [])}
    started = time.monotonic()
    ids, stage = [], "upload"
    row["document_ids"] = ids
    try:
        for i, text in enumerate(case["documents"]):
            if paid_guard:
                paid_guard(1)
            name = prefix + str(i) + ".txt"
            document = client.upload(name, text)
            stored = client.call("GET", "/api/v1/documents/" + document["id"])
            if stored["original_name"] != name:
                raise RuntimeError("Upload returned a document not owned by this case")
            ids.append(document["id"])
            stage, deadline = "index", time.monotonic() + timeout
            did = document["id"]
            while True:
                document = client.call("GET", "/api/v1/documents/" + did)
                if document["status"] == "ready":
                    break
                if document["status"] == "failed" or time.monotonic() > deadline:
                    raise RuntimeError("Index did not become ready")
                time.sleep(0.1)
            stage = "upload"
        selected = [ids[i] for i in case["selected_documents"]]
        row["selected_document_ids"] = selected
        for stage in ("search_cli", "answer_api"):
            tick = time.monotonic()
            try:
                if paid_guard:
                    paid_guard(1 if stage == "search_cli" else 2)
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
            if paid_guard and row["errors"]:
                break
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
    provider = environ.get("EVAL_PROVIDER", "fake")
    expected = {"CHAT_PROVIDER": provider, "EMBEDDING_PROVIDER": provider, "DATABASE_URL": "postgres://docmind:eval_local@postgres:5432/docmind_eval?sslmode=disable"}
    if provider not in ("fake", "local", "yandex") or any(environ.get(k) != v for k, v in expected.items()):
        raise ValueError("Evaluation requires the owned database and matching providers")
    if provider != "yandex" and any(environ.get(k) for k in ("YANDEX_API_KEY", "YANDEX_FOLDER_ID")):
        raise ValueError("Offline evaluation must not receive credentials")
    if provider == "local" and (environ.get("OLLAMA_URL"), environ.get("OLLAMA_CHAT_MODEL"), environ.get("OLLAMA_EMBEDDING_MODEL")) != ("http://ollama:11434", "qwen3:1.7b", "qwen3-embedding:0.6b"):
        raise ValueError("Local evaluation requires the isolated Ollama service and fixed models")
    if provider == "yandex":
        policy = {"EVAL_ALLOW_PAID_CALLS": "yes", "EVAL_MAX_CALLS": "30", "EVAL_RUN_BUDGET_RUB": "10", "AI_DAILY_BUDGET_RUB": "10", "WORKER_MAX_ATTEMPTS": "1",
                  "EMBEDDING_REVISION": "latest", "EMBEDDING_SPACE_EPOCH": "", "AI_CHAT_INPUT_RUB_PER_1K": "0.5",
                  "AI_CHAT_OUTPUT_RUB_PER_1K": "1.2", "AI_EMBEDDING_RUB_PER_1K": "0.0101"}
        if any(environ.get(k) != v for k, v in policy.items()) or not all(environ.get(k) for k in ("YANDEX_API_KEY", "YANDEX_FOLDER_ID")):
            raise ValueError("Paid pilot needs explicit consent, bounded calls, budget, prices and no retries")
    return run


PILOT_IDS = ("russian", "absent", "table", "conflict", "injection")


def pilot_cases(cases):
    selected = [next((c for c in cases if c["id"] == cid), None) for cid in PILOT_IDS]
    if any(c is None for c in selected) or any(len(text) > 1000 for c in selected for text in c["documents"]):
        raise ValueError("Pilot requires five original cases with single-chunk documents")
    planned = sum(len(c["documents"]) + 3 for c in selected)
    if planned > 30:
        raise ValueError("Pilot request plan exceeds the authorized bound")
    return selected, planned


def check_pilot_usage(usage, day, upcoming_calls):
    if usage["day_utc"] != day or usage["calls"] + upcoming_calls > 30:
        raise RuntimeError("Pilot stopped at UTC day or request-count boundary")
    if usage["unknown_calls"] or usage["pending_calls"] or usage["reservation_overruns"]:
        raise RuntimeError("Pilot stopped: unresolved usage requires review")
    if Decimal(usage["estimated_rub"]) + Decimal(usage["reserved_rub"]) >= Decimal("10"):
        raise RuntimeError("Pilot estimated budget exhausted")


def source_hash(root):
    digest = hashlib.sha256()
    for path in sorted(root.rglob("*")):
        if path.is_file() and "__pycache__" not in path.parts:
            digest.update(path.relative_to(root).as_posix().encode() + b"\0" + path.read_bytes() + b"\0")
    return digest.hexdigest()


def verified_images(path):
    images = json.loads(path.read_text(encoding="utf-8"))
    required = {"postgres", "migrate", "api", "worker", "evaluate"}
    if not isinstance(images, dict) or set(images) != required or not all(
            isinstance(v, str) and re.fullmatch(r"sha256:[0-9a-f]{64}", v) for v in images.values()):
        raise ValueError("Incomplete container image evidence")
    return images


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dataset", type=Path, default=Path("/eval/testdata/rag-eval.json"))
    parser.add_argument("--report-dir", type=Path, default=Path("/report"))
    parser.add_argument("--split", choices=("all", "development", "holdout"), default="all")
    args = parser.parse_args()
    run = require_isolation(os.environ)
    provider = os.environ.get("EVAL_PROVIDER", "fake")
    cases = load_cases(args.dataset)
    planned_calls = None
    if provider == "yandex":
        if args.split != "all":
            raise ValueError("Paid pilot does not accept a split override")
        cases, planned_calls = pilot_cases(cases)
    else:
        cases = [c for c in cases if args.split == "all" or c["split"] == args.split]
    out = args.report_dir
    out.mkdir(parents=True, exist_ok=True)
    manifest = {"schema_version": 2, "images": verified_images(out / "images.json"), "run_id": run, "started_at": utc_now(), "git_sha": os.environ["EVAL_CODE_SHA"],
                "git_dirty": os.environ["EVAL_CODE_DIRTY"].lower() == "true", "source_sha256": source_hash(Path("/eval/source")),
                "dataset_version": "documents-v2/annotations-v4", "dataset_sha256": hashlib.sha256(args.dataset.read_bytes()).hexdigest(), "case_ids": [c["id"] for c in cases],
                "python_version": platform.python_version(),
                "planned_max_calls": planned_calls,
                "settings": {"search_mode": os.environ.get("SEARCH_MODE", "vector"), "embedding_provider": provider, "chat_provider": provider,
                             "embedding_model": "fake-hash-v2-256" if provider == "fake" else "yandex:text-embeddings-v2:256",
                             "chat_model": "fake" if provider == "fake" else "aliceai-llm",
                             "embedding_revision": "latest" if provider == "yandex" else None, "embedding_dimensions": 256,
                             "top_k": 5, "split": args.split, "chunking": "unchanged: 1000/200 runes", "base_url": "http://api:8080"}}
    local = provider == "local"
    if local:
        manifest["settings"].update(embedding_model=os.environ["OLLAMA_EMBEDDING_MODEL"], chat_model=os.environ["OLLAMA_CHAT_MODEL"])
    (out / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding="utf-8")
    client, rows = Client("http://api:8080", timeout=200 if local else 30), []

    def search(question, ids):
        result = subprocess.run(["/docmind-search", "-question", question, "-documents", ",".join(ids), "-top-k", "5"], capture_output=True, text=True, timeout=70 if local else 40)
        if result.returncode:
            raise RuntimeError("Search CLI exited " + str(result.returncode) + ": " + result.stderr[:300])
        return json.loads(result.stdout)["matches"]

    def interrupted(signum, frame):
        raise InterruptedError("Evaluation interrupted")

    signal.signal(signal.SIGTERM, interrupted)
    fatal = None
    initial_usage = None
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
        initial_usage = client.call("GET", "/api/v1/usage")
        if initial_usage["calls"]:
            raise RuntimeError("Evaluation usage ledger is not empty")
        if provider == "yandex":
            manifest["pilot_policy"] = {"max_calls": 30, "run_budget_rub": "10", "daily_budget_rub": "10", "worker_attempts": 1,
                                        "input_rub_per_1k": "0.5", "output_rub_per_1k": "1.2", "embedding_rub_per_1k": "0.0101",
                                        "pricing_checked_on": "2026-12-14", "pricing_source": "https://aistudio.yandex.ru/ru/docs/ai-studio/pricing"}
        def guard(count):
            check_pilot_usage(client.call("GET", "/api/v1/usage"), initial_usage["day_utc"], count)

        with (out / "results.jsonl").open("x", encoding="utf-8") as report:
            for case in cases:
                if provider == "yandex":
                    check_pilot_usage(client.call("GET", "/api/v1/usage"), initial_usage["day_utc"], len(case["documents"]) + 3)
                row = evaluate_case(case, client, search, "eval-" + run + "-" + case["id"] + "-",
                                    timeout=310 if local else 60, paid_guard=guard if provider == "yandex" else None)
                if provider == "yandex":
                    try:
                        row["usage_after_case"] = client.call("GET", "/api/v1/usage")
                        check_pilot_usage(row["usage_after_case"], initial_usage["day_utc"], 0)
                    except Exception as error:
                        row["errors"].append({"stage": "usage", "message": str(error)[:500]})
                        row["status"] = "error"
                rows.append(row)
                report.write(json.dumps(row, ensure_ascii=False) + "\n")
                report.flush()
                print(case["id"], row["status"], flush=True)
                if provider == "yandex" and row["errors"]:
                    raise RuntimeError("Pilot stopped after first infrastructure/provider error; no automatic retry")
    except (Exception, KeyboardInterrupt) as error:
        fatal = str(error) or type(error).__name__
    finally:
        final_cleanup = cleanup(client, "eval-" + run + "-")
        (out / "cleanup.json").write_text(json.dumps(final_cleanup, ensure_ascii=False, indent=2), encoding="utf-8")
        manifest.update(finished_at=utc_now(), fatal_error=fatal, completed_cases=len(rows))
        try:
            manifest["usage"] = client.call("GET", "/api/v1/usage")
            if provider != "yandex" and manifest["usage"]["calls"] != 0:
                manifest["fatal_error"] = "Offline evaluation unexpectedly recorded paid attempts"
            if provider == "yandex" and manifest["usage"]["calls"] > 30:
                manifest["fatal_error"] = "Paid pilot exceeded request-count policy"
            if provider == "yandex":
                if initial_usage is None:
                    raise RuntimeError("Pilot did not initialize its usage ledger")
                check_pilot_usage(manifest["usage"], initial_usage["day_utc"], 0)
        except Exception as error:
            manifest["usage_error"] = str(error)
            manifest["fatal_error"] = manifest["fatal_error"] or "Final usage verification unavailable or outside pilot policy"
        (out / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding="utf-8")
        summary = summarize(rows)
        summary.update(usage=manifest.get("usage"), usage_error=manifest.get("usage_error"),
                       pilot_policy=manifest.get("pilot_policy"), fatal_error=manifest["fatal_error"],
                       incomplete_cases=len(cases) - len(rows), cleanup=final_cleanup, provider=provider)
        probe = out / "failure-probe.json"
        if probe.exists():
            data = json.loads(probe.read_text(encoding="utf-8"))
            summary["failure_probe"] = {k: data[k] for k in ("status", "errors", "cleanup", "sentinel_preserved")}
        (out / "summary.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
        write_summary(out / "REPORT.md", summary, rows)
    return int(bool(manifest["fatal_error"] or len(rows) != len(cases) or final_cleanup["errors"] or final_cleanup["remaining"] or any(r["errors"] for r in rows)))


if __name__ == "__main__":
    raise SystemExit(main())
