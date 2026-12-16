package llm

import "testing"

func TestFormatLocalComparison(t *testing.T) {
	for _, tc := range []struct{ q, a, b, raw, want string }{
		{"Сопоставь время стоянки в графиках «Лето» и «Зима». Укажи расхождение.", "График «Лето». На стоянку отведено 12 минут.", "График «Зима». На стоянку отведено 22 минуты. Стоянку продлили из-за проверки тормозов.", "Расхождение: График «Лето» отведено 12 минут, а график «Зима» — 22 минуты.", "Значения различаются. «Лето» — 12 минут, «Зима» — 22 минуты."},
		{"Сравни вместимость зала в документах «Осень» и «Весна».", "Программа «Весна». Вместимость зала составляет 210 мест.", "Программа «Осень». Вместимость зала составляет 160 мест.", "Вместимость составляет 210 мест и 160 мест. Расхождение: 210 мест в «Весне» и 160 мест в «Осне».", "Значения различаются. «Осень» — 160 мест, «Весна» — 210 мест."},
	} {
		in := ChatRequest{Question: tc.q, Fragments: []Fragment{{ID: "s1", Text: tc.a}, {ID: "s2", Text: tc.b}}}
		for _, ids := range [][]string{{"s1", "s2"}, {"s2", "s1"}} {
			out := ChatResult{Answer: tc.raw, SourceIDs: ids}
			got := formatLocalComparison(in, out)
			if got.Answer != tc.want || got.SourceIDs[0] != ids[0] || got.SourceIDs[1] != ids[1] {
				t.Fatal(got)
			}
		}
	}
}

func TestSkipAmbiguousComparison(t *testing.T) {
	const q = "Сравни время в планах «Сад» и «Дом»."
	const a = "План «Сад». На сбор отведено 12 минут."
	const b = "План «Дом». На сбор отведено 22 минуты."
	const raw = "Расхождение: 12 минут и 22 минуты."
	for _, tc := range []struct{ question, second, answer string }{
		{q, b, "Различий нет: 12 минут и 22 минуты."}, {q, b, "Различие: 112 минут и 22 минуты."},
		{q + " Объясни причину.", b, raw}, {q, b + " Ещё 4 минуты на дорогу.", raw},
		{q, "План «Дом». На сбор отведено до 22 минут.", raw},
		{q, "План «Дом». На выезд отведено 22 минуты.", raw},
		{q, "План «Дом». На сбор отведено 22 часа.", "Различие: 12 минут и 22 часа."},
		{q, b, "Расхождение: 12 минут и 40 минут."}, {q, a, raw}, {q, b, "Не удалось ответить."},
	} {
		in := ChatRequest{Question: tc.question, Fragments: []Fragment{{ID: "s1", Text: a}, {ID: "s2", Text: tc.second}}}
		out := ChatResult{Answer: tc.answer, SourceIDs: []string{"s1", "s2"}}
		if got := formatLocalComparison(in, out); got.Answer != tc.answer {
			t.Errorf("unexpected rewrite: %+v", got)
		}
	}
}

func TestCountQuestionCopiesCitedForm(t *testing.T) {
	for _, tc := range []struct{ q, text, want string }{
		{"Укажи число участков для посадки.", "Для посадки выделено 24 участка.", "24 участка"},
		{"Назови количество ящиков.", "В резерв выделено 24 ящика.", "24 ящика"},
		{"Сколько папок в архиве?", "В архиве 24 папки.", "24 папки"},
		{"Назови количество ящиков.", "Занято 24 места.", "24"},
		{"Укажи число участников.", "В группе 124 участника.", "24"},
	} {
		in := ChatRequest{Question: tc.q, Fragments: []Fragment{{ID: "s1", Text: tc.text}}}
		out := normalizeLocalAnswer(in, ChatResult{Answer: "24", SourceIDs: []string{"s1"}})
		if out.Answer != tc.want {
			t.Errorf("%q: %q", tc.q, out.Answer)
		}
	}
}

