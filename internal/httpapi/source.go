package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"docmind/internal/documents"
	"docmind/internal/rag"
)

type SourceReader interface {
	SourceText(context.Context, string, string) ([]rag.Source, error)
}

func registerSource(mux *http.ServeMux, reader SourceReader, timeout time.Duration) {
	mux.HandleFunc("GET /api/v1/documents/{id}/sources/{chunk}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		doc, chunk := r.PathValue("id"), r.PathValue("chunk")
		if !documents.ValidID(doc) || !documents.ValidID(chunk) {
			writeError(w, 400, "invalid_id", "Invalid source ID")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		parts, err := reader.SourceText(ctx, doc, chunk)
		if errors.Is(err, documents.ErrNotFound) {
			writeError(w, 404, "source_missing", "Source no longer available")
			return
		}
		if err != nil {
			writeError(w, 503, "source_unavailable", "Source unavailable")
			return
		}
		writeJSON(w, 200, parts)
	})
}
