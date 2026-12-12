// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
)

// This file is the scope names of a resource, one per action endpoint, and the automatic check of the scopes of a token against
// them. The names come from the declaration and nothing else; a scope admits an operation only by its exact name (round table 56
// #7): no scope implies another, and none reads a Secret (a Secret is cut at every exit, whatever the scope).

// ScopeNames are the scope names of r: the Scope column of its Catalogue (one name for each operation: "<plural>:read", ":list",
// ":create", ":update", ":patch", ":delete", ":restore", ":erase", the name of each move and Read, the Digest's activate and regenerate, the upload,
// download and open of each File field), then the names its schema declares (Scopes) that no operation names. An Immutable resource has
// no ":update", ":patch" or ":restore": no operation of its catalogue needs them (see Changes); it is erased too.
func (r Resource) ScopeNames() []string {
	var out []string
	for _, o := range Catalogue(r) {
		if !slices.Contains(out, o.Scope) {
			out = append(out, o.Scope)
		}
	}
	return append(out, r.Scopes...)
}

// checkScopes is the faults of the scope names of r: no two operations of its Catalogue (a move, a Read, the upload, download and open of a
// File field, the rest) and no name its schema declares (Scopes) may share one, whatever made the name: the declaration would otherwise
// merge a read scope with a write scope, and a token granted one would run the other.
// Law: Scopes.one_op_one_scope
func (r Resource) checkScopes() (ps []*Problem) {
	by := map[string]string{} // scope name -> the first that needs it
	add := func(scope, who string) {
		if first, dup := by[scope]; dup {
			ps = append(ps, bad(r.Name, "", "resource %q: %s and %s both need the scope %q: one operation, one scope (rename the action, the Read or the File field)", r.Name, first, who, scope))
			return
		}
		by[scope] = who
	}
	for _, o := range Catalogue(r) {
		add(o.Scope, "the operation "+o.ID)
	}
	for _, s := range r.Scopes {
		add(s, "a name Scopes() declares")
	}
	return ps
}

// scopeOf is the scope a request of r needs (see ScopeName): the name of its action counts for a PUT or a PATCH only.
func (r Resource) scopeOf(req Request) string {
	if req.Op != OpUpdate && req.Op != OpPatch {
		return r.ScopeName(req.Op, "")
	}
	return r.ScopeName(req.Op, req.Action)
}

// ScopeName is the scope an operation of r needs, and the one function that names it: for the check of a request, for the Scope column
// of the catalogue and for what a route asks of a token itself. With a name (a move, a Read, the Digest's activate and regenerate,
// "upload_<f>", "download_<f>" and "open_<f>") it is "<plural>:<name>"; without one it is the verb of the operation, and a get's is "read".
// A name that is no operation of r is a scope no token holds: it refuses, and the test of the catalogue finds it.
// Law: Scopes.one_op_one_scope
func (r Resource) ScopeName(op Op, name string) string {
	if name != "" {
		return r.Plural + ":" + name
	}
	if op == OpGet {
		return r.Plural + ":read"
	}
	return r.Plural + ":" + string(op)
}

// CheckScopes asks the scopes a token holds what req needs, by its exact name: need is the one scope it lacks, nil when it holds it.
func (r Resource) CheckScopes(held []string, req Request) (need []string) {
	if want := r.scopeOf(req); !slices.Contains(held, want) {
		return []string{want}
	}
	return nil
}

type scopeNotesKey struct{}

// WithScopeNotes returns a context whose writes are noted in *names: the scope names a write asked of the rule and that held (one for
// each op of every ask that passed; a move with another edit asks two), whether or not the token of the request is checked. The REST
// layer keeps them with the answer of an Idempotency-Key, so a replay is held to the scopes the write needed.
// A nil names turns noting off (a question asked inside a write is no part of it). An inner write (Request.Outer set: a Hook's Writer, a
// step of a flow) is noted by nobody: it is made under the scope of the write that asked for it. A transaction's writes are sequential, so
// the one slice of an attempt needs no lock; each attempt of a retried write gives its own.
// Law: Replay.recorded_is_the_write_check
func WithScopeNotes(ctx context.Context, names *[]string) context.Context {
	return context.WithValue(ctx, scopeNotesKey{}, names)
}

// NoteScopes adds to the notes of ctx the scope each write of reqs needs from r (a get and a list are not part of a write).
func NoteScopes(ctx context.Context, r Resource, reqs ...Request) {
	names, _ := ctx.Value(scopeNotesKey{}).(*[]string)
	if names == nil {
		return
	}
	for _, req := range reqs {
		if name := r.scopeOf(req); req.Op != OpGet && req.Op != OpList && !slices.Contains(*names, name) {
			*names = append(*names, name)
		}
	}
}

// CheckedScopes are the scopes of the token of a, to be checked against the names of the schema (the app turned the check on, or the
// verifier asked for it), and whether they are: a request with no token, or whose token is not checked, is not.
func (a Actor) CheckedScopes() ([]string, bool) {
	if a.Token == nil || !a.Token.Check {
		return nil, false
	}
	return a.Token.Scopes, true
}
