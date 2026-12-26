package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"time"

	"docmind/internal/identity"
)

type UserStore interface {
	ManagedDigest(context.Context, string) ([32]byte, bool, error)
	ManagedUsers(context.Context) ([]identity.User, error)
	ChangeUser(context.Context, string, []byte, bool) (bool, error)
}

type UserAdmin struct {
	Store      UserStore
	Configured Accounts
}

func (a *UserAdmin) register(mux *http.ServeMux, timeout time.Duration) {
	handle := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if identity.Account(r.Context()) != identity.Owner {
			writeError(w, 403, "forbidden", "Owner access required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			users, err := a.Store.ManagedUsers(ctx)
			if err != nil {
				writeError(w, 503, "unavailable", "Users unavailable")
				return
			}
			writeJSON(w, 200, users)
			return
		}
		if r.Header.Get("X-DocMind-Admin") != "1" {
			writeError(w, 403, "forbidden", "Admin header required")
			return
		}
		name := r.PathValue("name")
		if !identity.ValidName(name) {
			writeError(w, 400, "invalid_name", "Invalid account name")
			return
		}
		if _, exists := a.Configured[name]; exists || name == identity.Owner {
			writeError(w, 409, "reserved", "Configured account")
			return
		}
		var digest []byte
		var key string
		if r.Method != http.MethodDelete {
			key = rand.Text() + rand.Text()
			sum := sha256.Sum256([]byte(key))
			digest = sum[:]
		}
		create := r.Method == http.MethodPost
		changed, err := a.Store.ChangeUser(ctx, name, digest, create)
		if err != nil {
			writeError(w, 503, "unavailable", "Update failed")
			return
		}
		if !changed {
			if create {
				writeError(w, 409, "reserved", "Account already exists")
			} else {
				writeError(w, 404, "not_found", "Account not found")
			}
			return
		}
		if key == "" {
			w.WriteHeader(204)
			return
		}
		writeJSON(w, 200, map[string]string{"name": name, "key": key})
	}
	mux.HandleFunc("GET /api/v1/users", handle)
	for _, method := range []string{"POST", "PUT", "DELETE"} {
		mux.HandleFunc(method+" /api/v1/users/{name}", handle)
	}
}
