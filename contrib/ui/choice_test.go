// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/pgtest"
)

// The shop of these tests, on its first day: an invoice, which has a step and keeps who wrote it; a product, which has neither; the members, a list of people of
// two kinds; and the shifts, another list, whose person may be left open. Nobody may use any of them until a rule is chosen. The people come with the sign-in.
type (
	Account struct{ z0.Schema }
	Invoice struct{ z0.Schema }
	Member  struct{ z0.Schema }
	Product struct{ z0.Schema }
	Shift   struct{ z0.Schema }
)

func (Account) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100).Title()} }
func (Account) Actor() bool        { return true }

func (Invoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("customer").MaxLen(200).Title().Search().Filter(),
		z0.Decimal("amount", 10, 2).Filter().Sort(),
		z0.Enum("status").Values("new", "approved").Default("new").Strict().Filter(),
	}
}

func (Invoice) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new")}
}
func (Invoice) Writers() bool { return true }

func (Member) Fields() []z0.Field {
	return []z0.Field{z0.Enum("position").Values("helper", "manager").Filter()}
}
func (Member) Edges() []z0.Edge { return []z0.Edge{z0.To("account", Account{})} }

func (Product) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100).Title()} }

func (Shift) Fields() []z0.Field { return []z0.Field{z0.Date("day")} }
func (Shift) Edges() []z0.Edge   { return []z0.Edge{z0.To("account", Account{}).Optional()} }

var shopSchemas = []z0.Interface{Account{}, Invoice{}, Member{}, Product{}, Shift{}}

// Paper has a state that is no Strict one: whoever may write a paper may say its state, but for the edge of the step.
type Paper struct{ z0.Schema }

func (Paper) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100).Title(),
		z0.Enum("status").Values("draft", "sent", "signed").Default("draft"),
		z0.Enum("seal").Values("wax", "ink").Optional(),
	}
}

func (Paper) Actions() []z0.Action {
	return []z0.Action{z0.Act("sign").Sets("status", "signed").From("sent"), z0.Act("seal").Sets("seal", "wax").From("ink"), z0.Act("reopen").Sets("status", "draft").From("signed")}
}
func (Paper) Writers() bool { return true }

// Deed has what an application may have beside: states in its own letters, one of them longer than a key may be; a step with an input, two steps on one field and a
// strict step back; a step that sets no state; a file; and parts, which are records of their own: its lines, and marks, which may be of no deed.
type (
	Deed     struct{ z0.Schema }
	DeedLine struct{ z0.Schema }
	DeedMark struct{ z0.Schema }
)

const longState = "waiting-for-the-answer-of-the-land-registry-and-of-the-other-side"

func (Deed) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100).Title(),
		z0.Enum("status").Values("New", "Approved", "Void", "2nd look", "đã duyệt", "已批准", "已拒绝", longState).Default("New").Strict(),
		z0.Text("reason").Optional(),
		z0.Text("why").Optional().Strict(),
		z0.Decimal("credit", 10, 2).Optional().Strict(),
		z0.File("scan").Accept("image/png").MaxSize(1 << 20).Optional(),
	}
}

func (Deed) Actions() []z0.Action {
	to := func(name, state string) z0.Action { return z0.Act(name).Sets("status", state).From("New") }
	return []z0.Action{to("approve", "Approved").Input("why"), z0.Act("void").Sets("status", "Void").From("New", "Approved").Input("why"), z0.Act("grant").Input("credit"), to("look", "2nd look"), to("duyet", "đã duyệt"), to("yes", "已批准"), to("no", "已拒绝"),
		to("wait", longState), z0.Act("reopen").Sets("status", "New").From("Void", "2nd look", "đã duyệt", "已批准", "已拒绝", longState)}
}
func (Deed) Writers() bool { return true }

func (DeedLine) Fields() []z0.Field {
	return []z0.Field{
		z0.Decimal("amount", 10, 2),
		z0.Decimal("credit", 10, 2).Optional().Strict(),
		z0.Enum("state").Values("new", "sent").Default("new").Strict(),
		z0.Date("sent_on").Optional().Strict(),
	}
}

func (DeedLine) Edges() []z0.Edge { return []z0.Edge{z0.To("deed", Deed{}).Part()} }

func (DeedLine) Actions() []z0.Action {
	return []z0.Action{z0.Act("grant").Input("credit"), z0.Act("send").Sets("state", "sent").From("new").Input("sent_on")}
}
func (DeedMark) Fields() []z0.Field { return []z0.Field{z0.String("word").MaxLen(20)} }
func (DeedMark) Edges() []z0.Edge   { return []z0.Edge{z0.To("deed", Deed{}).Part().Optional()} }

// A gadget had a colour once, and the next release has none.
type (
	coloured struct{ z0.Schema }
	pale     struct{ z0.Schema }
)

func (coloured) Fields() []z0.Field {
	return append(pale{}.Fields(), z0.String("colour").MaxLen(20).Optional())
}
func (pale) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100).Title()} }

func gadgetBefore() z0.Interface {
	type Gadget struct{ coloured }
	return Gadget{}
}

func gadgetNow() z0.Interface {
	type Gadget struct{ pale }
	return Gadget{}
}

// The invoices of the documents: that of z0 init, and what docs/start.md makes of it.
func invoiceOfInit() z0.Interface {
	type Invoice struct{ plainInvoice }
	return Invoice{}
}

func invoiceOfTheStart() z0.Interface {
	type Invoice struct{ cancelled }
	return Invoice{}
}

type (
	plainInvoice struct{ z0.Schema }
	cancelled    struct{ z0.Schema }
)

func (plainInvoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("customer").MaxLen(200).Title().Search().Filter(),
		z0.Decimal("amount", 10, 2).Filter().Sort(),
		z0.Date("issued").Label("Date").Filter().Sort(),
		z0.Text("note").Optional(),
		z0.Enum("status").Values("new", "approved").Default("new").Strict().Filter(),
	}
}
func (plainInvoice) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new")}
}

func (cancelled) Fields() []z0.Field {
	fields := plainInvoice{}.Fields()
	return append(fields[:len(fields)-1], z0.Enum("status").Values("new", "approved", "cancelled").Default("new").Strict().Filter())
}
func (cancelled) Actions() []z0.Action {
	return append(plainInvoice{}.Actions(), z0.Act("cancel").Sets("status", "cancelled").From("new").HighImpact())
}
func (cancelled) Writers() bool { return true }

