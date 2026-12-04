// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// Note and Seat: a note of a team is read and written by the active seats of that team, the rule of the team read of a document.
type Note struct{ z0.Schema }

func (Note) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(20).Optional().Filter(),
		z0.String("team_id").MaxLen(20).Optional().Filter(),
		z0.Enum("stage").Values("draft", "published").Default("draft").Strict(),
		z0.Decimal("amount", 10, 2).Optional(),
		z0.Time("due").Optional(),
	}
}
func (Note) Edges() []z0.Edge { return []z0.Edge{z0.To("owner", Seat{}).Optional()} }
func (Note) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("publish", "stage", "published").From("draft")}
}
func (Note) Policy() z0.Rule { return recRule("note") }

type Seat struct{ z0.Schema }

func (Seat) Fields() []z0.Field {
	return []z0.Field{z0.String("team_id").MaxLen(20).Optional(), z0.String("user").MaxLen(40).Optional(), z0.Bool("active").Optional(),
		z0.String("role").MaxLen(20).Optional(), z0.Decimal("approval_limit", 10, 0).Optional(), z0.Time("valid_until").Optional(),
		z0.String("delegate").MaxLen(40).Optional(), z0.Time("delegate_ends").Optional()}
}
func (Seat) Policy() z0.Rule { return recRule("seat") }

var recRules sync.Map // resource name -> z0.Rule

func recRule(name string) z0.Rule {
	return func(ctx context.Context, rd z0.Reader, req z0.Request) (z0.Decision, error) {
		if r, ok := recRules.Load(name); ok {
			return r.(z0.Rule)(ctx, rd, req)
		}
		return z0.Deny(), nil
	}
}

func recAllow(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }

func recVerify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{itemAud, itemAud + "/mcp"}}
	switch tok {
	case "mona", "ann", "bob":
	case "viabot": // mona, through an agent
		p.Actor, p.Via = "mona", "bot"
	default:
		if len(tok) != 36 { // a UUID is an actor whose id names a record
			return z0.Principal{}, z0.ErrInvalidToken
		}
	}
	return p, nil
}

