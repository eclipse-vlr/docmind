package config

import (
	"errors"
	"fmt"
	"time"

	"docmind/internal/llm"
)

func Chat(getenv func(string) string) (llm.ChatProvider, error) {
	provider := getenv("CHAT_PROVIDER")
	if provider == "" || provider == "fake" {
		return llm.FakeChat{}, nil
	}
	if provider != "yandex" && provider != "local" {
		return nil, errors.New("CHAT_PROVIDER must be fake, local or yandex")
	}
	timeout := 10 * time.Second
	limit := time.Minute
	if provider == "local" {
		limit = 2 * time.Minute
	}
	if value := getenv("CHAT_HTTP_TIMEOUT"); value != "" {
		var err error
		timeout, err = time.ParseDuration(value)
		if err != nil || timeout <= 0 || timeout > limit {
			return nil, fmt.Errorf("CHAT_HTTP_TIMEOUT must be a positive duration up to %s", limit)
		}
	}
	if provider == "local" {
		return llm.NewOllamaChat(getenv("OLLAMA_URL"), getenv("OLLAMA_CHAT_MODEL"), timeout)
	}
	return llm.NewYandexChat(getenv("YANDEX_API_KEY"), getenv("YANDEX_FOLDER_ID"), timeout)
}

func QuestionTimeout(getenv func(string) string, writeTimeout time.Duration) (time.Duration, error) {
	timeout := 20 * time.Second
	if value := getenv("QUESTION_TIMEOUT"); value != "" {
		var err error
		timeout, err = time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return 0, errors.New("QUESTION_TIMEOUT must be a positive duration")
		}
	}
	if timeout >= writeTimeout {
		return 0, errors.New("QUESTION_TIMEOUT must be less than HTTP_WRITE_TIMEOUT")
	}
	return timeout, nil
}