// shops are the applications of these tests, each the shop with something beside.
var shops = map[string][]z0.Interface{
	"init":    {Account{}, invoiceOfInit()},
	"start":   {Account{}, invoiceOfTheStart()},
	"shop":    shopSchemas,
	"papers":  append(slices.Clone(shopSchemas), Paper{}),
	"deeds":   append(slices.Clone(shopSchemas), Deed{}, DeedLine{}, DeedMark{}),
	"gadgets": append(slices.Clone(shopSchemas), gadgetBefore()),
}

const shopOwner = "lan"

// shop is the application, with the pages at /app, and the accounts of its helpers by their names.
type shop struct {
	t    *testing.T
	app  *z0.App
	pool *pgxpool.Pool
	mu   sync.Mutex
	ids  map[string]string
	// keyed are the scopes of the key of an AI ("lan-key"), a []string.
	keyed atomic.Value
}

// verify knows the owner, her helpers by the ids of their accounts, an AI of each ("bob-ai"), each of them through an application that they have signed in to
// ("bob-web"), a program that is nobody's, and somebody of whom nothing is known.
func (s *shop) verify(_ context.Context, token string) (z0.Principal, error) {
	name, through, _ := strings.Cut(token, "-")
	s.mu.Lock()
	id, known := s.ids[name]
	s.mu.Unlock()
	p := z0.Principal{Actor: id, Kind: z0.KindPerson, Audience: []string{aud}, Claims: map[string]any{"name": strings.ToUpper(name[:1]) + name[1:], "token_kind": "session"}}
	switch {
	case token == "robot":
		p.Actor, p.Kind = "robot", z0.KindService
	case token == "stranger":
		p.Actor, p.Kind = shopOwner, "" // (the owner, by a sign-in that does not say what she is)
	case !known:
		return z0.Principal{}, z0.ErrInvalidToken
	case through == "ai":
		p.Kind, p.Via = z0.KindAgent, "an-ai"
	case through == "key":
		p.Kind, p.Via, p.CheckScopes, p.Scopes = z0.KindAgent, "a-key", true, s.keyed.Load().([]string)
	case through == "web":
		p.Via = "an-app"
	}
	return p, nil
}

func newShop(t *testing.T, name string) *shop {
	t.Helper()
	t.Setenv("Z0_OWNER", shopOwner) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	ddl := exec.Command(os.Args[0], "-test.run=^TestTheTablesOfTheShop$")
	ddl.Env = append(os.Environ(), "Z0_SHOP_DDL="+name)
	tables, err := ddl.Output()
	if err != nil {
		t.Fatalf("ddl: %v\n%s", err, tables)
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, string(tables)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := &shop{t: t, pool: pool, ids: map[string]string{shopOwner: shopOwner}}
	s.start(shops[name])
	for _, name := range []string{"bob", "cara", "dave"} {
		id := s.want(201, shopOwner, "POST", "/accounts", `{"name":"`+strings.ToUpper(name[:1])+name[1:]+`"}`, 0)["id"].(string)
		s.mu.Lock()
		s.ids[name] = id
		s.mu.Unlock()
	}
	return s
}

// start begins a release of the shop with these resources, on the database there is.
func (s *shop) start(schemas []z0.Interface) {
	s.t.Helper()
	u, err := ui.New(schemas, ui.WithName("Shop"), ui.WithSystem(Account{}), ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: s.verify, Login: "/login"}))
	if err != nil {
		s.t.Fatal(err)
	}
	const people = `[{"name":"accounts","resource":"account","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[
		{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}},
		{"key":"everybody-reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]}}]`
	login := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // (for a browser: the name is the sign-in)
		http.SetCookie(w, &http.Cookie{Name: "__Host-z0_session", Value: r.URL.Query().Get("as"), Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		w.Header().Set("Location", r.URL.Query().Get("return"))
		w.WriteHeader(http.StatusSeeOther)
	})
	s.app, err = z0.New(schemas, u.Plugin(), z0.WithPool(s.pool), z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)), z0.WithSeed([]byte(people)), z0.WithAuth(aud, s.verify, "https://idp.test"), withPublic(login, "/login"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(s.app.Close)
}

// The scopes that the page names to an owner, for the key of her AI, are what it takes to write a rule as those words ask: each is needed, and no more.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAKeyOfTheScopesThatThePageNamesWritesARule(t *testing.T) {
	texts, err := os.ReadFile("web/src/locales/en.json")
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile(`Such a key needs these scopes: ([a-z_: ]+)\.`).FindSubmatch(texts)
	if named == nil {
		t.Fatal("the words for an AI name no scopes")
	}
	s := newShop(t, "shop")
	all := strings.Fields(string(named[1]))
	used := map[string]bool{}
	asks := func(scope, method, path, body string, code int) map[string]any {
		t.Helper()
		used[scope] = true
		s.keyed.Store(slices.DeleteFunc(slices.Clone(all), func(one string) bool { return one == scope }))
		if got, doc := s.do("lan-key", method, path, body, 0); got != 403 || doc["scope"] != scope {
			t.Errorf("%s %s without %s: %d %v", method, path, scope, got, doc)
		}
		s.keyed.Store(all)
		return s.want(code, "lan-key", method, path, body, 0)
	}
	s.keyed.Store(all)
	s.want(200, "lan-key", "GET", "/catalogue.json?resource=invoice", "", 0)
	asks("decisions:list", "GET", "/decisions?resource=invoice", "", 200)
	rule := asks("decisions:create", "POST", "/decisions", `{"name":"invoice","resource":"invoice"}`, 201)["id"].(string)
	asks("decisions:read", "GET", "/decisions/"+rule, "", 200)
	asks("decision_versions:list", "GET", "/decision_versions?decision_id="+rule, "", 200)
	version := asks("decision_versions:create", "POST", "/decision_versions", `{"decision_id":"`+rule+`","reason":"Owners alone","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},
		"rows":[{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}]}}`, 201)["id"].(string)
	asks("decision_versions:read", "GET", "/decision_versions/"+version, "", 200)
	if len(used) != len(all) {
		t.Errorf("the page names %v, and the work uses %v", all, used)
	}
}

// TestTheTablesOfTheShop prints the tables of the shop when newShop runs this program again for them; it tests nothing.
//
//testhygiene:serial it is the one test of a program of its own, which it ends
func TestTheTablesOfTheShop(t *testing.T) {
	if os.Getenv("Z0_SHOP_DDL") == "" {
		t.Skip("it prints the tables of the shop for the other tests")
	}
	os.Args = []string{os.Args[0], "ddl"}
	z0.Run(shops[os.Getenv("Z0_SHOP_DDL")]) // exits
}

