package m // want `the line "auth.go: gone" matches nothing`

import "context"

// the engine's principals: its parameter is no verifier's answer
func asPrincipal(ctx context.Context, p Principal) context.Context { return authConfig{}.into(ctx, p) }

// the engine's own strip sets a principal's claims: a line of claimSetters
func withoutLogin(p Principal) Principal {
	p.Claims = nil
	return p
}

// a parameter of a function that is not the engine's is not admitted
func other(ctx context.Context, p Principal) context.Context {
	return authConfig{}.into(ctx, p) // want `in allowed.go: other that the admission did not assign`
}
