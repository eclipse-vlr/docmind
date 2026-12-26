package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"docmind/internal/identity"
)

// Accounts maps stable account names to digests of random access keys.
type Accounts map[string][sha256.Size]byte

var accountName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func ParseAccounts(raw string) (Accounts, error) {
	if raw == "" {
		return nil, nil
	}
	users := Accounts{}
	invalid := errors.New("invalid DOCMIND_ACCOUNTS: expected unique name:digest pairs including owner")
	seen := map[[sha256.Size]byte]bool{}
	for _, entry := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(entry, ":")
		digest, err := hex.DecodeString(value)
		_, duplicate := users[name]
		if !ok || !accountName.MatchString(name) || duplicate || err != nil || len(digest) != sha256.Size {
			return nil, invalid
		}
		hash := [sha256.Size]byte(digest)
		if seen[hash] {
			return nil, invalid
		}
		seen[hash] = true
		users[name] = hash
	}
	if _, ok := users[identity.Owner]; !ok {
		return nil, invalid
	}
	return users, nil
}

func (users Accounts) Protect(next http.Handler) http.Handler {
	if len(users) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Add("Vary", "Authorization")
		name, key, ok := r.BasicAuth()
		digest := sha256.Sum256([]byte(key))
		expected, exists := users[name]
		if subtle.ConstantTimeCompare(expected[:], digest[:]) != 1 || !ok || !exists || len(key) < 32 || len(key) > 256 {
			w.Header().Set("WWW-Authenticate", `Basic realm="DocMind", charset="UTF-8"`)
			writeError(w, 401, "unauthorized", "Authentication required")
			return
		}
		next.ServeHTTP(w, r.WithContext(identity.WithAccount(r.Context(), name)))
	})
}