func newRecWorld(t *testing.T, store string) *world {
	t.Helper()
	opts := []z0.Option{z0.WithAuth(itemAud, recVerify, "https://idp.test")}
	if store == "memory" {
		opts = append(opts, z0.InMemory())
	} else {
		itemDBWith(t, "testdata/records.sql")
	}
	app, err := z0.New([]z0.Interface{Note{}, Seat{}}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	cat, err := NewCatalogue([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	recRules.Store("seat", z0.Rule(recAllow))
	recRules.Store("note", z0.Rule(recAllow))
	return &world{t: t, url: ts.URL, cat: cat}
}

const recCols = `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"member","title":"M","source":"exists","field":"seat"},
{"key":"direct","title":"D","source":"$actor","field":"direct"}]`

// teamRow lets an active seat of the record's own team do the actions.
const teamRow = `"action":{"in":["get","list","create","update","patch","delete","restore","publish"]},"member":{"exists":[
{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":{"ref":"$actor.id"}},{"field":"active","eq":true}]}`

func (w *world) installNotes(rows ...string) *Compiled {
	w.t.Helper()
	d, err := ParseDocument([]byte(itemDoc(tableJSON("note", "t", "", recCols, rows...))))
	if err != nil {
		w.t.Fatal(err)
	}
	c := Compile(d, w.cat, "")
	if len(c.Health) != 0 {
		w.t.Fatalf("health: %v", c.Health)
	}
	recRules.Store("note", c.Rules["note"])
	return c
}

// make creates a record as ann under the rule in force and returns its id.
func (w *world) make(res, body string) string {
	w.t.Helper()
	code, out := w.call("ann", "POST", "/"+res, body)
	if code != 201 {
		w.t.Fatalf("create %s %s: %d %s", res, body, code, out)
	}
	var r struct{ ID string }
	_ = json.Unmarshal(out, &r)
	return r.ID
}

func (w *world) titles(tok, query string) []string {
	w.t.Helper()
	code, out := w.call(tok, "GET", "/notes?limit=200"+query, "")
	if code != 200 {
		w.t.Fatalf("list as %q %s: %d %s", tok, query, code, out)
	}
	var page struct{ Items []struct{ Title string } }
	_ = json.Unmarshal(out, &page)
	ls := []string{}
	for _, it := range page.Items {
		ls = append(ls, it.Title)
	}
	return ls
}

// tag is the ETag of the record at path, for an If-Match.
func (w *world) tag(tok, path string) string {
	w.t.Helper()
	r, _ := http.NewRequest("GET", w.url+path, nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Accept", "application/vnd.z0+json") // a deleted record is shown at its address in this type only
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.Header.Get("ETag")
}

// write sends a write that needs the ETag of the record it changes.
func (w *world) write(tok, method, path, body string) int {
	w.t.Helper()
	self := "/" + strings.Join(strings.Split(strings.TrimPrefix(path, "/"), "/")[:2], "/")
	c, _ := w.call(tok, method, path, body, "If-Match", w.tag(tok, self))
	return c
}

func stores() []string { return []string{"memory", "postgres"} }

func TestRecordsTheTeamReadJudgesEveryReadPath(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
			ids := map[string]string{}
			for _, n := range []string{`{"title":"n1","team_id":"A"}`, `{"title":"n2","team_id":"B"}`, `{"title":"n3"}`, `{"title":"n4","team_id":"C"}`} {
				ids[n[10:12]] = w.make("notes", n)
			}
			for _, s := range []string{
				`{"team_id":"A","user":"mona","active":true}`,
				`{"team_id":"B","user":"mona","active":false}`, // inactive
				`{"user":"mona","active":true}`,                // NULL team: NULL = NULL matches nothing
				`{"team_id":"C","user":"ann","active":true}`,
				`{"team_id":"A","user":"bob"}`, // active NULL
			} {
				w.make("seats", s)
			}
			w.installNotes(rowJSON("members", "allow", teamRow))
			if got := fmt.Sprint(w.titles("mona", "")); got != "[n1]" {
				t.Fatalf("mona lists %s", got)
			}
			if got := fmt.Sprint(w.titles("ann", "")); got != "[n4]" {
				t.Fatalf("ann lists %s", got)
			}
			if got := w.titles("bob", ""); len(got) != 0 {
				t.Fatalf("bob (active NULL) lists %v", got)
			}
			for n, want := range map[string]int{"n1": 200, "n2": 404, "n3": 404, "n4": 404} {
				if code, _ := w.call("mona", "GET", "/notes/"+ids[n], ""); code != want {
					t.Fatalf("get %s: %d, want %d", n, code, want)
				}
			}
			// a record the rule refuses cannot be counted, filtered or ordered: the oracle stays shut
			for _, q := range []string{"&title=n2", "&title=n3", "&team_id=B", "&sort=created_at", "&sort=-updated_at"} {
				for _, got := range w.titles("mona", q) {
					if got != "n1" {
						t.Fatalf("mona lists %q through %s", got, q)
					}
				}
			}
			if got := w.titles("mona", "&title=n2"); len(got) != 0 {
				t.Fatalf("a filter reaches a hidden record: %v", got)
			}
			// the same record through a batch item
			code, out := w.call("mona", "POST", "/batch", `{"operations":[{"resource":"notes","op":"patch","id":"`+ids["n2"]+`","body":{"title":"x"},"if_match":1}]}`)
			if code == 200 {
				t.Fatalf("a batch item patched a hidden record: %s", out)
			}
		})
	}
}

func TestRecordsAWriteJudgesTheNewRecordAndTheOldOne(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
			n1 := w.make("notes", `{"title":"n1","team_id":"A"}`)
			n5 := w.make("notes", `{"title":"n5","team_id":"D"}`)
			w.make("seats", `{"team_id":"A","user":"mona","active":true}`)
			w.make("seats", `{"team_id":"B","user":"mona","active":false}`)
			w.installNotes(rowJSON("members", "allow", teamRow))
			status := func(method, path, body string) int {
				if method == "POST" && strings.Count(path, "/") == 1 {
					c, _ := w.call("mona", method, path, body)
					return c
				}
				return w.write("mona", method, path, body)
			}
			if c, out := w.call("mona", "POST", "/notes", `{"title":"c","team_id":"A"}`); c != 201 {
				t.Fatalf("create in her team: %d %s", c, out)
			}
			for _, body := range []string{`{"title":"c","team_id":"B"}`, `{"title":"c"}`, `{"title":"c","team_id":"Z"}`} {
				if c := status("POST", "/notes", body); c != 403 {
					t.Fatalf("create %s: %d, want 403 (new record judged; a NULL never matches)", body, c)
				}
			}
			// the new record only: the old one is hers, the new one is a team she left
			if c := status("PATCH", "/notes/"+n1, `{"team_id":"B"}`); c == 200 {
				t.Fatal("moved a note into a team of an inactive seat")
			}
			// the old record only: the new one would be hers, the old one is not
			if c := status("PATCH", "/notes/"+n5, `{"team_id":"A"}`); c == 200 {
				t.Fatal("took a note of another team into hers")
			}
			// a patch is judged as the stored record merged with it: the unpatched team_id keeps its value, never NULL
			if c := status("PATCH", "/notes/"+n1, `{"title":"x"}`); c != 200 {
				t.Fatalf("patch of an unpatched team_id: %d", c)
			}
			// a named move
			if c := status("POST", "/notes/"+n1+"/publish", ``); c != 200 {
				t.Fatalf("move: %d", c)
			}
			if c := status("POST", "/notes/"+n5+"/publish", ``); c == 200 {
				t.Fatal("moved a note of another team")
			}
			// delete and restore judge the stored record
			if c := status("DELETE", "/notes/"+n5, ``); c == 204 {
				t.Fatal("deleted a note of another team")
			}
			if c := status("DELETE", "/notes/"+n1, ``); c != 204 {
				t.Fatalf("delete in her team: %d", c)
			}
			if c := status("POST", "/notes/"+n1+"/restore", ``); c != 200 {
				t.Fatalf("restore in her team: %d", c)
			}
			recRules.Store("note", z0.Rule(recAllow))
			w.call("ann", "DELETE", "/notes/"+n5, ``)
			w.installNotes(rowJSON("members", "allow", teamRow))
			if c := status("POST", "/notes/"+n5+"/restore", ``); c == 200 {
				t.Fatal("restored a note of another team")
			}
		})
	}
}

