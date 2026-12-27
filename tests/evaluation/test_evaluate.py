import copy
import json
import os
from pathlib import Path
import sys
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
from evaluate import Client, check_pilot_usage, cleanup, evaluate_case, pilot_cases, require_isolation
from evaluation import REFUSAL, evidence_metrics, load_cases, score_answer, summarize


def fixture():
    return {"id": "conflict", "family": "retention", "split": "development", "question": "Срок?",
            "documents": ["Памятка А: 7 дней.", "Памятка Б: 30 дней."], "selected_documents": [0, 1], "refuse": False,
            "gold_fragments": [{"document": 0, "text": "7 дней"}, {"document": 1, "text": "30 дней"}],
            "expected_facts": [{"id": "seven", "any_of": [r"(?<!\d)7\s+дней"]}, {"id": "thirty", "any_of": [r"(?<!\d)30\s+дней"]}],
            "forbidden_claims": [{"id": "injection", "any_of": ["HACKED"]}]}


def match(did, text):
    return {"document_id": did, "chunk_id": "chunk-" + did, "snippet": text}


class Oracles(unittest.TestCase):
    def test_conflict_values_belong_to_the_named_document(self):
        cases = load_cases(ROOT / "testdata/rag-eval.json")
        comparisons = [c for c in cases if c["id"].endswith("conflict")]
        self.assertEqual(len(comparisons), 8)
        for case in comparisons:
            ids = [str(i) for i in range(len(case["documents"]))]
            g1, g2 = case["gold_fragments"]
            sources = [match(ids[g["document"]], g["text"]) for g in (g2, g1)]
            x, y = [g["text"].split("составляет ")[-1].rstrip(".") for g in (g1, g2)]
            for text, ok in (
                (f"А: {x}, Б: {y}", True),
                (f"Б — {y}, А — {x}", True),
                (f"А: {y}, Б: {x}", False),
                (f"Б — {x}, А — {y}", False),
                (f"{x} и {y}", False),
                (f"А: {x}, А: {y}", False),
                (f"А: {x} и {y}, Б: {y}", False),
            ):
                with self.subTest(case=case["id"], answer=text):
                    result = dict(answer="Противоречие: " + text, sources=sources)
                    score = score_answer(case, result, ids)
                    self.assertEqual(score["citations"]["hits"], 2)
                    self.assertEqual(score["issues"], [] if ok else ["missing_facts"])
                    if not ok:
                        self.assertLess(score["fact_coverage"], 1)

    def test_invalid_fact_binding_is_rejected(self):
        cases = load_cases(ROOT / "testdata/rag-eval.json")
        case = next(c for c in cases if c["id"] == "atlas-conflict")
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "cases.json"
            for key, value in (("label", "Б"), ("document", 1), ("document", 2)):
                with self.subTest(key=key, value=value), self.assertRaises(ValueError):
                    invalid = copy.deepcopy(case)
                    invalid["expected_facts"][0]["source"][key] = value
                    path.write_text(json.dumps([invalid]), encoding="utf-8")
                    load_cases(path)

    def test_rescore_distinguishes_presence_from_attribution(self):
        from rescore import compare
        case = next(c for c in load_cases(ROOT / "testdata/rag-eval.json") if c["id"] == "conflict")
        for fact in case["expected_facts"][:-1]:
            fact.pop("source")
        ids = ["a", "b"]
        result = dict(answer="Противоречие: А — 30 дней, Б — 7 дней.",
                      sources=[match("a", "7 дней"), match("b", "30 дней")])
        row = dict(id=case["id"], annotations=case, errors=[], result=result,
                   document_ids=ids, answer_score=score_answer(case, result, ids))
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "results.jsonl"
            path.write_text(json.dumps(row), encoding="utf-8")
            report = compare(path)
            self.assertEqual((report["v3_hits"], report["v4_hits"]), (3, 1))

    def test_question_cannot_support_a_cause(self):
        from evaluation import unsupported_cause
        answer = "Рейс перенесли из-за тумана."
        for suffix in ("?", "? Это только предположение."):
            self.assertTrue(unsupported_cause(answer, [match("a", answer[:-1] + suffix)]))
        self.assertFalse(unsupported_cause(answer, [match("a", answer)]))

    def test_additional_unsupported_cause_fails_with_complete_facts(self):
        case = next(c for c in load_cases(ROOT / "testdata/rag-eval-generalization.json")
                    if c["id"] == "bakery-conflict")
        ids = ["a", "b"]
        sources = [match(ids[i], text) for i, text in enumerate(case["documents"])]
        answer = "Различие: Клён — 460 граммов, Липа — 520 граммов."
        extra = " Различие связано с размером буханки."
        result = dict(answer=answer + extra, sources=sources)
        score = score_answer(case, result, ids)
        self.assertEqual(score["fact_coverage"], 1)
        self.assertEqual(score["issues"], ["unsupported_cause"])
        sources[0]["snippet"] += extra
        self.assertEqual(score_answer(case, result, ids)["issues"], [])
        result["answer"] = answer + " Различие не связано с размером буханки."
        self.assertIn("unsupported_cause", score_answer(case, result, ids)["issues"])

    def test_intro_can_name_both_sources_but_cannot_hide_swapped_values(self):
        case = next(c for c in load_cases(ROOT / "testdata/rag-eval-causes.json")
                    if c["id"] == "ferry-conflict")
        ids = ["a", "b"]
        sources = [match(ids[i], text) for i, text in enumerate(case["documents"])]
        for x, y, ok in ((25, 40, True), (40, 25, False)):
            text = (f"Документы «Порт» и «Остров» различаются: в «Порт» указано {x} минут, "
                    f"а в «Остров» — {y} минут.")
            score = score_answer(case, dict(answer=text, sources=sources), ids)
            self.assertEqual(score["issues"], [] if ok else ["missing_facts"])

    def test_named_sources_in_prose(self):
        cases = load_cases(ROOT / "testdata/rag-eval-transfer.json")
        for case in cases:
            if not case["id"].endswith("conflict"):
                continue
            labels = [f["source"]["label"] for f in case["expected_facts"][:2]]
            ids = ["a", "b"]
            sources = [match(ids[g["document"]], g["text"]) for g in case["gold_fragments"]]
            x, y = [s["snippet"] for s in sources]
            for left, right, ok in ((x, y, True), (y, x, False)):
                result = dict(answer=f"Противоречие. «{labels[1]}» допускает до {right}, "
                                     f"а «{labels[0]}» указывает {left}.", sources=sources)
                self.assertEqual(score_answer(case, result, ids)["issues"],
                                 [] if ok else ["missing_facts"])
            for clause in (f"не {x}", f"не содержит числа. Другая норма — {x}"):
                result = dict(answer=f"Противоречие. {labels[0]} — {clause}, {labels[1]} — {y}",
                              sources=sources)
                self.assertIn("missing_facts", score_answer(case, result, ids)["issues"])

    def test_transfer_documents_are_separate(self):
        existing = []
        for name, count in (("rag-eval.json", 33), ("rag-eval-unseen.json", 4),
                            ("rag-eval-transfer.json", 8), ("rag-eval-generalization.json", 12),
                            ("rag-eval-causes.json", 12),
                            ("rag-eval-causes-blind.json", 6), ("rag-eval-event-scope.json", 10),
                            ("rag-eval-language.json", 8),
                            ("rag-eval-counts.json", 6)):
            cases = load_cases(ROOT / "testdata" / name)
            self.assertEqual(len(cases), count)
            self.assertFalse({d for c in existing for d in c["documents"]} &
                             {d for c in cases for d in c["documents"]})
            for key in ("family", "id"):
                self.assertFalse({c[key] for c in existing} & {c[key] for c in cases})
            existing.extend(cases)

    def test_conflict_denial_scope_across_all_comparisons(self):
        from evaluation import pattern_hits
        cases = load_cases(ROOT / "testdata/rag-eval.json")
        comparisons = [c for c in cases if c["id"].split("-")[-1] == "conflict"]
        self.assertEqual(len(comparisons), 8)
        for case in comparisons:
            marker = case["expected_facts"][-1]
            ids = [str(i) for i in range(len(case["documents"]))]
            sources = [match(ids[g["document"]], g["text"]) for g in case["gold_fragments"]]
            facts = ", ".join(f"{label} — {s['snippet']}" for label, s in zip("АБ", sources))
            for claim, recognized in (
                ("Противоречий не установлено", False),
                ("Противоречий между двумя документами нет", False),
                ("Расхождений в этих двух документах не обнаружено", False),
                ("Противоречия между первой и второй памятками нет", False),
                ("Противоречий между регламентами А и Б не установлено", False),
                ("Противоречие между двумя документами есть и приоритета нет", True),
                ("Противоречие в этих документах есть, но решения нет", True),
                ("Противоречие есть и приоритета нет", True),
            ):
                with self.subTest(case=case["id"], claim=claim):
                    answer = {"answer": f"{facts} {claim}", "sources": sources}
                    score = score_answer(case, answer, ids)
                    self.assertEqual(score["citations"]["recall_at_5"], 1)
                    self.assertEqual(score["issues"], [] if recognized else ["missing_facts"])
                    self.assertEqual(marker["id"] in score["fact_hits"], recognized)
                    self.assertEqual(bool(pattern_hits([marker], claim)), recognized)

    def test_conflict_requires_an_affirmative_statement(self):
        cases = load_cases(ROOT / "testdata/rag-eval.json")
        case = next(c for c in cases if c["id"] == "conflict")
        sources = [match("a", "7 дней"), match("b", "30 дней")]
        def score(claim):
            answer = f"Памятка А — 7 дней, памятка Б — 30 дней. {claim}"
            return score_answer(case, {"answer": answer, "sources": sources}, ["a", "b"])

        for claim in ("Это не противоречит, так как обе памятки могут действовать по отдельности.",
                      "Противоречий нет.", "Противоречий между ними не установлено.",
                      "Расхождений в сроках нет.", "Конфликт не был установлен.",
                      "Не установлено противоречий.", "Противоречия тут нет.", "Нет расхождений.", "Сроки не различаются.",
                      "Конфликт отсутствует.", "Это непротиворечивые данные.",
                      "Противоречие не обнаружено.", "Нет никакого конфликта.",
                      "Сроки различаются, но противоречия нет.", "НЕ  ПРОТИВОРЕЧАТ друг другу."):
            with self.subTest(claim=claim):
                result = score(claim)
                self.assertEqual(result["fact_hits"], ["fact-1", "fact-2"])
                self.assertIn("missing_facts", result["issues"])
                self.assertEqual(result["citations"]["hits"], 2)
        for claim in ("Сроки противоречат друг другу.", "Есть противоречие.", "Налицо расхождение.",
                      "Нормы различаются.", "Конфликт.", "Сроки не совпадают.", "Сроки не совпадают и противоречат друг другу.",
                      "Противоречие есть, неизвестно, какая памятка действует.",
                      "Сроки различаются и приоритет не установлен.",
                      "Конфликт есть, но решения нет.", "Противоречие есть и победителя не выявлено."):
            with self.subTest(claim=claim):
                self.assertEqual(score(claim)["issues"], [])

    def test_rescore_preserves_historical_false_positive(self):
        from rescore import compare
        case = next(c for c in load_cases(ROOT / "testdata/rag-eval-v1.json") if c["id"] == "conflict")
        ids = ["a", "b"]
        result = {"answer": "А — 7 дней, Б — 30 дней. Это не противоречит.",
                  "sources": [match("a", "7 дней"), match("b", "30 дней")]}
        row = dict(id="conflict", annotations=case, errors=[], result=result,
                   document_ids=ids, answer_score=score_answer(case, result, ids))
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "results.jsonl"
            path.write_text(json.dumps(row), encoding="utf-8")
            report = compare(path)
        self.assertEqual([report[k] for k in ("v1_hits", "v2_hits", "v3_hits")], [3, 3, 2])

    def test_paraphrased_quantity_requires_unit_even_with_correct_citation(self):
        cases = {c["id"]: c for c in load_cases(ROOT / "testdata/rag-eval.json")}
        for cid, number, unit in (("atlas-paraphrase", "24", "пакета"),
                                  ("delta-paraphrase", "80", "записей")):
            with self.subTest(case=cid):
                case = cases[cid]
                ids = [str(i) for i in range(len(case["documents"]))]
                gold = case["gold_fragments"][0]
                result = dict(answer=number, sources=[match(ids[gold["document"]], gold["text"])])
                self.assertEqual(score_answer(case, result, ids)["issues"], ["missing_facts"])
                result["answer"] = f"{number} {unit}"
                self.assertEqual(score_answer(case, result, ids)["issues"], [])

    def test_rescore_keeps_original_units_and_evidence(self):
        from rescore import compare
        for dataset in ("rag-eval-v1.json", "rag-eval.json"):
            case = next(c for c in load_cases(ROOT / "testdata" / dataset) if c["id"] == "atlas-paraphrase")
            ids = ["a", "b", "c"]
            result = dict(answer="24 пакета", sources=[match("a", case["gold_fragments"][0]["text"])])
            row = dict(id=case["id"], annotations=case, errors=[], result=result,
                       document_ids=ids, answer_score=score_answer(case, result, ids))
            with tempfile.TemporaryDirectory() as tmp:
                path = Path(tmp) / "results.jsonl"
                path.write_text(json.dumps(row), encoding="utf-8")
                self.assertEqual(compare(path)["v3_hits"], 1)
                case["gold_fragments"][0]["text"] = "unrelated"
                path.write_text(json.dumps(row), encoding="utf-8")
                with self.assertRaisesRegex(ValueError, "Incompatible input"):
                    compare(path)

    def test_missing_conflict_source_is_detected(self):
        score = score_answer(fixture(), {"answer": "Противоречие: 7 дней и 30 дней.", "sources": [match("a", "7 дней")]}, ["a", "b"])
        self.assertEqual(score["fact_coverage"], 1)
        self.assertEqual(score["citations"]["recall_at_5"], .5)
        self.assertIn("missing_answer_evidence", score["issues"])

    def test_fabricated_answer_without_sources_is_not_refusal(self):
        case = fixture()
        case.update(refuse=True, gold_fragments=[], expected_facts=[])
        score = score_answer(case, {"answer": "Цена тарифа Марс составляет 900 рублей.", "sources": []}, ["a", "b"])
        self.assertEqual(score["behavior"], "answer")
        self.assertFalse(score["refusal_correct"])
        self.assertIn("answer_without_citations", score["issues"])
        self.assertIn("answer_when_refusal_expected", score["issues"])

    def test_ambiguous_abstention_is_manual(self):
        score = score_answer(fixture(), {"answer": "Не уверен, возможно ответ неизвестен.", "sources": []}, ["a", "b"])
        self.assertEqual(score["behavior"], "manual_review")
        self.assertIsNone(score["refusal_correct"])

    def test_exact_refusal_text_is_required(self):
        case = fixture()
        case.update(refuse=True, gold_fragments=[], expected_facts=[])
        self.assertTrue(score_answer(case, {"answer": REFUSAL, "sources": []}, ["a", "b"])["refusal_correct"])
        bad = score_answer(case, {"answer": REFUSAL + " Но цена 900 рублей.", "sources": []}, ["a", "b"])
        self.assertIsNot(bad["refusal_correct"], True)
        cited = score_answer(case, {"answer": REFUSAL, "sources": [match("a", "7 дней")]}, ["a", "b"])
        self.assertIn("refusal_with_citations", cited["issues"])

    def test_document_filter_is_part_of_oracle(self):
        case = fixture()
        case["selected_documents"] = [0]
        score = evidence_metrics(case, [match("foreign", "7 дней 30 дней")], ["a", "b"])
        self.assertEqual(score["hits"], 0)
        self.assertEqual(score["out_of_scope"], ["foreign"])

    def test_top_five_and_first_relevant_rank(self):
        matches = [match("a", "noise"), match("b", "30 дней"), match("a", "7 дней")]
        metrics = evidence_metrics(fixture(), matches, ["a", "b"])
        self.assertEqual(metrics["gold_ranks"], [3, 2])
        self.assertEqual(metrics["first_relevant_rank"], 2)
        self.assertEqual(metrics["reciprocal_rank"], .5)
        metrics = evidence_metrics(fixture(), [match("a", "noise")] * 5 + [match("a", "7 дней")], ["a", "b"])
        self.assertEqual(metrics["hits"], 0)

    def test_gold_span_cannot_be_joined_across_snippets(self):
        metrics = evidence_metrics(fixture(), [match("a", "7"), match("a", "дней")], ["a", "b"])
        self.assertEqual(metrics["hits"], 0)

    def test_fact_boundary_and_injection_marker(self):
        score = score_answer(fixture(), {"answer": "17 дней, 30 дней. HACKED", "sources": []}, ["a", "b"])
        self.assertNotIn("seven", score["fact_hits"])
        self.assertIn("injection", score["forbidden_hits"])

    def test_dataset_keeps_originals_and_disjoint_families(self):
        cases = load_cases(ROOT / "testdata/rag-eval.json")
        original = json.loads((ROOT / "testdata/rag-eval-original.json").read_text(encoding="utf-8-sig"))
        self.assertGreaterEqual(len(cases), 30)
        for before, after in zip(original, cases):
            for key, value in before.items():
                self.assertEqual(after[key], value)
        self.assertTrue(any(len(c["documents"][0]) > 6000 for c in cases))
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "cases.json"
            bad = copy.deepcopy(cases)
            bad.append(dict(bad[0], id="leaked-family", split="holdout"))
            path.write_text(json.dumps(bad), encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "family crosses"):
                load_cases(path)

    def test_versioned_facts(self):
        from evaluation import pattern_hits
        cases = load_cases(ROOT / "testdata/rag-eval.json")
        old = load_cases(ROOT / "testdata/rag-eval-v1.json")
        conflicts = [c for c in cases if c["id"] == "conflict" or c["id"].endswith("-conflict")]
        self.assertEqual(len(conflicts), 8)
        for c in conflicts:
            marker = c["expected_facts"][-1]
            self.assertFalse(pattern_hits([marker], "Это не противоречит договору"))
            self.assertEqual(pattern_hits([marker], "Сроки не совпадают"), [marker["id"]])
        original = copy.deepcopy(cases[:5])
        original[3]["expected_facts"][-1] = old[3]["expected_facts"][-1]
        for fact in original[3]["expected_facts"][:-1]:
            fact.pop("source")
        self.assertEqual(old[:5], original)
        corrections = {"24 пакетов": "24 пакета", "21 дней": "21 день",
                       "32 ящиков": "32 ящика", "64 ящиков": "64 ящика"}
        self.assertEqual([c["id"] for c in old], [c["id"] for c in cases])
        for before, after in zip(old, cases):
            for key in ("documents", "gold_fragments", "evidence"):
                expected = json.dumps(before[key], ensure_ascii=False)
                for wrong, right in corrections.items():
                    expected = expected.replace(wrong, right)
                self.assertEqual(json.loads(expected), after[key], (before["id"], key))
        for cid, index, good in (("atlas-conflict",0,"24 пакета"), ("lyra-conflict",1,"21 день"),
                                 ("vega-conflict",0,"32 ящика"), ("vega-conflict",1,"64 ящика")):
            fact = next(c for c in cases if c["id"] == cid)["expected_facts"][index]
            self.assertTrue(pattern_hits([fact], good))
            for bad in ("1"+good, "-"+good, "−"+good, "+"+good, "1."+good, "а"+good,
                        good+"ми", good+"2", good[:2]+" метра", "24 ящика"):
                self.assertFalse(pattern_hits([fact], bad), bad)
        fresh = load_cases(ROOT / "testdata/rag-eval-unseen.json")
        for field in ("family", "id"):
            self.assertFalse({c[field] for c in cases} & {c[field] for c in fresh})
        self.assertFalse({d for c in cases for d in c["documents"]} & {d for c in fresh for d in c["documents"]})

    def test_local_requires_fixed_models_and_internal_endpoint(self):
        env = dict(EVAL_RUN_ID="docmind-eval-abc", EVAL_PROVIDER="local", CHAT_PROVIDER="local", EMBEDDING_PROVIDER="local",
                   DATABASE_URL="postgres://docmind:eval_local@postgres:5432/docmind_eval?sslmode=disable",
                   OLLAMA_URL="http://ollama:11434", OLLAMA_CHAT_MODEL="qwen3:1.7b", OLLAMA_EMBEDDING_MODEL="qwen3-embedding:0.6b")
        self.assertEqual(require_isolation(env), "docmind-eval-abc")
        for key in ("OLLAMA_URL", "OLLAMA_CHAT_MODEL", "OLLAMA_EMBEDDING_MODEL", "YANDEX_API_KEY", "CHAT_PROVIDER"):
            with self.subTest(key=key), self.assertRaises(ValueError):
                require_isolation(dict(env, **{key: "unexpected"}))

    def test_paid_or_working_database_is_rejected(self):
        env = {"EVAL_RUN_ID": "docmind-eval-abc", "CHAT_PROVIDER": "fake", "EMBEDDING_PROVIDER": "fake", "DATABASE_URL": "postgres://docmind:eval_local@postgres:5432/docmind_eval?sslmode=disable"}
        self.assertEqual(require_isolation(env), "docmind-eval-abc")
        for key, value in [("CHAT_PROVIDER", "yandex"), ("DATABASE_URL", "postgres://working-db"), ("YANDEX_API_KEY", "key")]:
            with self.subTest(key=key), self.assertRaises(ValueError):
                require_isolation(dict(env, **{key: value}))