func (s *shop) do(who, method, path, body string, version int) (int, map[string]any) {
	s.t.Helper()
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	if who != "" {
		r.Header.Set("Authorization", "Bearer "+who)
	}
	if body != "" {
		kind := "application/json"
		if method == "PATCH" {
			kind = "application/merge-patch+json"
		}
		r.Header.Set("Content-Type", kind)
	}
	if version > 0 {
		r.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
	}
	w := httptest.NewRecorder()
	s.app.ServeHTTP(w, r)
	var doc map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &doc) // (a 204 has none)
	return w.Code, doc
}

func (s *shop) want(code int, who, method, path, body string, version int) map[string]any {
	s.t.Helper()
	got, doc := s.do(who, method, path, body, version)
	if got != code {
		s.t.Fatalf("%s: %s %s %s: %d %v, want %d", who, method, path, body, got, doc, code)
	}
	return doc
}

// put has the owner save this table as a version of the rule of the resource, made when there is none, and put it in force. The save finds nothing to warn of.
func (s *shop) put(resource string, table json.RawMessage) {
	s.t.Helper()
	items := s.want(200, shopOwner, "GET", "/decisions?resource="+resource, "", 0)["items"].([]any)
	if len(items) == 0 {
		items = append(items, s.want(201, shopOwner, "POST", "/decisions", `{"name":"who-may-use-`+resource+`","resource":"`+resource+`"}`, 0))
	}
	rule := items[0].(map[string]any)
	version := s.want(201, shopOwner, "POST", "/decision_versions", `{"decision_id":"`+rule["id"].(string)+`","table":`+string(table)+`}`, 0)
	// (but that a record may be changed after its step, where that was the answer, and that the edge of a mark may be empty, which its line asks beside the count)
	known := (resource == "invoice" || resource == "paper") && !strings.Contains(string(table), "-stays") || resource == "deed_mark"
	if version["warnings"] != nil && !known {
		s.t.Errorf("the rule of the %s is saved with %v", resource, version["warnings"])
	}
	s.want(200, shopOwner, "POST", "/decisions/"+rule["id"].(string)+"/activate", `{"active_version_id":"`+version["id"].(string)+`"}`, int(rule["version"].(float64)))
}

