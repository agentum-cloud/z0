// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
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

const shopOwner = "lan"

// shop is the application, with the pages at /app, and the accounts of its helpers by their names.
type shop struct {
	t   *testing.T
	app *z0.App
	mu  sync.Mutex
	ids map[string]string
}

// verify knows the owner, her helpers by the ids of their accounts, an AI of each ("bob-ai"), a program that is nobody's, and somebody of whom nothing is known.
func (s *shop) verify(_ context.Context, token string) (z0.Principal, error) {
	name, _, ai := strings.Cut(token, "-ai")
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
	case ai:
		p.Kind, p.Via = z0.KindAgent, "an-ai"
	}
	return p, nil
}

func newShop(t *testing.T) *shop {
	t.Helper()
	t.Setenv("Z0_OWNER", shopOwner) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	ddl := exec.Command(os.Args[0], "-test.run=^TestTheTablesOfTheShop$")
	ddl.Env = append(os.Environ(), "Z0_SHOP_DDL=1")
	tables, err := ddl.Output()
	if err != nil {
		t.Fatalf("ddl: %v\n%s", err, tables)
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, string(tables)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := &shop{t: t, ids: map[string]string{shopOwner: shopOwner}}
	u, err := ui.New(shopSchemas, ui.WithName("Shop"), ui.WithSystem(Account{}), ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: s.verify, Login: "/login"}))
	if err != nil {
		t.Fatal(err)
	}
	const people = `[{"name":"accounts","resource":"account","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[
		{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}},
		{"key":"everybody-reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]}}]`
	login := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // (for a browser: the name is the sign-in)
		http.SetCookie(w, &http.Cookie{Name: "__Host-z0_session", Value: r.URL.Query().Get("as"), Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		w.Header().Set("Location", r.URL.Query().Get("return"))
		w.WriteHeader(http.StatusSeeOther)
	})
	s.app, err = z0.New(shopSchemas, u.Plugin(), z0.WithPool(pool), z0.WithSeed([]byte(people)), z0.WithAuth(aud, s.verify, "https://idp.test"), withPublic(login, "/login"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.app.Close)
	for _, name := range []string{"bob", "cara", "dave"} {
		id := s.want(201, shopOwner, "POST", "/accounts", `{"name":"`+strings.ToUpper(name[:1])+name[1:]+`"}`, 0)["id"].(string)
		s.mu.Lock()
		s.ids[name] = id
		s.mu.Unlock()
	}
	return s
}

// TestTheTablesOfTheShop prints the tables of the shop when newShop runs this program again for them; it tests nothing.
//
//testhygiene:serial it is the one test of a program of its own, which it ends
func TestTheTablesOfTheShop(t *testing.T) {
	if os.Getenv("Z0_SHOP_DDL") == "" {
		t.Skip("it prints the tables of the shop for the other tests")
	}
	os.Args = []string{os.Args[0], "ddl"}
	z0.Run(shopSchemas) // exits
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
	if version["warnings"] != nil && strings.Contains(string(table), "approved-stays") == (resource == "invoice") { // (but that an approved one may be changed, where that was the answer)
		s.t.Errorf("the rule of the %s is saved with %v", resource, version["warnings"])
	}
	s.want(200, shopOwner, "POST", "/decisions/"+rule["id"].(string)+"/activate", `{"active_version_id":"`+version["id"].(string)+`"}`, int(rule["version"].(float64)))
}

func (s *shop) page(resource string) json.RawMessage {
	s.t.Helper()
	b, err := json.Marshal(s.want(200, shopOwner, "GET", "/catalogue.json?resource="+resource, "", 0))
	if err != nil {
		s.t.Fatal(err)
	}
	return b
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
	s := newShop(t)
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

// TestWhatIsNotOpenYetIsSaidToWhoeverMayOpenIt: a resource with no rule in force is in the menu of the owner, and is said to be closed; nobody else's page names
// it. A rule in force that lets the owner do nothing is no closed one.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestWhatIsNotOpenYetIsSaidToWhoeverMayOpenIt(t *testing.T) {
	s := newShop(t)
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
	if closed, menu := named(shopOwner); !slices.Equal(closed, all[1:]) || strings.Contains(menu, `"path":"/invoices"`) {
		t.Errorf("with a rule that lets the owner do nothing, her page says that %q are closed, and its menu is %s", closed, menu)
	}
	if closed, menu := named("cara"); closed != nil || !strings.Contains(menu, `"path":"/invoices"`) {
		t.Errorf("cara, whom the rule lets in, has %q closed and the menu %s", closed, menu)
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
		srv := httptest.NewTLSServer(newShop(t).app)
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
