// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// allowNoSignIn is the environment variable that lets an app whose rules admit a request with no user listen outside loopback: a trial
// in a container. It is the deployment's decision, so it is not an option of the code.
const allowNoSignIn = "Z0_ALLOW_NO_SIGN_IN"

// unshownText is what a start message says of a rule that failed or panicked for the request with no user.
const unshownText = "the rule could not be shown to deny a request with no user"

// openResource is a resource some rule lets a request with no user do something on, with the operations (and moves) it names.
type openResource struct {
	plural, name string
	ruled        bool // false: no rule at all (WithUnsafeOpenAccess)
	ops          []string
	unshown      bool // a rule failed or panicked for a request with no user: it could not be shown to deny it
}

// openResources asks the rule of every resource, once, in one read-only transaction of the store, whether a request with no user may do
// anything (engine.NoUserOps). Under WithAuth it asks nothing: the verifier must name an actor (an empty one is a 500, never let in), so
// a rule never sees such a request, and a visitor (WithAnonymous) is the gate of its own.
func (a *App) openResources(ctx context.Context, rs []model.Resource, c config) ([]openResource, error) {
	if c.auth != nil {
		return nil, nil
	}
	rs = c.withRules(rs)
	var open []openResource
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	now := time.Now()
	err := a.store.View(ctx, func(tx model.Tx) error {
		memo := engine.NewMemo()
		for _, r := range rs {
			ops, unshown, err := engine.NoUserOps(ctx, tx, r, now, memo)
			if err != nil {
				return err // the database or the clock, not a rule: the start cannot say, so it fails
			}
			if len(ops) > 0 {
				open = append(open, openResource{plural: r.Plural, name: r.Name, ruled: r.Policy != nil, ops: ops, unshown: unshown})
			}
		}
		return nil
	})
	return open, err
}

// described is what the start messages say of the open resources: "invoices, orders" and "rule of Invoice: list, get; rule of Order: get".
func described(open []openResource) (plurals, rules string) {
	var ps, rs []string
	for _, o := range open {
		ps = append(ps, o.plural)
		if o.ruled {
			r := fmt.Sprintf("rule of %s: %s", o.name, strings.Join(o.ops, ", "))
			if o.unshown {
				r += " (" + unshownText + ")"
			}
			rs = append(rs, r)
		} else {
			rs = append(rs, fmt.Sprintf("%s, no rule: %s", openAccessName, strings.Join(o.ops, ", ")))
		}
	}
	return strings.Join(ps, ", "), strings.Join(rs, "; ")
}

// noSignIn decides the start of a serve on addr from the open resources and the value of Z0_ALLOW_NO_SIGN_IN (already checked to be
// empty or 1): what to print on stderr, and whether to refuse. Closed prints nothing, anywhere; open on loopback warns; open elsewhere
// refuses, or warns again at every start with the acknowledgement. The fix comes before the escape hatch.
func noSignIn(open []openResource, addr, ack string) (text string, refuse bool) {
	if len(open) == 0 {
		return "", false
	}
	plurals, rules := described(open)
	host, _, _ := net.SplitHostPort(addr)
	switch {
	case loopback(host):
		return fmt.Sprintf("z0: warning: %s let a request with no user in (%s); fine on this machine, refused outside it\n", plurals, rules), false
	case ack == "1":
		return fmt.Sprintf("z0: warning: %s=1: %s are open to anyone who reaches %s\n", allowNoSignIn, plurals, addr), false
	}
	return fmt.Sprintf("z0: %s let a request with no user in (%s), and z0 would listen on %s.\n"+
		"  fix: add a login (WithAuth, docs/auth.md; contrib/identity) and make the rule refuse a request with no user (z0 init's Owned: set devNoLogin false)\n"+
		"  for a trial only: %s=1\n", plurals, rules, addr, allowNoSignIn), true
}