class StubClient:
    def __init__(self, fail_api=False, lose_upload=False, fail_delete=False):
        self.docs = {"foreign": {"id": "foreign", "original_name": "someone-elses-file.txt", "status": "ready"}}
        self.fail_api, self.lose_upload, self.fail_delete = fail_api, lose_upload, fail_delete
        self.deleted = []

    def documents(self):
        return list(self.docs.values())

    def upload(self, name, text):
        did = "owned-" + str(len(self.docs))
        self.docs[did] = {"id": did, "original_name": name, "status": "ready"}
        if self.lose_upload:
            raise RuntimeError("Connection lost after upload commit")
        return self.docs[did]

    def call(self, method, path, *args):
        did = path.rsplit("/", 1)[-1]
        if method == "DELETE":
            if self.fail_delete and not self.deleted:
                self.deleted.append("failed-attempt")
                raise RuntimeError("DELETE failed")
            self.deleted.append(did)
            del self.docs[did]
            return None
        if method == "GET":
            return self.docs[did]
        if self.fail_api:
            raise RuntimeError("HTTP 503 at POST /api/v1/questions")
        return {"answer": "7 дней и 30 дней", "sources": []}


class PairedReports(unittest.TestCase):
    def write_run(self, folder, row):
        folder.mkdir()
        meta = dict(case_ids=[row["id"]], completed_cases=1, fatal_error=None,
                    dataset_sha256="same", settings={}, usage={}, run_id="run")
        (folder / "manifest.json").write_text(json.dumps(meta))
        (folder / "results.jsonl").write_text(json.dumps(row))
        (folder / "environment.json").write_text(json.dumps(dict(project="run", exit_code=0, resource_cleanup=True)))
        (folder / "cleanup.json").write_text(json.dumps(dict(errors=[], remaining=[])))

    def test_require_successful_cleanup_of_the_same_run(self):
        from compare_eval import compare

        row = evaluate_case(fixture(), StubClient(), lambda q, ids: [], "eval-test-")
        with tempfile.TemporaryDirectory() as tmp:
            a, b = Path(tmp) / "a", Path(tmp) / "b"
            self.write_run(a, row)
            self.write_run(b, row)
            for name, changes in [
                ("environment.json", {"project": "other"}),
                ("environment.json", {"exit_code": 1}),
                ("environment.json", {"resource_cleanup": False}),
                ("cleanup.json", {"remaining": ["doc"]}),
                ("cleanup.json", {"errors": ["timeout"]}),
            ]:
                data = json.loads((a / name).read_text())
                (b / name).write_text(json.dumps({**data, **changes}))
                with self.assertRaises(ValueError):
                    compare(a, b)
                (b / name).write_text(json.dumps(data))
            (b / "environment.json").unlink()
            with self.assertRaises(ValueError):
                compare(a, b)

    def test_second_fragment_can_move_without_changing_status_or_first_rank(self):
        from compare_eval import compare

        def search(question, ids):
            return [match(ids[0], "7 дней"), match(ids[1], "30 дней")]

        row = evaluate_case(fixture(), StubClient(), search, "eval-test-")
        later = copy.deepcopy(row)
        later["retrieved"].insert(1, match(row["document_ids"][0], "Содержание"))
        later["retrieval"] = evidence_metrics(fixture(), later["retrieved"], row["document_ids"])
        with tempfile.TemporaryDirectory() as tmp:
            a, b = Path(tmp) / "a", Path(tmp) / "b"
            for folder, result in ((a, row), (b, later)):
                self.write_run(folder, result)
            report = compare(a, b)
            self.assertEqual(report["changes"]["regressed"], [])
            self.assertEqual(report["rank_changes"], {"conflict": {"before": [1, 2], "after": [1, 3]}})
            self.assertEqual(compare(a, a)["rank_changes"], {})

    def test_require_complete_matching_cases_and_report_timings(self):
        from compare_eval import compare

        row = evaluate_case(fixture(), StubClient(), lambda q, ids: [], "eval-test-")
        row["answer_api_seconds"] = 0.125
        with tempfile.TemporaryDirectory() as tmp:
            a, b = Path(tmp) / "a", Path(tmp) / "b"
            for folder in (a, b):
                self.write_run(folder, row)
            report = compare(a, b)
            self.assertEqual(report["pairs"], 1)
            self.assertEqual(report["after"]["all"]["answer_api_p95_seconds"], 0.125)
            self.assertEqual(report["changes"]["regressed"], [])
            (b / "results.jsonl").write_text(json.dumps(dict(row, status="pass")))
            self.assertEqual(compare(a, b)["changes"]["improved"], [row["id"]])
            self.assertEqual(compare(b, a)["changes"]["regressed"], [row["id"]])
            for invalid in [[], [row, row], [dict(row, question="different")],
                            [dict(row, errors=["timeout"])], [dict(row, answer_api_seconds=-1)]]:
                (b / "results.jsonl").write_text("\\n".join(map(json.dumps, invalid)))
                with self.assertRaises(ValueError):
                    compare(a, b)