// page is what the catalogue says of a resource and of what it is a part of, for tablesOf.
func (s *shop) page(resource string) string {
	s.t.Helper()
	of := func(name string) map[string]any {
		return s.want(200, shopOwner, "GET", "/catalogue.json?resource="+name, "", 0)
	}
	page, wholes := of(resource), map[string]any{}
	for _, f := range page["resources"].([]any)[0].(map[string]any)["fields"].([]any) {
		if whole, is := f.(map[string]any)["part"].(string); is {
			wholes[whole] = of(whole)
		}
	}
	b, err := json.Marshal(struct {
		Page   any `json:"page"`
		Wholes any `json:"wholes"`
	}{page, wholes})
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

var shopBodies = map[string]string{"invoice": `{"customer":"Florist","amount":"10.00"}`, "product": `{"name":"Lamp"}`}

// may is what somebody can do with a record that writer made: c make one, r read it, u change it, d delete it, a approve it, s change it once it is approved. Each
// is tried on a record of its own.
func (s *shop) may(who, resource, writer string) string {
	s.t.Helper()
	list, body, change := "/"+resource+"s", shopBodies[resource], `{"name":"Desk"}`
	if resource == "invoice" {
		change = `{"customer":"Bakery"}`
	}
	fresh := func() string { return list + "/" + s.want(201, writer, "POST", list, body, 0)["id"].(string) }
	can := func(letter string, ok int, method, path, body string, version int) string {
		s.t.Helper()
		switch code, doc := s.do(who, method, path, body, version); code {
		case ok:
			return letter
		case 401, 403, 404:
			return ""
		default:
			s.t.Fatalf("%s: %s %s: %d %v", who, method, path, code, doc)
			return ""
		}
	}
	got := can("c", 201, "POST", list, body, 0) + can("r", 200, "GET", fresh(), "", 0) + can("u", 200, "PATCH", fresh(), change, 1) + can("d", 204, "DELETE", fresh(), "", 1)
	if resource != "invoice" {
		return got
	}
	approved, by := fresh(), shopOwner
	if writer == shopOwner { // (whoever wrote it may not be the one who approves it)
		by = "dave"
	}
	got += can("a", 200, "POST", fresh()+"/approve", "{}", 1)
	if code, _ := s.do(by, "POST", approved+"/approve", "{}", 1); code != 200 {
		s.want(200, shopOwner, "POST", approved+"/approve", "{}", 1)
	}
	return got + can("s", 200, "PATCH", approved, change, 2)
}

// TestEachReadyMadeRuleLetsInWhomItSays: each rule in force on a resource with a step and on one with none, tried by the API as the owner, a helper who wrote the
// record, another helper, an AI of each, a program and somebody who has not signed in; and with the people of a list in the place of everybody and of the owner.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestEachReadyMadeRuleLetsInWhomItSays(t *testing.T) {
	needsNode(t)
	s := newShop(t, "shop")
	own := json.RawMessage(`{"template":"owners"}`)
	s.put("member", tablesOf(t, s.page("member"), string(own))[0])
	add := func(name, position string) string {
		return "/members/" + s.want(201, shopOwner, "POST", "/members", `{"account_id":"`+s.ids[name]+`","position":"`+position+`"}`, 0)["id"].(string)
	}
	bobs := add("bob", "helper")
	add("dave", "manager")

	const (
		inList   = `{"resource":"member","edge":"account_id"}`
		managers = `{"resource":"member","edge":"account_id","only":{"field":"position","value":"manager"}}`
	)
	type who map[string]string
	for _, c := range []struct {
		name, choice string
		writer       string // of the records that are tried
		invoice      who    // beside whoever is not named, who may do nothing
		product      who
	}{
		{"owners only", `{"template":"owners"}`, "lan", who{"lan": "cruda", "lan-ai": "crud"}, who{"lan": "crud", "lan-ai": "crud"}},
		{"owners only, changed after the step", `{"template":"owners","answers":{"approve":{"open":true}}}`, "lan", who{"lan": "crudas", "lan-ai": "cruds"}, nil},
		{"each their own", `{"template":"own"}`, "bob", who{"lan": "cruda", "lan-ai": "crud", "bob": "crud", "bob-ai": "crud", "cara": "c", "cara-ai": "c", "dave": "c"},
			who{"lan": "crud", "lan-ai": "crud", "bob": "crud", "bob-ai": "crud", "cara": "c", "cara-ai": "c", "dave": "c"}},
		{"read all, change your own", `{"template":"read-own"}`, "bob", who{"lan": "cruda", "lan-ai": "crud", "bob": "crud", "bob-ai": "crud", "cara": "cr", "cara-ai": "cr", "dave": "cr"},
			who{"lan": "crud", "lan-ai": "crud", "bob": "crud", "bob-ai": "crud", "cara": "cr", "cara-ai": "cr", "dave": "cr"}},
		{"everybody reads, owners write", `{"template":"read"}`, "lan", who{"lan": "cruda", "lan-ai": "crud", "bob": "r", "bob-ai": "r", "cara": "r", "cara-ai": "r", "dave": "r"},
			who{"lan": "crud", "lan-ai": "crud", "bob": "r", "bob-ai": "r", "cara": "r", "cara-ai": "r", "dave": "r"}},
		{"everybody together", `{"template":"together"}`, "bob", who{"lan": "cruda", "lan-ai": "crud", "bob": "cru", "bob-ai": "cru", "cara": "cru", "cara-ai": "cru", "dave": "cru"},
			who{"lan": "crud", "lan-ai": "crud", "bob": "cru", "bob-ai": "cru", "cara": "cru", "cara-ai": "cru", "dave": "cru"}},
		{"everybody together, approved by another", `{"template":"together","answers":{"approve":{"byOthers":true}}}`, "bob",
			who{"lan": "cruda", "lan-ai": "crud", "bob": "cru", "bob-ai": "cru", "cara": "crua", "cara-ai": "cru", "dave": "crua"}, nil},
		{"the owner wrote it, approved by another", `{"template":"together","answers":{"approve":{"byOthers":true}}}`, "lan",
			who{"lan": "crud", "lan-ai": "crud", "bob": "crua", "bob-ai": "cru", "cara": "crua", "cara-ai": "cru", "dave": "crua"}, nil},
		// the list: bob, a helper, and dave, a manager, are in it, and cara is not
		{"each their own, of a list", `{"template":"own","everybody":` + inList + `}`, "bob", who{"lan": "cruda", "lan-ai": "crud", "bob": "crud", "bob-ai": "crud", "dave": "c"},
			who{"lan": "crud", "lan-ai": "crud", "bob": "crud", "bob-ai": "crud", "dave": "c"}},
		{"everybody together, of one kind of a list", `{"template":"together","everybody":` + managers + `}`, "lan", who{"lan": "cruda", "lan-ai": "crud", "dave": "cru"}, who{"lan": "crud", "lan-ai": "crud", "dave": "cru"}},
		{"everybody reads, managers as an owner", `{"template":"read","owners":` + managers + `}`, "lan", who{"lan": "cruda", "lan-ai": "crud", "dave": "cruda", "bob": "r", "bob-ai": "r", "cara": "r", "cara-ai": "r"},
			who{"lan": "crud", "lan-ai": "crud", "dave": "crud", "bob": "r", "bob-ai": "r", "cara": "r", "cara-ai": "r"}},
	} {
		for resource, want := range map[string]who{"invoice": c.invoice, "product": c.product} {
			if want == nil {
				continue
			}
			s.put(resource, tablesOf(t, s.page(resource), c.choice)[0])
			for _, name := range []string{"lan", "lan-ai", "bob", "bob-ai", "cara", "cara-ai", "dave", "robot", ""} {
				if got := s.may(name, resource, c.writer); got != want[name] {
					t.Errorf("%s: %q may %q with a %s of %s, want %q", c.name, name, got, resource, c.writer, want[name])
				}
			}
		}
	}

	// taken out of the list, and in it as what does not count
	s.put("product", tablesOf(t, s.page("product"), `{"template":"together","everybody":`+inList+`}`)[0])
	if got := s.may("bob", "product", "lan"); got != "cru" {
		t.Errorf("bob, who is in the list, may %q", got)
	}
	s.want(204, shopOwner, "DELETE", bobs, "", 1)
	if got := s.may("bob", "product", "lan"); got != "" {
		t.Errorf("bob, who was taken out of the list, may %q", got)
	}
	// nobody lets themselves in, or makes a manager of themselves
	if code, _ := s.do("bob", "POST", "/members", `{"account_id":"`+s.ids["bob"]+`","position":"manager"}`, 0); code != 403 {
		t.Errorf("bob adds himself to the list: %d", code)
	}

	// a record that names nobody shuts nobody else out
	s.put("shift", tablesOf(t, s.page("shift"), string(own))[0])
	s.want(201, shopOwner, "POST", "/shifts", `{"day":"2026-01-05"}`, 0)
	s.want(201, shopOwner, "POST", "/shifts", `{"day":"2026-01-05","account_id":"`+s.ids["cara"]+`"}`, 0)
	s.put("product", tablesOf(t, s.page("product"), `{"template":"together","everybody":{"resource":"shift","edge":"account_id","optional":true}}`)[0])
	if cara, bob := s.may("cara", "product", "lan"), s.may("bob", "product", "lan"); cara != "cru" || bob != "" {
		t.Errorf("of the shifts, cara may %q and bob %q", cara, bob)
	}
}