func TestRecordsTheExistsReadsOnTheTransactionOfTheWrite(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
			s1 := w.make("seats", `{"team_id":"A","user":"mona","active":true}`)
			n1 := w.make("notes", `{"title":"n1","team_id":"A"}`)
			w.installNotes(rowJSON("members", "allow", teamRow))
			// in ONE transaction: a seat of team E, then a note of team E: allowed only when the exists sees the write's own insert
			code, out := w.call("mona", "POST", "/batch", `{"operations":[
{"resource":"seats","op":"create","body":{"team_id":"E","user":"mona","active":true}},
{"resource":"notes","op":"create","body":{"title":"e","team_id":"E"}}]}`)
			if code != 200 {
				t.Fatalf("a seat and a note of its team in one batch: %d %s", code, out)
			}
			// in ONE transaction: the seat deactivated, then the note updated: refused
			code, out = w.call("mona", "POST", "/batch", `{"operations":[
{"resource":"seats","op":"patch","id":"`+s1+`","body":{"active":false},"if_match":1},
{"resource":"notes","op":"patch","id":"`+n1+`","body":{"title":"y"},"if_match":1}]}`)
			if code == 200 {
				t.Fatalf("a note updated after its seat was deactivated in the same batch: %s", out)
			}
			if got := w.titles("mona", ""); strings.Contains(fmt.Sprint(got), "y") {
				t.Fatalf("the refused batch left a write: %v", got)
			}
		})
	}
}

func TestRecordsADirectActorIsOneWhoseChainIsEmpty(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	build := func(effect, when string) *Compiled {
		d, err := ParseDocument([]byte(itemDoc(tableJSON("note", "t", "", recCols, rowJSON("r", effect, when)))))
		if err != nil {
			t.Fatal(err)
		}
		c := Compile(d, cat, "")
		if len(c.Health) != 0 {
			t.Fatalf("health %v", c.Health)
		}
		return c
	}
	allow := func(c *Compiled, req z0.Request) bool {
		d, _, err := c.Decide(req)
		if err != nil {
			t.Fatal(err)
		}
		return reflect.DeepEqual(d, z0.Allow()) // no record cell: the answer is all or nothing
	}
	direct := build("allow", `"direct":{"eq":true}`)
	indirect := build("allow", `"direct":{"eq":false}`)
	for _, tc := range []struct {
		name         string
		req          z0.Request
		wantD, wantI bool
	}{
		{"a direct person", z0.Request{Resource: "note", Op: z0.OpGet, Actor: "mona", Kind: z0.KindPerson}, true, false},
		{"a person through an agent", z0.Request{Resource: "note", Op: z0.OpGet, Actor: "mona", Via: "bot", Kind: z0.KindPerson}, false, true},
		{"no actor: the cell is NULL, folded", z0.Request{Resource: "note", Op: z0.OpGet}, false, false},
	} {
		if got := allow(direct, tc.req); got != tc.wantD {
			t.Errorf("direct eq true, %s: %v", tc.name, got)
		}
		if got := allow(indirect, tc.req); got != tc.wantI {
			t.Errorf("direct eq false, %s: %v", tc.name, got)
		}
	}
	// a deny row on "not direct" fires on no actor too (NULL fires a deny)
	deny := build("deny", `"direct":{"eq":false}`)
	d, _, _ := deny.Decide(z0.Request{Resource: "note", Op: z0.OpGet})
	if reflect.DeepEqual(d, z0.Allow()) {
		t.Error("a deny row on direct eq false lets the request with no actor through")
	}
}

