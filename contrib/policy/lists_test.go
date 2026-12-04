// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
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
func (Folder) Policy() z0.Rule { return recRule("folder") }

func (Team) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }
func (Team) Policy() z0.Rule    { return recRule("team") }

func (TeamLink) Fields() []z0.Field { return nil }
func (TeamLink) Edges() []z0.Edge {
	return []z0.Edge{z0.To("child", Team{}), z0.To("parent", Team{}).Ref("child_links")}
}
func (TeamLink) Policy() z0.Rule { return recRule("team_link") }

func (Share) Fields() []z0.Field { return []z0.Field{z0.String("who").MaxLen(20)} }
func (Share) Edges() []z0.Edge {
	return []z0.Edge{z0.To("folder", Folder{}).Optional(), z0.To("team", Team{}).Optional()}
}
func (Share) Policy() z0.Rule { return recRule("share") }

func (Paper) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(20)} }
func (Paper) Edges() []z0.Edge {
	return []z0.Edge{z0.To("folder", Folder{}).Optional(), z0.To("team", Team{}).Optional()}
}
func (Paper) Policy() z0.Rule { return recRule("paper") }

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
	return tableJSON("paper", "p", `"inputs":[`+strings.Join([]string{mineIn, myTeamsIn, teamsIn, upIn, lockedIn}, ",")+`],`,
		rowJSON("folder", "allow", listsAct+`{"field":"folder_id","in":{"ref":"$input.mine"}}`),
		rowJSON("team", "allow", listsAct+`{"field":"team_id","in":{"ref":"$input.teams"}}`),
		rowJSON("locked", "deny", listsAct+`{"field":"$input.locked","gt":0}`))
}

// openTable allows every action of a test of the resource.
func openTable(res string) string {
	return tableJSON(res, "open_"+res, "", rowJSON("all", "allow", `{"field":"$request.action","in":["get","list","create","patch","delete"]}`))
}

type listsData struct {
	w      *world
	papers map[string]string // title -> id
	root   string            // the locked folder at the top
	under  string            // the folder two levels below it
	open   string            // a folder with nothing above it
	link   string            // the join row mid -> top
}

// seedLists: root(locked) <- a <- under; open alone; teams child -> mid -> top; ann is shared under, open and child.
func seedLists(w *world) listsData {
	w.t.Helper()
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
	d.w.t.Helper()
	code, out := d.w.call(tok, "GET", "/papers?limit=200", "")
	if code != 200 {
		d.w.t.Fatalf("%s: list as %s: %d %s", what, tok, code, out)
	}
	var page struct{ Items []struct{ Title string } }
	_ = json.Unmarshal(out, &page)
	got := []string{}
	for _, it := range page.Items {
		got = append(got, it.Title)
	}
	slices.Sort(got)
	slices.Sort(want)
	same(d.w.t, what+" (list)", got, want...)
	for title, id := range d.papers {
		code, out := d.w.call(tok, "GET", "/papers/"+id, "")
		if ok := slices.Contains(want, title); ok != (code == 200) || !ok && code != 403 && code != 404 {
			d.w.t.Errorf("%s: get %s as %s: %d %s, listed %v", what, title, tok, code, out, ok)
		}
	}
}

