package llm

import (
	"regexp"
	"slices"
	"strings"
)

var (
	whyQuestion    = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:почему|отчего|из-за чего|по какой причине|в ч[её]м причина|чем объясняется|с чем связан[аоы]?|why)(?:$|[^\p{L}])`)
	causePhrase    = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:связан[аоы]? с|обусловлен[аоы]?|вызван[аоы]?|объясняется|объясняются|из-за|в связи с|благодаря|вследствие|потому что|так как|поскольку|причина|причиной|по причине|поэтому|because|due to|caused by)(?:$|[^\p{L}])`)
	sentenceBreak  = regexp.MustCompile(`[.!?;]+(?:\s+|$)`)
	comparisonNoun = regexp.MustCompile(`(?i)^(различие|расхождение|противоречие)\s`)
)

// Preserve punctuation until we know whether a source is making a claim.
func statements(text string) []string {
	var parts []string
	start := 0
	for _, span := range sentenceBreak.FindAllStringIndex(text, -1) {
		parts = append(parts, strings.TrimSpace(text[start:span[1]]))
		start = span[1]
	}
	if tail := strings.TrimSpace(text[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func sentenceKey(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.Trim(text, " \n\t\r.!?;«»\"")), " "))
}

// A causal claim must be a complete sentence in a cited fragment. Matching
// only the reason would also accept a different subject or a dropped negation.
func guardLocalCauses(in ChatRequest, out ChatResult) ChatResult {
	why := whyQuestion.MatchString(in.Question)
	if why {
		return reasonForEvent(in, out)
	}
	if out.InsufficientContext || !causePhrase.MatchString(out.Answer) {
		return out
	}
	cited := make(map[string]bool)
	for _, id := range out.SourceIDs {
		cited[id] = true
	}
	evidence := make(map[string]bool)
	for _, f := range in.Fragments {
		if cited[f.ID] {
			for _, sentence := range evidenceStatements(f.Text) {
				evidence[sentenceKey(sentence)] = true
			}
		}
	}
	// Never splice a partial explanation out of a sentence. A standalone
	// unsupported explanation may follow an otherwise useful comparison.
	parts := statements(out.Answer)
	kept := []string{}
	label := ""
	for _, part := range parts {
		if strings.ContainsAny(part, "?!;") {
			continue
		}
		causal := causePhrase.MatchString(part)
		if causal && !evidence[sentenceKey(part)] {
			if len(kept) > 0 && len(out.SourceIDs) > 1 {
				if m := comparisonNoun.FindStringSubmatch(part); m != nil {
					label = m[1]
				}
			}
			continue
		}
		kept = append(kept, part)
	}
	if len(kept) == 0 {
		return ChatResult{InsufficientContext: true, SourceIDs: []string{}}
	}
	if len(kept) != len(parts) {
		out.Answer = strings.Join(kept, " ")
		if label != "" && strings.ContainsAny(out.Answer, "0123456789") && !strings.Contains(strings.ToLower(out.Answer), strings.ToLower(label)) {
			out.Answer = label + ": " + out.Answer
		}
		if !strings.HasSuffix(out.Answer, ".") && !strings.HasSuffix(out.Answer, "!") && !strings.HasSuffix(out.Answer, "?") {
			out.Answer += "."
		}
	}
	return out
}

var causeWord = regexp.MustCompile(`[\p{L}\p{N}]+`)
var explicitLink = regexp.MustCompile(`(?i) (?:из-за|вследствие|благодаря|по причине|в связи с|потому что|поскольку|так как|because of|due to|because) `)

// A quoted title at the start of the document may scope an event. Ordinary
// neighboring sentences, including dates in a different statement, cannot.
var documentTitle = regexp.MustCompile(`^\s*[\p{L} -]{1,40}«([\p{L} -]+)»\s*\.`)

