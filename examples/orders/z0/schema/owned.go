package schema

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// Owned is a rule to embed in a resource: type Invoice struct{ z0.Schema; Owned }.
// A signed-in user reads and changes only the records they created.
type Owned struct{}

// devNoLogin allows every request that has no user: right only while you try z0 locally with no login.
// It also lets through a request your own middleware passes without z0.WithActor, the mcp command without
// Z0_ACTOR, a handler's write-back without WithActor, and anything behind a proxy on localhost.
// Set it to false when you add a login (docs/identity.md). Records created while it is true have no owner,
// so after that no user sees them.
const devNoLogin = true

// Policy lets a user reach the records they created.
func (Owned) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			if devNoLogin && !req.Anonymous {
				return z0.Allow(), nil
			}
			return z0.Deny(), nil
		}
		return z0.Allow(z0.Eq("created_by", req.Actor)), nil
	}
}
