package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"docmind/internal/rag"
)

func TestQuestionStream(t *testing.T) {
	text := strings.Repeat("ёж 🐈 ", 20)
	h := questionHandler(questionFunc(func(context.Context, string, []string) (rag.Answer, error) {
		return rag.Answer{Answer: text, Sources: []rag.Source{{Snippet: "source"}}}, nil
	}), time.Second, io.Discard)
	r := questionRequest(questionBody())
	r.Header.Set("Accept", "application/x-ndjson")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !w.Flushed || w.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatal(w.Header())
	}
	var got string
	var chunks int
	d := json.NewDecoder(w.Body)
	for {
		var e struct {
			Type, Text string
			Sources    []rag.Source
		}
		if err := d.Decode(&e); err != nil {
			t.Fatal(err)
		}
		if e.Type == "done" {
			if got != text || chunks < 2 || len(e.Sources) != 1 || e.Sources[0].Snippet != "source" || d.More() {
				t.Fatal(e, got)
			}
			break
		}
		if e.Type != "text" {
			t.Fatal(e)
		}
		chunks++
		got += e.Text
	}
}
