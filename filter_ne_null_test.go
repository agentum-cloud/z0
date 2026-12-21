// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// Tote has an Optional filtered field, tag, and a required one, rank, which also sorts: the fields of _ne and _null.
type Tote struct{ Schema }

func (Tote) Fields() []Field {
	return []Field{String("title").MaxLen(20).Filter(), String("tag").MaxLen(20).Optional().Filter(), Int("rank").Filter().Sort()}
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

// personPatches lets a person patch a tote.
const personPatches = `{"key":"person-patches","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}`

// Review 18.34 P1: a filter that keeps the records hiding rank (rank_ne) with a sort by rank places them as NULL, by id alone, whatever
// their ranks; pages of one give the order of one page, and no cursor carries a hidden rank. The ranks are set once the ids are known
// (5, 1, 5, 1 in the order of the ids, review e19-13d L2), so a sort that read them would part the 1s from the 5s in either direction, and
// the order by id alone never matches it.
func TestMaskNeSortedByTheHiddenField(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, personPatches, crateReaders, crateOpen},
			[3]any{"closed", nil, 1}, [3]any{"closed", nil, 1}, [3]any{"closed", nil, 1}, [3]any{"closed", nil, 1},
			[3]any{"open", nil, 2}, [3]any{"open", nil, 3})
		up := sortedOf(ids[:4]...)
		for i, id := range up {
			_, h, _ := hdo(t, "GET", base+"/"+id, "", bearerOf("person")...)
			code, _, body := hdo(t, "PATCH", base+"/"+id, fmt.Sprintf(`{"rank":%d}`, 5-4*(i%2)),
				append(bearerOf("person"), "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")...)
			if code != 200 {
				t.Fatalf("patch the rank of %s: %d %s", id, code, body)
			}
		}
		down := slices.Clone(up)
		slices.Reverse(down)
		for sort, want := range map[string][]string{
			"rank":  append([]string{ids[4], ids[5]}, up...),
			"-rank": append(down, ids[5], ids[4]),
		} {
			q := "rank_ne=4&sort=" + sort
			if got := idsOf(listPouches(t, base, q)); !slices.Equal(got, want) {
				t.Errorf("?%s: %v, want %v", q, got, want)
			}
			var paged []string
			page := q + "&limit=1"
			for range 10 {
				p := listPouches(t, base, page)
				paged = append(paged, idsOf(p)...)
				if p.Next == "" {
					break
				}
				raw, err := base64.RawURLEncoding.DecodeString(p.Next)
				var c struct{ V any }
				if err != nil || json.Unmarshal(raw, &c) != nil {
					t.Fatalf("cursor %q: %v", p.Next, err)
				}
				if c.V != nil && c.V != 2.0 && c.V != 3.0 {
					t.Errorf("?%s: a cursor carries %v, a hidden rank", q, c.V)
				}
				page = q + "&limit=1&cursor=" + url.QueryEscape(p.Next)
			}
			if !slices.Equal(paged, want) {
				t.Errorf("?%s by pages of one: %v, want %v", q, paged, want)
			}
		}
	})
}

// crateTagOpen shows every field where tag is "open": on an empty tag its condition is NULL, not FALSE.
const crateTagOpen = `{"key":"tag-open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"tag","eq":"open"}]},"then":{"effect":"allow","fields":["title","tag","rank"]}}`

// Review 18.34 P2: a shown condition that is NULL (tag eq open on an empty tag) hides as FALSE does: the record with no tag and the one
// tagged shut are twins in every filter and in the body, though their rank is the shown record's.
func TestMaskNeAndNullOnANullShownCondition(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, crateReaders, crateTagOpen},
			[3]any{"a", nil, 2}, [3]any{"b", "open", 2}, [3]any{"c", "shut", 2})
		hidden := []string{ids[0], ids[2]}
		for q, want := range map[string][]string{
			"rank=2":         {ids[1]},
			"rank_ne=2":      hidden,
			"tag_ne=open":    hidden,
			"tag_null=true":  hidden,
			"tag_null=false": {ids[1]},
		} {
			if got := sortedIDs(t, base, q, 1); !slices.Equal(got, sortedOf(want...)) {
				t.Errorf("?%s: %v, want %v", q, got, sortedOf(want...))
			}
		}
		for _, id := range hidden {
			code, _, body := hdo(t, "GET", base+"/"+id, "", bearerOf("person")...)
			if code != 200 || strings.Contains(body, `"rank"`) || strings.Contains(body, `"tag"`) {
				t.Errorf("get %s: %d %s, want the record without rank and tag", id, code, body)
			}
		}
	})
}
