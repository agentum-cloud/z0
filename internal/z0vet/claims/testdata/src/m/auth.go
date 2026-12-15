package m

import (
	"context"
	"encoding/json"
	"maps"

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
	p, _ := a.verify(ctx, token) // want `calls a Verifier in auth.go: authConfig.shortcut`
	return a.into(ctx, p)        // want `gives the token's maker a Principal in auth.go: authConfig.shortcut that the admission did not assign`
}

func (a authConfig) around(ctx context.Context, token string) context.Context {
	p, _ := a.call(ctx, token) // want `calls auth.go: authConfig.call, which runs the verifier, from auth.go: authConfig.around`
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

// the natural style of 18.3 M1 (W6-GATES L-1): the claims set after the admission, or a token's claims set after it is built
func (a authConfig) setAfter(ctx context.Context, token string) context.Context {
	p, _ := a.admit(ctx, token)
	p.Claims = map[string]any{"token_kind": "run"} // want `sets Principal.Claims in auth.go: authConfig.setAfter`
	return a.into(ctx, p)
}

func (a authConfig) setKey(ctx context.Context, token string) context.Context {
	p, _ := a.admit(ctx, token)
	(p.Claims)["token_kind"] = "run" // want `sets Principal.Claims in auth.go: authConfig.setKey`
	return a.into(ctx, p)
}

// claims added by a call after the admission (W6-GATES D-2); a call that reads or removes them is no write
func (a authConfig) copyAfter(ctx context.Context, token string, extra map[string]any) context.Context {
	p, _ := a.admit(ctx, token)
	maps.Copy(p.Claims, extra) // want `sets Principal.Claims in auth.go: authConfig.copyAfter`
	addClaims(p.Claims)        // want `sets Principal.Claims in auth.go: authConfig.copyAfter`
	_, _ = maps.Clone(p.Claims), len(p.Claims)
	_, _ = json.Marshal(p.Claims)
	maps.DeleteFunc(p.Claims, func(string, any) bool { return false })
	delete(p.Claims, "amr")
	t := &model.Token{Scopes: nil}
	maps.Copy(t.Claims, extra) // want `sets model.Token.Claims in auth.go: authConfig.copyAfter`
	return a.into(ctx, p)
}

func addClaims(m map[string]any) { m["token_kind"] = "run" }

func tokenAfter(p Principal) *model.Token {
	t := &model.Token{Scopes: nil}
	t.Claims = p.Claims // want `sets model.Token.Claims in auth.go: tokenAfter`
	return t
}

// a method named as the admission on another type is not the admission (W6-GATES L-2)
type fake struct{}

func (fake) admit(_ context.Context, _ string) (Principal, int) { return Principal{}, 0 }

func (a authConfig) fooled(ctx context.Context, token string) context.Context {
	p, _ := fake{}.admit(ctx, token)
	return a.into(ctx, p) // want `in auth.go: authConfig.fooled that the admission did not assign`
}
