package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// webDir is the web package of contrib/ui: its browser tests are in e2e/.
const webDir = "../../contrib/ui/web"

// claim is a resource of the browser tests alone, what a customer claims for a product: it has the kinds of field that the resources of the example have
// not, so that each input of a form is used against the service. Nobody gives it an icon, so the menu has an entry with none among those that have one.
type claim struct{ z0.Schema }

func (claim) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(20).Unique().Title().Filter().Search(),
		z0.Enum("reason").Values("damaged", "missing", "late", "other"),
		z0.Enum("heard_by").Values("phone", "mail").Optional().Filter(),
		z0.Bool("urgent").Optional(),
		z0.Bool("insured").Default(false),
		z0.Int("parcels").Min(1).Max(99).Default(1),
		z0.Decimal("amount", 10, 2).Min(0).Label("Amount claimed").Comment("Without tax."),
		z0.Date("bought_on").Optional(),
		z0.Time("found_at").Optional(),
		z0.Text("story").Optional().MaxLen(4000),
		z0.JSON("parts").Optional(),
		z0.File("photo").Accept("image/png", "image/jpeg").MaxSize(1 << 20).Optional(),
		z0.String("pin").Secret().Optional().Comment("The word the customer gives on the phone."),
		z0.String("shop").Immutable().MaxLen(40),
	}
}

func (claim) Edges() []z0.Edge { return []z0.Edge{z0.To("product", schema.Product{}).Optional()} }

// claimRules lets whoever made a claim do anything with it.
const claimRules = `[{"name":"claims","resource":"claim","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},
	"rows":[{"key":"own","then":{"effect":"allow"},"when":{"field":"created_by","eq":{"ref":"$actor.id"}}}]}}]`

// ownSchemas are the resources a person works with here, the first part of the menu.
var ownSchemas = append(slices.Clone(schema.All), claim{})

// webSchemas are the resources of this app and the two of the theme, which the menu puts with the system's.
var webSchemas = append(slices.Clone(ownSchemas), ui.UITheme{}, ui.UIAppearance{})

// testers are who signs in, by the name the login takes. alice wrote every record the app begins with and may change the theme and the policy, and bob paid
// her orders. carol may read orders, their number and status alone, and has no customer of her own. dave holds no scope of a list. lan has the scopes of alice
// and no record: a browser test makes the ones it changes as her, and nobody else reads them.
var testers = map[string]z0.Principal{
	"lan":   {Kind: z0.KindPerson, Claims: map[string]any{"name": "Trần Thị Lan", "email": "lan@example.com"}},
	"alice": {Kind: z0.KindPerson, Claims: map[string]any{"name": "Ngô Thị Bích Phương", "email": "phuong@example.com"}},
	"bob":   {Kind: z0.KindPerson},
	"carol": {Kind: z0.KindPerson, Claims: map[string]any{"name": "Carol Díaz", "email": "carol@example.com"},
		Scopes: []string{"orders:list", "orders:read", "customers:list", "customers:read"}},
	"dave": {Kind: z0.KindPerson, Claims: map[string]any{"email": "dave@example.com"}, Scopes: []string{"orders:pay"}},
}

