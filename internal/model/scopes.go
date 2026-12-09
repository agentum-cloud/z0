// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"sync"
)

// This file is the scope names of a resource, one per action endpoint, and the automatic check of the scopes of a token against
// them. The names come from the declaration and nothing else; a scope admits an operation only by its exact name (round table 56
// #7): no scope implies another, and none reads a Secret (a Secret is cut at every exit, whatever the scope).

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

// CheckScopes asks the scopes a token holds what req needs, by its exact name: need is the one scope it lacks, nil when it holds it.
func (r Resource) CheckScopes(held []string, req Request) (need []string) {
	if want := r.scopeOf(req); !slices.Contains(held, want) {
		return []string{want}
	}
	return nil
}

// ScopeNotes collects the scope names a write asked of the rule: one for each op of every ask (a move with another edit asks two),
// whether or not the token of the request is checked. The REST layer keeps them with the answer of an Idempotency-Key, so a replay is
// held to the scopes the write needed (Lean Replay.lean, `keep`).
type ScopeNotes struct {
	mu    sync.Mutex
	names []string
}

type scopeNotesKey struct{}

// WithScopeNotes returns a context whose writes are noted in n; a nil n turns noting off (a question asked inside a write is no part of it).
func WithScopeNotes(ctx context.Context, n *ScopeNotes) context.Context {
	return context.WithValue(ctx, scopeNotesKey{}, n)
}

// NoteScopes adds to the notes of ctx the scope each write of reqs needs from r (a get and a list are not part of a write).
func NoteScopes(ctx context.Context, r Resource, reqs ...Request) {
	n, _ := ctx.Value(scopeNotesKey{}).(*ScopeNotes)
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, req := range reqs {
		if name := r.scopeOf(req); req.Op != OpGet && req.Op != OpList && !slices.Contains(n.names, name) {
			n.names = append(n.names, name)
		}
	}
}

// Reset forgets the names of an attempt: every attempt of a retried write starts empty.
func (n *ScopeNotes) Reset() {
	n.mu.Lock()
	n.names = nil
	n.mu.Unlock()
}

// Names are the scope names noted since the last Reset, in the order asked.
func (n *ScopeNotes) Names() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.names)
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
