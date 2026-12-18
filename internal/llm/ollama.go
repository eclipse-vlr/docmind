package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type ollama struct {
	base, model string
	client      *http.Client
}

type OllamaChat struct{ *ollama }

func (p *OllamaChat) Model() string { return p.model }

type OllamaEmbeddings struct {
	*ollama
	space string
}

var localModelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,47}(:[a-zA-Z0-9_.-]{1,32})?$`)

func newOllama(base, model string, timeout time.Duration) (*ollama, error) {
	if base == "" {
		base = "http://127.0.0.1:11434"
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		!(net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost" || u.Hostname() == "ollama" || u.Hostname() == "host.docker.internal") {
		return nil, errors.New("OLLAMA_URL must be a local HTTP origin")
	}
	if !localModelName.MatchString(model) || strings.Contains(strings.ToLower(model), "cloud") || timeout <= 0 {
		return nil, errors.New("invalid local model or timeout")
	}
	return &ollama{base: "http://" + u.Host, model: model, client: &http.Client{Timeout: timeout, Transport: &http.Transport{MaxResponseHeaderBytes: 1 << 16, IdleConnTimeout: time.Minute}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func NewOllamaChat(base, model string, timeout time.Duration) (*OllamaChat, error) {
	if model == "" {
		model = "qwen3:1.7b"
	}
	p, err := newOllama(base, model, timeout)
	if err != nil {
		return nil, err
	}
	return &OllamaChat{p}, nil
}

func NewOllamaEmbeddings(base, model, epoch string, timeout time.Duration) (*OllamaEmbeddings, error) {
	if model == "" {
		model = "qwen3-embedding:0.6b"
	}
	p, err := newOllama(base, model, timeout)
	if err != nil {
		return nil, err
	}
	if epoch != "" && !regexp.MustCompile(`^[a-zA-Z0-9._-]{1,32}$`).MatchString(epoch) {
		return nil, errors.New("invalid embedding epoch")
	}
	return &OllamaEmbeddings{p, "local:" + model + ":256:" + epoch}, nil
}

func (p *ollama) post(ctx context.Context, path string, body map[string]any, out any) error {
	body["model"] = p.model
	data, err := json.Marshal(body)
	if err != nil {
		return ErrInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+path, bytes.NewReader(data))
	if err != nil {
		return ErrInput
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return localFailure(ctx, err)
	}
	defer res.Body.Close()
	if res.StatusCode == 404 || res.StatusCode == 429 || res.StatusCode >= 500 {
		return ErrUnavailable
	}
	if res.StatusCode != 200 {
		return ErrRejected
	}
	const maxBody = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return localFailure(ctx, err)
	}
	if len(raw) > maxBody || !utf8.Valid(raw) || json.Unmarshal(raw, out) != nil {
		return ErrResponse
	}
	return nil
}

func localFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	return ErrUnavailable
}

func (p *OllamaEmbeddings) Model() string { return p.space }

func (p *OllamaEmbeddings) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if err := validateInput(texts); err != nil {
		return nil, err
	}
	var out struct {
		Embeddings [][]float32
		Error      string
	}
	if err := p.post(ctx, "/api/embed", map[string]any{"input": texts, "truncate": false, "dimensions": Dimensions}, &out); err != nil {
		return nil, err
	}
	if out.Error != "" || len(out.Embeddings) != len(texts) {
		return nil, ErrResponse
	}
	for _, v := range out.Embeddings {
		if err := ValidateVector(v); err != nil {
			return nil, err
		}
	}
	return out.Embeddings, nil
}

// Small local models may otherwise invent conditions to reconcile conflicting facts.
const localInstructions = answerInstructions + `
For a quantity, include the unit stated in the source, even in a short answer. Keep the number and unit together. Never invent a unit. Example: "18 литров".
Check that the quantity answers the question. If the requested information is missing, return {"result":"insufficient_context"}.
Use correct grammar. For conflicting quantities give just one sentence: conflict label, source names and values. No explanations.
A comparison question requires BOTH sources. Report what EACH document says, even when neither has priority. Do not reconcile different values. Example for conflicting measurements: {"result":{"answer":"Противоречие: договор — 15 литров, акт — 19 литров.","source_ids":["s1","s2"]}}. Only use facts from the given fragments.`

func (p *OllamaChat) Chat(ctx context.Context, in ChatRequest) (ChatResult, error) {
	if err := validateChatInput(in); err != nil {
		return ChatResult{}, err
	}
	data, err := json.Marshal(in)
	if err != nil {
		return ChatResult{}, ErrInput
	}
	var out struct {
		Done       bool
		DoneReason string `json:"done_reason"`
		Message    struct{ Role, Content string }
		Error      string
	}
	instructions := localInstructions
	if whyQuestion.MatchString(in.Question) {
		instructions += "\nFor a why question, return only a verbatim complete sentence from a cited fragment explicitly stating the cause. If no cause is stated, return {\"result\":\"insufficient_context\"}."
	}
	err = p.post(ctx, "/api/chat", map[string]any{
		"stream": false, "think": false, "format": answerSchema(in),
		"options":  map[string]int{"temperature": 0, "num_ctx": 8192, "num_predict": 512},
		"messages": []map[string]string{{"role": "system", "content": instructions}, {"role": "user", "content": string(data)}},
	}, &out)
	if err != nil {
		return ChatResult{}, err
	}
	if out.Error != "" || !out.Done || out.DoneReason != "stop" || out.Message.Role != "assistant" {
		return ChatResult{}, ErrResponse
	}
	answer, err := decodeAnswer(out.Message.Content, in)
	if err != nil {
		return ChatResult{}, err
	}
	answer = guardLocalCauses(in, normalizeLocalAnswer(in, answer))
	return formatLocalComparison(in, answer), nil
}

// Only normalize standalone absence statements, never a sentence containing a
// number or an additional claim. Validate the model's source IDs before this step.
var localAbsence = regexp.MustCompile(`(?i)^[\p{L} -]+ не (?:указан[аыо]?|привед[её]н[аыо]?|сообщается)(?: в (?:предоставленных |выбранных |данных )?(?:фрагментах|документах|источниках))?[.!]?$`)
var bareInteger = regexp.MustCompile(`^[0-9]+$`)
var quantityQuestion = regexp.MustCompile(`(?i)(?:^|\s)(?:сколько|число|количество)\s+(\p{L}+)(?:$|[?!.:\s,])`)
var quantityInText = regexp.MustCompile(`(?:^|[\s(])([0-9]+)[ \t]+(\p{L}+)(?:$|[.,;:!?)]|\s)`)

func normalizeLocalAnswer(in ChatRequest, out ChatResult) ChatResult {
	text := strings.TrimSpace(out.Answer)
	if localAbsence.MatchString(text) {
		return ChatResult{InsufficientContext: true, SourceIDs: []string{}}
	}
	if !bareInteger.MatchString(text) || len(out.SourceIDs) != 1 {
		return out
	}
	// Copy a complete phrase from the cited passage only when the question
	// explicitly asks for the same unit. Do not infer units from the number.
	q := quantityQuestion.FindStringSubmatch(in.Question)
	if q == nil {
		return out
	}
	for _, f := range in.Fragments {
		if f.ID != out.SourceIDs[0] {
			continue
		}
		for _, m := range quantityInText.FindAllStringSubmatch(f.Text, -1) {
			if m[1] == text && sameUnit(strings.ToLower(m[2]), strings.ToLower(q[1])) {
				out.Answer = text + " " + m[2]
				return out
			}
		}
	}
	return out
}