func webVerify(_ context.Context, token string) (z0.Principal, error) {
	p, ok := testers[token]
	if !ok {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	p.Actor, p.Audience = token, []string{aud}
	if p.Scopes == nil {
		scopes, err := z0.Scopes(webSchemas)
		if err != nil {
			return z0.Principal{}, err
		}
		p.Scopes = append(scopes, ui.Scope)
	}
	return p, nil
}

// webApp serves the application with its screens and the resource claim over TLS, on a database of its own with records a person would believe, and gives its
// address. Its login is the trial's, for the testers.
func webApp(t *testing.T) string {
	t.Helper()
	ddl := exec.Command(os.Args[0], "ddl")
	ddl.Env = append(os.Environ(), "ORDERS_DDL=web")
	tables, err := ddl.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, string(tables)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	pages, err := screens(ownSchemas, z0.Session{Cookie: cookie, Verify: webVerify, Login: "/login"}, ui.WithThemes())
	if err != nil {
		t.Fatal(err)
	}
	var who []person
	for id := range testers {
		who = append(who, person{ID: id})
	}
	app, err := z0.New(ownSchemas, pages, loginRoutes(who), z0.WithPool(pool), z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)), z0.WithAuth(aud, webVerify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	for _, rules := range [][]byte{uiRules(t), []byte(claimRules)} {
		if err := ownertest.PutInForce(app, ownertest.Bearer("alice"), rules); err != nil {
			t.Fatal(err)
		}
	}
	fill(t, app)
	srv := httptest.NewTLSServer(app)
	t.Cleanup(srv.Close)
	return srv.URL
}

// The words of the records: names of the length and the letters that a table meets, the first of them 60 characters long.
var (
	companies = []string{
		"Công ty Trách nhiệm hữu hạn Thương mại và Dịch vụ Ánh Dương", "Müller & Söhne Großhandelsgesellschaft für Bürobedarf mbH", "Acme",
		"Société coopérative des maraîchers de Saint-Étienne", "Żółta Łódź Spółka z ograniczoną odpowiedzialnością", "Northwind Traders", "Fabrikam",
		"İstanbul Çağdaş Tasarım Anonim Şirketi", "Ångström Mätteknik", "Contoso Pharmaceuticals", "Panadería Señor Muñoz e Hijos", "Ðà Nẵng Coffee Roasters",
	}
	goods = []string{"Oak desk, 160 cm", "Office chair with lumbar support", "Desk lamp", "Monitor arm for two screens of up to 32 inches each", "Whiteboard", "Filing cabinet", "Standing mat", "Notebook, A5, dotted"}
)

// fill makes the records through the API: 12 customers, 8 products and 200 orders of alice's, some of them paid by bob and some shipped; the newest is new.
// website and domain are left empty in most, as people leave them.
func fill(t *testing.T, app http.Handler) {
	t.Helper()
	as := func(who, path string, body map[string]any, version ...int) (id string) {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "http://localhost"+path, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+who)
		r.Header.Set("Content-Type", "application/json")
		for _, v := range version {
			r.Header.Set("If-Match", fmt.Sprintf(`"%d"`, v))
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		var rec struct{ ID string }
		if w.Code >= 300 || json.Unmarshal(w.Body.Bytes(), &rec) != nil {
			t.Fatalf("%s: POST %s: %d %s", who, path, w.Code, w.Body)
		}
		return rec.ID
	}
	customers := make([]string, len(companies))
	for i, name := range companies {
		customers[i] = as("alice", "/customers", map[string]any{"name": name, "email": fmt.Sprintf("orders%d@example.com", i+1)})
	}
	for i, title := range goods {
		as("alice", "/products", map[string]any{"sku": fmt.Sprintf("NW-%04d", 1010+i*7), "title": title, "price": 1290 + i*i*730, "in_stock": i%3 != 0})
	}
	for i := range 200 {
		order := map[string]any{
			"number": fmt.Sprintf("SO-2026-%04d", i+1), "customer_id": customers[(i*7)%len(customers)], "total": 4200 + (i*7919)%98000,
			"placed_at": fmt.Sprintf("2026-%02d-%02dT%02d:%02d:00Z", 7+i/40, 1+i%28, 8+i%10, (i*13)%60), "contact": fmt.Sprintf("orders%d@example.com", (i*7)%len(customers)+1),
		}
		if i%9 == 0 {
			order["phone"] = "+84912345678"
			order["website"] = "https://example.com/orders"
		}
		id := as("alice", "/orders", order)
		if i%3 == 0 || i == 199 {
			continue
		}
		as("bob", "/orders/"+id+"/pay", map[string]any{}, 1)
		if i%3 == 1 {
			as("alice", "/orders/"+id+"/ship", map[string]any{}, 2)
		}
	}
}

// TestTheAppInABrowser runs the browser tests of contrib/ui (contrib/ui/web/e2e, Playwright) against this app and the resource claim: `bin/check --web-e2e`
// sets Z0_WEB_E2E, and any other run of this package skips it. A run is of one browser, on an app of its own: Chromium, with the tests of the theme after the
// others, or WebKit with Z0_WEB_BROWSER=webkit. Z0_UI_PICTURES=<folder> takes the pictures of the screens into that folder instead.
func TestTheAppInABrowser(t *testing.T) {
	t.Parallel()
	inABrowser(t, func(t *testing.T) []string { return []string{"Z0_E2E_URL=" + webApp(t)} }, "pictures", "webkit", "chromium", "theme")
}

// TestTheExampleInABrowser uses the example (contrib/ui/web/e2e/orders.spec.ts) as README.md starts it, closed, where Alice chooses who may do what by the steps of
// the README; and once Alice has put the rules of these tests in force: she, Bob and her AI come in by the login page, and Bob rejects what the AI asks for. It is run as TestTheAppInABrowser is; the pictures it takes are those of the README of z0.
func TestTheExampleInABrowser(t *testing.T) {
	t.Parallel()
	inABrowser(t, func(t *testing.T) []string {
		closed, err := trialApp(database(t), "1")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(closed.Close)
		var env []string
		for name, app := range map[string]*z0.App{"Z0_E2E_URL": newTrial(t, "1").app, "Z0_E2E_CLOSED_URL": closed} {
			srv := httptest.NewTLSServer(app)
			t.Cleanup(srv.Close)
			env = append(env, name+"="+srv.URL)
		}
		return env
	}, "readme-pictures", "orders-webkit", "orders")
}

// TestWhatIsOfferedForALineIsSaved: whatever the page offers for a line of a rule is taken by the save, for each resource of the example
// (contrib/ui/web/e2e/offered.test.ts and counted.test.ts, vitest). It needs no browser, but the packages of web, so `bin/check --web-e2e` runs it.
func TestWhatIsOfferedForALineIsSaved(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("it needs the packages of web: it runs under bin/check --web-e2e")
	}
	srv := httptest.NewServer(newTrial(t, "1").app)
	defer srv.Close()
	cmd := exec.CommandContext(t.Context(), "pnpm", "exec", "vitest", "run", "--no-file-parallelism", "e2e/offered.test.ts", "e2e/counted.test.ts")
	cmd.Dir = webDir
	cmd.Env = append(os.Environ(), "Z0_E2E_URL="+srv.URL, "Z0_E2E_TOKEN=alice")
	cmd.Stdout, cmd.Stderr = io.Writer(os.Stdout), os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

// inABrowser runs one of the Playwright projects pictures, webkit and chromium, the last of which may be several, on the addresses app gives as
// variables of the environment.
func inABrowser(t *testing.T, app func(*testing.T) []string, pictures, webkit string, chromium ...string) {
	t.Helper()
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	projects := chromium
	switch {
	case os.Getenv("Z0_UI_PICTURES") != "":
		projects = []string{pictures}
	case os.Getenv("Z0_WEB_BROWSER") == "webkit":
		projects = []string{webkit}
	}
	args := []string{"exec", "playwright", "test"}
	for _, p := range projects {
		args = append(args, "--project="+p)
	}
	if only := os.Getenv("Z0_WEB_E2E"); only != "1" { // a part of the title of the tests to run, for the one who writes them
		args = append(args, "--grep", only)
	}
	cmd := exec.CommandContext(t.Context(), "pnpm", args...)
	cmd.Dir = webDir
	cmd.Env = append(os.Environ(), app(t)...)
	cmd.Stdout, cmd.Stderr = io.Writer(os.Stdout), os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the browser tests: %v", err)
	}
}
