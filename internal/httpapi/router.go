package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"docmind/internal/identity"
)

func NewHandler(ready func(context.Context) error, dbTimeout time.Duration, logger *slog.Logger, service DocumentService, questions *QuestionOptions) http.Handler {
	mux := http.NewServeMux()
	metrics := newHTTPMetrics()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if identity.Account(r.Context()) != identity.Owner {
			writeError(w, 403, "forbidden", "Owner access required")
			return
		}
		if stats, ok := service.(interface {
			AIStats(context.Context) (string, error)
		}); ok {
			ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
			defer cancel()
			data, err := stats.AIStats(ctx)
			if err != nil {
				writeError(w, 503, "metrics_unavailable", "Metrics unavailable")
				return
			}
			metrics.ServeHTTP(w, r)
			_, _ = w.Write([]byte(data))
			return
		}
		metrics.ServeHTTP(w, r)
	})
	registerWorkspace(mux, false)
	if questions != nil && questions.Users != nil && len(questions.Users.Configured) > 0 {
		questions.Users.register(mux, dbTimeout)
	}
	if questions != nil && questions.Retry != nil {
		registerRetry(mux, questions.Retry, dbTimeout)
	}
	if questions != nil && questions.Sources != nil {
		registerSource(mux, questions.Sources, dbTimeout)
	}
	if questions != nil && questions.History != nil {
		registerHistory(mux, questions.History, dbTimeout)
	}
	if questions != nil && questions.Usage != nil {
		mux.HandleFunc("GET /api/v1/usage", func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
			defer cancel()
			summary, err := questions.Usage.Summary(ctx)
			if err != nil {
				writeError(w, 503, "accounting_unavailable", "AI usage accounting is temporarily unavailable")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, summary)
		})
	}
	if service != nil {
		registerDocuments(mux, service, dbTimeout, logger)
	}
	if questions != nil && questions.Service != nil {
		registerQuestions(mux, questions, logger)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
		defer cancel()
		if err := ready(ctx); err != nil {
			logger.WarnContext(r.Context(), "readiness_failed", "request_id", RequestID(r.Context()))
			writeError(w, http.StatusServiceUnavailable, "not_ready", "Service is not ready")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		data := map[string]any{"status": "ready"}
		if questions != nil && questions.Model != nil {
			data["model"] = questions.Model
			data["account"] = identity.Account(r.Context())
			if questions.Users != nil && len(questions.Users.Configured) > 0 && identity.Account(r.Context()) == identity.Owner {
				data["manage_users"] = true
			}
		}
		writeJSON(w, http.StatusOK, data)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if questions != nil && questions.Service != nil && r.URL.Path == "/api/v1/questions" {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method is not allowed")
			return
		}
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method is not allowed")
			return
		}
		if questions != nil && questions.Usage != nil && r.URL.Path == "/api/v1/usage" {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, 405, "method_not_allowed", "Method is not allowed")
			return
		}
		if service != nil {
			allow := ""
			if r.URL.Path == "/api/v1/documents" {
				allow = "GET, HEAD, POST"
			}
			if strings.HasPrefix(r.URL.Path, "/api/v1/documents/") && strings.Count(r.URL.Path, "/") == 4 {
				allow = "GET, HEAD, DELETE"
			}
			if allow != "" {
				w.Header().Set("Allow", allow)
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method is not allowed")
				return
			}
		}
		writeError(w, http.StatusNotFound, "not_found", "Endpoint not found")
	})
	// Headerless CLI clients are allowed by the standard policy. Browser
	// cross-site mutations are rejected before handlers read or persist data.
	return observe(http.NewCrossOriginProtection().Handler(metrics.wrap(mux)), logger)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// Bodies here contain only JSON-compatible values. Network write failures
	// cannot be repaired by writing a second response.
	_ = json.NewEncoder(w).Encode(body)
}
