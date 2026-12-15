// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// Tote has an Optional filtered field, tag, and a required one, rank: the fields of _ne and _null.
type Tote struct{ Schema }

func (Tote) Fields() []Field {
	return []Field{String("title").MaxLen(20).Filter(), String("tag").MaxLen(20).Optional().Filter(), Int("rank").Filter()}
}

const (
	crateAll     = `{"key":"all","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`
	crateReaders = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["title"]}}`
	crateOpen    = `{"key":"open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","tag","rank"]}}`
)

// crates serves Tote under rows and creates one tote of each (title, tag, rank) as a person, a nil tag left out: ids in that order.
func crates(t *testing.T, mk appMaker, rows []string, recs ...[3]any) (base string, ids []string) {
	t.Helper()
	seed := []byte(`[{"name":"totes","resource":"tote","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
	_, ts := mk(t, []Interface{Tote{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(seed), WithAnonymous())
	for _, r := range recs {
		tag := ""
		if r[1] != nil {
			tag = fmt.Sprintf(`,"tag":%q`, r[1])
		}
		code, _, body := hdo(t, "POST", ts.URL+"/totes", fmt.Sprintf(`{"title":%q,"rank":%d%s}`, r[0], r[2], tag), bearerOf("person")...)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("create: %d %s", code, body)
		}
		ids = append(ids, rec.ID)
	}
	return ts.URL + "/totes", ids
}

// sortedIDs is the ids of every page of the list of base under query, followed by pages of limit records.
func sortedIDs(t *testing.T, base, query string, limit int) []string {
	t.Helper()
	var out []string
	q := query + "&limit=" + fmt.Sprint(limit)
	for range 10 {
		p := listPouches(t, base, q)
		out = append(out, idsOf(p)...)
		if p.Next == "" {
			break
		}
		q = query + "&limit=" + fmt.Sprint(limit) + "&cursor=" + url.QueryEscape(p.Next)
	}
	slices.Sort(out)
	return out
}

func sortedOf(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// _ne is "not equal to the value", a record whose field is empty included (IS DISTINCT FROM), and pages over it by its cursor; _null
// says empty or not, and exists only on an Optional field; a value that is no bool is refused as a bad filter is.
func TestListFilterNeAndNull(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, crateAll}, [3]any{"a", nil, 1}, [3]any{"b", "x", 2}, [3]any{"c", "y", 3})
		for q, want := range map[string][]string{
			"tag_ne=x":                {ids[0], ids[2]},
			"tag_ne=x&tag_null=false": {ids[2]},
			"tag_ne=z":                ids,
			"tag_null=true":           {ids[0]},
			"tag_null=false":          {ids[1], ids[2]},
			"rank_ne=2":               {ids[0], ids[2]},
			"title_ne=a&rank_ne=3":    {ids[1]},
		} {
			for _, limit := range []int{1, 50} {
				if got := sortedIDs(t, base, q, limit); !slices.Equal(got, sortedOf(want...)) {
					t.Errorf("?%s, pages of %d: %v, want %v", q, limit, got, sortedOf(want...))
				}
			}
		}
		for _, q := range []string{"rank_null=true", "title_null=false", "tag_null=yes", "tag_null=", "id_null=true", "created_at_ne=2026-01-01T00:00:00Z"} {
			code, _, body := hdo(t, "GET", base+"?"+q, "", bearerOf("person")...)
			if code != 400 || !strings.Contains(body, `"invalid_query"`) {
				t.Errorf("?%s: %d %s, want 400 invalid_query", q, code, body)
			}
		}
	})
}

// No oracle: _ne and _null on a field the caller's mask hides read it as empty, so two hidden records that differ only in its value are
// both listed or both left out, whatever the filter; an open record, which shows it, is filtered by its value.
func TestMaskNeAndNullGiveNoOracle(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, crateReaders, crateOpen},
			[3]any{"closed", "x", 1}, [3]any{"closed", nil, 2}, [3]any{"open", "x", 1}, [3]any{"open", nil, 2})
		twins, openX, openNil := []string{ids[0], ids[1]}, ids[2], ids[3]
		for q, want := range map[string][]string{
			"tag_ne=x":                append(slices.Clone(twins), openNil),
			"tag_ne=z":                ids,
			"tag_ne=x&tag_null=false": nil,
			"tag_null=true":           append(slices.Clone(twins), openNil),
			"tag_null=false":          {openX},
			"rank_ne=1":               append(slices.Clone(twins), openNil),
			"rank_ne=2":               append(slices.Clone(twins), openX),
		} {
			if got := sortedIDs(t, base, q, 1); !slices.Equal(got, sortedOf(want...)) {
				t.Errorf("?%s: %v, want %v", q, got, sortedOf(want...))
			}
		}
	})
}
