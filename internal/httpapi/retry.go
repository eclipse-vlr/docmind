package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"docmind/internal/documents"
)

type RetryStore interface {
	RetryFailed(context.Context, string) error
}

func registerRetry(mux *http.ServeMux, store RetryStore, timeout time.Duration) {
	mux.HandleFunc("POST /api/v1/documents/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !documents.ValidID(id) {
			writeError(w, 400, "invalid_id", "Invalid document ID")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		err := store.RetryFailed(ctx, id)
		switch {
		case errors.Is(err, documents.ErrNotFound):
			writeError(w, 404, "document_not_found", "Document not found")
		case errors.Is(err, documents.ErrNotFailed):
			writeError(w, 409, "not_failed", "Document is not failed")
		case err != nil:
			writeError(w, 503, "retry_unavailable", "Retry unavailable")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
