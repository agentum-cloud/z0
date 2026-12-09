package outbox

import (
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
