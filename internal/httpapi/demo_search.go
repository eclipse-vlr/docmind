package httpapi

import (
	"context"
	"strings"
	"unicode"

	"docmind/internal/llm"
)

// demoSearch is deliberately limited to the vocabulary of the two example
// documents. It quotes a matching line verbatim, without a model or network.
type demoSearch struct{}

func (demoSearch) Chat(ctx context.Context, in llm.ChatRequest) (llm.ChatResult, error) {
	if err := ctx.Err(); err != nil {
		return llm.ChatResult{}, err
	}
	query := demoTerms(in.Question)
	if len(query) == 0 {
		return llm.ChatResult{InsufficientContext: true}, nil
	}
	for _, f := range in.Fragments {
		for line := range strings.Lines(f.Text) {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "Это вымышлен") {
				continue
			}
			terms := demoTerms(line)
			matches := true
			for term := range query {
				if !terms[term] {
					matches = false
					break
				}
			}
			if matches {
				return llm.ChatResult{Answer: line, SourceIDs: []string{f.ID}}, nil
			}
		}
	}
	return llm.ChatResult{InsufficientContext: true, SourceIDs: []string{}}, nil
}

func demoTerms(s string) map[string]bool {
	s = strings.ReplaceAll(strings.ToLower(s), "ё", "е")
	// Preserve "сколько" in price and quantity questions.
	s = strings.Join(strings.Fields(s), " ")
	s = strings.ReplaceAll(s, "во сколько", "когда")
	s = strings.ReplaceAll(s, "что нужно", "нужен")
	terms := map[string]bool{}
	for _, word := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		switch word {
		case "в", "во", "у", "на", "из", "для", "с", "к", "по", "о", "об", "и", "а", "от", "ли", "что", "где", "когда", "как", "какой", "какая", "какие", "какое", "можно", "находится", "будет", "нужно", "время", "времени", "это", "пожалуйста", "мне", "я":
			continue
		case "регистрации", "регистрацию", "зарегистрироваться", "регистрироваться":
			word = "регистрация"
		case "начало", "начинается", "стартует", "начнется":
			word = "начало"
		case "конец", "завершится", "заканчивается", "закончится":
			word = "конец"
		case "доклада", "докладу":
			word = "доклад"
		case "встречи", "встречу":
			word = "встреча"
		case "входа", "войти", "зайти":
			word = "вход"
		case "здания":
			word = "здание"
		case "требуется", "необходим":
			word = "нужен"
		case "билета":
			word = "билет"
		case "гардеробе":
			word = "гардероб"
		case "информацию":
			word = "информации"
		}
		terms[word] = true
	}
	return terms
}