// TestAStepIsTakenByNoOtherRoad: where only some may take a step, nobody writes the state it leads to with a new record, an edit or a whole new one; and whoever
// may approve what somebody else wrote does not write it in the same request, or in the request before it of one batch.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAStepIsTakenByNoOtherRoad(t *testing.T) {
	needsNode(t)
	s := newShop(t, "papers")
	refused := func(what, who, method, path, body string, version int) {
		t.Helper()
		if code, doc := s.do(who, method, path, body, version); code != 403 && code != 404 { // (404: they may not even read it)
			t.Errorf("%s: %s: %s %s %s: %d %v, want it refused", what, who, method, path, body, code, doc)
		}
	}
	for _, choice := range []string{`{"template":"own"}`, `{"template":"read-own"}`, `{"template":"together"}`, `{"template":"together","answers":{"sign":{"byOthers":true}}}`} {
		s.put("paper", tablesOf(t, s.page("paper"), choice)[0])
		paper := func(status string) string {
			return "/papers/" + s.want(201, "bob", "POST", "/papers", `{"name":"Lease","status":"`+status+`"}`, 0)["id"].(string)
		}
		for _, who := range []string{"bob", "bob-ai", "lan-ai", "lan"} {
			refused(choice, who, "POST", "/papers", `{"name":"Lease","status":"signed"}`, 0)
		}
		draft, sent := paper("draft"), paper("sent")
		refused(choice, "bob", "PATCH", draft, `{"status":"signed"}`, 1)              // no edge of the step: it starts from sent
		refused(choice, "bob", "PUT", draft, `{"name":"Lease","status":"signed"}`, 1) //
		refused(choice, "bob", "PATCH", sent, `{"status":"signed"}`, 1)               // the edge itself, which is the step
		refused(choice, "bob", "PUT", sent, `{"name":"Lease","status":"signed"}`, 1)  //
		refused(choice, "bob", "PATCH", draft, `{"seal":"wax"}`, 1)                   // of a state that may be empty
		refused(choice, "bob", "POST", "/papers", `{"name":"Lease","seal":"wax"}`, 0) //
		s.want(200, "bob", "PATCH", draft, `{"status":"sent","name":"The lease"}`, 1) // a state that no step leads to is a field as any
		s.want(200, "bob", "PATCH", draft, `{"seal":"ink"}`, 2)                       //
		s.want(200, "bob", "PATCH", draft, `{"name":"A lease"}`, 3)                   //
		s.want(200, "lan", "POST", draft+"/sign", `{}`, 4)                            //
		refused(choice, "bob", "PATCH", draft, `{"status":"draft"}`, 5)               //
		s.want(200, "lan", "POST", draft+"/reopen", `{}`, 5)                          // a step back, which decides nothing: a new one has the same state
		s.want(200, "bob", "PATCH", draft, `{"name":"Lease"}`, 6)
	}
	// and where nobody but an owner writes, an AI of hers takes no step by hand either
	for _, choice := range []string{`{"template":"owners"}`, `{"template":"read"}`, `{"template":"read","answers":{"sign":{"open":true},"seal":{"open":true}}}`} {
		s.put("paper", tablesOf(t, s.page("paper"), choice)[0])
		paper := func(status string) string {
			return "/papers/" + s.want(201, "lan-ai", "POST", "/papers", `{"name":"Lease","status":"`+status+`"}`, 0)["id"].(string)
		}
		draft, sent := paper("draft"), paper("sent")
		for _, status := range []string{"draft", "sent"} {
			id := paper(status)
			refused(choice, "lan-ai", "PATCH", id, `{"status":"signed"}`, 1)
			refused(choice, "lan-ai", "PATCH", id, `{"name":"The lease","status":"signed"}`, 1)
			refused(choice, "lan-ai", "PUT", id, `{"name":"Lease","status":"signed"}`, 1)
			refused(choice, "lan-ai", "PATCH", id, `{"seal":"wax"}`, 1)
		}
		refused(choice, "lan-ai", "POST", "/papers", `{"name":"Lease","status":"signed"}`, 0)
		refused(choice, "lan-ai", "POST", "/papers", `{"name":"Lease","seal":"wax"}`, 0)
		refused(choice, "lan-ai", "POST", sent+"/sign", `{}`, 1)
		refused(choice, "lan-ai", "PATCH", sent, `{"status":"draft"}`, 1) // (what reopen writes)
		s.want(200, "lan-ai", "PATCH", draft, `{"name":"The lease","status":"sent"}`, 1)
		s.want(200, "lan", "POST", sent+"/sign", `{}`, 1)
		refused(choice, "lan-ai", "PATCH", sent, `{"status":"draft"}`, 2)
		refused(choice, "lan-ai", "POST", sent+"/reopen", `{}`, 2)
		s.want(200, "lan", "POST", sent+"/reopen", `{}`, 2)
	}
	// what may still be changed after the step is, and by the step alone it came there
	s.put("paper", tablesOf(t, s.page("paper"), `{"template":"own","answers":{"sign":{"open":true}}}`)[0])
	id := "/papers/" + s.want(201, "bob", "POST", "/papers", `{"name":"Lease","status":"sent"}`, 0)["id"].(string)
	s.want(200, "lan", "POST", id+"/sign", `{}`, 1)
	s.want(200, "bob", "PATCH", id, `{"name":"The lease"}`, 2)
	refused("changed after the step", "bob", "PATCH", id, `{"status":"draft"}`, 3) // (reopened by hand)
	refused("changed after the step", "bob", "PATCH", id, `{"status":"sent"}`, 3)  // (from where anybody could go on to where only reopen leads)
	refused("changed after the step", "bob", "PUT", id, `{"name":"Lease"}`, 3)     // (which leaves the state as it is in a new one)
	s.want(200, "bob", "PUT", id, `{"name":"Lease","status":"signed"}`, 3)

	const managers = `{"resource":"member","edge":"account_id","only":{"field":"position","value":"manager"}}`
	s.put("member", tablesOf(t, s.page("member"), `{"template":"owners"}`)[0])
	for name, position := range map[string]string{"cara": "helper", "dave": "manager"} {
		s.want(201, shopOwner, "POST", "/members", `{"account_id":"`+s.ids[name]+`","position":"`+position+`"}`, 0)
	}
	const byOthers = `"answers":{"approve":{"byOthers":true}}`
	for _, choice := range []string{`{"template":"together",` + byOthers + `}`, `{"template":"together","owners":` + managers + `,` + byOthers + `}`, `{"template":"together","everybody":` + managers + `,"owners":` + managers + `,` + byOthers + `}`} {
		s.put("invoice", tablesOf(t, s.page("invoice"), choice)[0])
		invoice := func() string {
			return "/invoices/" + s.want(201, "lan", "POST", "/invoices", shopBodies["invoice"], 0)["id"].(string)
		}
		if strings.Contains(choice, "everybody") {
			invoice = func() string {
				return "/invoices/" + s.want(201, "dave", "POST", "/invoices", shopBodies["invoice"], 0)["id"].(string)
			}
		}
		approver := "dave"
		if strings.Contains(choice, "everybody") {
			approver = shopOwner // (dave wrote it)
		}
		for _, who := range []string{approver, "lan", "dave", "cara", "cara-ai"} {
			id := invoice()
			refused(choice, who, "PATCH", id, `{"amount":"9999.00","status":"approved"}`, 1)
			refused(choice, who, "PUT", id, `{"customer":"Florist","amount":"9999.00","status":"approved"}`, 1)
			code, doc := s.do(who, "POST", "/batch", `{"operations":[{"resource":"invoices","op":"patch","id":"`+strings.TrimPrefix(id, "/invoices/")+`","if_match":1,"body":{"amount":"9999.00"}},
				{"resource":"invoices","op":"approve","id":"`+strings.TrimPrefix(id, "/invoices/")+`","if_match":2}]}`, 0)
			if code != 403 && code != 404 {
				t.Errorf("%s: %s edits and approves in one batch: %d %v", choice, who, code, doc)
			}
			if now := s.want(200, shopOwner, "GET", id, "", 0); now["status"] != "new" || now["amount"] != "10.00" {
				t.Errorf("%s: %s left %v", choice, who, now)
			}
		}
		id := invoice()
		s.want(200, approver, "PATCH", id, `{"status":"approved"}`, 1) // the step alone is the step, by whatever road
	}

	// an application that somebody signed in through is that person; an AI that works for them is not
	id = "/invoices/" + s.want(201, "dave-web", "POST", "/invoices", shopBodies["invoice"], 0)["id"].(string)
	refused("an AI of the owner", "lan-ai", "POST", id+"/approve", `{}`, 1)
	s.want(200, "lan", "POST", id+"/approve", `{}`, 1)
	s.put("invoice", tablesOf(t, s.page("invoice"), `{"template":"own"}`)[0])
	id = "/invoices/" + s.want(201, "bob", "POST", "/invoices", shopBodies["invoice"], 0)["id"].(string)
	refused("an AI of the owner", "lan-ai", "POST", id+"/approve", `{}`, 1)
	s.want(200, "lan-web", "POST", id+"/approve", `{}`, 1)
}

