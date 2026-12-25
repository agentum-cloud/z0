package model

import "context"

// Token is what $request.token reads.
type Token struct {
	Scopes []string
	Claims map[string]any
}

// Actor is the actor of a request.
type Actor struct {
	ID    string
	Token *Token
}

// WithActor is ctx with a.
func WithActor(ctx context.Context, a Actor) context.Context { return ctx }
