package iampolicy

import "context"

type identityKey struct{}

// WithIdentity stores the authenticated IAM identity in ctx.
func WithIdentity(ctx context.Context, id *Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// IdentityFromContext returns the IAM identity of the request (nil when the
// request was not authenticated by OpenIAM).
func IdentityFromContext(ctx context.Context) *Identity {
	id, _ := ctx.Value(identityKey{}).(*Identity)
	return id
}
