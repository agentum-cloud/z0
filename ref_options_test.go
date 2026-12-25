// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Four resources for the choices of a Ref filter: a Payable has an edge to each of three kinds of target. A Supplier names its records by
// a Title that is searched, a Depot has a Title that is not, and a Region has none.
type (
	Supplier struct{ Schema }
	Depot    struct{ Schema }
	Region   struct{ Schema }
	Payable  struct{ Schema }
)

func (Supplier) Fields() []Field {
	return []Field{String("name").MaxLen(60).Title().Filter().Search(), String("phone").MaxLen(20).Optional()}
}
func (Depot) Fields() []Field  { return []Field{String("code").MaxLen(20).Title().Filter()} }
func (Region) Fields() []Field { return []Field{String("code").MaxLen(20)} }
func (Payable) Fields() []Field {
	return []Field{Int("total").Filter()}
}
func (Payable) Edges() []Edge {
	return []Edge{To("supplier", Supplier{}), To("depot", Depot{}).Optional(), To("region", Region{}).Optional()}
}

const (
	refReader = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`
	// a reader of a supplier sees its phone and not its name, the Title
	refNoName = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["phone"]}}`
)

// refSeed is the tables of the four resources: a person creates and reads all but the suppliers, whose rows are supplierRows.
func refSeed(supplierRows ...string) []byte {
	table := func(name, res string, rows ...string) string {
		return `{"name":"` + name + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
	}
	return []byte("[" + table("suppliers", "supplier", supplierRows...) + "," + table("depots", "depot", personCreates, refReader) + "," +
		table("regions", "region", personCreates, refReader) + "," + table("payables", "payable", personCreates, refReader) + "]")
}

