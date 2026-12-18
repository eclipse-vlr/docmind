package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
)

// Only stream validated output. Provider JSON may be rejected or rewritten
// by grounding checks, so it must never be forwarded directly.
func streamText(ctx context.Context, w http.ResponseWriter, text string) error {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	enc := json.NewEncoder(w)
	rc := http.NewResponseController(w)
	runes := []rune(text)
	for len(runes) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(32, len(runes))
		if err := enc.Encode(map[string]string{"type": "text", "text": string(runes[:n])}); err != nil {
			return err
		}
		if err := rc.Flush(); err != nil {
			return err
		}
		runes = runes[n:]
	}
	return nil
}
