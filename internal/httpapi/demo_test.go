package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"docmind/internal/documents"
	"docmind/internal/rag"
)

func TestDemoIsolation(t *testing.T) {
	t.Setenv("CHAT_PROVIDER", "yandex")
	t.Setenv("EMBEDDING_PROVIDER", "yandex")
	h := NewDemoHandler()
	call := func(method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s => %d: %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(call("GET", "/", "", 200), `data-demo="true"`) {
		t.Fatal("demo marker missing")
	}
	var info struct{ Model ModelInfo }
	if err := json.Unmarshal([]byte(call("GET", "/readyz", "", 200)), &info); err != nil || info.Model.PaidAnswer || info.Model.PaidSearch || info.Model.Name != "Демо" {
		t.Fatal(info, err)
	}
	const docs = "/api/v1/documents"
	var page struct{ Items []documents.Document }
	if err := json.Unmarshal([]byte(call("GET", docs, "", 200)), &page); err != nil || len(page.Items) != 2 {
		t.Fatal(page, err)
	}
	id := page.Items[0].ID
	for _, path := range []string{"/metrics", "/api/v1/history", "/api/v1/usage", "/openapi.yaml"} {
		call("GET", path, "", 404)
	}
	call("POST", docs, "", 405)
	call("DELETE", docs+"/"+id, "", 404)
	call("POST", docs+"/"+id+"/retry", "", 404)
	const questions = "/api/v1/questions"
	body := fmt.Sprintf(`{"question":"Когда начинается регистрация?","document_ids":["%s"]}`, id)
	call("POST", questions, strings.Replace(body, id, documents.NewID(), 1), 404)
	for i := 1; i < 30; i++ {
		var answer rag.Answer
		if err := json.Unmarshal([]byte(call("POST", questions, body, 200)), &answer); err != nil || !strings.Contains(answer.Answer, "09:30") || len(answer.Sources) != 1 {
			t.Fatal(answer, err)
		}
		if i == 1 {
			call("GET", docs+"/"+id+"/sources/"+answer.Sources[0].ChunkID, "", 200)
		}
	}
	call("POST", questions, body, 429)
}

func TestDemoConcurrentLimit(t *testing.T) {
	var quota demoQuota
	var wg sync.WaitGroup
	var accepted atomic.Int64
	now := time.Now()
	for range 100 {
		wg.Go(func() {
			if quota.allow(now) {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 30 || quota.allow(now.Add(59*time.Second)) || !quota.allow(now.Add(time.Minute)) {
		t.Fatal(accepted.Load())
	}
}
