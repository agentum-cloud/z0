// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// The resources of the list tests (testdata/lists.sql): a folder tree by a self edge, a team tree by a join resource, the shares that name
// who may see a folder or a team, and the papers judged.
type (
	Folder   struct{ z0.Schema }
	Team     struct{ z0.Schema }
	TeamLink struct{ z0.Schema }
	Share    struct{ z0.Schema }
	Paper    struct{ z0.Schema }
)

func (Folder) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }
func (Folder) Edges() []z0.Edge {
	return []z0.Edge{z0.To("parent", Folder{}).Optional().Ref("children")}
}
func (Folder) Indexes() []z0.Index { return []z0.Index{z0.Fields("name")} } // locked counts by `name eq`, the conjunct that narrows

func (Team) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }

func (TeamLink) Fields() []z0.Field { return nil }
func (TeamLink) Edges() []z0.Edge {
	return []z0.Edge{z0.To("child", Team{}), z0.To("parent", Team{}).Ref("child_links")}
}
func (TeamLink) Indexes() []z0.Index { return []z0.Index{z0.Unique("child", "parent")} } // a path with a key walks a unique pair

// Transfer has two edges to one resource and no unique pair: an event, which a path with a key may not walk.
type Transfer struct{ z0.Schema }

func (Transfer) Fields() []z0.Field { return nil }
func (Transfer) Edges() []z0.Edge {
	return []z0.Edge{z0.To("from", Team{}), z0.To("to", Team{}).Ref("transfers_in")}
}

func (Share) Fields() []z0.Field { return []z0.Field{z0.String("who").MaxLen(20)} }
func (Share) Edges() []z0.Edge {
	return []z0.Edge{z0.To("folder", Folder{}).Optional(), z0.To("team", Team{}).Optional()}
}

func (Paper) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(20)} }
func (Paper) Edges() []z0.Edge {
	return []z0.Edge{z0.To("folder", Folder{}).Optional(), z0.To("team", Team{}).Optional()}
}

func listSchemas() []z0.Interface {
	return []z0.Interface{Folder{}, Team{}, TeamLink{}, Share{}, Paper{}}
}

// The inputs of the paper table: the folders and the teams shared with the caller (values, and a path through the join from that list), and
// how many folders above the paper's are locked (a path along the self edge, read inside the where of a count).
const (
	mineIn    = `{"name":"mine","value":{"values":{"resource":"share","field":"folder_id","where":{"field":"who","eq":{"ref":"$actor.id"}}}}}`
	myTeamsIn = `{"name":"my_teams","value":{"values":{"resource":"share","field":"team_id","where":{"field":"who","eq":{"ref":"$actor.id"}}}}}`
	teamsIn   = `{"name":"teams","value":{"path":{"resource":"team_link","key":"child_id","edge":"parent_id","from":{"ref":"$input.my_teams"}}}}`
	upIn      = `{"name":"up","value":{"path":{"resource":"folder","edge":"parent_id","from":{"ref":"$record.folder_id"}}}}`
	lockedIn  = `{"name":"locked","value":{"count":{"resource":"folder","where":{"all":[{"field":"id","in":{"ref":"$input.up"}},{"field":"name","eq":"locked"}]}}}}`
	listsAct  = `{"field":"$request.action","in":["get","list","create"]},`
)

func paperTable() string {
	return TableJSON(`"inputs":[`+strings.Join([]string{mineIn, myTeamsIn, teamsIn, upIn, lockedIn}, ",")+`],`,
		RowJSON("folder", "allow", listsAct+`{"field":"folder_id","in":{"ref":"$input.mine"}}`),
		RowJSON("team", "allow", listsAct+`{"field":"team_id","in":{"ref":"$input.teams"}}`),
		RowJSON("locked", "deny", listsAct+`{"field":"$input.locked","gt":0}`))

}

type listsData struct {
	w      *World
	papers map[string]string // title -> id
	root   string            // the locked folder at the top
	under  string            // the folder two levels below it
	open   string            // a folder with nothing above it
	link   string            // the join row mid -> top
}

