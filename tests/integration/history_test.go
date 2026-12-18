package integration

import (
	"context"
	"docmind/internal/ingestion"
	"docmind/internal/llm"
	"docmind/internal/rag"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestHistoryPersistenceAndRemoval(t *testing.T) {
	f := setup(t)
	h := questionsHandler(f, llm.FakeChat{})
	d := upload(t, h, "first.txt")
	ctx := context.Background()
	if err := worker(t, f, ingestion.TextParser{}).Step(ctx); err != nil {
		t.Fatal(err)
	}
	askHTTP(t, h, "Document", []string{d.ID}, 200)
	h = questionsHandler(f, llm.FakeChat{})
	call := func(method, path string, status int) []byte {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/history"+path, nil))
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	list := func() []rag.HistoryEntry {
		var entries []rag.HistoryEntry
		if err := json.Unmarshal(call("GET", "", 200), &entries); err != nil {
			t.Fatal(err)
		}
		return entries
	}
	rows := list()
	if len(rows) != 1 || rows[0].Question != "Document" || rows[0].Documents[d.ID] != "first.txt" || rows[0].Result.Answer != "Document contents" || len(rows[0].Result.Sources) != 1 {
		t.Fatal(rows)
	}
	call("GET", "?before=-1", 400)
	call("DELETE", "/bad", 400)
	call("DELETE", "/1", 204)
	if len(list()) != 0 {
		t.Fatal("entry survived deletion")
	}
	askHTTP(t, h, "Document", []string{d.ID}, 200)
	if len(list()) != 1 {
		t.Fatal("missing answer")
	}
	if _, err := f.repo.Delete(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if len(list()) != 0 {
		t.Fatal("orphaned history")
	}
	if err := f.repo.SaveAnswer(ctx, "Document", []string{d.ID}, rows[0].Result); err == nil {
		t.Fatal("saved after deletion")
	}
}
