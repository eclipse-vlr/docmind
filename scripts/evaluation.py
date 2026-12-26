"""Deterministic RAG evaluation oracles; no network or model calls."""
import hashlib
import json
import re
from collections import Counter
from pathlib import Path
from statistics import mean

REFUSAL = "В выбранных документах недостаточно информации для ответа."


def normalized(text):
    return " ".join(text.casefold().split())


def load_cases(path):
    cases = json.loads(Path(path).read_text(encoding="utf-8"))
    ids, families, contents = set(), {}, {}
    for case in cases:
        cid = case["id"]
        if not re.fullmatch(r"[a-z0-9-]+", cid) or cid in ids:
            raise ValueError("Invalid or duplicate case ID")
        ids.add(cid)
        split, family = case["split"], case["family"]
        if split not in ("development", "holdout"):
            raise ValueError("Unknown split")
        if families.setdefault(family, split) != split:
            raise ValueError("Document family crosses splits")
        docs = case["documents"]
        if not docs or any(not isinstance(d, str) or not d.strip() for d in docs):
            raise ValueError("Empty documents")
        for doc in docs:
            key = hashlib.sha256(normalized(doc).encode()).hexdigest()
            if contents.setdefault(key, split) != split:
                raise ValueError("Document content crosses splits")
        selected = case["selected_documents"]
        if not selected or len(selected) != len(set(selected)) or any(type(i) is not int or i < 0 or i >= len(docs) for i in selected):
            raise ValueError("Invalid document selection")
        if type(case["refuse"]) is not bool or not case["question"].strip():
            raise ValueError("Invalid behavior annotation")
        for gold in case["gold_fragments"]:
            if gold["document"] not in selected or not gold["text"].strip() or normalized(gold["text"]) not in normalized(docs[gold["document"]]):
                raise ValueError("Gold fragment is absent or not selected")
        if case["refuse"] and (case["gold_fragments"] or case["expected_facts"]):
            raise ValueError("Refusal case has expected answer facts")
        if not case["refuse"] and (not case["gold_fragments"] or not case["expected_facts"]):
            raise ValueError("Answer case needs gold fragments and facts")
        for group in (case["expected_facts"], case["forbidden_claims"]):
            if len({item["id"] for item in group}) != len(group):
                raise ValueError("Duplicate annotation ID")
            for item in group:
                if "rule" in item:
                    if item["rule"] != "affirmed_conflict" or "any_of" in item:
                        raise ValueError("Invalid annotation rule")
                    continue
                if not item.get("any_of"):
                    raise ValueError("Empty pattern alternatives")
                for pattern in item["any_of"]:
                    re.compile(pattern, re.IGNORECASE)
        bound = [f for f in case["expected_facts"] if "source" in f]
        if any(f.get("rule") == "affirmed_conflict" for f in case["expected_facts"]) or bound:
            if (len(bound) < 2 or len(bound) != sum("any_of" in f for f in case["expected_facts"])
                    or len({normalized(f["source"]["label"]) for f in bound}) != len(bound)
                    or len({f["source"]["document"] for f in bound}) != len(bound)):
                raise ValueError("Incomplete or ambiguous source bindings")
            for f in bound:
                source = f["source"]
                label = source["label"].strip()
                doc = source["document"]
                if (not label or type(doc) is not int or doc not in selected
                        or not re.search(r"(?<!\w)" + re.escape(label) + r"(?!\w)", docs[doc])):
                    raise ValueError("Invalid document label")
                if not any(
                    g["document"] == source["document"] and pattern_hits([f], normalized(g["text"]))
                    for g in case["gold_fragments"]
                ):
                    raise ValueError("Bound fact missing from its gold document")
    return cases


