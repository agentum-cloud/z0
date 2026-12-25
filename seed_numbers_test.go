// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"testing"
)

// Dial has a number field, for a seed row that holds a number.
type Dial struct{ Schema }

func (Dial) Fields() []Field { return []Field{Int("level").Optional()} }

var dialSchemas = []Interface{Dial{}}

// dialSeed is the seed of the dial's table with one row that holds a number as the seed writes it (3e2: the store keeps 300).
func dialSeed() Option {
	rows := "[" + allowRow + `,{"key":"low","when":{"field":"level","lt":3e2},"then":{"effect":"allow"}}]`
	table, _ := json.Marshal(tableOf(rows))
	return WithSeed([]byte(`[{"name":"dials","resource":"dial","table":` + string(table) + `}]`))
}

func versionsOfDial(t *testing.T, u string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id::text = v.decision_id::text WHERE d.resource = 'dial'`)
}

// F21: a seed that writes 3e2 and the store that keeps 300 are one table: restarted twice, the seed adds no draft.
func TestASeedNumberIsComparedByValue(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, dialSchemas))
	for i := range 3 {
		if err := startSeededOf(t, dialSchemas, u, "ann", dialSeed()); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	if n := versionsOfDial(t, u); n != 1 {
		t.Errorf("%d versions after three starts of one seed, want 1", n)
	}
}

// F24: the seed's version is looked for among the newest 500 versions of the table: with 500 older ones of other tables (the seed's the newest of
// 501) a restart finds it and adds nothing.
func TestASeedVersionNewestOf501IsFound(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, dialSchemas))
	if err := startSeededOf(t, dialSchemas, u, "ann", dialSeed()); err != nil {
		t.Fatal(err)
	}
	exec(t, u, `INSERT INTO decision_versions SELECT (jsonb_populate_record(v, jsonb_build_object('id', gen_random_uuid(), 'table', '[]'::jsonb,
		'created_at', v.created_at - make_interval(secs => g)))).* FROM decision_versions v, generate_series(1, 500) g`)
	if err := startSeededOf(t, dialSchemas, u, "ann", dialSeed()); err != nil {
		t.Fatal(err)
	}
	if n := versionsOfDial(t, u); n != 501 {
		t.Errorf("%d versions, want 501: the seed's, the newest, was offered again", n)
	}
}
