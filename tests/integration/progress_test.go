package integration

import (
	"context"
	"docmind/internal/ingestion"
	"docmind/internal/llm"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProgressAndRetry(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	h := questionsHandler(f, llm.FakeChat{})
	d := queuedDocument(t, f, strings.Repeat("document ", 250))
	retry := func(status int) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/documents/"+d.ID+"/retry", nil))
		if w.Code != status {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	}
	retry(409)
	job := claim(t, f)
	retry(409)
	job.Model = llm.Fake{}.Model()
	job.ChunksTotal = 3
	job.ChunksDone = 1
	hash := strings.Repeat("a", 64)
	if _, err := f.repo.LoadEmbedding(ctx, job, hash); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Get(ctx, d.ID)
	if err != nil || got.ChunksDone != 1 || got.ChunksTotal != 3 {
		t.Fatal(got, err)
	}
	if err := f.repo.FailJob(ctx, job, "failure", true, 3); err != nil {
		t.Fatal(err)
	}
	retry(204)
	retry(409)
	if _, err := f.repo.LoadEmbedding(ctx, job, hash); !errors.Is(err, ingestion.ErrLeaseLost) {
		t.Fatal(err)
	}
	got, err = f.repo.Get(ctx, d.ID)
	if err != nil || got.Status != "queued" || got.ErrorMessage != "" || got.ChunksTotal != 0 {
		t.Fatal(got, err)
	}
	if err := worker(t, f, ingestion.TextParser{}).Step(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = f.repo.Get(ctx, d.ID)
	if err != nil || got.Status != "ready" || got.ChunksTotal < 2 || got.ChunksTotal != got.ChunksDone {
		t.Fatal(got, err)
	}
	retry(409)
}
