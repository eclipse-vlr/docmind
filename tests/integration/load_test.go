package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"docmind/internal/ingestion"
	"docmind/internal/llm"
	"docmind/internal/rag"
	"docmind/internal/usage"
)

func TestQueueAndCostMetrics(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	queuedDocument(t, f, "example")
	h := questionsHandler(f, llm.FakeChat{})
	check := func(want ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		for _, s := range want {
			if w.Code != 200 || !strings.Contains(w.Body.String(), "docmind_ai_"+s+"\n") {
				t.Fatalf("missing %q in %s", s, w.Body)
			}
		}
	}
	check("ingestion_queued 1", "day_reserved_nanorub 0", "day_initialized 0")
	j := claim(t, f)
	id, err := f.repo.ReserveUsage(ctx, 1000, usage.Request{Kind: "chat", Reserved: 100, InputRate: 2, OutputRate: 3})
	if err != nil {
		t.Fatal(err)
	}
	check("ingestion_processing 1", "day_reserved_nanorub 100", "day_limit_nanorub 1000", "day_initialized 1")
	if err = f.repo.FinishUsage(ctx, id, &usage.Tokens{Input: 10, Output: 1}); err != nil {
		t.Fatal(err)
	}
	if err = f.repo.FailJob(ctx, j, "failed", true, 3); err != nil {
		t.Fatal(err)
	}
	check("ingestion_failed 1", "ingestion_processing 0", "day_estimated_nanorub 23", "day_reserved_nanorub 0")
}

func TestLocalLoad(t *testing.T) {
	if os.Getenv("DOCMIND_LOAD") != "1" {
		t.Skip("opt in with DOCMIND_LOAD=1")
	}
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("set TEST_DATABASE_URL to an isolated test database")
	}
	count, questions := 20, 80
	switch os.Getenv("DOCMIND_LOAD_SIZE") {
	case "", "20":
	case "100":
		count, questions = 100, 1000
	case "1000":
		count, questions = 1000, 1000
	default:
		t.Fatal("DOCMIND_LOAD_SIZE must be 20, 100 or 1000")
	}
	t.Logf("documents=%d go=%s gomaxprocs=%d", count, runtime.Version(), runtime.GOMAXPROCS(0))
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	ids := make([]string, count)
	for i := range ids {
		ids[i] = queuedDocument(t, f, fmt.Sprintf("Schedule %d starts at 09:30. ", i)+strings.Repeat("Details of the meeting. ", 100)).ID
	}
	worker := worker(t, f, ingestion.TextParser{})
	for range ids {
		if err := worker.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var latency []time.Duration
	for _, id := range ids {
		doc, err := f.repo.Get(ctx, id)
		if err != nil || doc.Status != "ready" {
			t.Fatalf("indexing failed: %v %s", err, doc.Status)
		}
		latency = append(latency, doc.UpdatedAt.Sub(doc.CreatedAt))
	}
	report := func(label string, values []time.Duration, total int) {
		t.Helper()
		if len(values) == 0 {
			t.Fatal("no successful operations", label)
		}
		slices.Sort(values)
		ms := func(percent int) float64 {
			return float64(values[(len(values)*percent+99)/100-1]) / float64(time.Millisecond)
		}
		t.Logf("%s total=%d errors=%d (%.2f%%) p50=%.2fms p95=%.2fms p99=%.2fms", label, total, total-len(values), 100*float64(total-len(values))/float64(total), ms(50), ms(95), ms(99))
	}
	report("queued-to-ready", latency, count)
	srv := httptest.NewServer(questionsHandler(f, llm.FakeChat{}))
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 5 * time.Second
	for _, clients := range []int{2, 8} {
		type sample struct {
			elapsed time.Duration
			status  int
		}
		results := make(chan sample, questions)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for n := range clients {
			wg.Go(func() {
				<-start
				for i := n; i < questions; i += clients {
					id := ids[i%count]
					body := fmt.Sprintf(`{"question":"Schedule","document_ids":["%s"]}`, id)
					req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/v1/questions", strings.NewReader(body))
					if err != nil {
						t.Error(err)
						return
					}
					req.Header.Set("Content-Type", "application/json")
					begin := time.Now()
					res, err := client.Do(req)
					if err != nil {
						results <- sample{}
						continue
					}
					raw, err := io.ReadAll(res.Body)
					res.Body.Close()
					status := res.StatusCode
					if status == 503 {
						var problem struct{ Error struct{ Code string } }
						if err != nil || json.Unmarshal(raw, &problem) != nil || problem.Error.Code != "service_unavailable" {
							status = -2
						}
					}
					var answer rag.Answer
					if status == 200 && (err != nil || json.Unmarshal(raw, &answer) != nil || len(answer.Sources) == 0 || answer.Sources[0].DocumentID != id || !strings.Contains(answer.Answer, "09:30") || res.Header.Get("X-History-Saved") == "false") {
						status = -1
					}
					results <- sample{time.Since(begin), status}
				}
			})
		}
		begin := time.Now()
		close(start)
		wg.Wait()
		elapsed := time.Since(begin)
		close(results)
		var times []time.Duration
		codes := map[int]int{}
		for result := range results {
			codes[result.status]++
			if result.status == 200 {
				times = append(times, result.elapsed)
			}
		}
		report(fmt.Sprintf("questions clients=%d statuses=%v", clients, codes), times, questions)
		t.Logf("clients=%d duration=%s successful/s=%.2f", clients, elapsed, float64(len(times))/elapsed.Seconds())
		if codes[200] != questions {
			t.Errorf("unexpected responses: %v", codes)
		}
	}
}
