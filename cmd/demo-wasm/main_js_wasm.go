// Command demo-wasm runs the same read-only handler as cmd/demo inside one tab.
package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall/js"

	"docmind/internal/httpapi"
)

func main() {
	handler := httpapi.NewDemoHandler()
	js.Global().Set("docmindRequest", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) != 4 {
			return nil
		}
		req, err := http.NewRequest(args[0].String(), args[1].String(), strings.NewReader(args[2].String()))
		if err != nil || req.URL.IsAbs() || req.Host != "" {
			return nil
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", args[3].String())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return map[string]any{"status": rec.Code, "type": rec.Header().Get("Content-Type"), "body": rec.Body.String()}
	}))
	select {}
}
