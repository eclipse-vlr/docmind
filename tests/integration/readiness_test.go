package integration

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"docmind/internal/httpapi"
)

func TestReadinessRequiresAllBundledMigrations(t *testing.T) {
	for _, last := range []int{6, 7, 8} {
		t.Run(fmt.Sprintf("through_%03d", last), func(t *testing.T) {
			f := setupSchema(t, false)
			ctx := context.Background()
			if _, err := f.pool.Exec(ctx, "CREATE TABLE schema_migrations (version text PRIMARY KEY, checksum text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())"); err != nil {
				t.Fatal(err)
			}
			names, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.up.sql"))
			if err != nil || len(names) < last {
				t.Fatalf("migration fixtures: %v", err)
			}
			for _, name := range names[:last] {
				body, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.pool.Exec(ctx, string(body)); err != nil {
					t.Fatal(err)
				}
				if _, err := f.pool.Exec(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES($1,$2)", filepath.Base(name), fmt.Sprintf("%x", sha256.Sum256(body))); err != nil {
					t.Fatal(err)
				}
			}
			h := httpapi.NewHandler(f.repo.SchemaReady, time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)), f.service, nil)
			check := func(want int) {
				t.Helper()
				response := httptest.NewRecorder()
				h.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
				if response.Code != want {
					t.Fatalf("readyz=%d, want %d: %s", response.Code, want, response.Body.String())
				}
			}
			if err := f.repo.SchemaReady(ctx); err == nil {
				t.Fatal("incompatible schema accepted at startup")
			}
			check(http.StatusServiceUnavailable)
			if err := f.repo.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			check(http.StatusOK)
			upload(t, h, "ready.txt")
			if _, err := f.repo.AIStats(ctx); err != nil {
				t.Fatal("new schema cannot serve metrics", err)
			}
			if _, err := f.pool.Exec(ctx, "UPDATE schema_migrations SET checksum='changed' WHERE version=(SELECT min(version) FROM schema_migrations)"); err != nil {
				t.Fatal(err)
			}
			check(http.StatusServiceUnavailable)
		})
	}
}
