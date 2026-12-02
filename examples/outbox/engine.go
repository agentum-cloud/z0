package outbox

import (
	"context"
	"log/slog"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/lifecycle"
)

// Schemas are Task and the resources of the policy engine.
func Schemas() ([]z0.Interface, error) { return policy.Schemas([]z0.Interface{Task{}}) }

// Options wires the engine: the first start puts policy/seed.json in force. The persons of the demo are the ones the seed's lock-out test counts.
func Options() []z0.Option {
	if os.Getenv("Z0_STORE") == "memory" {
		slog.Warn("outbox: Z0_STORE=memory: the policy is read from policy/seed.json, which the memory store does not run, so every resource is closed; use PostgreSQL")
	}
	return policy.Options(policy.WithPopulation(people))
}

func people(context.Context) ([]lifecycle.Present, error) {
	return []lifecycle.Present{{Actor: "ann", Kind: z0.KindPerson}, {Actor: "bob", Kind: z0.KindPerson}}, nil
}