// allTemplates are the five, with the answers that are there from the first.
var allTemplates = []string{`{"template":"owners"}`, `{"template":"own"}`, `{"template":"read-own"}`, `{"template":"read"}`, `{"template":"together"}`}

// TestARecordIsKeptWithItsParts: once a deed is approved, or in any other state that a step leads to, nobody adds a line to it, changes one, takes one away, brings
// one back, moves one in or out, or writes into one by a step that sets no state, under whatever rule of the lines; where that was the answer they still may. The lines of a deed that is not decided, and the
// marks that are of no deed, are as the rule says.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestARecordIsKeptWithItsParts(t *testing.T) {
	needsNode(t)
	s := newShop(t, "deeds")
	for _, choice := range append([]string{`{"template":"together","answers":{"approve":{"byOthers":true},"void":{"byOthers":true}}}`}, allTemplates...) {
		s.put("deed", tablesOf(t, s.page("deed"), choice)[0]) // (states in any letters: each of them is saved, without a warning)
	}
	id := func(who, path, body string) string {
		t.Helper()
		return s.want(201, who, "POST", path, body, 0)["id"].(string)
	}
	version := func(path string) int {
		return int(s.want(200, "lan", "GET", path, "", 0)["version"].(float64))
	}
	const step = "approve"
	for _, choice := range allTemplates {
		who := "bob"
		if strings.Contains(choice, "owners") || strings.Contains(choice, `"read"`) {
			who = "lan" // (who alone may write a line)
		}
		s.put("deed_line", tablesOf(t, s.page("deed_line"), choice)[0])
		s.put("deed_mark", tablesOf(t, s.page("deed_mark"), choice)[0])
		for _, way := range []string{"approve", "void", "wait"} {
			deed, other := id("lan", "/deeds", `{"name":"Lease"}`), id("lan", "/deeds", `{"name":"Another"}`)
			line := func(of string) string {
				return "/deed_lines/" + id(who, "/deed_lines", `{"deed_id":"`+of+`","amount":"900.00"}`)
			}
			kept, gone, away, goes := line(deed), line(deed), line(other), line(deed)
			s.want(200, "lan", "POST", goes+"/grant", `{"credit":"5.00"}`, 1)
			s.want(204, "lan", "DELETE", gone, "", 1)
			s.want(200, who, "PATCH", kept, `{"amount":"901.00"}`, 1)
			s.want(200, "lan", "POST", "/deeds/"+deed+"/"+way, `{}`, version("/deeds/"+deed))
			for _, by := range []string{who, "lan", "lan-ai"} {
				for _, try := range []struct {
					method, path, body string
					version            int
				}{
					{"PATCH", kept, `{"amount":"1.00"}`, 2}, {"PUT", kept, `{"deed_id":"` + deed + `","amount":"1.00"}`, 2}, {"DELETE", kept, "", 2},
					{"POST", "/deed_lines", `{"deed_id":"` + deed + `","amount":"5000.00"}`, 0}, {"POST", gone + "/restore", "", 2},
					{"PATCH", kept, `{"deed_id":"` + other + `"}`, 2}, {"PATCH", away, `{"deed_id":"` + deed + `"}`, 1},
					{"POST", kept + "/grant", `{"credit":"500.00"}`, 2},
				} {
					if code, doc := s.do(by, try.method, try.path, try.body, try.version); code != 403 || doc["row"] != "the-deed-is-decided" && (doc["row"] != "default" || by != "bob" || try.path != gone+"/restore") { // (bob may bring none back in any case under "together")
						t.Errorf("%s, after %s: %s: %s %s %s: %d %v", choice, way, by, try.method, try.path, try.body, code, doc)
					}
				}
			}
			if code, doc := s.do("lan", "POST", "/batch", `{"operations":[{"resource":"deed_lines","op":"grant","id":"`+strings.TrimPrefix(kept, "/deed_lines/")+`","if_match":2,"body":{"credit":"500.00"}}]}`, 0); code != 403 {
				t.Errorf("%s, after %s: a grant in a batch: %d %v", choice, way, code, doc)
			}
			if code, doc := s.do("lan", "PATCH", goes, `{"state":"sent","sent_on":"2027-01-02","amount":"1.00"}`, 2); code != 403 || doc["row"] != "the-deed-is-decided" {
				t.Errorf("%s, after %s: an amount that goes with the step: %d %v", choice, way, code, doc)
			}
			s.want(200, "lan", "POST", goes+"/send", `{"sent_on":"2027-01-02"}`, 2) // (a stage of its own life, with its day)
			s.want(200, who, "PATCH", away, `{"amount":"1.00"}`, 1)
			// a mark of that deed is kept too, and one of none is a record as any
			if code, _ := s.do(who, "POST", "/deed_marks", `{"deed_id":"`+deed+`","word":"x"}`, 0); code != 403 {
				t.Errorf("%s, after %s: a mark on the deed: %d", choice, way, code)
			}
			mark := "/deed_marks/" + id(who, "/deed_marks", `{"word":"free"}`)
			s.want(200, who, "PATCH", mark, `{"word":"still"}`, 1)
			if way != step {
				s.want(200, "lan", "POST", "/deeds/"+deed+"/reopen", `{}`, version("/deeds/"+deed))
				s.want(200, who, "PATCH", kept, `{"amount":"2.00"}`, 2) // (a step back, and it is no longer decided)
			}
		}
	}
	// the answer that a line may still be changed
	s.put("deed_line", tablesOf(t, s.page("deed_line"), `{"template":"together","openParts":["deed_id"]}`)[0])
	deed := id("lan", "/deeds", `{"name":"Lease"}`)
	line := "/deed_lines/" + id("bob", "/deed_lines", `{"deed_id":"`+deed+`","amount":"900.00"}`)
	s.want(200, "lan", "POST", "/deeds/"+deed+"/approve", `{}`, version("/deeds/"+deed))
	s.want(200, "bob", "PATCH", line, `{"amount":"1.00"}`, 1)
}