// seedLists: root(locked) <- a <- under; open alone; teams child -> mid -> top; ann is shared under, open and child.
func seedLists(w *World) listsData {
	w.T.Helper()
	d := listsData{w: w, papers: map[string]string{}}
	folder := func(name, parent string) string {
		if parent != "" {
			parent = `,"parent_id":"` + parent + `"`
		}
		return w.make("folders", `{"name":"`+name+`"`+parent+`}`)
	}
	d.root = folder("locked", "")
	d.under = folder("under", folder("a", d.root))
	d.open = folder("open", "")
	team := func(name string) string { return w.make("teams", `{"name":"`+name+`"}`) }
	top, mid, child := team("top"), team("mid"), team("child")
	w.make("team_links", `{"child_id":"`+child+`","parent_id":"`+mid+`"}`)
	d.link = w.make("team_links", `{"child_id":"`+mid+`","parent_id":"`+top+`"}`)
	for _, s := range []string{`"folder_id":"` + d.under + `"`, `"folder_id":"` + d.open + `"`, `"team_id":"` + child + `"`} {
		w.make("shares", `{"who":"ann",`+s+`}`)
	}
	for title, at := range map[string]string{
		"locked": `,"folder_id":"` + d.under + `"`, "open": `,"folder_id":"` + d.open + `"`,
		"top": `,"team_id":"` + top + `"`, "mid": `,"team_id":"` + mid + `"`, "none": "",
	} {
		d.papers[title] = w.make("papers", `{"title":"`+title+`"`+at+`}`)
	}
	return d
}

// sees checks the list of the caller's papers and a get of every paper against it.
func (d listsData) sees(what, tok string, want ...string) {
	d.w.T.Helper()
	code, out := d.w.Call(tok, "GET", "/papers?limit=200", "")
	if code != 200 {
		d.w.T.Fatalf("%s: list as %s: %d %s", what, tok, code, out)
	}
	var page struct{ Items []struct{ Title string } }
	_ = json.Unmarshal(out, &page)
	got := []string{}
	for _, it := range page.Items {
		got = append(got, it.Title)
	}
	slices.Sort(got)
	slices.Sort(want)
	same(d.w.T, what+" (list)", got, want...)
	for title, id := range d.papers {
		code, out := d.w.Call(tok, "GET", "/papers/"+id, "")
		if ok := slices.Contains(want, title); ok != (code == 200) || !ok && code != 403 && code != 404 {
			d.w.T.Errorf("%s: get %s as %s: %d %s, listed %v", what, title, tok, code, out, ok)
		}
	}
}

// judged is the story told over the API: both inputs, the deny above, the unlink of a join row, and a create judged on the new record.
func (d listsData) judged() {
	t := d.w.T
	t.Helper()
	d.sees("shared folders and teams, none under a locked folder", "ann", "open", "top", "mid")
	d.sees("nothing is shared with bob", "bob")
	for folder, want := range map[string]int{d.under: 403, d.open: 201} {
		code, out := d.w.Call("ann", "POST", "/papers", fmt.Sprintf(`{"title":"new","folder_id":%q}`, folder))
		if code != want {
			t.Errorf("create in %s: %d %s, want %d", folder, code, out, want)
		}
		if code == 201 {
			var m struct{ ID string }
			_ = json.Unmarshal(out, &m)
			d.papers["new"] = m.ID
		}
	}
	if c := d.w.write("ann", "DELETE", "/team_links/"+d.link, ""); c != 204 {
		t.Fatalf("unlink: %d", c)
	}
	d.sees("the right inherited through the link went with it", "ann", "open", "mid", "new")
	if c := d.w.write("ann", "PATCH", "/folders/"+d.root, `{"name":"free"}`); c != 200 {
		t.Fatalf("rename the root: %d", c)
	}
	d.sees("nothing above is locked any more", "ann", "open", "locked", "mid", "new")
}

