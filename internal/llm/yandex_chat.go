package llm

import (
	"context"
	"encoding/json"
	"errors"

	"net/http"

	"time"
	"unicode/utf8"

	"docmind/internal/usage"
)

const YandexChatModel = "aliceai-llm"
const maxChatResponseBytes = 128 << 10

type YandexChat struct {
	key      string
	folder   string
	client   *http.Client
	endpoint string
	meter    *usage.Meter
}

func (p *YandexChat) SetUsageMeter(meter *usage.Meter) { p.meter = meter }

func NewYandexChat(key, folder string, timeout time.Duration) (*YandexChat, error) {
	client, err := newYandexClient(key, folder, timeout)
	if err != nil {
		return nil, err
	}
	return &YandexChat{key: key, folder: folder, endpoint: "https://ai.api.cloud.yandex.net/v1/responses", client: client}, nil
}
func (p *YandexChat) Chat(ctx context.Context, in ChatRequest) (ChatResult, error) {
	if err := validateChatInput(in); err != nil {
		return ChatResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ChatResult{}, err
	}
	input, err := json.Marshal(in)
	if err != nil {
		return ChatResult{}, ErrInput
	}
	body, err := json.Marshal(map[string]any{
		"model": "gpt://" + p.folder + "/" + YandexChatModel, "instructions": answerInstructions,
		"input": []map[string]string{{"role": "user", "content": string(input)}},
		"store": false, "max_output_tokens": 2048,
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": "document_answer", "strict": true,
			"schema": answerSchema(in),
		}},
	})
	if err != nil {
		return ChatResult{}, ErrInput
	}
	raw, err := yandexRequest(ctx, p.client, p.endpoint, p.key, p.folder, body, maxChatResponseBytes, p.meter, "chat")
	if errors.Is(err, ErrRejected) {
		return ChatResult{}, &chatFailure{err, "http_status"}
	}
	if err != nil {
		return ChatResult{}, err
	}
	return decodeChatResponse(raw, in)
}

func decodeChatResponse(raw []byte, in ChatRequest) (ChatResult, error) {
	if !utf8.Valid(raw) {
		return ChatResult{}, &chatFailure{ErrResponse, "invalid_envelope"}
	}
	var response struct {
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
		Output []struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Status  string `json:"status"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return ChatResult{}, &chatFailure{ErrResponse, "invalid_envelope"}
	}
	if response.Status != "completed" || (len(response.Error) > 0 && string(response.Error) != "null") {
		return ChatResult{}, &chatFailure{ErrResponse, "response_status"}
	}
	text := ""
	parts := 0
	for _, item := range response.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || item.Status != "completed" {
			return ChatResult{}, &chatFailure{ErrResponse, "message_status"}
		}
		for _, part := range item.Content {
			if part.Type == "refusal" {
				return ChatResult{}, &chatFailure{ErrRejected, "provider_refusal"}
			}
			parts++
			if part.Type != "output_text" || parts != 1 {
				return ChatResult{}, &chatFailure{ErrResponse, "invalid_content"}
			}
			text = part.Text
		}
	}
	return decodeAnswer(text, in)
}
