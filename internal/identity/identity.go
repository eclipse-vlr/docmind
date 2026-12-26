// Package identity carries the authenticated account to storage and billing.
package identity

import "context"

const Owner = "owner"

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
