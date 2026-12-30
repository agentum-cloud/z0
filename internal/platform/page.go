// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package platform

import "context"

type confirmation struct{}

// WithConfirmation binds one direct sign-in check to a same-origin browser write.
func WithConfirmation(ctx context.Context, check func(context.Context, string) (context.Context, bool)) context.Context {
	return context.WithValue(ctx, confirmation{}, check)
}

// Confirm verifies an independent access token for the same person. A browser
// cookie never supplies the authentication methods or scopes for the operation.
func Confirm(ctx context.Context, token string) (context.Context, bool) {
	check, ok := ctx.Value(confirmation{}).(func(context.Context, string) (context.Context, bool))
	if !ok {
		return ctx, false
	}
	return check(ctx, token)
}
