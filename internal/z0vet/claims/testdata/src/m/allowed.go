package m // want `the line "auth.go: gone" matches nothing`

import "context"

// the engine's principals: its parameter is no verifier's answer
func asPrincipal(ctx context.Context, p Principal) context.Context { return authConfig{}.into(ctx, p) }

// a parameter of a function that is not the engine's is not admitted
func other(ctx context.Context, p Principal) context.Context {
	return authConfig{}.into(ctx, p) // want `in allowed.go: other that the admission did not assign`
}
