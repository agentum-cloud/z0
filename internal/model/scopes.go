// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"strings"
)

// This file is the scope names of a resource, one per action endpoint, and the automatic check of the scopes of a token against
// them. The names come from the declaration and nothing else; every scope of a resource implies its read, a "create" only of the
// records its holder created, and none the read of a Secret (a Secret is cut at every exit, whatever the scope).

// ScopeNames are the scope names of r: "<plural>:read", ":create", ":update", ":delete", ":restore", one for each declared move
// (":" and its name) and one for each of its ScopeActions.
func (r Resource) ScopeNames() []string {
	out := []string{r.Plural + ":read", r.Plural + ":create", r.Plural + ":update", r.Plural + ":delete", r.Plural + ":restore"}
	for _, m := range r.Moves {
		out = append(out, r.Plural+":"+m.Name)
	}
	for _, a := range r.ScopeActions {
		out = append(out, r.Plural+":"+a)
	}
	return out
}

// HoldsScope says the scopes held give want: want itself, or, for the read of a resource ("<plural>:read"), any other scope of that
// resource but its create (which reads only the records its holder created: see [Resource.CheckScopes]).
func HoldsScope(held []string, want string) bool {
	if slices.Contains(held, want) {
		return true
	}
	plural, ok := strings.CutSuffix(want, ":read")
	return ok && slices.ContainsFunc(held, func(h string) bool {
		verb, ok := strings.CutPrefix(h, plural+":")
		return ok && verb != "" && verb != "create"
	})
}

// scopeOf is the scope a request of r needs (see scopeFor).
func (r Resource) scopeOf(req Request) string { return r.scopeFor(req.Op, req.Move) }

// scopeFor is the scope an operation of r needs, and the one function that names it, for the check of a request and for the
// catalogue: the read for a get and a list, the move's (or action's) name for a write that is one, else the verb of its operation (a patch is
// an update).
func (r Resource) scopeFor(op Op, move string) string {
	p := r.Plural + ":"
	switch op {
	case OpCreate:
		return p + "create"
	case OpUpdate, OpPatch:
		if _, ok := r.MoveByName(move); ok || slices.Contains(r.ScopeActions, move) {
			return p + move
		}
		return p + "update"
	case OpDelete:
		return p + "delete"
	case OpRestore:
		return p + "restore"
	}
	return p + "read"
}

// CheckScopes asks the scopes a token holds (only the names of r count: an IdP's own scope says nothing here) what req needs: need
// is the one scope it lacks, nil when it holds it; own says the token may read only the records its actor created (it holds the
// create of r and no other scope of it).
func (r Resource) CheckScopes(held []string, req Request) (need []string, own bool) {
	names := r.ScopeNames()
	held = slices.DeleteFunc(slices.Clone(held), func(s string) bool { return !slices.Contains(names, s) })
	want := r.scopeOf(req)
	if HoldsScope(held, want) {
		return nil, false
	}
	if want == r.Plural+":read" && slices.Contains(held, r.Plural+":create") {
		return nil, true
	}
	return []string{want}, false
}

type scopeCheckKey struct{}

type tokenScopes struct{ held []string }

// WithScopeCheck returns a context that says the request has a token holding scopes, to be checked against the names of the schema
// (the app turned the check on, or the verifier asked for it). A request without it is not checked.
func WithScopeCheck(ctx context.Context, scopes []string) context.Context {
	return context.WithValue(ctx, scopeCheckKey{}, tokenScopes{scopes})
}

// WithoutScopeCheck returns a context that carries no check of scopes, whatever ctx carried: a question asked for another principal must not
// meet the check of the token of the request it is asked in.
func WithoutScopeCheck(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeCheckKey{}, nil)
}

// ScopeCheckFrom returns the scopes WithScopeCheck put in ctx, and whether it did.
func ScopeCheckFrom(ctx context.Context) ([]string, bool) {
	t, ok := ctx.Value(scopeCheckKey{}).(tokenScopes)
	return t.held, ok
}
