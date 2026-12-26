package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"docmind/internal/identity"
)

func TestAccounts(t *testing.T) {
	key := rand.Text() + rand.Text()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	for _, bad := range []string{" ", "owner:bad", "guest:" + digest, "owner:" + digest + ",guest:" + digest, "owner:" + digest + ",owner:" + digest, "owner:" + digest + ",BAD:" + digest} {
		if _, err := ParseAccounts(bad); err == nil {
			t.Fatal("accepted malformed account settings")
		}
	}
	users, err := ParseAccounts("owner:" + digest)
	if err != nil {
		t.Fatal(err)
	}
	handler := users.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if identity.Account(r.Context()) != "owner" {
			t.Fatal("wrong account")
		}
		w.WriteHeader(204)
	}))
	for _, tc := range []struct {
		name, key string
		want      int
	}{{"owner", key, 204}, {"owner", key + "x", 401}, {"unknown", key, 401}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetBasicAuth(tc.name, tc.key)
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}
