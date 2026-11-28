// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A Bin is its owner's, who sees live bins only; the "viewer" refuses a live get and allows one that includes deleted records
// (a trash viewer).
type Bin struct{ Schema }

func (Bin) Fields() []Field { return []Field{String("title").MaxLen(50)} }

func (Bin) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "viewer" {
			if req.IncludeDeleted {
				return Allow(), nil
			}
			return Deny(), nil
		}
		if req.IncludeDeleted || req.Actor == "" {
			return Deny(), nil
		}
		return Allow(), nil
	}
}

// A list that includes deleted records and a get that asks for them agree (the law list_iff_get): the viewer reads a deleted bin
// by its id when the list shows it, though a live get refuses it; a live bin stays refused (403), as a missing one.
func TestAGetOfADeletedRecordAgreesWithTheListOfDeletedOnes(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), func() string {
		u := scratch(t)
		_, ddl, _ := do(t, envOf(), []Interface{Bin{}}, "ddl")
		exec(t, u, ddl)
		return u
	}())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for name, opt := range map[string]Option{"memory": InMemory(), "postgres": WithPool(pool)} {
		t.Run(name, func(t *testing.T) {
			a, err := New([]Interface{Bin{}}, opt)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			_, b := asUser(a, "alice", "POST", "/bins", `{"title":"gone"}`)
			gone := idOf(t, b)
			_, b = asUser(a, "alice", "POST", "/bins", `{"title":"live"}`)
			live := idOf(t, b)
			if c, b := asUser(a, "alice", "DELETE", "/bins/"+gone, "", "If-Match", `"1.z0"`); c != 204 && c != 200 {
				t.Fatalf("delete: %d %s", c, b)
			}
			hm := []string{"Accept", "application/vnd.z0+json"}
			if c, b := asUser(a, "viewer", "GET", "/bins?include_deleted=true", ""); c != 200 || !strings.Contains(b, gone) {
				t.Errorf("the viewer lists with deleted: %d %s", c, b)
			}
			if c, b := asUser(a, "viewer", "GET", "/bins/"+gone, "", hm...); c != 200 || !strings.Contains(b, gone) {
				t.Errorf("the viewer gets the deleted bin the list shows: %d %s", c, b)
			}
			for what, id := range map[string]string{"live": live, "missing": "00000000-0000-4000-8000-000000000000"} {
				if c, b := asUser(a, "viewer", "GET", "/bins/"+id, "", hm...); c != 403 {
					t.Errorf("the viewer gets a %s bin: %d %s, want 403", what, c, b)
				}
			}
			if c, b := asUser(a, "alice", "GET", "/bins/"+gone, "", hm...); c != 403 && c != 404 {
				t.Errorf("alice gets the deleted bin: %d %s", c, b)
			}
		})
	}
}