func TestRecordsTheDocumentIsRefusedWhenTheReferenceCannotBeJudged(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	cols := recCols[:len(recCols)-1] + `,{"key":"title","title":"T","source":"record","field":"title"}]`
	refuse := func(name, effect, when, want string) {
		t.Helper()
		d, err := ParseDocument([]byte(itemDoc(tableJSON("note", "t", "", cols, rowJSON("r", effect, when)))))
		if err == nil {
			err = d.Validate(cat)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ex := func(cond string) string { return `"action":{"eq":"get"},"member":{"exists":[` + cond + `]}` }
	refuse("an exists on a deny row", "deny", ex(`{"field":"user","eq":"ann"}`), "deny row")
	refuse("$record outside an exists", "allow", `"title":{"eq":{"ref":"$record.title"}}`, "record")
	refuse("a missing field", "allow", ex(`{"field":"team_id","eq":{"ref":"$record.nothing"}}`), "nothing")
	refuse("a field of another kind", "allow", ex(`{"field":"active","eq":{"ref":"$record.title"}}`), "kind")
	refuse("a missing related field", "allow", ex(`{"field":"nothing","eq":{"ref":"$record.title"}}`), "nothing")
	refuse("in with a reference", "allow", ex(`{"field":"team_id","in":[{"ref":"$record.team_id"}]}`), "/exists/where/0/in")
	refuse("a range with a reference", "allow", ex(`{"field":"team_id","gt":{"ref":"$record.team_id"}}`), "/exists/where/0/gt")
	refuse("ne on an open column", "allow", `"title":{"ne":"x"}`, "closed domain")
}

func TestRecordsTheLimitsCountAReferenceAsOneCondition(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	ref := `{"field":"team_id","eq":{"ref":"$record.team_id"}}`
	table := func(i int, exists int) string {
		var cols, when []string
		cols = append(cols, `{"key":"action","title":"A","source":"$request","field":"action"}`)
		when = append(when, `"action":{"eq":"get"}`)
		for j := range exists {
			cols = append(cols, fmt.Sprintf(`{"key":"m%d","title":"M","source":"exists","field":"seat"}`, j))
			when = append(when, fmt.Sprintf(`"m%d":{"exists":[%s]}`, j, ref))
		}
		return tableJSON("note", fmt.Sprintf("t%d", i), "", "["+strings.Join(cols, ",")+"]", rowJSON("r", "allow", strings.Join(when, ",")))
	}
	doc := func(tables ...string) error {
		d, err := ParseDocument([]byte(itemDoc(tables...)))
		if err != nil {
			return err
		}
		return d.Validate(cat)
	}
	if err := doc(table(0, 2), table(1, 2), table(2, 2), table(3, 2)); err != nil {
		t.Fatalf("8 exists: %v", err)
	}
	if err := doc(table(0, 2), table(1, 2), table(2, 2), table(3, 2), table(4, 1)); err == nil {
		t.Fatal("9 exists are accepted")
	}
}

func TestRecordsTheSameDocumentCompilesToTheSameRule(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDocument([]byte(itemDoc(tableJSON("note", "t", "", recCols, rowJSON("members", "allow", teamRow)))))
	if err != nil {
		t.Fatal(err)
	}
	req := z0.Request{Resource: "note", Op: z0.OpList, Actor: "mona", Kind: z0.KindPerson}
	a, _, _ := Compile(d, cat, "").Decide(req)
	b, _, _ := Compile(d, cat, "").Decide(req)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two compiles of one document differ")
	}
}

func TestRecordsTheCheckReachesAnActorWhoActsThroughAnAgent(t *testing.T) {
	colsD := strings.Replace(colsL, `{"key":"writers"`, `{"key":"direct","title":"D","source":"$actor","field":"direct"},{"key":"writers"`, 1)
	doc := lintDoc(tbl("orders", "order", colsD, "["+rowL("a", `{"action":{"eq":"get"}}`, "allow")+","+rowL("d", `{"action":{"eq":"get"},"direct":{"eq":false}}`, "deny")+"]"))
	fs := runLint(t, doc, "")
	noFinding(t, fs, "deny_unused") // the deny row fires on a witness whose actor acts through an agent
	oneFinding(t, fs, "cut")
}

// the relations instance: the related record is the one the record names (id = $record.<ref>), and a second condition holds the same value on both
func TestRecordsAnExistsMayNameTheRelatedRecordByTheReferenceOfTheRecord(t *testing.T) {
	cols := `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"o","title":"O","source":"exists","field":"order"}]`
	d, err := ParseDocument([]byte(itemDoc(tableJSON("membership", "t", "", cols,
		rowJSON("r", "allow", `"action":{"eq":"get"},"o":{"exists":[{"field":"id","eq":{"ref":"$record.order_id"}},{"field":"id","eq":{"ref":"$record.order_id"}}]}`)))))
	if err != nil {
		t.Fatal(err)
	}
	if c := Compile(d, catalogue(t), ""); len(c.Health) != 0 {
		t.Fatalf("the reference of the record: %v", c.Health)
	}
}