// Check adjacent qualifications before dropping any punctuation. Only the
// source is evidence: a model cannot remove a retraction by quoting less.
var uncertain = regexp.MustCompile(`(?i)(?:предполож|гипотез|догадк|по слухам|возможно|вероятно|якобы|опроверг|опроверж|недостовер|неверн|ошибочн|неподтвержд|не подтвержд|не подтверд|не доказан|по предварительным данным|лишь версия|только версия|причин[аыу][^.!?]{0,32}(?:неизвестн|не (?:установ|выясн|известн|подтвержд)))`)

func evidenceStatements(text string) []string {
	parts := statements(text)
	var accepted []string
	for i, part := range parts {
		if !strings.ContainsAny(part, "?!;") && !qualified(parts, i) {
			accepted = append(accepted, part)
		}
	}
	return accepted
}

func qualified(parts []string, i int) bool {
	for _, s := range parts[max(0, i-1):min(len(parts), i+2)] {
		if uncertain.MatchString(s) {
			return true
		}
	}
	return false
}

func eventWords(text string) []string {
	return causeWord.FindAllString(strings.ToLower(text), -1)
}

// In Russian an impersonal plural verb can move before its object in a
// question ("рейс перенесли" / "перенесли рейс"). Keep all other tokens
// in order, including repeated organization types, names and prepositions.
func sameEvent(q, event []string) bool {
	if len(q) != len(event) || len(event) < 2 || slices.Contains(event, "не") {
		return false
	}
	if slices.Equal(q, event) {
		return true
	}
	last := event[len(event)-1]
	if !strings.HasSuffix(last, "ли") {
		return false
	}
	i := slices.Index(q, last)
	return i >= 0 && slices.Equal(q[:i], event[:i]) && slices.Equal(q[i+1:], event[i:len(event)-1])
}

func matchesEvent(question []string, sentence, title string) bool {
	link := explicitLink.FindStringIndex(sentence)
	if link == nil || link[1] >= len(sentence) || len(sentence) >= MaxAnswerBytes {
		return false
	}
	event := eventWords(sentence[:link[0]])
	if sameEvent(question, event) {
		return true
	}
	// A leading location or season may refer to the quoted document title.
	// Never borrow words from neighboring sentences or drop a participant.
	if title == "" || len(question) < 3 {
		return false
	}
	if (question[0] == "в" || question[0] == "на") && strings.TrimSuffix(question[1], "е") == title {
		return sameEvent(question[2:], event)
	}
	return strings.HasSuffix(question[0], "ью") && strings.TrimSuffix(question[0], "ю") == title && sameEvent(question[1:], event)
}

// Use the same event and ambiguity checks for a model quote and a recovered
// answer. A supplied answer must also name the fragment that contains it.
func reasonForEvent(in ChatRequest, out ChatResult) ChatResult {
	refusal := ChatResult{InsufficientContext: true, SourceIDs: []string{}}
	question := eventWords(whyQuestion.ReplaceAllString(in.Question, " "))
	var found ChatResult
	for _, f := range in.Fragments {
		title := ""
		if m := documentTitle.FindStringSubmatch(f.Text); m != nil {
			title = strings.ToLower(m[1])
		}
		for _, sentence := range evidenceStatements(f.Text) {
			if !matchesEvent(question, sentence, title) {
				continue
			}
			if found.Answer != "" {
				return refusal
			}
			found = ChatResult{Answer: strings.TrimSuffix(sentence, ".") + ".", SourceIDs: []string{f.ID}}
		}
	}
	if found.Answer == "" {
		return refusal
	}
	if out.InsufficientContext {
		return found
	}
	for _, id := range out.SourceIDs {
		if id != found.SourceIDs[0] {
			continue
		}
		for _, part := range statements(out.Answer) {
			if strings.ContainsAny(part, "?!;") {
				continue
			}
			if sentenceKey(part) == sentenceKey(found.Answer) {
				return found
			}
		}
	}
	return refusal
}
