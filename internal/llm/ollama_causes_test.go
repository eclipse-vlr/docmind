package llm

import "testing"

func TestLocalCauseEvidence(t *testing.T) {
	const quote = "Рейс перенесли из-за тумана."
	const comparison = "В расписании А — 15 минут, в расписании Б — 25 минут."
	in := ChatRequest{Fragments: []Fragment{
		{ID: "s1", Text: "Расписание А. В пути 15 минут. " + quote},
		{ID: "s2", Text: "Расписание Б. В пути 25 минут. Рейс не отменили из-за снега."},
	}}
	for _, tc := range []struct {
		name, question, answer, want string
		ids                          []string
	}{
		{"unsupported extra sentence", "Сравни расписания.", comparison + " Различие связано с погодой.", "Различие: " + comparison, []string{"s1", "s2"}},
		{"ordinary comparison", "Сравни расписания.", comparison, comparison, []string{"s2", "s1"}},
		{"exact cause", "Почему перенесли рейс?", quote, quote, []string{"s1"}},
		{"no citation for cause", "Почему перенесли рейс?", quote, "", []string{"s2"}},
		{"wrong subject", "Почему задержали поезд?", "Поезд задержали из-за тумана.", "", []string{"s1"}},
		{"dropped negation", "Почему отменили рейс?", "Рейс отменили из-за снега.", "", []string{"s2"}},
		{"facts only", "Почему расписания расходятся?", comparison, "", []string{"s1", "s2"}},
		{"unsupported inline", "Сравни расписания.", "Время в пути отличается из-за ветра.", "", []string{"s1", "s2"}},
		{"mixed", "Почему перенесли рейс?", quote + " Вероятно, из-за штормового ветра.", quote, []string{"s1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in.Question = tc.question
			got := guardLocalCauses(in, ChatResult{Answer: tc.answer, SourceIDs: tc.ids})
			if got.Answer != tc.want || got.InsufficientContext != (tc.want == "") || (got.InsufficientContext && len(got.SourceIDs) > 0) {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestLocalReasonAfterRefusal(t *testing.T) {
	const question = "Почему перенесли рейс?"
	const statement = "Рейс перенесли из-за тумана."
	for _, tc := range []struct{ question, first, second, want string }{
		{question, statement, "Сбор в 10:00.", statement},
		{question, statement, "Рейс перенесли вследствие поломки.", ""},
		{question, "Рейс не перенесли из-за тумана.", "Утром был туман.", ""},
		{question, "Рейс перенесли.", "Выезд отменили из-за тумана.", ""},
		{"Почему перенесли вечерний рейс?", statement, "Рейс вечерний.", ""},
		{"Когда перенесли рейс?", statement, "", ""},
	} {
		in := ChatRequest{Question: tc.question, Fragments: []Fragment{{ID: "s1", Text: tc.first}, {ID: "s2", Text: tc.second}}}
		got := guardLocalCauses(in, ChatResult{InsufficientContext: true})
		if got.Answer != tc.want || got.InsufficientContext != (tc.want == "") || (tc.want != "" && (len(got.SourceIDs) != 1 || got.SourceIDs[0] != "s1")) {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

func TestCauseEventScope(t *testing.T) {
	const flight = "Рейс перенесли из-за тумана."
	const why = "Почему рейс перенесли?"
	for _, tc := range []struct {
		name, q, doc, quote string
		valid               bool
	}{
		{"reverse roles", "Почему ООО «Север» купило ООО «Юг»?", "ООО «Юг» купило ООО «Север» из-за долгов.", "ООО «Юг» купило ООО «Север» из-за долгов.", false},
		{"matching roles", "Почему ООО «Север» купило ООО «Юг»?", "ООО «Север» купило ООО «Юг» из-за долгов.", "ООО «Север» купило ООО «Юг» из-за долгов.", true},
		{"qualified after", why, flight + " Это лишь предположение. Подлинная причина неизвестна.", flight, false},
		{"qualified before", why, "По предварительным данным: " + flight, flight, false},
		{"hypothesis before", why, "Это только гипотеза. " + flight, flight, false},
		{"withdrawn", why, flight + " Эту версию опровергли.", flight, false},
		{"unrelated qualification", why, "Цена неизвестна. " + flight, flight, true},
		{"question", why, "Рейс перенесли из-за тумана? Это только предположение.", flight, false},
		{"terminal question", why, "Рейс перенесли из-за тумана?", flight, false},
		{"other date", "Почему сегодня рейс перенесли?", flight + " Сегодня причина неизвестна.", flight, false},
		{"yesterday", "Почему сегодня рейс перенесли?", "Вчера рейс перенесли из-за тумана. Сегодня причина неизвестна.", "Вчера рейс перенесли из-за тумана.", false},
		{"other event", why, "Поезд отменили из-за ремонта.", "Поезд отменили из-за ремонта.", false},
		{"wrong action", why, "Рейс отменили из-за тумана.", "Рейс отменили из-за тумана.", false},
		{"valid date", "Почему сегодня перенесли рейс?", "Сегодня рейс перенесли из-за тумана.", "Сегодня рейс перенесли из-за тумана.", true},
		{"valid heading", "Почему в филиале продлили срок выдачи книг?", "Правила «Филиал». Срок выдачи книг продлили из-за ремонта.", "Срок выдачи книг продлили из-за ремонта.", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := ChatRequest{Question: tc.q, Fragments: []Fragment{{ID: "s1", Text: tc.doc}}}
			for _, out := range []ChatResult{{InsufficientContext: true}, {Answer: tc.quote, SourceIDs: []string{"s1"}}} {
				got := guardLocalCauses(in, out)
				if tc.valid {
					if got.Answer != tc.quote || got.InsufficientContext {
						t.Errorf("lost evidence: %+v", got)
					}
				} else if !got.InsufficientContext || got.Answer != "" || len(got.SourceIDs) > 0 {
					t.Errorf("refusal=%v: %+v", out.InsufficientContext, got)
				}
			}
		})
	}
}
