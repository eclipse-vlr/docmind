package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLocalChatContract(t *testing.T) {
	for _, tc := range []struct {
		content          string
		refusal, invalid bool
	}{
		{`{"result":{"answer":"text","source_ids":["s1"]}}`, false, false},
		{`{"result":"insufficient_context"}`, true, false},
		{`{"result":{"answer":"text","source_ids":["s5"]}}`, false, true},
		{`{"result":{"answer":"Масса вазы не указана.","source_ids":["s1"]}}`, true, false},
		{`{"result":{"answer":"Масса вазы не указана.","source_ids":["s5"]}}`, false, true},
		{`{"result":"insufficient_context","source_ids":["s1"]}`, false, true},
		{"broken", false, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model         string
				Stream, Think *bool
				Format        map[string]any
				Messages      []struct{ Role, Content string }
			}
			if r.URL.Path != "/api/chat" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "qwen3:1.7b" || body.Stream == nil || *body.Stream || body.Think == nil || *body.Think || body.Format["type"] != "object" || len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[0].Content != localInstructions || body.Messages[1].Role != "user" {
				t.Error("wrong local request")
			}
			json.NewEncoder(w).Encode(map[string]any{"done": true, "done_reason": "stop", "message": map[string]string{"role": "assistant", "content": tc.content}})
		}))
		p, err := NewOllamaChat(srv.URL, "", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		out, err := p.Chat(t.Context(), chatInput())
		srv.Close()
		if tc.invalid {
			if !errors.Is(err, ErrResponse) {
				t.Fatal(err)
			}
			continue
		}
		if err != nil || out.InsufficientContext != tc.refusal || (!tc.refusal && out.Answer != "text") {
			t.Fatal(out, err)
		}
	}
}

func TestLocalEmbeddings(t *testing.T) {
	for _, size := range []int{Dimensions, 3, 0} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Dimensions int
				Truncate   *bool
				Input      []string
			}
			if r.URL.Path != "/api/embed" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Truncate == nil || *in.Truncate || in.Dimensions != Dimensions || len(in.Input) != 2 {
				t.Error("bad embedding request")
			}
			a, b := make([]float32, Dimensions), make([]float32, Dimensions)
			a[0] = 1
			if size != 0 {
				b = b[:size]
				b[1] = 1
			}
			json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float32{a, b}})
		}))
		p, err := NewOllamaEmbeddings(srv.URL, "", "", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		vs, err := p.Embed(t.Context(), []string{"first", "second"})
		srv.Close()
		if size != Dimensions {
			if !errors.Is(err, ErrResponse) {
				t.Fatal(err)
			}
			continue
		}
		if err != nil || len(vs) != 2 || vs[0][0] != 1 || vs[1][1] != 1 {
			t.Fatal(err)
		}
	}
}

func TestLocalTransport(t *testing.T) {
	for _, base := range []string{"http://example.org", "https://127.0.0.1", "http://user@localhost", "http://localhost/private", "http://ollama.example.com"} {
		if _, err := NewOllamaChat(base, "", time.Second); err == nil {
			t.Fatal(base)
		}
	}
	if _, err := NewOllamaChat("", "model:cloud", time.Second); err == nil {
		t.Fatal("cloud accepted")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/other", 307)
	}))
	defer srv.Close()
	p, _ := NewOllamaChat(srv.URL, "", time.Second)
	if _, err := p.Chat(t.Context(), chatInput()); !errors.Is(err, ErrRejected) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Chat(ctx, chatInput()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestLocalAnswerNormalization(t *testing.T) {
	in := ChatRequest{Question: "Сколько человек помещается в зале?", Fragments: []Fragment{{ID: "s1", Text: "Зал вмещает 18 человек."}, {ID: "s2", Text: "Очередь: 20 человек."}}}
	for _, tc := range []struct{ raw, want string }{
		{"18", "18 человек"}, {"20", "20"}, {"8", "8"}, {"18 мест", "18 мест"},
		{"Цена билета в обсерваторию не указана в предоставленных фрагментах.", ""},
		{"До сушки масса вазы не указана.", ""},
		{"Цена 20 рублей, дата не указана.", "Цена 20 рублей, дата не указана."},
		{"Срок не указан. Цена известна.", "Срок не указан. Цена известна."},
	} {
		got := normalizeLocalAnswer(in, ChatResult{Answer: tc.raw, SourceIDs: []string{"s1"}})
		if got.Answer != tc.want || got.InsufficientContext != (tc.want == "") || (tc.want == "" && len(got.SourceIDs) > 0) {
			t.Errorf("%q: %+v", tc.raw, got)
		}
	}
	in.Question = "Сколько минут длится сеанс?"
	if got := normalizeLocalAnswer(in, ChatResult{Answer: "18", SourceIDs: []string{"s1"}}); got.Answer != "18" {
		t.Fatal(got)
	}
}
