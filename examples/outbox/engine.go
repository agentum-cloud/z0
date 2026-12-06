package outbox

import (
	"log/slog"
	"os"

	"github.com/agentum-cloud/z0"
)

// Schemas are Task and the resources of the policy engine.
func Schemas() ([]z0.Interface, error) {
	schemas, _, err := engine()
	return schemas, err
}

// Options wires the engine: the first start puts the tables of policy/seed.json in force, beside those of the decisions themselves, which
// ann and bob manage.
func Options() []z0.Option {
	if os.Getenv("Z0_STORE") == "memory" {
		slog.Warn("outbox: Z0_STORE=memory: the policy is read from policy/seed.json, which the memory store does not run, so every resource is closed; use PostgreSQL")
	}
	_, opts, err := engine()
	if err != nil {
		panic(err) // never run without the engine
	}
	return opts
}

func engine() ([]z0.Interface, []z0.Option, error) {
	seed, err := os.ReadFile("policy/seed.json")
	if err != nil {
		return nil, nil, err
	}
	return []z0.Interface{Task{}}, []z0.Option{z0.WithDecisionTables([]string{"ann", "bob"}), z0.WithSeed(seed)}, nil
}
