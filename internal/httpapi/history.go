package httpapi

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"time"

	"docmind/internal/rag"
)

type HistoryStore interface {
	SaveAnswer(context.Context, string, []string, rag.Answer) error
	History(context.Context, int64) ([]rag.HistoryEntry, error)
	DeleteAnswer(context.Context, int64) error
}

func registerHistory(mux *http.ServeMux, store HistoryStore, timeout time.Duration) {
	mux.HandleFunc("GET /api/v1/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		before := int64(math.MaxInt64)
		if raw := r.URL.Query().Get("before"); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				writeError(w, 400, "invalid_cursor", "Invalid cursor")
				return
			}
			before = n
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		entries, err := store.History(ctx, before)
		if err != nil {
			writeError(w, 503, "history_unavailable", "History unavailable")
			return
		}
		writeJSON(w, 200, entries)
	})
	mux.HandleFunc("DELETE /api/v1/history/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, 400, "invalid_id", "Invalid ID")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		if err := store.DeleteAnswer(ctx, id); err != nil {
			writeError(w, 503, "history_unavailable", "History unavailable")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