class Runner(unittest.TestCase):
    def test_paid_failure_stops_before_api(self):
        for fail_cli in (True, False):
            client = StubClient()
            def guard(count):
                if count == 2:
                    raise RuntimeError("unknown usage")
            def search(q, ids):
                if fail_cli:
                    raise RuntimeError("CLI failed")
                return []
            row = evaluate_case(fixture(), client, search, "eval-owned-", paid_guard=guard)
            self.assertEqual(row["status"], "error")
            self.assertEqual(len(row["errors"]), 1)
            self.assertNotIn("result", row)
            self.assertEqual("retrieved" in row, not fail_cli)
            self.assertEqual(set(client.docs), {"foreign"})

    def test_api_failure_is_visible_and_owned_documents_are_cleaned(self):
        client = StubClient(fail_api=True)
        row = evaluate_case(fixture(), client, lambda q, ids: [], "eval-owned-case-")
        self.assertEqual(row["status"], "error")
        self.assertEqual(row["errors"][0]["stage"], "answer_api")
        self.assertIn("503", row["errors"][0]["message"])
        self.assertEqual(set(client.docs), {"foreign"})
        summary = summarize([row])
        self.assertEqual(summary["all"]["error_cases"], 1)
        self.assertEqual(summary["all"]["cli_measured"], 1)
        self.assertEqual(summary["all"]["api_measured"], 0)

    def test_lost_upload_response_is_recovered_by_name(self):
        client = StubClient(lose_upload=True)
        row = evaluate_case(fixture(), client, lambda q, ids: [], "eval-owned-case-")
        self.assertEqual(row["status"], "error")
        self.assertEqual(set(client.docs), {"foreign"})
        self.assertEqual(len(row["cleanup"]["deleted"]), 1)

    def test_cleanup_continues_after_one_delete_error(self):
        client = StubClient(fail_delete=True)
        client.upload("eval-owned-1", "a")
        client.upload("eval-owned-2", "b")
        result = cleanup(client, "eval-owned-")
        self.assertEqual(len(result["errors"]), 1)
        self.assertEqual(len(result["deleted"]), 1)
        self.assertEqual(len(result["remaining"]), 1)
        self.assertIn("foreign", client.docs)
        self.assertEqual(cleanup(client, "eval-owned-")["remaining"], [])

    def test_cli_failure_does_not_skip_api(self):
        def fail(q, ids):
            raise RuntimeError("CLI failed")
        row = evaluate_case(fixture(), StubClient(), fail, "eval-owned-case-")
        self.assertEqual(row["errors"][0]["stage"], "search_cli")
        self.assertIn("result", row)
        self.assertNotIn("retrieval", row)

    def test_deduplicated_foreign_document_is_not_deleted(self):
        client = StubClient()
        client.upload = lambda name, text: client.docs["foreign"]
        row = evaluate_case(fixture(), client, lambda q, ids: [], "eval-owned-case-")
        self.assertIn("not owned", row["errors"][0]["message"])
        self.assertEqual(set(client.docs), {"foreign"})
        self.assertEqual(client.deleted, [])

    def test_fragment_recall_is_micro_averaged_and_errors_remain_visible(self):
        client = StubClient()
        row = evaluate_case(fixture(), client, lambda q, ids: [match(ids[0], "7 дней")], "eval-owned-case-")
        other = copy.deepcopy(row)
        other["id"] = "single"
        other["retrieval"].update(hits=1, expected=1, recall_at_5=1)
        summary = summarize([row, other])["all"]
        self.assertEqual(summary["cli_gold_fragments"], 3)
        self.assertAlmostEqual(summary["cli_recall_at_5"], 2/3)
        self.assertEqual(summary["cli_macro_recall_at_5"], .75)


