// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"golang.org/x/text/unicode/norm"
)

// Mug has two fields a list can search by their first letters: name, which the tables show, and note, which they hide on some records.
type Mug struct{ Schema }

func (Mug) Fields() []Field {
	return []Field{
		String("name").MaxLen(40).Filter().Search(),
		String("note").MaxLen(40).Optional().Filter().Search(),
		Int("rank").Filter().Sort(),
	}
}

const (
	// a reader gets the records of rank 1 or 9 and only their name; the note is shown on the records named open
	mugReaders = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"rank","lte":2}]},"then":{"effect":"allow","fields":["name","rank"]}}`
	mugOpen    = `{"key":"open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"name","eq":"open"}]},"then":{"effect":"allow","fields":["name","note","rank"]}}`
)

func mugSeed(rows ...string) []byte {
	return []byte(`[{"name":"mugs","resource":"mug","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

// mug is one record to create: name, note ("" for none) and rank.
type mug struct {
	name, note string
	rank       int
}

// mugs serves Mug under the rows on the store of mk, with the options, and creates each record as a person: ids in that order.
func mugs(t *testing.T, mk appMaker, rows []string, recs []mug, opts ...Option) (base string, ids []string) {
	t.Helper()
	opts = append([]Option{WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(mugSeed(rows...)), WithAnonymous()}, opts...)
	_, ts := mk(t, []Interface{Mug{}}, opts...)
	for _, m := range recs {
		body := map[string]any{"name": m.name, "rank": m.rank}
		if m.note != "" {
			body["note"] = m.note
		}
		b, _ := json.Marshal(body)
		code, _, out := hdo(t, "POST", ts.URL+"/mugs", string(b), bearerOf("person")...)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
			t.Fatalf("create %q: %d %s", m.name, code, out)
		}
		ids = append(ids, rec.ID)
	}
	return ts.URL + "/mugs", ids
}

func listMugs(t *testing.T, base, query string) (lockerPage, string) {
	t.Helper()
	code, _, body := hdo(t, "GET", base+"?"+query, "", bearerOf("person")...)
	var p lockerPage
	if err := json.Unmarshal([]byte(body), &p); code != 200 || err != nil {
		t.Fatalf("%s: %d %s", query, code, body)
	}
	return p, body
}

func sorted(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }

var openMugs = []string{personCreates, mugReaders, mugOpen}

// TestPrefixExact: the prefix reads the masked value and the rows the person may list: a record the read rows refuse never appears, a
// letter of a pattern is a letter (%, _ and \), the case and the accents of the fold are ignored, and a prefix in NFD finds a value in NFC;
// and every item of a prefix page is in the unfiltered list.
func TestPrefixExact(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := mugs(t, mk, openMugs, []mug{
			{"Nguyễn Văn An", "", 1}, {"Nguyễn Thị Ba", "", 9}, {"Trần Nguyên", "", 1}, {"NGUYEN Cuong", "", 2},
			{"ab", "", 1}, {"a%", "", 1}, {"a_", "", 1}, {`a\x`, "", 1}, {"Ab", "", 1},
		})
		all, _ := listMugs(t, base, "limit=200")
		for q, want := range map[string][]string{
			"name_prefix=nguyen": {ids[0], ids[3]},
			"name_prefix=NG":     {ids[0], ids[3]},
			"name_prefix=" + url.QueryEscape("Nguyễn"): {ids[0], ids[3]}, // NFD, the value is NFC
			"name_prefix=tran":                     {ids[2]},
			"name_prefix=a":                        {ids[4], ids[5], ids[6], ids[7], ids[8]},
			"name_prefix=" + url.QueryEscape("a%"): {ids[5]},
			"name_prefix=" + url.QueryEscape("a_"): {ids[6]},
			"name_prefix=" + url.QueryEscape(`a\`): {ids[7]},
			"name_prefix=ab":                       {ids[4], ids[8]},
			"name_prefix=zzz":                      nil,
		} {
			p, _ := listMugs(t, base, q)
			if got := sorted(idsOf(p)); !slices.Equal(got, sorted(want)) {
				t.Errorf("?%s: %v, want %v", q, got, sorted(want))
			}
			for _, id := range idsOf(p) {
				if !slices.Contains(idsOf(all), id) {
					t.Errorf("?%s: %s is not in the unfiltered list", q, id)
				}
			}
		}
		if p, _ := listMugs(t, base, "name_prefix=nguyen&name=Trần+Nguyên"); len(p.Items) != 0 { // a conjunct of two filters
			t.Errorf("a prefix and an equality are one AND: %v", idsOf(p))
		}
		if p, _ := listMugs(t, base, "name_prefix=tran&name=Trần+Nguyên"); !slices.Equal(idsOf(p), []string{ids[2]}) {
			t.Errorf("the conjunct that holds: %v", idsOf(p))
		}
	})
}

// TestPrefixFoldIsOne: fold is a function of the text alone, the same on the value and on the prefix; an app replaces it
// with one option, and z0 holds no table of a language: the default leaves đ alone.
func TestPrefixFoldIsOne(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"Nguyễn", "NGUYỄN", "nguyễn", "Straße", "ﬁle", "Đức"} {
		if a, b := foldForTest(s), foldForTest(s); a != b || norm.NFC.String(a) != a {
			t.Errorf("fold(%q) = %q then %q: not one text, or not NFC", s, a, b)
		}
	}
	if got := foldForTest("Nguyễn"); got != "nguyen" {
		t.Errorf("fold(Nguyễn) = %q", got)
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		recs := []mug{{"Đức", "", 1}, {"Duc", "", 1}}
		base, ids := mugs(t, mk, openMugs, recs)
		if p, _ := listMugs(t, base, "name_prefix=duc"); !slices.Equal(idsOf(p), []string{ids[1]}) { // the default has no table of a language
			t.Errorf("default: %v", idsOf(p))
		}
		own := func(s string) string {
			return strings.ToLower(strings.NewReplacer("Đ", "d", "đ", "d").Replace(foldForTest(s)))
		}
		base, ids = mugs(t, mk, openMugs, recs, WithSearchFold(own))
		if p, _ := listMugs(t, base, "name_prefix=DUC"); !slices.Equal(sorted(idsOf(p)), sorted(ids)) {
			t.Errorf("own fold: %v, want %v", idsOf(p), ids)
		}
	})
}

// TestPrefixEmpty: an empty prefix, and one that folds to nothing, is no filter, not 400: the unfiltered list, a record with no note
// included.
func TestPrefixEmpty(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := mugs(t, mk, openMugs, []mug{{"open", "ngu", 1}, {"shut", "", 1}})
		all, _ := listMugs(t, base, "")
		for _, q := range []string{"name_prefix=", "note_prefix=", "name_prefix=" + url.QueryEscape("́")} {
			if p, _ := listMugs(t, base, q); !slices.Equal(idsOf(p), idsOf(all)) || len(p.Items) != len(ids) {
				t.Errorf("?%s: %v, want the unfiltered %v", q, idsOf(p), idsOf(all))
			}
		}
	})
}

// TestPrefixPaging: pages of 1 and of 2 over records of one rank, so equal sort keys, return every match once in the order of the
// unfiltered list; the cursor holds the sort key and the id of the last record and no hidden value.
func TestPrefixPaging(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var recs []mug
		for _, n := range []string{"Nguyen A", "Nguyễn B", "NGUYEN C", "Tran D", "Nguyen E"} {
			recs = append(recs, mug{n, "", 1})
		}
		base, _ := mugs(t, mk, openMugs, recs)
		want, _ := listMugs(t, base, "name_prefix=ngu&sort=rank&limit=200")
		if len(want.Items) != 4 {
			t.Fatalf("matches: %v", idsOf(want))
		}
		for _, size := range []int{1, 2} {
			var got []string
			q := fmt.Sprintf("name_prefix=ngu&sort=rank&limit=%d", size)
			for range 10 {
				p, _ := listMugs(t, base, q)
				got = append(got, idsOf(p)...)
				if p.Next == "" {
					break
				}
				q = fmt.Sprintf("name_prefix=ngu&sort=rank&limit=%d&cursor=%s", size, url.QueryEscape(p.Next))
			}
			if !slices.Equal(got, idsOf(want)) {
				t.Errorf("pages of %d: %v, want %v", size, got, idsOf(want))
			}
		}
	})
}

// TestPrefixHiddenNone: a note the table hides answers 200 and an empty page, the same body as a field that is NULL everywhere, and
// changing the hidden value changes no byte; a field that is no Search is 400 as before.
func TestPrefixHiddenNone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		ask := func(note string) string {
			base, _ := mugs(t, mk, openMugs, []mug{{"shut", note, 1}})
			p, body := listMugs(t, base, "note_prefix=ngu")
			if len(p.Items) != 0 {
				t.Errorf("note %q: a hidden note was found: %v", note, p.Items)
			}
			return normalizeIDs(body)
		}
		if a, b, none := ask("nguyen"), ask("zzz"), ask(""); a != b || a != none {
			t.Errorf("the page tells the hidden value:\n%s\n%s\n%s", a, b, none)
		}
		base, _ := mugs(t, mk, openMugs, nil)
		if code, _, _ := hdo(t, "GET", base+"?rank_prefix=1", "", bearerOf("person")...); code != 400 {
			t.Errorf("rank_prefix: %d, want 400", code)
		}
		if code, _, _ := hdo(t, "GET", base+"?id_prefix=1", "", bearerOf("person")...); code != 400 {
			t.Errorf("id_prefix: %d, want 400", code)
		}
	})
}

// TestPrefixBounds: the text is bounded (400 above), a prefix given twice is 400, and the folded column is in no answer, no document and no
// OpenAPI.
func TestPrefixBounds(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, _ := mugs(t, mk, openMugs, []mug{{"open", "nguyen", 1}})
		get := func(q string) int { c, _, _ := hdo(t, "GET", base+"?"+q, "", bearerOf("person")...); return c }
		if c := get("name_prefix=" + strings.Repeat("a", 256)); c != 200 {
			t.Errorf("256 bytes: %d", c)
		}
		if c := get("name_prefix=" + strings.Repeat("a", 257)); c != 400 {
			t.Errorf("257 bytes: %d", c)
		}
		if c := get("name_prefix=a&name_prefix=b"); c != 400 {
			t.Errorf("twice: %d", c)
		}
		if p, _ := listMugs(t, base, "note_prefix=NGU"); len(p.Items) != 1 { // shown on this record: the hidden-note tests find none because it is hidden
			t.Errorf("a shown note: %v", idsOf(p))
		}
		_, body := listMugs(t, base, "name_prefix=o")
		if strings.Contains(body, "_fold") {
			t.Errorf("a list holds the folded column: %s", body)
		}
		_, _, doc := hdo(t, "GET", strings.TrimSuffix(base, "/mugs")+"/openapi.json", "", bearerOf("person")...)
		if strings.Contains(doc, "_fold") || !strings.Contains(doc, "name_prefix") || !strings.Contains(doc, "note_prefix") {
			t.Errorf("OpenAPI: the folded column, or no prefix parameter")
		}
	})
}

// TestSearchRefused: a Secret field, an Enum or a field that is no Filter cannot declare Search, and a field named like the folded column
// of another is refused.
func TestSearchRefused(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]*FieldBuilder{
		"secret": String("k").MaxLen(40).Secret().Search(), "enum": Enum("k").Values("a").Filter().Search(), "nofilter": String("k").MaxLen(40).Search(),
		"int": Int("k").Filter().Search(), "generated": String("k").MaxLen(40).Filter().Search().Generated(),
	} {
		if _, _, err := f.build(); err != nil {
			t.Fatalf("%s: the builder itself fails: %v", name, err)
		}
		fld, _, _ := f.build()
		err := (modelResourceOf(fld)).Validate()
		if err == nil {
			t.Errorf("%s: Search was accepted", name)
		} else if name == "generated" && (!strings.Contains(err.Error(), `"k"`) || !strings.Contains(err.Error(), "Generated")) {
			t.Errorf("generated: the message does not name the field and the cause: %v", err)
		}
	}
}

// TestSearchFoldRefused: a fold that panics, changes between calls, gives invalid text, is not its own fold, empties a word or gives a text
// far longer than its input is refused at start, naming the option; a good one starts.
func TestSearchFoldRefused(t *testing.T) {
	t.Parallel()
	calls := 0
	for name, fold := range map[string]func(string) string{
		"panic":      func(string) string { panic("no") },
		"changing":   func(s string) string { calls++; return fmt.Sprint(s, calls) },
		"nul":        func(s string) string { return s + "\x00" },
		"utf8":       func(s string) string { return s + "\xff" },
		"not itself": func(s string) string { return s + "x" },
		"empty":      func(string) string { return "" },
		"long":       func(string) string { return strings.Repeat("a", 8192) }, // deterministic and its own fold, but far longer than its text
	} {
		_, err := pgNew(t, []Interface{Mug{}}, WithSearchFold(fold))
		if err == nil || !strings.Contains(err.Error(), "WithSearchFold") {
			t.Errorf("%s: %v", name, err)
		}
	}
	a, err := pgNew(t, []Interface{Mug{}}, WithSearchFold(strings.ToLower))
	if err != nil {
		t.Fatalf("a good fold: %v", err)
	}
	a.Close()
}

func foldForTest(s string) string { return model.DefaultFold(s) }

func modelResourceOf(f model.Field) model.Resource {
	return model.Resource{Name: "mug", Plural: "mugs", Fields: []model.Field{f}}
}

// normalizeIDs keeps only the shape of a page body: the ids and times differ from one app to the next.
func normalizeIDs(body string) string {
	var p map[string]any
	_ = json.Unmarshal([]byte(body), &p)
	delete(p, "_links")
	b, _ := json.Marshal(p)
	return string(b)
}

// TestPrefixControlOffersWhatIsShown: the search control of a list names a prefix parameter for a field some record shows to the person,
// and none for a field their rows show on no record; the list still answers the parameter (200, an empty page) as before.
func TestPrefixControlOffersWhatIsShown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		names := func(rows []string) []string {
			base, _ := mugs(t, mk, rows, []mug{{"shut", "ngu", 1}})
			code, _, body := hdo(t, "GET", base, "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
			var doc struct {
				Controls struct {
					Search struct{ Fields []struct{ Name string } }
				} `json:"_controls"`
			}
			if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			var out []string
			for _, f := range doc.Controls.Search.Fields {
				if strings.HasSuffix(f.Name, "_prefix") {
					out = append(out, f.Name)
				}
			}
			if p, _ := listMugs(t, base, "note_prefix=ngu"); len(p.Items) != 0 {
				t.Errorf("a note the rows never show was found: %v", p.Items)
			}
			return sorted(out)
		}
		if got := names(openMugs); !slices.Equal(got, []string{"name_prefix", "note_prefix"}) {
			t.Errorf("a note shown on some records: %v", got)
		}
		if got := names([]string{personCreates, mugReaders}); !slices.Equal(got, []string{"name_prefix"}) {
			t.Errorf("a note shown on none: %v", got)
		}
	})
}

// TestPrefixThroughMCP: the tools carry the document of the API, so an agent searches by the control's own parameter, and neither the
// answer of a create nor a page holds the folded column.
func TestPrefixThroughMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Mug{}}, append(allowTables(Mug{}), withOpenRules())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	cs := mcpSession(t, ts.URL+"/mcp")
	href := hrefOf(t, cs, "/mugs")
	if text, bad := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"name": "Nguyễn", "rank": 1}}); bad || strings.Contains(text, model.FoldSuffix) {
		t.Fatalf("create: %v %s", bad, text)
	}
	page, bad := tool(t, cs, "open", map[string]any{"href": href + "?name_prefix=NGUY"})
	if bad || !strings.Contains(page, "Nguyễn") || !strings.Contains(page, `"name_prefix"`) || strings.Contains(page, model.FoldSuffix) {
		t.Errorf("a prefix page: %v %s", bad, page)
	}
	if page, bad = tool(t, cs, "open", map[string]any{"href": href + "?name_prefix=zz"}); bad || strings.Contains(page, "Nguyễn") {
		t.Errorf("another prefix: %v %s", bad, page)
	}
}
