// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"slices"

	"github.com/agentum-cloud/z0"
)

// ownRules are the rows an app seeds so that a user reads their own record, reads and lists their own keys, renames or deletes one of them
// with the scope identity:keys, and a person's access token makes a key: what the module's own Policy did before the rows said it. It rules
// nothing but the two resources of the module.
func ownRules(resource string) z0.Rule {
	switch resource {
	case "user":
		return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
			if req.Op == z0.OpGet && req.Actor != "" {
				return z0.Allow(z0.Eq("id", req.Actor)), nil
			}
			return z0.Deny(), nil
		}
	case "api_key":
		return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
			p, ok := z0.PrincipalFrom(ctx)
			switch {
			case req.Actor == "":
				return z0.Deny(), nil
			case req.Op == z0.OpGet || req.Op == z0.OpList:
				return z0.Allow(z0.Eq("actor", req.Actor)), nil
			case req.Op == z0.OpUpdate || req.Op == z0.OpPatch || req.Op == z0.OpDelete:
				if !ok || !slices.Contains(p.Scopes, "identity:keys") {
					return z0.Decision{}, z0.InsufficientScope("identity:keys")
				}
				return z0.Allow(z0.Eq("actor", req.Actor)), nil
			case req.Op == z0.OpCreate && req.Kind == z0.KindPerson && req.Via == "" && p.Claims["token_kind"] == "access":
				return z0.Allow(), nil
			}
			return z0.Deny(), nil
		}
	}
	return nil
}