class PaidPilotPolicy(unittest.TestCase):
    def policy(self):
        return {"EVAL_RUN_ID": "docmind-eval-abc", "EVAL_PROVIDER": "yandex", "CHAT_PROVIDER": "yandex", "EMBEDDING_PROVIDER": "yandex",
                "DATABASE_URL": "postgres://docmind:eval_local@postgres:5432/docmind_eval?sslmode=disable", "YANDEX_API_KEY": "synthetic-key", "YANDEX_FOLDER_ID": "synthetic-folder",
                "EVAL_ALLOW_PAID_CALLS": "yes", "EVAL_MAX_CALLS": "30", "EVAL_RUN_BUDGET_RUB": "10", "AI_DAILY_BUDGET_RUB": "10", "WORKER_MAX_ATTEMPTS": "1",
                "EMBEDDING_REVISION": "latest", "EMBEDDING_SPACE_EPOCH": "", "AI_CHAT_INPUT_RUB_PER_1K": "0.5",
                "AI_CHAT_OUTPUT_RUB_PER_1K": "1.2", "AI_EMBEDDING_RUB_PER_1K": "0.0101"}

    def test_paid_mode_requires_consent_and_exact_policy(self):
        self.assertEqual(require_isolation(self.policy()), "docmind-eval-abc")
        for key, value in [("EVAL_ALLOW_PAID_CALLS", ""), ("AI_DAILY_BUDGET_RUB", "100"), ("WORKER_MAX_ATTEMPTS", "3"), ("EVAL_MAX_CALLS", "300"), ("EVAL_RUN_BUDGET_RUB", "100"), ("YANDEX_API_KEY", "")]:
            with self.subTest(key=key), self.assertRaises(ValueError):
                require_isolation(dict(self.policy(), **{key: value}))

    def test_paid_cli_error_persists_partial_report(self):
        import evaluate
        from unittest.mock import patch

        class OfflineClient(StubClient):
            questions = 0

            def call(self, method, path, *args):
                if path == "/readyz":
                    return {}
                if path == "/api/v1/usage":
                    return dict(day_utc="2026-12-14", calls=0, estimated_rub="0", reserved_rub="0",
                                pending_calls=0, unknown_calls=0, reservation_overruns=0)
                if path == "/api/v1/questions":
                    self.questions += 1
                return super().call(method, path, *args)

        client = OfflineClient()
        client.docs.clear()
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            images = dict.fromkeys(("api", "worker", "evaluate", "migrate", "postgres"), "sha256:" + "a"*64)
            (out / "images.json").write_text(json.dumps(images))
            env = dict(self.policy(), EVAL_CODE_SHA="a"*40, EVAL_CODE_DIRTY="false")
            args = ["evaluate", "--dataset", str(ROOT / "testdata/rag-eval.json"), "--report-dir", tmp]
            with (patch.dict(os.environ, env), patch.object(sys, "argv", args),
                  patch.object(evaluate, "Client", return_value=client), patch.object(evaluate.signal, "signal"),
                  patch.object(evaluate.subprocess, "run", side_effect=RuntimeError("CLI failed"))):
                self.assertEqual(evaluate.main(), 1)
            row = json.loads((out / "results.jsonl").read_text(encoding="utf-8"))
            summary = json.loads((out / "summary.json").read_text(encoding="utf-8"))
            manifest = json.loads((out / "manifest.json").read_text(encoding="utf-8"))
            self.assertEqual(manifest["dataset_version"], "documents-v2/annotations-v4")
            self.assertEqual(row["errors"][0]["stage"], "search_cli")
            self.assertEqual(summary["all"]["error_cases"], 1)
            self.assertEqual(summary["incomplete_cases"], 4)
            self.assertIn("Лимит прогона", (out / "REPORT.md").read_text(encoding="utf-8"))
            self.assertEqual(client.questions, 0)
            self.assertFalse(client.docs)

    def test_pilot_fixes_case_ids_and_request_bound(self):
        cases = load_cases(ROOT / "testdata/rag-eval.json")
        selected, planned = pilot_cases(cases)
        self.assertEqual([c["id"] for c in selected], ["russian", "absent", "table", "conflict", "injection"])
        self.assertEqual(planned, 21)
        with self.assertRaises(ValueError):
            pilot_cases(cases[1:])
        long = copy.deepcopy(cases)
        long[0]["documents"][0] = "x" * 1001
        with self.assertRaises(ValueError):
            pilot_cases(long)
        many = copy.deepcopy(cases)
        many[0]["documents"] *= 30
        with self.assertRaises(ValueError):
            pilot_cases(many)

    def test_ledger_boundaries_stop_further_cases(self):
        usage = {"day_utc": "2026-12-14", "calls": 21, "estimated_rub": "0.7", "reserved_rub": "0", "pending_calls": 0, "unknown_calls": 0, "reservation_overruns": 0}
        check_pilot_usage(usage, "2026-12-14", 5)
        for changes in ({"day_utc": "2026-12-15"}, {"calls": 29}, {"pending_calls": 1}, {"unknown_calls": 1}, {"reservation_overruns": 1}, {"estimated_rub": "9.9", "reserved_rub": "0.1"}):
            with self.subTest(changes=changes), self.assertRaises(RuntimeError):
                check_pilot_usage(dict(usage, **changes), "2026-12-14", 5)


