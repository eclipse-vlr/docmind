// Package identity carries the authenticated account to storage and billing.
package identity

import (
	"context"
	"regexp"
)

var accountName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func ValidName(name string) bool { return accountName.MatchString(name) }

const Owner = "owner"

type User struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type accountKey struct{}

func WithAccount(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, accountKey{}, name)
}

// Local single-user mode and legacy maintenance commands use the original library.
// HTTP authentication always installs a verified account before dispatch.
func Account(ctx context.Context) string {
	if name, ok := ctx.Value(accountKey{}).(string); ok {
		return name
	}
	return Owner
}
