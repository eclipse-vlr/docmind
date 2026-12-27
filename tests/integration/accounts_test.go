package integration

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"docmind/internal/documents"
	"docmind/internal/httpapi"
	"docmind/internal/identity"
	"docmind/internal/ingestion"
	"docmind/internal/llm"
	"docmind/internal/rag"
	"docmind/internal/usage"
)

func TestManagedAccounts(t *testing.T) {
	f := setup(t)
	owner := rand.Text() + rand.Text()
	keys := httpapi.Accounts{"owner": sha256.Sum256([]byte(owner))}
	start := func() http.Handler {
		h := httpapi.NewHandler(f.repo.SchemaReady, time.Second, slog.Default(), nil, &httpapi.QuestionOptions{Users: &httpapi.UserAdmin{Store: f.repo, Configured: keys}, Model: &httpapi.ModelInfo{}})
		return keys.ProtectManaged(h, f.repo, time.Second)
	}
	h := start()
	call := func(user, key, method, path string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.SetBasicAuth(user, key)
		r.Header.Set("X-DocMind-Admin", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d", method, path, w.Code, want)
		}
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cacheable")
		}
		return w.Body.String()
	}
	const route = "/api/v1/users"
	if _, err := f.service.Upload(identity.WithAccount(t.Context(), "former"), "old.txt", []byte("existing library")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"owner", "former"} {
		call("owner", owner, "POST", route+"/"+name, 409)
	}
	call("owner", owner, "POST", route+"/BAD", 400)
	issue := func(method string) string {
		var result struct{ Key string }
		if err := json.Unmarshal([]byte(call("owner", owner, method, route+"/anna", 200)), &result); err != nil || len(result.Key) < 32 {
			t.Fatal("missing key")
		}
		return result.Key
	}
	for _, origin := range []string{"", "https://other.invalid"} {
		r := httptest.NewRequest("POST", route+"/cross", nil)
		r.SetBasicAuth("owner", owner)
		if origin != "" {
			r.Header.Set("Origin", origin)
			r.Header.Set("X-DocMind-Admin", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("missing admin header or foreign origin: %d", w.Code)
		}
	}
	first := issue("POST")
	call("owner", owner, "POST", route+"/anna", 409)
	h = start()
	call("anna", first, "GET", "/readyz", 200)
	call("anna", first, "GET", route, 403)
	call("anna", first, "POST", route+"/bob", 403)
	call("anna", first, "DELETE", route+"/anna", 403)
	if body := call("owner", owner, "GET", route, 200); strings.Contains(body, first) || !strings.Contains(body, "anna") {
		t.Fatal("invalid list")
	}
	second := issue("PUT")
	call("anna", first, "GET", "/readyz", 401)
	call("anna", second, "GET", "/readyz", 200)
	call("owner", owner, "DELETE", route+"/anna", 204)
	h = start()
	call("anna", second, "GET", "/readyz", 401)
	call("owner", owner, "POST", route+"/anna", 409)
	call("anna", issue("PUT"), "GET", "/readyz", 200)
}

func TestAccountIsolation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	other := identity.WithAccount(ctx, "second")
	keys := map[string]string{"owner": rand.Text() + rand.Text(), "second": rand.Text() + rand.Text()}
	accounts, err := httpapi.ParseAccounts(fmt.Sprintf("owner:%x,second:%x", sha256.Sum256([]byte(keys["owner"])), sha256.Sum256([]byte(keys["second"]))))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.repo.CheckAccountMode(ctx, true); err != nil {
		t.Fatal(err)
	}
	if f.repo.CheckAccountMode(ctx, false) == nil {
		t.Fatal("accepted missing credentials")
	}
	h := accounts.Protect(questionsHandler(f, llm.FakeChat{}))
	call := func(name, method, path, body string, status int) string {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if name != "" {
			r.SetBasicAuth(name, keys[name])
		}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s %s: got %d want %d: %s", name, method, path, w.Code, status, w.Body)
		}
		return w.Body.String()
	}
	const docs = "/api/v1/documents"
	const history = "/api/v1/history"
	call("", "GET", docs, "", 401)
	call("unknown", "GET", history, "", 401)
	call("second", "GET", "/metrics", "", 403)
	call("owner", "GET", "/metrics", "", 200)
	a := queuedDocument(t, f, "Document contents")
	b, err := f.service.Upload(other, "other.txt", []byte("Document contents"))
	if err != nil || b.ID == a.ID {
		t.Fatal("shared deduplication", err)
	}
	for range 2 {
		if err := worker(t, f, ingestion.TextParser{}).Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	list := call("second", "GET", docs, "", 200)
	if strings.Contains(list, a.ID) || !strings.Contains(list, b.ID) {
		t.Fatal(list)
	}
	call("second", "GET", docs+"/"+a.ID, "", 404)
	call("second", "DELETE", docs+"/"+a.ID, "", 404)
	call("second", "POST", docs+"/"+a.ID+"/retry", "", 404)
	body := fmt.Sprintf(`{"question":"Document","document_ids":["%s"]}`, a.ID)
	call("second", "POST", "/api/v1/questions", body, 404)
	var result rag.Answer
	if err = json.Unmarshal([]byte(call("owner", "POST", "/api/v1/questions", body, 200)), &result); err != nil || len(result.Sources) == 0 {
		t.Fatal(err)
	}
	source := docs + "/" + a.ID + "/sources/" + result.Sources[0].ChunkID
	call("second", "GET", source, "", 404)
	call("owner", "GET", source, "", 200)
	if strings.TrimSpace(call("second", "GET", history, "", 200)) != "[]" {
		t.Fatal("history leak")
	}
	call("second", "DELETE", history+"/1", "", 204)
	if !strings.Contains(call("owner", "GET", history, "", 200), a.ID) {
		t.Fatal("lost owner history")
	}
	if err = f.repo.SaveAnswer(other, "Document", []string{a.ID}, result); !errors.Is(err, documents.ErrNotFound) {
		t.Fatal(err)
	}
	if err := f.repo.RequeueDocument(ctx, b.ID); !errors.Is(err, documents.ErrNotFound) {
		t.Fatal("cross-account reindex", err)
	}
	if err := f.repo.RequeueDocument(other, b.ID); err != nil {
		t.Fatal(err)
	}
	req := usage.Request{Kind: "chat", Reserved: 100, InputRate: 2, OutputRate: 3}
	id, err := f.repo.ReserveUsage(other, 100, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.ReserveUsage(ctx, 100, req); !errors.Is(err, usage.ErrBudget) {
		t.Fatal("budget multiplied", err)
	}
	if err = f.repo.FinishUsage(other, id, &usage.Tokens{Input: 10, Output: 1}); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[context.Context]int64{ctx: 0, other: 23} {
		snapshot, err := f.repo.UsageSnapshot(user, 100)
		if err != nil || snapshot.Estimated != want {
			t.Fatal(snapshot, err)
		}
	}
}
