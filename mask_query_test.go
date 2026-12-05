// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// Pouch has a field, rank, that a filter and a sort read; the tables of lockerSeed hide it on some records.
type Pouch struct{ Schema }

func (Pouch) Fields() []Field {
	return []Field{String("title").MaxLen(20).Filter(), Int("rank").Filter().Sort()}
}
func (Pouch) Public() []Op { return []Op{OpGet, OpList} }
func (Pouch) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Deny(), nil }
}

const (
	lockerReaders = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["title"]}}`
	openPouches   = `{"key":"open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","rank"]}}`
	rankThree     = `{"key":"rank-three","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"rank","eq":3}]},"then":{"effect":"allow","fields":["title"]}}`
)

func lockerSeed(rows ...string) []byte {
	return []byte(`[{"name":"pouches","resource":"pouch","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

// lockers serves Pouch under the rows on the store of mk and creates a locker of each (title, rank), as a person: ids in that order.
func lockers(t *testing.T, mk appMaker, rows []string, recs ...[2]any) (base string, ids []string) {
	t.Helper()
	_, ts := mk(t, []Interface{Pouch{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(lockerSeed(rows...)), WithAnonymous())
	for _, r := range recs {
		code, _, body := hdo(t, "POST", ts.URL+"/pouches", fmt.Sprintf(`{"title":%q,"rank":%d}`, r[0], r[1]), bearerOf("person")...)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("create: %d %s", code, body)
		}
		ids = append(ids, rec.ID)
	}
	return ts.URL + "/pouches", ids
}

type lockerPage struct {
	Items []map[string]any
	Next  string
}

func listPouches(t *testing.T, base, query string) lockerPage {
	t.Helper()
	code, _, body := hdo(t, "GET", base+"?"+query, "", bearerOf("person")...)
	var p lockerPage
	if err := json.Unmarshal([]byte(body), &p); code != 200 || err != nil {
		t.Fatalf("%s: %d %s", query, code, body)
	}
	return p
}

func idsOf(p lockerPage) []string {
	var out []string
	for _, it := range p.Items {
		out = append(out, it["id"].(string))
	}
	return out
}

// A filter, a sort and a cursor read a masked field as empty (draft §6): a filter on a hidden value finds nothing, a sort places the
// records that hide it as NULL (last ascending, first descending, by id), and a cursor carries no hidden value; pages of one record
// return every record once, in the order of one page.
func TestMaskFilterSortCursor(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		base, ids := lockers(t, mk, []string{personCreates, lockerReaders, openPouches},
			[2]any{"closed", 1}, [2]any{"open", 2}, [2]any{"closed", 3}, [2]any{"open", 4}, [2]any{"closed", 5})
		closed := []string{ids[0], ids[2], ids[4]}
		for q, want := range map[string][]string{
			"rank=3": nil, "rank=1": nil, "rank=2": {ids[1]}, "rank_gt=0": {ids[1], ids[3]}, "rank_lte=3": {ids[1]},
		} {
			got := idsOf(listPouches(t, base, q))
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("?%s: %v, want %v", q, got, want)
			}
		}
		up := slices.Clone(closed)
		slices.Sort(up)
		down := slices.Clone(up)
		slices.Reverse(down)
		for sort, want := range map[string][]string{
			"rank":  append([]string{ids[1], ids[3]}, up...),
			"-rank": append(down, ids[3], ids[1]),
		} {
			if got := idsOf(listPouches(t, base, "sort="+sort)); !slices.Equal(got, want) {
				t.Errorf("sort=%s: %v, want %v", sort, got, want)
			}
			var paged []string
			q := "sort=" + sort + "&limit=1"
			for range 10 {
				p := listPouches(t, base, q)
				paged = append(paged, idsOf(p)...)
				if p.Next == "" {
					break
				}
				raw, err := base64.RawURLEncoding.DecodeString(p.Next)
				var c struct{ V any }
				if err != nil || json.Unmarshal(raw, &c) != nil {
					t.Fatalf("cursor %q: %v", p.Next, err)
				}
				if c.V != nil && c.V != 2.0 && c.V != 4.0 {
					t.Errorf("sort=%s: a cursor carries %v, a hidden rank", sort, c.V)
				}
				q = "sort=" + sort + "&limit=1&cursor=" + url.QueryEscape(p.Next)
			}
			if !slices.Equal(paged, want) {
				t.Errorf("sort=%s by pages of one: %v, want %v", sort, paged, want)
			}
		}
	})
}

// Satchel has a long body, which lockerReaders hides on every record.
type Satchel struct{ Schema }

func (Satchel) Fields() []Field { return []Field{String("title").MaxLen(20), Text("body")} }
func (Satchel) Public() []Op    { return []Op{OpGet, OpList} }
func (Satchel) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Deny(), nil }
}

// The page bound weighs a record after its mask, so a page's length never tells of a hidden value: twelve satchels whose hidden
// bodies weigh about 1 MiB each (over the 8 MiB bound in all) come in one page, as twelve whose bodies weigh one byte do.
func TestMaskAPageWeighsTheMaskedRecords(t *testing.T) {
	seed := []byte(`[{"name":"satchels","resource":"satchel","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + personCreates + `,` + lockerReaders + `]}}]`)
	onBothStores(t, func(t *testing.T, mk appMaker) {
		for _, size := range []int{1, 1<<20 - 64} {
			_, ts := mk(t, []Interface{Satchel{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(seed), WithAnonymous())
			body := fmt.Sprintf(`{"title":"t","body":%q}`, strings.Repeat("x", size))
			for range 12 {
				if code, _, got := hdo(t, "POST", ts.URL+"/satchels", body, bearerOf("person")...); code != 201 {
					t.Fatalf("create: %d %.200s", code, got)
				}
			}
			if p := listPouches(t, ts.URL+"/satchels", "limit=50"); len(p.Items) != 12 || p.Next != "" {
				t.Errorf("hidden bodies of %d bytes: a page of %d records, next %q; want all 12 and no next", size, len(p.Items), p.Next)
			}
		}
	})
}

// A row whose condition reads a field it hides still tells of that field through the records it shows (not proved in Lean): rank-three
// shows only the locker of rank 3, without its rank, and so says that its rank is 3.
func TestMaskARowThatReadsAHiddenFieldTellsItByItsRecords(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		base, ids := lockers(t, mk, []string{personCreates, rankThree}, [2]any{"a", 1}, [2]any{"b", 3})
		p := listPouches(t, base, "")
		if got := idsOf(p); !slices.Equal(got, []string{ids[1]}) {
			t.Fatalf("%v, want the locker of rank 3 only", got)
		}
		if _, has := p.Items[0]["rank"]; has {
			t.Errorf("the rank is shown: %v", p.Items[0])
		}
	})
}

// A replayed answer shows what a get shows now: answered with the note to a token with settings:reveal, the same key replayed to a token of
// the same actor without it shows no note.
func TestMaskIdempotentReplayIsMasked(t *testing.T) {
	reveal := `{"key":"revealers","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.scopes","has":"settings:reveal"}]},"then":{"effect":"allow"}}`
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u-p", Kind: KindPerson, Scopes: []string{"notices:read", "notices:create"}, Audience: bothAud}
		if tok == "reveal" {
			p.Scopes = append(p.Scopes, "settings:reveal")
		}
		return p, nil
	}
	f := newAuth(t, verify, []Interface{Notice{}, Mailing{}}, WithDecisionTables(nil, "settings:reveal"), WithSeed(maskSeed(personCreates, reveal, memoReaders)), WithAnonymous())
	body := `{"title":"closed","note":"secret"}`
	w := f.send(t, "/notices", body, append(bearerOf("reveal"), "Idempotency-Key", "k1")...)
	if got := fieldsOf(t, w.Body.Bytes(), "note"); w.Code != 201 || !got["note"] {
		t.Fatalf("the first answer: %d %s", w.Code, w.Body)
	}
	w = f.send(t, "/notices", body, append(bearerOf("plain"), "Idempotency-Key", "k1")...)
	if w.Code != 201 || w.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("not replayed: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if got := fieldsOf(t, w.Body.Bytes(), "title", "note"); !got["title"] || got["note"] {
		t.Errorf("the replay to a token without reveal: %v %s", got, w.Body)
	}
}