// refApp serves the four resources under refSeed(supplierRows...) and returns its URL.
func refApp(t *testing.T, mk appMaker, supplierRows ...string) string {
	t.Helper()
	_, ts := mk(t, []Interface{Supplier{}, Depot{}, Region{}, Payable{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(refSeed(supplierRows...)))
	return ts.URL
}

// searchOf is the fields of the search control of the list of payables, by name, as a person reads it.
func searchOf(t *testing.T, base string) map[string]map[string]any {
	t.Helper()
	code, _, body := hdo(t, "GET", base+"/payables", "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
	var doc struct {
		Controls struct {
			Search struct{ Fields []map[string]any }
		} `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	out := map[string]map[string]any{}
	for _, f := range doc.Controls.Search.Fields {
		out[f["name"].(string)] = f
	}
	return out
}

func optionsOf(fields map[string]map[string]any, name string) any { return fields[name]["options"] }

var (
	supplierPick = map[string]any{"href": "/suppliers", "value": "id", "search": "name_prefix"}
	depotPick    = map[string]any{"href": "/depots", "value": "id"} // a Title that is not searched: the picker pages it
	regionPick   = map[string]any{"href": "/regions", "value": "id"}
)

// TestRefFilterSaysWhereItsChoicesAre: the Ref filters of the search control (the edge and its _in list) carry options {href, value}, and
// search, the prefix parameter of the target's Title, only when the target has a Title that declares Search; no other parameter has options.
func TestRefFilterSaysWhereItsChoicesAre(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := searchOf(t, refApp(t, mk, personCreates, refReader))
		for name, want := range map[string]any{
			"supplier_id": supplierPick, "supplier_id_in": supplierPick, "depot_id": depotPick, "depot_id_in": depotPick,
			"region_id": regionPick, "region_id_in": regionPick,
		} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: options %v, want %v", name, got, want)
			}
		}
		for _, name := range []string{"id_in", "total", "limit", "include_deleted", "created_at_gt"} {
			if f[name] == nil {
				t.Errorf("%s: no such parameter", name)
			} else if _, has := f[name]["options"]; has {
				t.Errorf("%s has options %v", name, f[name]["options"])
			}
		}
	})
}

// TestARefFilterOffersNoChoicesOfATargetThePersonCannotList: the person's rows give no list of the suppliers, so the filters on the supplier
// have no options and name no search (the others keep theirs); and the plain JSON list is as before.
func TestARefFilterOffersNoChoicesOfATargetThePersonCannotList(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := searchOf(t, refApp(t, mk, personCreates)) // no row lets a person get or list a supplier
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got, has := f[name]["options"]; has {
				t.Errorf("%s: options %v for a target the person cannot list", name, got)
			}
			if f[name] == nil {
				t.Errorf("%s: the filter itself is gone", name)
			}
		}
		if got := optionsOf(f, "depot_id"); !reflect.DeepEqual(got, depotPick) {
			t.Errorf("depot_id: options %v, want %v", got, depotPick)
		}
	})
}

// TestARefFilterNamesNoSearchOnAMaskedTitle: the supplier rows list the suppliers and show their phone and not their name, so the choices are
// there and the search by name is not: the Title is hidden on every record.
func TestARefFilterNamesNoSearchOnAMaskedTitle(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := searchOf(t, refApp(t, mk, personCreates, refNoName))
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got, want := optionsOf(f, name), map[string]any{"href": "/suppliers", "value": "id"}; !reflect.DeepEqual(got, want) {
				t.Errorf("%s: options %v, want %v", name, got, want)
			}
		}
	})
}

// TestTheCatalogueOffersTheSearchFieldsOfAPage: the operation that lists a resource carries Query, the fields of its search control, with the
// same options as the hypermedia control (the catalogue has no person: the denied rule is the request's); no other operation has one.
func TestTheCatalogueOffersTheSearchFieldsOfAPage(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Supplier{}, Depot{}, Region{}, Payable{}})
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	for _, o := range ops {
		if o.Result != ResultPage {
			if len(o.Query) != 0 {
				t.Errorf("%s has a Query", o.ID)
			}
			continue
		}
		if !slices.Contains([]string{"supplier", "depot", "region", "payable"}, o.Resource) { // core's own resources list pages too
			continue
		}
		pages++
		if len(o.Query) == 0 {
			t.Fatalf("%s: a page with no Query", o.ID)
		}
		if o.Resource != "payable" {
			continue
		}
		byName := map[string]FormField{}
		for _, q := range o.Query {
			byName[q.Name] = q
		}
		if q := byName["supplier_id"]; q.Type != "ref" || !reflect.DeepEqual(q.Options, supplierPick) {
			t.Errorf("supplier_id: %+v", q)
		}
		if q := byName["supplier_id_in"]; !q.List || q.MinItems != 1 || q.MaxItems != 200 || !reflect.DeepEqual(q.Options, supplierPick) {
			t.Errorf("supplier_id_in: %+v", q)
		}
		if q := byName["region_id"]; !reflect.DeepEqual(q.Options, regionPick) {
			t.Errorf("region_id: %+v", q)
		}
		if q := byName["limit"]; q.Name == "" || q.Maximum == nil {
			t.Errorf("limit: %+v", q)
		}
	}
	if pages != 4 {
		t.Errorf("%d operations list a page, want 4", pages)
	}
}

// A Unit has a parent that is a Unit: an edge of a resource to itself.
type Unit struct{ Schema }

func (Unit) Fields() []Field { return []Field{String("name").MaxLen(60).Title().Filter().Search()} }
func (Unit) Edges() []Edge   { return []Edge{To("parent", Unit{}).Optional()} }

// TestARefFilterToItsOwnResourceOffersTheListItself: the target is the resource the list is of, so the target's list is that list: the
// options name its href and the prefix of its title. (A person who cannot list it is refused the page itself.)
func TestARefFilterToItsOwnResourceOffersTheListItself(t *testing.T) {
	t.Parallel()
	seed := func(rows ...string) []byte {
		return []byte(`[{"name":"units","resource":"unit","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		fieldsOf := func(rows ...string) map[string]map[string]any {
			_, ts := mk(t, []Interface{Unit{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(seed(rows...)))
			code, _, body := hdo(t, "GET", ts.URL+"/units", "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
			var doc struct {
				Controls struct {
					Search struct{ Fields []map[string]any }
				} `json:"_controls"`
			}
			if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			out := map[string]map[string]any{}
			for _, f := range doc.Controls.Search.Fields {
				out[f["name"].(string)] = f
			}
			return out
		}
		want := map[string]any{"href": "/units", "value": "id", "search": "name_prefix"}
		f := fieldsOf(personCreates, refReader)
		for _, name := range []string{"parent_id", "parent_id_in"} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: options %v, want %v", name, got, want)
			}
		}
	})
}

// The supplier rows of a tenant filter: a person lists and gets only the suppliers whose phone is "open" (the phone stands for the tenant
// of the record), and sees the name of those.
const (
	refNarrow = `{"key":"narrow","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"phone","eq":"open"}]},"then":{"effect":"allow"}}`
	// the name is shown only on the records whose phone is "open"; the phone on all
	refOpenNames = `{"key":"open-names","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"phone","eq":"open"}]},"then":{"effect":"allow","fields":["name","phone"]}}`
)

// refSuppliers creates the suppliers [name, phone] as a person.
func refSuppliers(t *testing.T, base string, rows ...[2]string) {
	t.Helper()
	for _, r := range rows {
		if code, _, out := hdo(t, "POST", base+"/suppliers", `{"name":"`+r[0]+`","phone":"`+r[1]+`"}`, bearerOf("person")...); code != 201 {
			t.Fatalf("create %v: %d %s", r, code, out)
		}
	}
}

// refFound asks the search of a Ref filter as a client that follows its options does: the href and the prefix parameter the control names,
// from the root. It returns the items of the page as the person reads them.
func refFound(t *testing.T, base string, options any, text string) []map[string]any {
	t.Helper()
	o, _ := options.(map[string]any)
	href, _ := o["href"].(string)
	param, _ := o["search"].(string)
	if href == "" || param == "" {
		t.Fatalf("the options name no search: %v", options)
	}
	code, _, body := hdo(t, "GET", base+href+"?"+param+"="+text, "", bearerOf("person")...)
	var page struct{ Items []map[string]any }
	if err := json.Unmarshal([]byte(body), &page); err != nil || code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	return page.Items
}

// TestARefFilterOffersTheListOfATargetTheActorReadsThroughANarrowerRow: the supplier rows let a person list only the suppliers whose phone is
// "open" (a tenant filter, a row condition on the record): the list of the target is one the person may ask, so the choices are offered, and
// search with them: the offer is only an offer, the server finds by the title only the records the person may read. The search made through
// the offered href does not find the other tenant's record, whose title matches.
func TestARefFilterOffersTheListOfATargetTheActorReadsThroughANarrowerRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base := refApp(t, mk, personCreates, refNarrow)
		refSuppliers(t, base, [2]string{"Acme Open", "open"}, [2]string{"Acme Shut", "shut"})
		f := searchOf(t, base)
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, supplierPick) {
				t.Errorf("%s: options %v, want %v", name, got, supplierPick)
			}
		}
		items := refFound(t, base, optionsOf(f, "supplier_id"), "acme")
		if len(items) != 1 || items[0]["name"] != "Acme Open" {
			t.Errorf("the search found %v, want only Acme Open", items)
		}
	})
}

