package integration

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"docmind/internal/ingestion"
	"docmind/internal/llm"
	"docmind/internal/rag"
)

func TestSourceReader(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	h := questionsHandler(f, llm.FakeChat{})
	d := queuedDocument(t, f, strings.Repeat("alpha ", 200)+"omega")
	if err := worker(t, f, ingestion.TextParser{}).Step(ctx); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := f.pool.QueryRow(ctx, "SELECT id::text FROM document_chunks WHERE document_id=$1 AND ordinal=1", d.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	get := func(doc, chunk string, status int) []byte {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/documents/"+doc+"/sources/"+chunk, nil))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	var parts []rag.Source
	if err := json.Unmarshal(get(d.ID, id, 200), &parts); err != nil {
		t.Fatal(err)
	}
	if len(parts) < 2 || parts[1].ChunkID != id || !strings.HasSuffix(parts[len(parts)-1].Snippet, "omega") {
		t.Fatal(parts)
	}
	get(d.ID, "bad", 400)
	other := queuedDocument(t, f, "other")
	if err := worker(t, f, ingestion.TextParser{}).Step(ctx); err != nil {
		t.Fatal(err)
	}
	get(other.ID, id, 404)
	if err := f.repo.RequeueDocument(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := worker(t, f, ingestion.TextParser{}).Step(ctx); err != nil {
		t.Fatal(err)
	}
	get(d.ID, id, 404)
}
