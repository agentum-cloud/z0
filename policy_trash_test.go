// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"reflect"
	"strings"
	"testing"
)

// A table cannot see `include_deleted` as such, and neither `deleted_at` (no row field names either): the rows that judge a live record
// judge a deleted one, by its other fields. These two tests are the row-form ports of the tests of the Go rules that read
// Request.IncludeDeleted (15.7 F1): the list that includes deleted records and the get agree, and a refusal says nothing about them.

// A Bin is read by its owner, live or deleted; a write is any actor's.
type Bin struct{ Schema }

func (Bin) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("owner").MaxLen(20).Filter()}
}

// A Vault is written by "writer" and read by its owner "alice" alone.
type Vault struct{ Schema }

func (Vault) Fields() []Field { return []Field{String("owner").MaxLen(20).Filter()} }

const (
	binRows = `[{"key":"writes","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}},` +
		`{"key":"owner-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"owner","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}]`
	vaultRows = `[{"key":"writes","when":{"all":[{"field":"$actor.id","eq":"writer"},{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}},` +
		`{"key":"alice-reads","when":{"all":[{"field":"$actor.id","eq":"alice"},{"field":"$request.action","in":["get","list"]},{"field":"owner","eq":"alice"}]},"then":{"effect":"allow"}}]`
)

func init() {
	rowsOf[reflect.TypeOf(Bin{})] = binRows
	rowsOf[reflect.TypeOf(Vault{})] = vaultRows
}

// trashApp serves the schemas on the memory store or on PostgreSQL, over their tables.
func trashApp(t *testing.T, pg bool, schemas ...Interface) *App {
	t.Helper()
	opts := allowAllSeed(schemas)
	env := envOf()
	if pg {
		url := scratch(t)
		exec(t, url, seededDDL(t, schemas))
		env = envOf("DATABASE_URL", url)
	} else {
		opts = append(opts, InMemory())
	}
	a, err := newEnv(env, schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// A list that includes deleted records and a get agree (the law list_iff_get): the viewer reads a deleted bin of theirs by its id when the
// list with include_deleted shows it, the list without it does not, and the bin of another, deleted or not, is refused as a missing one is.
func TestAGetOfADeletedRecordAgreesWithTheListOfDeletedOnes(t *testing.T) {
	t.Parallel()
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			t.Parallel()
			a := trashApp(t, pg, Bin{})
			mk := func(owner string, del bool) string {
				_, b := asUser(a, "alice", "POST", "/bins", `{"title":"t","owner":"`+owner+`"}`)
				id := idOf(t, b)
				if del {
					if c, b := asUser(a, "alice", "DELETE", "/bins/"+id, "", "If-Match", `"1.z0"`); c != 204 && c != 200 {
						t.Fatalf("delete: %d %s", c, b)
					}
				}
				return id
			}
			gone, live, others := mk("viewer", true), mk("viewer", false), mk("bob", true)
			hm := []string{"Accept", "application/vnd.z0+json"}
			c, b := asUser(a, "viewer", "GET", "/bins?include_deleted=true", "")
			if c != 200 || !strings.Contains(b, gone) || !strings.Contains(b, live) || strings.Contains(b, others) {
				t.Errorf("the viewer lists with deleted: %d %s", c, b)
			}
			if c, b := asUser(a, "viewer", "GET", "/bins", ""); c != 200 || strings.Contains(b, gone) || !strings.Contains(b, live) {
				t.Errorf("the viewer lists without deleted: %d %s", c, b)
			}
			for what, id := range map[string]string{"deleted": gone, "live": live} {
				if c, b := asUser(a, "viewer", "GET", "/bins/"+id, "", hm...); c != 200 || !strings.Contains(b, id) {
					t.Errorf("the viewer gets the %s bin the list shows: %d %s", what, c, b)
				}
			}
			ref, want := asUser(a, "viewer", "GET", "/bins/00000000-0000-4000-8000-000000000000", "", hm...)
			if c, b := asUser(a, "viewer", "GET", "/bins/"+others, "", hm...); c != ref || b != want || (ref != 403 && ref != 404) {
				t.Errorf("the viewer gets the deleted bin of bob: %d %s, want the answer of a missing id: %d %s", c, b, ref, want)
			}
		})
	}
}

// A get that refuses a record answers the same for every id: a deleted record is not told from a live or an absent one, so the refusal
// does not say whether a record exists.
func TestARefusedGetOfADeletedRecordSaysNothingAboutIt(t *testing.T) {
	t.Parallel()
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			t.Parallel()
			a := trashApp(t, pg, Vault{})
			mk := func(owner string, del bool) string {
				_, b := asUser(a, "writer", "POST", "/vaults", `{"owner":"`+owner+`"}`)
				id := idOf(t, b)
				if del {
					if c, b := asUser(a, "writer", "DELETE", "/vaults/"+id, "", "If-Match", `"1.z0"`); c != 204 && c != 200 {
						t.Fatalf("delete: %d %s", c, b)
					}
				}
				return id
			}
			ids := map[string]string{"alice's deleted": mk("alice", true), "bob's deleted": mk("bob", true), "bob's live": mk("bob", false), "absent": "00000000-0000-4000-8000-000000000000"}
			hm := []string{"Accept", "application/vnd.z0+json"}
			for _, user := range []string{"bob", "alice", ""} {
				ref, want := asUser(a, user, "GET", "/vaults/"+ids["absent"], "", hm...) // 403 for who reads nothing, 404 for alice, whose scope leaves the id out
				if ref != 403 && ref != 404 {
					t.Fatalf("%q gets an absent id: %d %s", user, ref, want)
				}
				for what, id := range ids {
					c, b := asUser(a, user, "GET", "/vaults/"+id, "", hm...)
					if user == "alice" && what == "alice's deleted" {
						if c != 200 {
							t.Errorf("alice gets her deleted vault: %d %s", c, b)
						}
						continue
					}
					if c != ref || b != want {
						t.Errorf("%q gets %s: %d %s, want the answer of an absent id %s", user, what, c, b, want)
					}
				}
			}
		})
	}
}
