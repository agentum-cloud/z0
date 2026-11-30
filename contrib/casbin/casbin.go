// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package z0casbin makes a z0 rule of a Casbin enforcer. It lives in a module of its own so that z0 itself does not depend
// on Casbin.
package z0casbin

import (
	"cmp"
	"context"

	"github.com/agentum-cloud/z0"
	"github.com/casbin/casbin/v2"
)

// Rule asks the enforcer whether the actor may do the operation on the resource, as Enforce(actor, resource, op): the
// resource is its singular name (`doc`) and the operation is the name of the declared move the write is ([z0.Request].Move) or else one of get, list, create, update, patch, delete, restore. A PATCH that makes a move and also edits other fields is asked twice, the move then `patch`, and needs both grants.
// A yes allows every record, a no refuses, and an error of the enforcer refuses and is logged by z0, never shown to the client.
// A yes on get is a yes for every record, the deleted ones too when the get asks for them (the Casbin request does not say that
// it does): a policy that is to hide deleted records from some actors needs a rule of your own.
//
// The answer is whole-resource. For a rule on rows, write your own: ask the enforcer, then narrow the answer,
//
//	ok, err := e.Enforce(req.Actor, req.Resource, cmp.Or(req.Move, string(req.Op)))
//	if err != nil || !ok {
//		return z0.Deny(), err
//	}
//	return z0.Allow(z0.Eq("owner", req.Actor)), nil
//
// A rule must be a pure function and runs inside the transaction (see docs/policy.md): give Casbin its policy in memory,
// and do not use a watcher or an adapter that calls a service from the enforcer.
func Rule(e casbin.IEnforcer) z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		ok, err := e.Enforce(req.Actor, req.Resource, cmp.Or(req.Move, string(req.Op)))
		if err != nil || !ok {
			return z0.Deny(), err
		}
		return z0.Allow(), nil
	}
}