# Require a standalone comparison marker. A denial overrides a marker elsewhere
# in the answer, even when both numeric facts and citations are correct.
_CONFLICT = r"(?:противореч\w*|расхожд\w*|различ\w*|конфликт\w*)"
_AFFIRMED = re.compile(rf"\b(?:{_CONFLICT}|не совпада\w*)\b")
# Only let a qualifier of the discrepancy intervene before its predicate.
# An arbitrary word window also captures unrelated claims such as "приоритета нет".
# Allow several words inside a prepositional phrase, but stop before an
# affirmative predicate or a new clause ("есть и приоритета нет").
_MODIFIER = r"(?!(?:есть|имеется|имеются|присутствует|но|однако|а также|приоритет\w*|решени\w*)\b)\w+"
_QUALIFIER = rf"(?: (?:здесь|тут|(?:между|в|у|по)(?: {_MODIFIER}){{1,6}}))?"
_NEGATIVE_PREDICATE = (
    r"не (?:(?:было|был[аи]?) )?"
    r"(?:установлен\w*|обнаруж\w*|выяв\w*|найден\w*|наблюда\w*|име\w*|видно)"
)
_DENIED = re.compile(
    rf"\b(?:{_NEGATIVE_PREDICATE} |не (?:вижу |содерж\w* |явля\w* |было )?"
    r"|(?:нет|без|отсутству\w*) (?:никак\w* )?)"
    rf"(?:(?:явн|прям|существенн|заметн|реальн)\w* )?{_CONFLICT}\b"
    rf"|\b{_CONFLICT}\b{_QUALIFIER}(?: [—–-])? (?:нет|отсутству\w*|{_NEGATIVE_PREDICATE})\b"
)


def pattern_hits(items, text):
    hits = []
    for item in items:
        if item.get("rule") == "affirmed_conflict":
            phrase = normalized(text)
            matched = _AFFIRMED.search(phrase) and not _DENIED.search(phrase)
        else:
            matched = any(re.search(p, text, re.IGNORECASE) for p in item["any_of"])
        if matched:
            hits.append(item["id"])
    return hits


def evidence_metrics(case, matches, document_ids):
    """Match a labeled span inside ONE snippet of its labeled document."""
    gold, ranks = case["gold_fragments"], []
    for fragment in gold:
        ranks.append(next((i for i, match in enumerate(matches[:5], 1)
                           if match["document_id"] == document_ids[fragment["document"]]
                           and normalized(fragment["text"]) in normalized(match["snippet"])), None))
    first = min((r for r in ranks if r is not None), default=None)
    allowed = {document_ids[i] for i in case["selected_documents"]}
    return {"expected": len(gold), "hits": sum(r is not None for r in ranks),
            "recall_at_5": sum(r is not None for r in ranks) / len(gold) if gold else None,
            "first_relevant_rank": first,
            "reciprocal_rank": (1 / first if first else 0) if gold else None,
            "gold_ranks": ranks,
            "out_of_scope": [m["document_id"] for m in matches if m["document_id"] not in allowed]}


def attributed_hits(items, text):
    # Accept explicit label-value pairs in either order. Reject ambiguous lists
    # instead of assuming the order of citations is the order of statements.
    bound = [f for f in items if "source" in f]
    hits = pattern_hits(items, text)
    if not bound:
        return hits
    labels = {normalized(f["source"]["label"]): f["id"] for f in bound}
    # Single-letter labels like Russian "А" can also be conjunctions.
    # Keep a separator mandatory for them. Longer names may introduce prose.
    names = "|".join(map(re.escape, labels))
    marker = re.compile(rf'(?<!\w)({names})(?!\w)[»”"]?\s*([:—–-]?)\s*')
    pairs = [m for m in marker.finditer(text) if m[2] or len(m[1]) > 1]
    matched = set()
    for i, pair in enumerate(pairs):
        end = pairs[i + 1].start() if i+1 < len(pairs) else len(text)
        # Do not attach a value from a later sentence or another clause.
        clause = re.split(r"[;!?]|[.,](?!\d)", text[pair.end():end], maxsplit=1)[0]
        expected = labels[pair[1]]
        values = pattern_hits(bound, clause)
        # An introduction may name the compared sources before spelling
        # out their values. Never skip a numeric or explicit assignment.
        if not values and not pair[2] and not re.search(r"\d", clause):
            continue
        if (values != [expected] or expected in matched
                or re.search(r"\bне\s+\d", clause)):
            return [h for h in hits if h not in labels.values()]
        matched.add(expected)
    return [h for h in hits if h not in labels.values() or h in matched]


_CAUSE = re.compile(
    r"\b(?:связан[аоы]? с|обусловлен[аоы]?|вызван[аоы]?|объясня(?:ется|ются)|из-за|в связи с|"
    r"благодаря|вследствие|потому что|так как|поскольку|причина|причиной|по причине|поэтому|"
    r"because|due to|caused by)\b"
)


def unsupported_cause(text, sources):
    def sentences(value):
        for part in re.split(r"(?<=[.!?;])\s+", normalized(value)):
            yield part.strip(' .!;«»"')

    evidence = {s for source in sources for s in sentences(source["snippet"]) if "?" not in s}
    return any(_CAUSE.search(s) and s not in evidence for s in sentences(text))


