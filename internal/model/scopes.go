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

// ScopeNames are the scope names of r: "<plural>:read", ":create", ":update", ":delete", ":restore", one for each declared move
// (":" and its name) and one for each of its Reads, then the names its schema declares (Scopes) that no operation names. An Immutable
// resource has no ":update" and no ":restore": no operation of its catalogue needs them (see Changes).
func (r Resource) ScopeNames() []string {
	out := []string{r.Plural + ":read", r.Plural + ":create"}
	if r.Changes(OpUpdate) {
		out = append(out, r.Plural+":update")
	}
	out = append(out, r.Plural+":delete")
	if r.Changes(OpRestore) {
		out = append(out, r.Plural+":restore")
	}
	for _, m := range r.Moves {
		out = append(out, r.Plural+":"+m.Name)
	}
	for _, q := range r.Reads {
		out = append(out, r.Plural+":"+q.Name)
	}
	return append(out, r.Scopes...)
}

// scopeOf is the scope a request of r needs (see scopeFor).
func (r Resource) scopeOf(req Request) string { return r.scopeFor(req.Op, req.Action) }

// scopeFor is the scope an operation of r needs, and the one function that names it, for the check of a request and for the
// catalogue: the read for a get and a list, the move's (or action's) name for a write that is one, else the verb of its operation (a patch is
// an update).
// Law: Scopes.exact_scope
func (r Resource) scopeFor(op Op, move string) string {
	p := r.Plural + ":"
	switch op {
	case OpCreate:
		return p + "create"
	case OpUpdate, OpPatch:
		if _, ok := r.MoveByName(move); ok || slices.ContainsFunc(r.Reads, func(q ReadOp) bool { return q.Name == move }) {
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