func TestCompoundComparison(t *testing.T) {
	const reason = "Стоянку продлили из-за проверки тормозов."
	const values = "Значения различаются. «Лето» — 12 минут, «Зима» — 22 минуты."
	const q = "Сравни время стоянки в графиках «Лето» и «Зима». "
	for _, tc := range []struct{ request, source, raw, want string }{
		{"Укажи причину расхождения.", reason, values + " " + reason, values + " " + reason},
		{"Укажи причину расхождения.", reason, values, values + " " + reason},
		{"Укажи суммарное время.", "", values + " Всего 34 минуты.", values + " Всего 34 минуты."},
		{"Укажи суммарное время.", "", values, values + " Всего 34 минуты."},
		{"Укажи суммарное время.", "", values + " Всего 35 минут.", values + " Всего 34 минуты."},
		{"Укажи причину расхождения.", "Ремонт продлили из-за проверки тормозов.", values, values + " Подтвердить причину расхождения не удалось."},
		{"Укажи причину расхождения.", "Стоянку продлили из-за тумана?", values, values + " Подтвердить причину расхождения не удалось."},
		{"Укажи максимальное время.", "", values + " Максимум 22 минуты.", values + " Максимум 22 минуты."},
		{"Укажи причину и сумму.", reason, values + " " + reason + " Всего 34 минуты.", values + " " + reason + " Всего 34 минуты."},
	} {
		in := ChatRequest{Question: q + tc.request, Fragments: []Fragment{{ID: "a", Text: "График «Лето». На стоянку отведено 12 минут."}, {ID: "b", Text: "График «Зима». На стоянку отведено 22 минуты. " + tc.source}}}
		out := ChatResult{Answer: tc.raw, SourceIDs: []string{"b", "a"}}
		got := formatLocalComparison(in, guardLocalCauses(in, normalizeLocalAnswer(in, out)))
		if got.Answer != tc.want {
			t.Errorf("%s %q: got %q want %q", tc.request, tc.source, got.Answer, tc.want)
		}
	}
}

func TestDurationTotal(t *testing.T) {
	for _, tc := range []struct{ a, b, unit, want string }{
		{"5", "6", "дней", "11 дней"}, {"1", "13", "секунд", "14 секунд"},
		{"8", "13", "минута", "21 минута"}, {"9", "13", "часов", "22 часа"},
		{"14", "97", "минут", "111 минут"}, {"9999999999999", "1", "час", ""},
		{"10", "1", "мест", ""},
	} {
		got, ok := durationTotal([2]string{tc.a, tc.b}, tc.unit)
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%+v: %q, %v", tc, got, ok)
		}
	}
}

func TestComparisonWithOnlyTotalFromModel(t *testing.T) {
	const q = "Сравни время стоянки в графиках «Лето» и «Зима». Укажи суммарное время."
	const raw = "34 минуты"
	for _, tc := range []struct{ question, value, want string }{
		{q, "22 минуты", "Значения различаются. «Лето» — 12 минут, «Зима» — 22 минуты. Всего 34 минуты."},
		{q, "22 часа", raw}, {q, "22 минуты. Ещё 3 минуты на выезд", raw},
		{"Сравни время посадки в графиках «Лето» и «Зима». Укажи суммарное время.", "22 минуты", raw},
	} {
		in := ChatRequest{Question: tc.question, Fragments: []Fragment{{ID: "a", Text: "График «Лето». На стоянку отведено 12 минут."}, {ID: "b", Text: "График «Зима». На стоянку отведено " + tc.value + "."}}}
		got := formatLocalComparison(in, ChatResult{Answer: raw, SourceIDs: []string{"b", "a"}})
		if got.Answer != tc.want {
			t.Errorf("%+v: %q", tc, got.Answer)
		}
	}
}

func TestComparisonReasonScope(t *testing.T) {
	const values = "Значения различаются. «Лето» — 12 минут, «Зима» — 22 минуты."
	const purpose = "Стоянку продлили, чтобы проверить тормоза."
	const old = "Стоянку продлили из-за тумана."
	const unknown = "Подтвердить причину расхождения не удалось."
	for _, tc := range []struct{ name, source, model, want string }{
		{"quoted purpose", purpose, purpose, purpose},
		{"omitted purpose", purpose, "", purpose},
		{"purpose with negation", "Стоянку продлили, чтобы не задерживать посадку.", "", "Стоянку продлили, чтобы не задерживать посадку."},
		{"long conjunction", "Стоянку продлили для того, чтобы проверить тормоза.", "", "Стоянку продлили для того, чтобы проверить тормоза."},
		{"historical example", "Пример из прошлого графика. " + old + " К текущему графику пример не относится.", "", unknown},
		{"quoted historical example", "Пример из прошлого графика. " + old, old, unknown},
		{"withdrawn", old + " Это объяснение отозвано.", old, unknown},
		{"past event", "Стоянку продлили из-за тумана вчера.", "", unknown},
		{"unrelated purpose", "Посадку продлили, чтобы проверить билеты.", "", unknown},
		{"question", "Стоянку продлили, чтобы проверить тормоза?", "", unknown},
		{"two causes", old + " " + purpose, "", unknown},
		{"control", old, "", old},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := ChatRequest{Question: "Сравни время стоянки в графиках «Лето» и «Зима». Укажи причину расхождения.", Fragments: []Fragment{{ID: "a", Text: "График «Лето». На стоянку отведено 12 минут."}, {ID: "b", Text: "График «Зима». На стоянку отведено 22 минуты. " + tc.source}}}
			out := ChatResult{Answer: values, SourceIDs: []string{"a", "b"}}
			if tc.model != "" {
				out.Answer += " " + tc.model
			}
			got := formatLocalComparison(in, guardLocalCauses(in, normalizeLocalAnswer(in, out)))
			if got.Answer != values+" "+tc.want {
				t.Errorf("got %q, want %q", got.Answer, values+" "+tc.want)
			}
		})
	}
}
