// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// Held is unique per seat while it is not released, and one active and one next per kind, checked at the commit.
type Held struct{ Schema }

func (Held) Fields() []Field {
	return []Field{
		String("seat").MaxLen(20), String("kind").MaxLen(20), Time("released_at").Optional(),
		Enum("state").Values("next", "active", "retired").Default("next"),
	}
}
func (Held) Indexes() []Index {
	return []Index{
		Unique("seat").WhereNull("released_at"),
		Unique("kind", "state").WhereIn("state", "active", "next").Deferred(),
	}
}

func TestUniqueWhereAndDeferredAreDeclared(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Held{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`CREATE UNIQUE INDEX "helds_seat_key" ON "helds" ("seat") WHERE ((released_at IS NULL) AND (deleted_at IS NULL))`,
		`CONSTRAINT "helds_kind_state_key" EXCLUDE ("kind" WITH =, "state" WITH =) WHERE ((state = ANY (ARRAY['active'::text, 'next'::text])) AND (deleted_at IS NULL)) DEFERRABLE INITIALLY DEFERRED`,
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("no %s in\n%s", want, ddl)
		}
	}
}

type BadIndexes struct{ Schema }

func (BadIndexes) Fields() []Field {
	return []Field{String("a").MaxLen(20), Time("gone_at").Optional(), Enum("s").Values("x", "y").Default("x")}
}
func (BadIndexes) Indexes() []Index {
	return []Index{
		Fields("a").WhereNull("gone_at"),
		Fields("a", "s").Deferred(),
		Unique("a").WhereNull("gone_at").WhereIn("s", "x"),
		Unique("a", "s").WhereIn("s"),
		Unique("a", "gone_at").WhereNull("a"),
		Unique("a", "s").WhereIn("s", "z"),
	}
}

func TestTheFaultsOfAnIndexWithALimit(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{BadIndexes{}})
	if err == nil {
		t.Fatal("no fault")
	}
	for _, want := range []string{
		`Fields(a) is a plain index: WhereNull, WhereIn and Deferred are for Unique`,
		`Fields(a, s) is a plain index`,
		`Unique(a): at most one of WhereNull and WhereIn`,
		`Unique(a, s): WhereIn needs at least one value`,
		`WhereNull("a"): the field is required`,
		`"z" is not one of its Enum`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in\n%v", want, err)
		}
	}
}