// TestAStepWithAnInputAndWhatWasDeleted: a step takes its input with it, by its route and by an edit, and nothing beside; one that sets no state is an edit, and is
// refused with the others; two steps on one field and a step back
// that is a strict one lead where they lead; and what a page of a choice says of deleted records is so.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAStepWithAnInputAndWhatWasDeleted(t *testing.T) {
	needsNode(t)
	s := newShop(t, "deeds")
	s.put("deed", tablesOf(t, s.page("deed"), `{"template":"together","answers":{"approve":{"byOthers":true}}}`)[0])
	deed := func(who string) string {
		return "/deeds/" + s.want(201, who, "POST", "/deeds", `{"name":"Lease"}`, 0)["id"].(string)
	}
	id := deed("bob")
	s.want(403, "bob", "POST", id+"/approve", `{"why":"mine"}`, 1)
	s.want(403, "cara", "PATCH", id, `{"status":"Approved","name":"Another"}`, 1)
	s.want(200, "cara", "POST", id+"/approve", `{"why":"it is right"}`, 1)
	for _, body := range []string{`{"name":"Another"}`, `{"reason":"x"}`, `{"scan":null,"name":"x"}`, `{"status":"New"}`, `{"status":"Void"}`} {
		if code, doc := s.do("bob", "PATCH", id, body, 2); code != 403 {
			t.Errorf("bob changes an approved deed, %s: %d %v", body, code, doc)
		}
	}
	for _, by := range []string{"lan", "bob"} { // (the strict amount that only this step writes)
		if code, doc := s.do(by, "POST", id+"/grant", `{"credit":"500.00"}`, 2); code != 403 || doc["row"] != "approved-stays" {
			t.Errorf("%s grants a credit to an approved deed: %d %v", by, code, doc)
		}
	}
	another := deed("bob")
	s.want(200, "lan", "POST", another+"/grant", `{"credit":"500.00"}`, 1)
	s.want(403, "bob", "POST", id+"/void", `{}`, 2)
	s.want(403, "lan", "PATCH", id, `{"status":"Void","why":"a mistake","name":"Another"}`, 2)
	s.want(200, "lan", "POST", id+"/void", `{"why":"a mistake"}`, 2)
	s.want(403, "lan-ai", "POST", id+"/reopen", `{}`, 3)
	s.want(200, "lan", "POST", id+"/reopen", `{}`, 3)
	s.want(200, "bob", "PATCH", id, `{"name":"Another"}`, 4)

	for choice, sees := range map[string]bool{`{"template":"own"}`: false, `{"template":"read-own"}`: true, `{"template":"read"}`: true, `{"template":"together"}`: true} {
		s.put("product", tablesOf(t, s.page("product"), `{"template":"together"}`)[0])
		lamp := func(who string) string {
			id := "/products/" + s.want(201, who, "POST", "/products", shopBodies["product"], 0)["id"].(string)
			s.want(204, "lan", "DELETE", id, "", 1)
			return strings.TrimPrefix(id, "/products/")
		}
		lans, bobs := lamp("lan"), lamp("bob")
		s.put("product", tablesOf(t, s.page("product"), choice)[0])
		items, _ := s.want(200, "bob", "GET", "/products?include_deleted=true&id_in="+lans, "", 0)["items"].([]any)
		if len(items) == 1 != sees {
			t.Errorf("%s: bob sees %d deleted products of the owner", choice, len(items))
		}
		back, _ := s.do("bob", "POST", "/products/"+bobs+"/restore", "", 2)
		if (back == 200) != strings.Contains(choice, "own") {
			t.Errorf("%s: bob brings back what the owner deleted of his: %d", choice, back)
		}
	}
}

