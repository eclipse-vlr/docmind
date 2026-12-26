package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"docmind/examples/demo"
	"docmind/internal/documents"
	"docmind/internal/llm"
	"docmind/internal/rag"
)

type publicLibrary []rag.Source

func (lib publicLibrary) Search(ctx context.Context, _ string, ids []string, k int) ([]rag.Match, error) {
	var found []rag.Match
	for _, id := range ids {
		for _, s := range lib {
			if s.DocumentID == id {
				found = append(found, rag.Match{DocumentID: id, ChunkID: s.ChunkID, Snippet: s.Snippet})
			}
		}
	}
	if len(found) != len(ids) {
		return nil, documents.ErrNotFound
	}
	return found[:min(k, len(found))], ctx.Err()
}

func (lib publicLibrary) SourceText(_ context.Context, doc, chunk string) ([]rag.Source, error) {
	for _, s := range lib {
		if s.DocumentID == doc && s.ChunkID == chunk {
			return []rag.Source{s}, nil
		}
	}
	return nil, documents.ErrNotFound
}

// The quota applies to the entire process, regardless of proxy headers.
// The fixed ring bounds memory independently of the number of visitors.
type demoQuota struct {
	mu    sync.Mutex
	times [30]time.Time
	next  int
}

func (q *demoQuota) allow(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if now.Sub(q.times[q.next]) < time.Minute {
		return false
	}
	q.times[q.next] = now
	q.next = (q.next + 1) % len(q.times)
	return true
}

// NewDemoHandler has no database, storage, credentials or configurable AI provider.
func NewDemoHandler() http.Handler {
	mux := http.NewServeMux()
	registerWorkspace(mux, true)
	var lib publicLibrary
	var items []documents.Document
	for _, f := range []struct{ name, text string }{{"schedule.md", demo.Schedule}, {"visitor-guide.md", demo.Guide}} {
		id := documents.NewID()
		items = append(items, documents.Document{ID: id, OriginalName: f.name, MIMEType: "text/markdown", SizeBytes: int64(len(f.text)), Status: "ready"})
		lib = append(lib, rag.Source{DocumentID: id, ChunkID: documents.NewID(), Snippet: strings.TrimSpace(f.text)})
	}
	mux.HandleFunc("GET /api/v1/documents", func(w http.ResponseWriter, r *http.Request) {
		p, err := parsePagination(r)
		if err != nil {
			writeError(w, 400, "invalid_page", "Invalid pagination")
			return
		}
		start := min(p[1], len(items))
		writeJSON(w, 200, map[string]any{"items": items[start:min(start+p[0], len(items))], "offset": p[1], "limit": p[0]})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"status": "ready", "model": ModelInfo{Name: "Демо"}})
	})
	registerSource(mux, lib, time.Second)
	h := questionHandlers{service: rag.NewQuestions(lib, llm.FakeChat{}), timeout: 5 * time.Second, logger: slog.Default(), slots: make(chan struct{}, 2), waiting: make(chan struct{}, 6)}
	var quota demoQuota
	mux.HandleFunc("POST /api/v1/questions", func(w http.ResponseWriter, r *http.Request) {
		if !quota.allow(time.Now()) {
			w.Header().Set("Retry-After", "60")
			writeError(w, 429, "demo_limit", "Question limit reached")
			return
		}
		h.ask(w, r)
	})
	return http.NewCrossOriginProtection().Handler(mux)
}
