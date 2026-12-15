package m

import (
	"context"

	"m/internal/model"
)

type Principal struct {
	Actor  string
	Claims map[string]any
}

type Verifier func(ctx context.Context, token string) (Principal, error)

type authConfig struct{ verify Verifier }

func (a authConfig) call(ctx context.Context, token string) (Principal, error) {
	done := make(chan Principal, 1)
	go func() { p, _ := a.verify(ctx, token); done <- p }() // the goroutine of call: its own
	return <-done, nil
}

func (a authConfig) admit(ctx context.Context, token string) (Principal, int) {
	p, err := a.call(ctx, token)
	if err != nil {
		return p, 401
	}
	delete(p.Claims, "token_kind")
	return p, 0
}

func (a authConfig) stdio(ctx context.Context, token string) (Principal, error) {
	p, _ := a.admit(ctx, token)
	return p, nil
}

func (a authConfig) into(ctx context.Context, p Principal) context.Context {
	return model.WithActor(ctx, model.Actor{ID: p.Actor, Token: &model.Token{Claims: p.Claims}})
}

func (a authConfig) serve(ctx context.Context, token string) context.Context {
	p, status := a.admit(ctx, token)
	if status != 0 {
		return ctx
	}
	p.Actor += "" // a field set after the admission keeps it admitted
	return a.into(ctx, p)
}

func (a authConfig) cli(ctx context.Context, token string) func() context.Context {
	p, _ := a.stdio(ctx, token)
	return func() context.Context { return a.into(ctx, p) }
}

// the 18.3 M1 class: a path that reads the verifier's answer past the admission
func (a authConfig) shortcut(ctx context.Context, token string) context.Context {
	p, _ := a.verify(ctx, token) // want `calls a Verifier in auth.go: shortcut`
	return a.into(ctx, p)        // want `gives the token's maker a Principal in auth.go: shortcut that the admission did not assign`
}

func (a authConfig) around(ctx context.Context, token string) context.Context {
	p, _ := a.call(ctx, token) // want `calls auth.go: call, which runs the verifier, from auth.go: around`
	return a.into(ctx, p)      // want `that the admission did not assign`
}

func (a authConfig) twice(ctx context.Context, token string, q Principal) context.Context {
	p, _ := a.admit(ctx, token)
	p = q
	return a.into(ctx, p) // want `that the admission did not assign`
}

func (a authConfig) built(ctx context.Context) context.Context {
	return a.into(ctx, Principal{Actor: "x", Claims: map[string]any{"token_kind": "run"}}) // want `that the admission did not assign`
}

func token(c map[string]any) *model.Token {
	_ = &model.Token{Scopes: nil}  // no claims: no $request.token kind
	return &model.Token{Claims: c} // want `builds a model.Token with Claims in auth.go: token`
}