// configOf is the config of the page that somebody gets at an address.
func (s *shop) configOf(who, path string) map[string]json.RawMessage {
	s.t.Helper()
	r := httptest.NewRequest("GET", "http://localhost"+path, nil)
	r.Header.Set("Cookie", "__Host-z0_session="+who)
	for k, v := range navigation {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.app.ServeHTTP(w, r)
	m := configIn.FindSubmatch(w.Body.Bytes())
	var doc map[string]json.RawMessage
	if m == nil || json.Unmarshal(m[1], &doc) != nil {
		s.t.Fatalf("GET %s as %s: %d", path, who, w.Code)
	}
	return doc
}

// TestTheRulesOfThePagesAreThoseOfTheScreen: the rule that docs/start.md shows as JSON is the one the screen makes of the answers the page names, to the letter,
// and so is the one by which the tests of what z0 init makes open its invoices.
//
//testhygiene:serial newShop sets Z0_OWNER, the environment of the process
func TestTheRulesOfThePagesAreThoseOfTheScreen(t *testing.T) {
	needsNode(t)
	page, err := os.ReadFile("../../docs/start.md")
	if err != nil {
		t.Fatal(err)
	}
	_, shown, found := strings.Cut(string(page), "```json\n{\"hit\"")
	shown, _, ended := strings.Cut(shown, "\n```")
	for _, answer := range []string{"**Each their own**", "Pick **Everybody together**", "For \"Who may approve?\" tick\n**Somebody who did not write it**"} {
		if !strings.Contains(string(page), answer) {
			t.Errorf("docs/start.md does not say %q any more", answer)
		}
	}
	if !found || !ended {
		t.Fatal("docs/start.md shows no rule")
	}
	init, err := os.ReadFile("../../cmd/z0/testdata/each-their-own.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ choice, table string }{
		"init":  {`{"template":"own"}`, string(init)},
		"start": {`{"template":"together","answers":{"approve":{"byOthers":true}}}`, `{"hit"` + shown},
	} {
		s := newShop(t, name)
		var want, got any
		if err := errors.Join(json.Unmarshal(tablesOf(t, s.page("invoice"), c.choice)[0], &want), json.Unmarshal([]byte(c.table), &got)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			b, _ := json.Marshal(want)
			t.Errorf("%s: the screen makes\n%s\nand the page has\n%s", name, b, c.table)
		}
		s.put("invoice", json.RawMessage(c.table))
	}
}

// TestWhatIsNotOpenYetIsSaidToWhoeverMayOpenIt: a resource with no rule in force is in the menu of the owner, and is said to be closed; nobody else's page names
// it. A rule in force that lets the owner do nothing is no closed one.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestWhatIsNotOpenYetIsSaidToWhoeverMayOpenIt(t *testing.T) {
	s := newShop(t, "shop")
	named := func(who string) (closed []string, menu string) {
		doc := s.configOf(who, "/app/invoices")
		var of map[string]struct{ Path string }
		if doc["closed"] != nil {
			if err := json.Unmarshal(doc["closed"], &of); err != nil {
				t.Fatal(err)
			}
		}
		for name, link := range of {
			if link.Path != "/"+name+"s" {
				t.Errorf("the path of %s is %q", name, link.Path)
			}
			closed = append(closed, name)
		}
		slices.Sort(closed)
		var shut map[string]json.RawMessage
		if doc["shut"] != nil {
			if err := json.Unmarshal(doc["shut"], &shut); err != nil {
				t.Fatal(err)
			}
		}
		for name := range shut {
			closed = append(closed, "shut "+name)
		}
		return closed, string(bytes.Join([][]byte{doc["menus"], doc["resources"], doc["lists"]}, []byte(" ")))
	}
	all := []string{"invoice", "member", "product", "shift"}
	if closed, menu := named(shopOwner); !slices.Equal(closed, all) || !strings.Contains(menu, `"path":"/invoices"`) {
		t.Errorf("the page of the owner says that %q are closed, and its menu is %s", closed, menu)
	}
	for _, who := range []string{"bob", "bob-ai", "robot"} {
		if closed, menu := named(who); closed != nil || strings.Contains(menu, "invoices") || strings.Contains(menu, "members") {
			t.Errorf("the page of %s names what is closed: %q %s", who, closed, menu)
		}
	}
	silent := func(rows string) json.RawMessage {
		return json.RawMessage(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + rows + `]}`)
	}
	s.put("invoice", silent(`{"key":"cara","when":{"all":[{"field":"$actor.id","in":["`+s.ids["cara"]+`"]},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`))
	if closed, menu := named(shopOwner); !slices.Equal(closed, append(slices.Clone(all[1:]), "shut invoice")) || strings.Contains(menu, `"path":"/invoices"`) {
		t.Errorf("with a rule that lets the owner do nothing, her page says that %q are closed, and its menu is %s", closed, menu)
	}
	if closed, menu := named("cara"); closed != nil || !strings.Contains(menu, `"path":"/invoices"`) {
		t.Errorf("cara, whom the rule lets in, has %q closed and the menu %s", closed, menu)
	}

	// a release that takes away a field which a rule reads: the app cannot judge by it, and says to nobody but whoever may mend it that there is a rule
	s = newShop(t, "gadgets")
	s.put("gadget", silent(`{"key":"red","when":{"all":[{"field":"$request.action","in":["get","list","create"]},{"field":"colour","eq":"red"}]},"then":{"effect":"allow"}}`))
	s.app.Close()
	s.start(append(slices.Clone(shopSchemas), gadgetNow()))
	if code, doc := s.do(shopOwner, "GET", "/gadgets", "", 0); code != 403 || doc["decision"] != nil {
		t.Fatalf("a rule that cannot be judged by: %d %v", code, doc)
	}
	if closed, _ := named(shopOwner); !slices.Contains(closed, "shut gadget") {
		t.Errorf("the page of the owner says %q of a rule that does not work", closed)
	}
	if closed, _ := named("bob"); closed != nil {
		t.Errorf("the page of bob says %q of a rule that does not work", closed)
	}
	var user struct{ Kind string }
	for who, kind := range map[string]string{shopOwner: "person", "bob-ai": "agent", "stranger": "unknown"} {
		if err := json.Unmarshal(s.configOf(who, "/app")["user"], &user); err != nil || user.Kind != kind {
			t.Errorf("the page of %s says that they are %q, want %q", who, user.Kind, kind)
		}
	}
}

// TestARuleIsChosenInABrowser takes the owner through her first day with a browser (web/e2e/choose.spec.ts, Playwright): she is told that nobody may use the invoices,
// chooses a rule, reads it, puts it in force and makes one, and a helper sees what is his; on a desk and on a phone, each with a shop of its own. `bin/check --web-e2e`
// sets Z0_WEB_E2E, and any other run of this package skips it. A run is of one browser: Chromium, or WebKit with Z0_WEB_BROWSER=webkit. Z0_UI_PICTURES=<folder> takes the
// pictures of the screens into that folder instead.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestARuleIsChosenInABrowser(t *testing.T) {
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	project, windows := "choose", []string{"1440x900", "390x844"}
	switch {
	case os.Getenv("Z0_UI_PICTURES") != "":
		project, windows = "choose-pictures", []string{"1440x900"} // (each picture is of both)
	case os.Getenv("Z0_WEB_BROWSER") == "webkit":
		project = "choose-webkit"
	}
	for _, window := range windows {
		srv := httptest.NewTLSServer(newShop(t, "deeds").app)
		cmd := exec.CommandContext(t.Context(), "pnpm", "exec", "playwright", "test", "--project="+project)
		cmd.Dir = "web"
		cmd.Env = append(os.Environ(), "Z0_E2E_URL="+srv.URL, "Z0_E2E_WINDOW="+window)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		err := cmd.Run()
		srv.Close()
		if err != nil {
			t.Fatalf("the browser tests, %s: %v", window, err)
		}
	}
}