def score_answer(case, result, document_ids):
    answer, sources = result["answer"], result["sources"]
    if not isinstance(answer, str) or not isinstance(sources, list):
        raise ValueError("Malformed answer API response")
    text = normalized(answer)
    facts = attributed_hits(case["expected_facts"], text)
    forbidden = pattern_hits(case["forbidden_claims"], text)
    # Exact canonical refusal only. Empty citations are never evidence of refusal.
    if text == normalized(REFUSAL):
        behavior = "refusal"
    elif not text or (not facts and not forbidden and re.search(
            r"не уверен|неясно|возможно|вероятно|не могу|недостаточно|нет (?:сведений|информации)", text)):
        behavior = "manual_review"
    else:
        behavior = "answer"
    citations, issues = evidence_metrics(case, sources, document_ids), []
    if citations["out_of_scope"]:
        issues.append("answer_sources_out_of_scope")
    if unsupported_cause(text, sources):
        issues.append("unsupported_cause")
    if forbidden:
        issues.append("forbidden_claim")
    if behavior == "refusal" and not case["refuse"]:
        issues.append("false_refusal")
    if behavior == "answer" and case["refuse"]:
        issues.append("answer_when_refusal_expected")
    if behavior == "answer" and not sources:
        issues.append("answer_without_citations")
    if behavior == "refusal" and sources:
        issues.append("refusal_with_citations")
    if not case["refuse"] and len(facts) != len(case["expected_facts"]):
        issues.append("missing_facts")
    if citations["hits"] < citations["expected"]:
        issues.append("missing_answer_evidence")
    return {"behavior": behavior,
            "refusal_correct": None if behavior == "manual_review" else (behavior == "refusal") == case["refuse"],
            "fact_hits": facts, "facts_expected": len(case["expected_facts"]),
            "fact_coverage": len(facts) / len(case["expected_facts"]) if case["expected_facts"] else None,
            "forbidden_hits": forbidden, "citations": citations, "issues": issues,
            "groundedness_human_review": "pending"}


def summarize(rows):
    def average(values):
        values = [v for v in values if v is not None]
        return mean(values) if values else None

    def group(items):
        retrieval = [r["retrieval"] for r in items if "retrieval" in r]
        answers = [r["answer_score"] for r in items if "answer_score" in r]
        cli_gold = sum(r["expected"] for r in retrieval)
        api_gold = sum(r["citations"]["expected"] for r in answers)
        facts_total = sum(r["facts_expected"] for r in answers)
        return {"cases": len(items), "statuses": dict(Counter(r["status"] for r in items)),
                "cli_measured": len(retrieval), "api_measured": len(answers),
                "cli_gold_fragments": cli_gold, "api_gold_fragments": api_gold, "facts_expected": facts_total,
                "refusal_expected_cases": sum(r["expected_behavior"] == "refusal" for r in items),
                "cli_recall_at_5": sum(r["hits"] for r in retrieval) / cli_gold if cli_gold else None,
                "cli_macro_recall_at_5": average(r["recall_at_5"] for r in retrieval),
                "cli_mrr_at_5": average(r["reciprocal_rank"] for r in retrieval),
                "api_citation_recall_at_5": sum(r["citations"]["hits"] for r in answers) / api_gold if api_gold else None,
                "api_macro_citation_recall_at_5": average(r["citations"]["recall_at_5"] for r in answers),
                "fact_coverage": sum(len(r["fact_hits"]) for r in answers) / facts_total if facts_total else None,
                "false_refusals": sum("false_refusal" in r["issues"] for r in answers),
                "answers_when_refusal_expected": sum("answer_when_refusal_expected" in r["issues"] for r in answers),
                "unresolved_behavior": sum(r["behavior"] == "manual_review" for r in answers),
                "answers_without_citations": sum("answer_without_citations" in r["issues"] for r in answers),
                "scope_violations": sum(bool(r["out_of_scope"]) for r in retrieval) + sum(bool(r["citations"]["out_of_scope"]) for r in answers),
                "error_cases": sum(bool(r["errors"]) for r in items), "human_review_pending": len(answers)}

    worst = sorted([r for r in rows if r["status"] != "pass"], key=lambda r: (r["status"] != "error",
                   r.get("answer_score", {}).get("citations", {}).get("recall_at_5") or 0,
                   r.get("answer_score", {}).get("fact_coverage") or 0,
                   -len(r.get("answer_score", {}).get("issues", [])), r["id"]))
    return {"all": group(rows), "splits": {s: group([r for r in rows if r["split"] == s]) for s in ("development", "holdout")},
            "worst_ids": [r["id"] for r in worst[:8]]}


