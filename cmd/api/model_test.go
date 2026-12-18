package main

import (
	"docmind/internal/llm"
	"testing"
	"time"
)

func TestPublicModel(t *testing.T) {
	local, err := llm.NewOllamaChat("", "custom:2b", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		chat llm.ChatProvider
		name string
		paid bool
	}{
		{llm.FakeChat{}, "Демо", false},
		{local, "Ollama · custom:2b", false},
		{&llm.YandexChat{}, "Яндекс · " + llm.YandexChatModel, true},
	} {
		for _, search := range []bool{false, true} {
			var encoder llm.EmbeddingProvider = llm.Fake{}
			if search {
				encoder = &llm.YandexEmbeddings{}
			}
			got := publicModel(tc.chat, encoder)
			if got == nil || got.Name != tc.name || got.PaidAnswer != tc.paid || got.PaidSearch != search {
				t.Fatalf("unexpected public configuration: %+v", got)
			}
		}
	}
}