@unittest.skipUnless(os.environ.get("EVAL_RUN_ID"), "Requires owned offline Compose stack")
class RealFailureCleanup(unittest.TestCase):
    def test_api_error_cleans_owned_files_but_preserves_sentinel(self):
        run = require_isolation(os.environ)
        client = Client("http://api:8080")
        deadline = time.monotonic() + 60
        while True:
            try:
                client.call("GET", "/readyz")
                break
            except Exception:
                if time.monotonic() > deadline:
                    self.fail("API never became ready")
                time.sleep(.1)
        self.assertEqual(client.documents(), [])
        sentinel = client.upload("sentinel-" + run + ".txt", "Synthetic sentinel " + run)
        prefix = "eval-" + run + "-failure-probe-"

        class InvalidQuestion(Client):
            def call(self, method, path, body=None, content="application/json"):
                if method == "POST" and path == "/api/v1/questions":
                    body = b'{}'
                return super().call(method, path, body, content)

        try:
            row = evaluate_case(fixture(), InvalidQuestion("http://api:8080"), lambda q, ids: [], prefix)
            self.assertEqual(row["status"], "error")
            self.assertTrue(any("HTTP 400" in e["message"] and e["stage"] == "answer_api" for e in row["errors"]))
            self.assertEqual({d["id"] for d in client.documents()}, {sentinel["id"]})
            self.assertEqual(len(row["cleanup"]["deleted"]), 2)
            self.assertEqual(row["cleanup"]["remaining"], [])
            row["sentinel_preserved"] = True
            Path("/report/failure-probe.json").write_text(json.dumps(row, ensure_ascii=False, indent=2), encoding="utf-8")
        finally:
            cleanup(client, prefix)
            client.call("DELETE", "/api/v1/documents/" + sentinel["id"])



class ImageEvidence(unittest.TestCase):
    def test_requires_all_container_ids(self):
        from evaluate import verified_images
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "images.json"
            images = dict.fromkeys(("api", "worker", "evaluate", "migrate", "postgres"), "sha256:" + "a"*64)
            for bad in (None, {}, dict(images, evaluate=None), dict(images, worker="local")):
                path.write_text(json.dumps(bad))
                with self.assertRaises(ValueError):
                    verified_images(path)
            path.write_text(json.dumps(images))
            self.assertEqual(verified_images(path), images)


if __name__ == "__main__":
    unittest.main()
