package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"docmind/internal/documents"
	"docmind/internal/llm"
	"docmind/internal/rag"
	"docmind/internal/usage"
)

const maxQuestionBody = 16 << 10

var errQuestionBodyTimeout = errors.New("question body read timed out")

type QuestionService interface {
	Ask(context.Context, string, []string) (rag.Answer, error)
}

type ModelInfo struct {
	Name       string `json:"name"`
	PaidAnswer bool   `json:"paid_answer"`
	PaidSearch bool   `json:"paid_search"`
}

type QuestionOptions struct {
	Users   *UserAdmin
	Retry   RetryStore
	Sources SourceReader
	History HistoryStore
	Model   *ModelInfo
	Service QuestionService
	Timeout time.Duration
	Usage   interface {
		Summary(context.Context) (usage.Summary, error)
	}
}

type questionHandlers struct {
	history HistoryStore
	service QuestionService
	timeout time.Duration
	logger  *slog.Logger
	slots   chan struct{}
	waiting chan struct{}
}

func registerQuestions(mux *http.ServeMux, options *QuestionOptions, logger *slog.Logger) {
	h := &questionHandlers{history: options.History, service: options.Service, timeout: options.Timeout, logger: logger, slots: make(chan struct{}, 2), waiting: make(chan struct{}, 6)}
	mux.HandleFunc("POST /api/v1/questions", h.ask)
}

// Absorb short bursts without increasing provider concurrency or retrying paid requests.
func (h *questionHandlers) acquire(ctx context.Context) error {
	select {
	case h.slots <- struct{}{}:
		return nil
	default:
	}
	select {
	case h.waiting <- struct{}{}:
		defer func() { <-h.waiting }()
	default:
		return rag.ErrUnavailable
	}
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case h.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return rag.ErrUnavailable
	}
}