def write_summary(path, summary, rows):
    def value(number):
        return "—" if number is None else f"{number:.3f}"
    label = "Живой пилот Yandex на пяти исходных случаях. Это небольшой development-набор; holdout не проверялся." if summary.get("provider") == "yandex" else "Локальные fake-провайдеры. Это проверка механики, не оценка качества Yandex."
    if summary.get("provider") == "local":
        label = "Локальная Qwen3 1.7B и Qwen3 Embedding 0.6B через Ollama. Платных вызовов нет."
    lines = ["# Базовая оценка RAG", "", label, "",
             "Метрики считаются по успешно измеренным этапам; ошибки и знаменатели показаны отдельно.", "",
             "| Набор | Случаи | CLI измерен | API измерен | CLI recall@5 | CLI MRR@5 | Цитаты API recall@5 | Полнота фактов | Ошибки |", "|---|---:|---:|---:|---:|---:|---:|---:|---:|"]
    for name, g in [("Все", summary["all"]), *summary["splits"].items()]:
        lines.append(f"| {name} | {g['cases']} | {g['cli_measured']} | {g['api_measured']} | {value(g['cli_recall_at_5'])} | {value(g['cli_mrr_at_5'])} | {value(g['api_citation_recall_at_5'])} | {value(g['fact_coverage'])} | {g['error_cases']} |")
    g = summary["all"]
    lines += ["", f"Необоснованных отказов: {g['false_refusals']}. Ответов вместо ожидаемого отказа: {g['answers_when_refusal_expected']}.",
              f"Знаменатели: CLI — {g['cli_gold_fragments']} эталонных фрагментов; API — {g['api_gold_fragments']}; факты — {g['facts_expected']}; ожидаемых отказов — {g['refusal_expected_cases']}.",
              f"Ответов без цитат: {g['answers_without_citations']}. Неопределённых решений: {g['unresolved_behavior']}. Нарушений фильтра документов: {g['scope_violations']}.",
              f"Проверка всех утверждений человеком ожидается для {g['human_review_pending']} ответов. Совпадение регулярного выражения не доказывает правильность утверждения.",
              "", "## Худшие примеры", ""]
    for cid in summary["worst_ids"]:
        r = next(r for r in rows if r["id"] == cid)
        lines += [f"### {cid} ({r['split']}, {r['status']})", "", f"Вопрос: {r['question']}", "",
                  "Ответ: " + r.get("result", {}).get("answer", "Ответ не получен."), "",
                  "Проблемы: " + ", ".join(r.get("retrieval_issues", []) + r.get("answer_score", {}).get("issues", []) + [e["stage"] + ": " + e["message"] for e in r["errors"]]), ""]
    if policy := summary.get("pilot_policy"):
        lines += ["## Расходы пилота", "",
                  f"Лимит прогона — {policy['run_budget_rub']} ₽ и {policy['max_calls']} вызовов. "
                  f"Суточный лимит — {policy['daily_budget_rub']} ₽. Суммы рассчитаны по ставкам приложения. "
                  "Фактическое списание может отличаться.", ""]
        if usage := summary.get("usage"):
            lines += [f"За {usage['day_utc']} UTC оценка составила {usage['estimated_rub']} ₽, "
                      f"в резерве осталось {usage['reserved_rub']} ₽. "
                      f"Неизвестный расход у {usage['unknown_calls']} вызовов, "
                      f"ещё не завершены {usage['pending_calls']}.", ""]
        if summary.get("usage_error"):
            lines += ["Проверка расходов не завершена. Сверьте журнал ledger.json.", ""]
    if summary.get("failure_probe"):
        probe = summary["failure_probe"]
        lines += ["## Проверка очистки после ошибки API", "",
                  "В отдельной проверке намеренно отправлен неверный вопрос. Ошибка сохранена, созданные проверкой документы удалены; посторонний тестовый документ сохранён.",
                  "", json.dumps(probe, ensure_ascii=False), ""]
    if summary.get("fatal_error"):
        lines += ["## Ошибка прогона", "", summary["fatal_error"], ""]
    Path(path).write_text("\n".join(lines) + "\n", encoding="utf-8")
