// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// Indexed has plain indexes over fields and an edge, a unique pair, and a field (note) that no index leads.
type Indexed struct{ Schema }

func (Indexed) Fields() []Field {
	return []Field{String("owner").MaxLen(20), Int("amount"), String("note").MaxLen(20).Optional()}
}
func (Indexed) Edges() []Edge { return []Edge{To("post", Post{}).Optional()} }
func (Indexed) Indexes() []Index {
	return []Index{Fields("owner", "amount"), Fields("post"), Unique("owner", "post")}
}

var indexeds = []Interface{Post{}, Indexed{}}

func TestFieldsDeclaresAPlainPartialIndexAndOpensNoFilter(t *testing.T) {
	t.Parallel()
	rs, err := resources(indexeds)
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`CREATE INDEX "indexeds_owner_amount_idx" ON "indexeds" ("owner", "amount") WHERE (deleted_at IS NULL)`,
		`CREATE INDEX "indexeds_post_id_idx" ON "indexeds" ("post_id") WHERE (deleted_at IS NULL)`, // an edge by its name
		`CREATE UNIQUE INDEX "indexeds_owner_post_id_key" ON "indexeds" ("owner", "post_id") WHERE (deleted_at IS NULL)`,
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("no %s in\n%s", want, ddl)
		}
	}
	if strings.Contains(ddl, `UNIQUE INDEX "indexeds_owner_amount`) {
		t.Errorf("Fields made a unique index:\n%s", ddl)
	}
	var indexed = rs[1]
	if indexed.Name != "indexed" || !indexed.Indexed("owner") || indexed.Indexed("amount") || indexed.Indexed("note") {
		t.Errorf("the check sees owner as indexed, amount and note not: %v %v %v", indexed.Indexed("owner"), indexed.Indexed("amount"), indexed.Indexed("note"))
	}
	// the index serves a policy, not the API: a filter on the field stays refused
	h := handlerFor(t, indexeds)
	if w := call(h, "GET", "/indexeds?owner=a", ""); w.Code != http.StatusBadRequest {
		t.Errorf("?owner=a: %d %s, want 400: Fields opens no filter", w.Code, w.Body)
	}
}

type fieldsEmpty struct{ Schema }

func (fieldsEmpty) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsEmpty) Indexes() []Index { return []Index{Fields()} }

type fieldsUnknown struct{ Schema }

func (fieldsUnknown) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsUnknown) Indexes() []Index { return []Index{Fields("a", "b")} }

type fieldsTwice struct{ Schema }

func (fieldsTwice) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsTwice) Indexes() []Index { return []Index{Fields("a", "a")} }

type fieldsText struct{ Schema }

func (fieldsText) Fields() []Field  { return []Field{Text("a")} }
func (fieldsText) Indexes() []Index { return []Index{Fields("a")} }

type fieldsMany struct{ Schema }

func (fieldsMany) Fields() []Field { return []Field{String("a").MaxLen(10)} }
func (fieldsMany) Indexes() []Index {
	return []Index{Fields(strings.Split(strings.Repeat("a,", 33), ",")[:33]...)}
}

type fieldsSame struct{ Schema }

func (fieldsSame) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsSame) Indexes() []Index { return []Index{Fields("a"), Fields("a")} }

type fieldsBuiltIn struct{ Schema }

func (fieldsBuiltIn) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsBuiltIn) Indexes() []Index { return []Index{Fields("created_at", "id")} }

func TestFieldsFaultsAreRefusedAtDeclaration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s    Interface
		want string
	}{
		{fieldsEmpty{}, "Fields(): an index needs at least one field or edge"},
		{fieldsUnknown{}, `Fields(a, b): "b" is neither a field nor an edge`},
		{fieldsTwice{}, `Fields(a, a): "a" is named twice`},
		{fieldsText{}, "cannot be indexed"},
		{fieldsMany{}, "at most 32 members"},
		{fieldsSame{}, "two indexes would both be"},
		{fieldsBuiltIn{}, "two indexes would both be"},
	} {
		if _, err := resources([]Interface{tc.s}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%T: %v, want %q", tc.s, err, tc.want)
		}
	}
}
