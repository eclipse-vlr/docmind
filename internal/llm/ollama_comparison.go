package llm

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	numberToken      = regexp.MustCompile(`[0-9]+`)
	difference       = regexp.MustCompile(`(?i)(расхожд|различ|противореч|отлича)`)
	deniedDifference = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:нет|не|без|отсутству\p{L}*)(?:$|[^\p{L}])`)
	compareRequest   = regexp.MustCompile(`(?i)^\s*(?:сравни(?:те)?|сопоставь(?:те)?)\s+([\p{L} -]+) «[\p{L} -]+» и «[\p{L} -]+»(?:[.,]?\s+(?:и\s+)?укажи(?:те)? (различие|расхождение|противоречие|причину расхождения|суммарное время))?[.?!]?\s*$`)
	durationSubject  = regexp.MustCompile(`^На ([\p{L} -]+) отведено $`)
	extraRequest     = regexp.MustCompile(`(?i)(?:на сколько|насколько|вычисл|рассчита|объясн|процент|разниц|какой|какая|какое|поясни|покажи|предложи)`)
	namedTitle       = regexp.MustCompile(`«[\p{L} -]{1,40}»`)
	directValue      = regexp.MustCompile(`(?i) (?:составляет|составляют|отведено|передано|отправлено|выделено|занимает|равно|равна|равен|стоит) $`)
	exactQuantity    = regexp.MustCompile(`^([\p{L} -]+ )([1-9][0-9]*) (\p{L}+)\.?$`)
)

// Keep titles verbatim and avoid generating inflected names twice. Only
// shorten parallel statements with the same wording before a single value.
func formatLocalComparison(in ChatRequest, out ChatResult) ChatResult {
	request := compareRequest.FindStringSubmatch(in.Question)
	if out.InsufficientContext || len(out.SourceIDs) != 2 || request == nil ||
		strings.Contains(strings.ToLower(request[1]), " и ") || deniedDifference.MatchString(out.Answer) || whyQuestion.MatchString(in.Question) || extraRequest.MatchString(in.Question) {
		return out
	}
	names := namedTitle.FindAllString(in.Question, -1)
	if len(names) != 2 || names[0] == names[1] {
		return out
	}
	quantities := quantityInText.FindAllStringSubmatch(out.Answer, -1)
	task := strings.ToLower(request[2])
	compound := task == "суммарное время" || task == "причину расхождения"
	var values [2]string
	var amounts [2]string
	var evidence [2][]string
	var prefix, number, unit string
	for _, id := range out.SourceIDs {
		var text string
		for _, f := range in.Fragments {
			if f.ID == id {
				text = f.Text
				break
			}
		}
		title := documentTitle.FindStringSubmatch(text)
		if title == nil {
			return out
		}
		name := "«" + title[1] + "»"
		index := 0
		if name == names[1] {
			index = 1
		} else if name != names[0] {
			return out
		}
		if values[index] != "" {
			return out
		}
		body := strings.TrimSpace(text[len(title[0]):])
		parts := statements(body)
		if len(parts) == 0 || len(numberToken.FindAllString(body, 2)) != 1 || qualified(parts, 0) {
			return out
		}
		m := exactQuantity.FindStringSubmatch(parts[0])
		if m == nil || !directValue.MatchString(m[1]) || strings.Contains(strings.ToLower(m[1]), " не ") {
			return out
		}
		if !compound && !slices.ContainsFunc(quantities, func(q []string) bool { return q[1] == m[2] && q[2] == m[3] }) {
			return out
		}
		if prefix != "" && (prefix != m[1] || number == m[2] || !sameComparisonUnit(unit, m[3])) {
			return out
		}
		prefix, number, unit = m[1], m[2], m[3]
		amounts[index] = number
		evidence[index] = parts
		values[index] = number + " " + unit
	}
	// Only shorten requests whose every part we can answer.
	var detail string
	subject := durationSubject.FindStringSubmatch(prefix)
	// The model sometimes returns just the total. Recover both operands
	// only for a duration explicitly tied to the activity in the question.
	matchedDuration := subject != nil && matchesDuration(request[1], subject[1])
	if compound && (!matchedDuration || durationForms(unit)[0] == "") {
		return out
	}
	switch task {
	case "суммарное время":
		total, ok := durationTotal(amounts, unit)
		if !ok {
			return out
		}
		detail = " Всего " + total + "."
	case "причину расхождения":
		reason := durationReason(subject[1], evidence)
		if reason == "" {
			reason = "Подтвердить причину расхождения не удалось."
		}
		detail = " " + reason
	default:
		if !difference.MatchString(out.Answer) && !(matchedDuration && (task == "различие" || task == "расхождение")) {
			return out
		}
	}
	out.Answer = "Значения различаются. " + names[0] + " — " + values[0] + ", " + names[1] + " — " + values[1] + "." + detail
	return out
}

// Match common accusative/genitive pairs such as стоянку/стоянки.
// An unsupported inflection leaves the original response alone.
func matchesDuration(request, activity string) bool {
	topic, _, ok := strings.Cut(strings.ToLower(request), " в ")
	if !ok {
		return false
	}
	noun, ok := strings.CutPrefix(topic, "время ")
	if !ok || len([]rune(noun)) < 3 {
		return false
	}
	base := strings.TrimSuffix(activity, "у")
	return base != activity && (noun == base+"и" || noun == base+"ы") ||
		strings.HasSuffix(activity, "ю") && noun == strings.TrimSuffix(activity, "ю")+"и"
}

func durationForms(unit string) [3]string {
	var forms [3]string
	switch unit {
	case "секунда", "секунды", "секунд":
		forms = [3]string{"секунда", "секунды", "секунд"}
	case "минута", "минуты", "минут":
		forms = [3]string{"минута", "минуты", "минут"}
	case "час", "часа", "часов":
		forms = [3]string{"час", "часа", "часов"}
	case "день", "дня", "дней":
		forms = [3]string{"день", "дня", "дней"}
	}
	return forms
}

func sameComparisonUnit(a, b string) bool {
	if forms := durationForms(a); forms[0] != "" || durationForms(b)[0] != "" {
		return forms == durationForms(b)
	}
	return sameUnit(a, b)
}

// Bound both inputs before adding so the result always fits in int64.
func durationTotal(amounts [2]string, unit string) (string, bool) {
	forms := durationForms(unit)
	if forms[0] == "" {
		return "", false
	}
	var total int64
	for _, v := range amounts {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			return "", false
		}
		total += n
	}
	form := 2
	if total%100 < 11 || total%100 > 14 {
		switch total % 10 {
		case 1:
			form = 0
		case 2, 3, 4:
			form = 1
		}
	}
	return strconv.FormatInt(total, 10) + " " + forms[form], true
}

var purposeLink = regexp.MustCompile(`(?i)(?: для того)?, чтобы `)
var historicalContext = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:вчера|позавчера|ранее|прежде|тогда|прошл\p{L}*|предыдущ\p{L}*|прежн\p{L}*|архивн\p{L}*|устаревш\p{L}*|старом|старой|назад)(?:$|[^\p{L}])`)