// judged is the story told over the API: both inputs, the deny above, the unlink of a join row, and a create judged on the new record.
func (d listsData) judged() {
	t := d.w.t
	t.Helper()
	d.sees("shared folders and teams, none under a locked folder", "ann", "open", "top", "mid")
	d.sees("nothing is shared with bob", "bob")
	for folder, want := range map[string]int{d.under: 403, d.open: 201} {
		code, out := d.w.call("ann", "POST", "/papers", fmt.Sprintf(`{"title":"new","folder_id":%q}`, folder))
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
// alike on the memory store (Go) and on PostgreSQL (SQL); Eval, the reference a case is run by, says the same of every record.
func TestListsValuesAndPathAreJudgedOnBothStores(t *testing.T) {
	cat, err := NewCatalogue(listSchemas())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseDocument([]byte(itemDoc(paperTable())))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(cat); err != nil {
		t.Fatal(err)
	}
	for _, store := range []string{"memory", "postgres"} {
		t.Run(store, func(t *testing.T) {
			opts := []z0.Option{z0.WithAuth(itemAud, recVerify, "https://idp.test")}
			if store == "memory" {
				opts = append(opts, z0.InMemory())
			} else {
				itemDBWith(t, "testdata/lists.sql")
			}
			app, err := z0.New(listSchemas(), opts...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			ts := httptest.NewServer(app)
			t.Cleanup(ts.Close)
			for _, res := range []string{"folder", "team", "team_link", "share", "paper"} {
				recRules.Store(res, z0.Rule(recAllow))
			}
			d := seedLists(&world{t: t, url: ts.URL, cat: cat})
			c := Compile(doc, cat, "")
			if len(c.Health) != 0 {
				t.Fatal(c.Health)
			}
			var evaled []string // what Eval allows, asked inside the transaction of each list
			recRules.Store("paper", z0.Rule(func(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
				if req.Op == "list" {
					recs, err := rd.List("paper", 100)
					if err != nil {
						return z0.Deny(), err
					}
					evaled = nil
					for _, rec := range recs {
						a, err := doc.Eval(cat, rd, req, rec)
						if err != nil || a.Closed != "" {
							return z0.Deny(), fmt.Errorf("eval: %v %s", err, a.Closed)
						}
						if a.Allow {
							evaled = append(evaled, fmt.Sprint(rec["title"]))
						}
					}
					slices.Sort(evaled)
				}
				return c.Rules["paper"](ctx, rd, req)
			}))
			d.sees("the reference", "ann", "mid", "open", "top")
			same(t, "Eval", evaled, "mid", "open", "top")
			d.judged()
		})
	}
}

// A saved version that reads values and path is checked when saved, put in force and judged by the engine, over PostgreSQL (a version
// needs it).
func TestListsASavedVersionIsCheckedAndJudged(t *testing.T) {
	var open []string
	for _, res := range []string{"folder", "team", "team_link", "share"} {
		open = append(open, openTable(res))
	}
	version := func(paper string) string {
		return fmt.Sprintf(`{"schema":1,"tables":[%s,%s],"meta":%s}`, strings.Join(open, ","), paper, metaOne)
	}
	l := newLCWith(t, version(openTable("paper")), "testdata/lists.sql", listSchemas())
	d := seedLists(&world{t: t, url: l.url})
	d.sees("the seed allows everything", "ann", "locked", "mid", "none", "open", "top")

	bad := strings.Replace(paperTable(), `"edge":"parent_id","from":{"ref":"$record.folder_id"}`, `"edge":"name","from":{"ref":"$record.folder_id"}`, 1)
	code, out := l.do("ann", "POST", "/policy_versions", `{"title":"v","reason":"why","document":`+version(bad)+`}`)
	if code == 201 {
		var m struct{ ID string }
		_ = json.Unmarshal([]byte(out), &m)
		code, out = l.move("ann", m.ID, "check")
	}
	if code < 400 || !strings.Contains(out, "not an edge") {
		t.Fatalf("a path along a field that is no edge: %d %s", code, out)
	}

	v := l.propose("ann", version(paperTable()))
	if c, out := l.move("ann", v, "check"); c != 200 {
		t.Fatalf("check: %d %s", c, out)
	}
	l.approve("ann", v)
	if c, out := l.move("ann", v, "activate"); c != 200 {
		t.Fatalf("activate: %d %s", c, out)
	}
	d.judged()
}

// values and path count against the bound of the reads of other records, and read no table of the policy module and no unknown resource.
func TestListsAreBoundedAndDeclared(t *testing.T) {
	cat, err := NewCatalogue(listSchemas())
	if err != nil {
		t.Fatal(err)
	}
	check := func(table, want string) {
		t.Helper()
		doc, err := ParseDocument([]byte(itemDoc(table)))
		if err != nil {
			t.Fatal(err)
		}
		if err := doc.Validate(cat); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	var rows []string
	for i := range 5 { // each row reads the path and the values it starts from
		rows = append(rows, rowJSON(fmt.Sprintf("r%d", i), "allow", listsAct+`{"field":"team_id","in":{"ref":"$input.teams"}}`))
	}
	check(tableJSON("paper", "p", `"inputs":[`+myTeamsIn+`,`+teamsIn+`],`, rows...), "read 10 aggregates")
	for res, want := range map[string]string{"nothing": "no resource", "policy_version": "policy module"} {
		for _, value := range []string{
			`{"values":{"resource":"` + res + `","field":"id"}}`,
			`{"path":{"resource":"` + res + `","edge":"parent_id","from":{"ref":"$record.folder_id"}}}`,
		} {
			check(tableJSON("paper", "p", `"inputs":[{"name":"x","value":`+value+`}],`,
				rowJSON("r", "allow", listsAct+`{"field":"folder_id","in":{"ref":"$input.x"}}`)), want)
		}
	}
}