// A document that reads values and path is checked against the catalogue and compiled, and the rule judges a list, a get and a create
// alike on PostgreSQL (SQL); Eval, the reference a case is run by, says the same of every record.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestListsValuesAndPathAreJudgedOnBothStores(t *testing.T) {
	cat, err := appOf(listSchemas())
	if err != nil {
		t.Fatal(err)
	}
	doc := Checked(t, cat, "paper", paperTable())
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			itemDBWith(t, "testdata/lists.sql")
			w := serve(t, listSchemas(), z0.WithAuth(itemAud, recVerify, "https://idp.test"),
				seedAllow("folder", "team", "team_link", "share", "paper"))
			d := seedLists(w)
			c := decision.Compile(cat, cat.Resources["paper"], doc)
			if len(HealthOf(c)) != 0 {
				t.Fatal(HealthOf(c))
			}
			w.Put("paper", paperTable())
			var evaled []string // what Eval allows, asked inside the transaction of each list
			w.Spy("paper", func(next model.Rule) model.Rule {
				return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
					if req.Op == "list" {
						recs, err := rd.List("paper", 100)
						if err != nil {
							return model.Deny(), err
						}
						evaled = nil
						for _, rec := range recs {
							a, err := Eval(doc, cat, rd, req, decision.Credential{}, rec)
							if err != nil {
								return model.Deny(), fmt.Errorf("eval: %v", err)
							}
							// evaluate's answer on the stored record, through the plan with the record bound, is Eval's: an aggregate asks rd
							effect, row, determined, err := decision.Permission(cat, doc, rd, req, decision.Credential{}, rec)
							// (a row that cannot be judged is undetermined for evaluate, a refusal for Eval: no effect, not an allow)
							if err != nil || determined != (effect != "") || (effect == "allow") != a.Allow || a.Allow && !slices.Contains(a.Rows, row) {
								return model.Deny(), fmt.Errorf("evaluate answers %q by row %q (determined %v, %v) on %v, Eval %+v", effect, row, determined, err, rec["title"], a)
							}
							if a.Allow {
								evaled = append(evaled, fmt.Sprint(rec["title"]))
							}
						}
						slices.Sort(evaled)
					}
					return next(ctx, rd, req)
				}
			})
			d.sees("the reference", "ann", "mid", "open", "top")
			same(t, "Eval", evaled, "mid", "open", "top")
			d.judged()
		})
	}
}

// values and path count against the bound of the reads of other records, and read no unknown resource.
func TestListsAreBoundedAndDeclared(t *testing.T) {
	t.Parallel()
	cat, err := appOf(listSchemas())
	if err != nil {
		t.Fatal(err)
	}
	check := func(table, want string) {
		t.Helper()
		if err := CheckOnly(cat, "paper", table); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	// 16 values and a path, each a read of the record judged: one past core's 16 (a read of the caller alone, as my_teams, adds none)
	inputs, rows := []string{upIn}, []string{RowJSON("up", "allow", listsAct+`{"field":"folder_id","in":{"ref":"$input.up"}}`)}
	for i := range 16 {
		inputs = append(inputs, fmt.Sprintf(`{"name":"v%d","value":{"values":{"resource":"share","field":"folder_id","where":{"all":[{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"who","eq":"w%d"}]}}}}`, i, i))
		rows = append(rows, RowJSON(fmt.Sprintf("r%d", i), "allow", listsAct+fmt.Sprintf(`{"field":"folder_id","in":{"ref":"$input.v%d"}}`, i)))
	}
	check(TableJSON(`"inputs":[`+strings.Join(inputs, ",")+`],`, rows...), "16 aggregates")
	for res, want := range map[string]string{"nothing": "no resource"} {
		for _, value := range []string{
			`{"values":{"resource":"` + res + `","field":"id"}}`,
			`{"path":{"resource":"` + res + `","edge":"parent_id","from":{"ref":"$record.folder_id"}}}`,
		} {
			check(TableJSON(`"inputs":[{"name":"x","value":`+value+`}],`,
				RowJSON("r", "allow", listsAct+`{"field":"folder_id","in":{"ref":"$input.x"}}`)),
				want)
		}
	}
	// 15.7 S11 (15.B S5): a path with a key walks only a resource that declares the unique pair of its key and edge, the pair the depth check
	// of a write keeps within K; two edges with none (an event) are refused at save, naming the Unique to declare
	withTransfer, err := appOf(append(listSchemas(), Transfer{}))
	if err != nil {
		t.Fatal(err)
	}
	via := `{"name":"via","value":{"path":{"resource":"transfer","key":"from_id","edge":"to_id","from":{"ref":"$input.my_teams"}}}}`
	viaRow := RowJSON("via", "allow", listsAct+`{"field":"team_id","in":{"ref":"$input.via"}}`)
	if err := CheckOnly(withTransfer, "paper", TableJSON(`"inputs":[`+myTeamsIn+`,`+via+`],`, viaRow)); err == nil ||
		!strings.Contains(err.Error(), `z0.Unique("from", "to")`) {
		t.Errorf("a path over transfer, no unique pair: want refused naming z0.Unique(\"from\", \"to\"): %v", err)
	}
	if err := CheckOnly(withTransfer, "paper", paperTable()); err != nil {
		t.Errorf("a path over team_link, which declares Unique(child, parent): %v", err)
	}
}