// Only quote a single explanation directly attached to the allocation.
// Extra sentences may introduce another period or retract a statement.
// Never fall back to a model quote that lost that surrounding context.
func durationReason(subject string, evidence [2][]string) string {
	var reason string
	for _, parts := range evidence {
		if len(parts) == 1 {
			continue
		}
		if len(parts) != 2 || reason != "" || qualified(parts, 1) {
			return ""
		}
		sentence := parts[1]
		if strings.ContainsAny(sentence, "?!;") || historicalContext.MatchString(sentence) {
			return ""
		}
		link := purposeLink.FindStringIndex(sentence)
		if link == nil {
			link = explicitLink.FindStringIndex(sentence)
		}
		if link == nil || strings.Trim(strings.TrimSpace(sentence[link[1]:]), ".") == "" {
			return ""
		}
		event := strings.ToLower(sentence[:link[0]])
		switch event {
		case subject + " продлили", subject + " сократили", subject + " увеличили":
			reason = sentence
		default:
			return ""
		}
	}
	return reason
}

// The source supplies the spelling. This check only recognizes common
// differences between Russian counting forms, never converts quantities.
func sameUnit(a, b string) bool {
	if a == b {
		return true
	}
	// Match common singular/plural endings, including a fleeting vowel
	// before the final к. Keep short symbols and abbreviations exact.
	stem := func(word string) string {
		if strings.HasSuffix(word, "ок") {
			return strings.TrimSuffix(word, "ок") + "к"
		}
		for _, ending := range []string{"ов", "ей", "а", "ы", "и", "я"} {
			if strings.HasSuffix(word, ending) {
				return strings.TrimSuffix(word, ending)
			}
		}
		return word
	}
	x := stem(a)
	return len([]rune(x)) >= 3 && x == stem(b)
}