func (h *questionHandlers) ask(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	if err := h.acquire(ctx); err != nil {
		h.fail(w, r, err)
		return
	}
	defer func() { <-h.slots }()
	if ctx.Err() != nil {
		return
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || r.Header.Get("Content-Encoding") != "" || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Use application/json with UTF-8 encoding")
		return
	}
	raw, err := readQuestionBody(ctx, w, r)
	if err != nil {
		// An incomplete HTTP/1 body cannot safely share a keep-alive connection.
		if r.ProtoMajor == 1 {
			w.Header().Set("Connection", "close")
		}
		var tooLarge *http.MaxBytesError
		var networkError net.Error
		deadline, _ := ctx.Deadline()
		switch {
		case errors.As(err, &tooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Question body is too large")
		case errors.Is(err, context.DeadlineExceeded) || !time.Now().Before(deadline):
			h.fail(w, r, context.DeadlineExceeded)
		case errors.As(err, &networkError) && networkError.Timeout():
			h.fail(w, r, errQuestionBodyTimeout)
		case errors.Is(err, context.Canceled):
			h.fail(w, r, context.Canceled)
		default:
			h.fail(w, r, rag.ErrInvalid)
		}
		return
	}
	if !utf8.Valid(raw) {
		h.fail(w, r, rag.ErrInvalid)
		return
	}
	var body *struct {
		Question    string   `json:"question"`
		DocumentIDs []string `json:"document_ids"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || body == nil || decoder.Decode(new(any)) != io.EOF {
		h.fail(w, r, rag.ErrInvalid)
		return
	}
	if err := rag.ValidateQuestion(body.Question, body.DocumentIDs); err != nil {
		h.fail(w, r, err)
		return
	}
	answer, err := h.service.Ask(ctx, body.Question, body.DocumentIDs)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Accept")
	streaming := r.Header.Get("Accept") == "application/x-ndjson"
	if streaming {
		if err := streamText(ctx, w, answer.Answer); err != nil {
			return
		}
	}
	saved := false
	if h.history != nil {
		if err := h.history.SaveAnswer(ctx, strings.TrimSpace(body.Question), body.DocumentIDs, answer); err != nil {
			if !streaming {
				w.Header().Set("X-History-Saved", "false")
			}
			h.logger.WarnContext(ctx, "history_save_failed")
		} else {
			saved = true
		}
	}
	if streaming {
		if ctx.Err() != nil {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "done", "sources": answer.Sources, "saved": saved})
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// readQuestionBody owns the read, close and cancellation callback. A derived
// context alone cannot interrupt net/http's body reads. Only expiring the read
// deadline on cancellation preserves any earlier server ReadTimeout.
func readQuestionBody(ctx context.Context, w http.ResponseWriter, r *http.Request) (data []byte, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxQuestionBody)
	controller := http.NewResponseController(w)
	var closeOnce sync.Once
	var closeErr error
	closeBody := func() error {
		closeOnce.Do(func() { closeErr = r.Body.Close() })
		return closeErr
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		if controller.SetReadDeadline(time.Now()) != nil {
			// Request bodies must support concurrent Close to unblock Read.
			_ = closeBody()
		}
	})
	defer func() {
		// Keep cancellation active during Close: net/http may drain unread data.
		bodyErr := closeBody()
		if !stop() {
			<-interrupted
		}
		if err == nil {
			err = bodyErr
		}
		if err == nil {
			err = ctx.Err()
		}
	}()
	data, err = io.ReadAll(r.Body)
	if err != nil {
		// Do not wait for an oversized or broken body to finish during Close.
		_ = controller.SetReadDeadline(time.Now())
	}
	return data, err
}

func (h *questionHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := http.StatusInternalServerError, "internal_error", "Question processing failed"
	switch {
	case errors.Is(err, usage.ErrBudget):
		status, code, message = 429, "budget_exceeded", "Daily AI budget is exhausted; wait for the next UTC day"
		w.Header().Set("Retry-After", fmt.Sprint(max(1, int(time.Until(time.Now().UTC().Truncate(24*time.Hour).Add(24*time.Hour)).Seconds()))))
	case errors.Is(err, usage.ErrUnavailable):
		status, code, message = 503, "accounting_unavailable", "AI usage accounting is temporarily unavailable"
	case errors.Is(err, rag.ErrInvalid):
		status, code, message = 400, "invalid_question", "Provide a nonempty question and 1-20 unique document UUIDs"
	case errors.Is(err, documents.ErrNotFound):
		status, code, message = 404, "document_not_found", "Document not found"
	case errors.Is(err, rag.ErrNotReady):
		status, code, message = 409, "documents_not_ready", "All selected documents must be ready"
	case errors.Is(err, rag.ErrModelMismatch):
		status, code, message = 409, "embedding_model_mismatch", "Reindex documents with the selected embedding provider"
	case errors.Is(err, llm.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		status, code, message = 504, "question_timeout", "Question processing timed out"
	case errors.Is(err, llm.ErrUnavailable):
		status, code, message = 503, "provider_unavailable", "Model provider is temporarily unavailable"
	case errors.Is(err, rag.ErrUnavailable):
		status, code, message = 503, "service_unavailable", "Question service is temporarily unavailable"
	case errors.Is(err, llm.ErrRejected), errors.Is(err, llm.ErrResponse), errors.Is(err, llm.ErrInput):
		status, code, message = 502, "provider_error", "Model provider could not produce a valid answer"
	case errors.Is(err, context.Canceled):
		status, code, message = 408, "request_canceled", "Request was canceled"
	case errors.Is(err, errQuestionBodyTimeout):
		status, code, message = 408, "request_body_timeout", "Question body read timed out"
	}
	if status == 503 {
		w.Header().Set("Retry-After", "1")
	}
	if status == 502 {
		h.logger.WarnContext(r.Context(), "question_failed", "request_id", RequestID(r.Context()), "code", code, "reason", llm.ChatFailureReason(err))
	} else if status >= 500 {
		h.logger.WarnContext(r.Context(), "question_failed", "request_id", RequestID(r.Context()), "code", code)
	}
	writeError(w, status, code, message)
}