// TestARefFilterKeepsSearchWhereTheTitleIsHiddenOnSomeRecords: the supplier rows list every supplier and show the name only on those whose
// phone is "open" (a mask with a condition on the record): search is offered, and a record that hides its name never matches a prefix.
func TestARefFilterKeepsSearchWhereTheTitleIsHiddenOnSomeRecords(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base := refApp(t, mk, personCreates, refNoName, refOpenNames)
		refSuppliers(t, base, [2]string{"Acme Open", "open"}, [2]string{"Acme Shut", "shut"})
		f := searchOf(t, base)
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, supplierPick) {
				t.Errorf("%s: options %v, want %v", name, got, supplierPick)
			}
		}
		items := refFound(t, base, optionsOf(f, "supplier_id"), "acme")
		if len(items) != 1 || items[0]["name"] != "Acme Open" {
			t.Errorf("the search found %v, want only Acme Open", items)
		}
	})
}

// TestTheSearchControlOfAListWithARefFilterIsTheBytesOfTheGolden compares the collection of payables, with one record and the options of
// its three Ref filters, byte for byte with testdata/ref_filter_collection.json (times replaced; -update rewrites it).
func TestTheSearchControlOfAListWithARefFilterIsTheBytesOfTheGolden(t *testing.T) {
	t.Parallel()
	const supplier, payable = "7c9e6679-7425-40de-944b-e07fc1f90ae7", "0b7a3d52-91c8-4f1e-8a34-5d6e2f0c9b11"
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base := refApp(t, mk, personCreates, refReader)
		for _, c := range [][2]string{{"/suppliers", `{"id":"` + supplier + `","name":"Nguyễn Văn An"}`},
			{"/payables", `{"id":"` + payable + `","total":5,"supplier_id":"` + supplier + `"}`}} {
			if code, _, out := hdo(t, "POST", base+c[0], c[1], bearerOf("person")...); code != 201 {
				t.Fatalf("create %s: %d %s", c[0], code, out)
			}
		}
		_, _, got := hdo(t, "GET", base+"/payables", "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
		got = goldenTime.ReplaceAllString(got, "TIME")
		const file = "testdata/ref_filter_collection.json"
		if *update {
			if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(want) != got {
			t.Errorf("the collection differs from %s:\n%s", file, got)
		}
	})
}
