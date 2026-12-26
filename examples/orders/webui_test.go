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
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
	"github.com/agentum-cloud/z0/pgtest"
)

// webDir is the web package of contrib/ui: its browser tests are in e2e/.
const webDir = "../../contrib/ui/web"

// claim is a resource of the browser tests alone, what a customer claims for a product: it has the kinds of field that the resources of the example have
// not, so that each input of a form is used against the service.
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

// claimSeed lets whoever made a claim do anything with it.
const claimSeed = `[{"name":"claims","resource":"claim","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},
	"rows":[{"key":"own","then":{"effect":"allow"},"when":{"field":"created_by","eq":{"ref":"$actor.id"}}}]}}]`

// ownSchemas are the resources a person works with here, the first part of the menu.
var ownSchemas = append(slices.Clone(schema.All), claim{})

// webSchemas are the resources of this app and the two of the theme, which the menu puts with the system's.
var webSchemas = append(slices.Clone(ownSchemas), ui.UITheme{}, ui.UIAppearance{})

// people are who signs in, by the name the test's login takes. alice owns every record and may change the theme and the policy. carol may read orders,
// their number and status alone, and has no customer of her own. dave holds no scope of a list. lan has the scopes of alice and no record: a browser
// test makes the ones it changes as her, and nobody else reads them.
var people = map[string]z0.Principal{
	"lan":   {Kind: z0.KindPerson, Claims: map[string]any{"name": "Trần Thị Lan", "email": "lan@example.com"}},
	"alice": {Kind: z0.KindPerson, Claims: map[string]any{"name": "Ngô Thị Bích Phương", "email": "phuong@example.com"}},
	"carol": {Kind: z0.KindPerson, Claims: map[string]any{"name": "Carol Díaz", "email": "carol@example.com"},
		Scopes: []string{"orders:list", "orders:read", "customers:list", "customers:read"}},
	"dave": {Kind: z0.KindPerson, Claims: map[string]any{"email": "dave@example.com"}, Scopes: []string{"orders:pay"}},
}

func webVerify(_ context.Context, token string) (z0.Principal, error) {
	p, ok := people[token]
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

// webLogin is the session of the test: /login?as=alice signs in with no question asked, and /end_session signs out. It is a test's, never an
// application's: whoever asks is let in.
func webLogin() z0.Option {
	cookie := func(w http.ResponseWriter, value string, age int) {
		http.SetCookie(w, &http.Cookie{Name: "__Host-z0_session", Value: value, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	page := func(w http.ResponseWriter, title string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><title>%s</title><h1>%s</h1>`, title, title)
	}
	login := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, back := r.URL.Query().Get("as"), r.URL.Query().Get("return")
		if _, ok := people[who]; !ok {
			page(w, "Sign in")
			return
		}
		cookie(w, who, 3600)
		if !strings.HasPrefix(back, "/app") {
			back = "/app"
		}
		http.Redirect(w, r, back, http.StatusSeeOther)
	})
	logout := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { cookie(w, "", -1); page(w, "Signed out") })
	_, o := z0.WithPlugin(z0.Plugin{Name: "test_login", Routes: []z0.Route{
		{Method: http.MethodGet, Path: "/login", ID: "get_login", Public: true, Handler: login},
		{Method: http.MethodGet, Path: "/end_session", ID: "get_end_session", Public: true, Handler: logout},
	}})
	return o
}

// webApp serves this app with the pages of contrib/ui over TLS, on a database of its own with records a person would believe, and gives its address.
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
	u, err := ui.New(ownSchemas, ui.WithName("Northwind Orders"), ui.WithLogout("/end_session"),
		ui.Resource("order", ui.Icon("shopping-cart"), ui.Tones("status", map[string]string{"new": "info", "paid": "success", "shipped": "success", "cancelled": "danger", "returned": "warning"})),
		ui.Resource("customer", ui.Icon("users")), ui.Resource("product", ui.Icon("package")), ui.Resource("claim", ui.Icon("shield-alert")),
		ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: webVerify, Login: "/login"}))
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(webSchemas, u.Plugin(), webLogin(), z0.WithPool(pool), z0.WithSeed(uiSeed(t)), z0.WithSeed([]byte(claimSeed)), z0.WithSeed(ui.Seed()),
		z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)), z0.WithAuth(aud, webVerify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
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

// fill makes the records through the API, as alice: 12 customers, 8 products and 200 orders, some of them paid and some shipped. website and
// domain are left empty in most, as people leave them.
func fill(t *testing.T, app http.Handler) {
	t.Helper()
	post := func(path string, body map[string]any, version ...int) (id string) {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "http://localhost"+path, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer alice")
		r.Header.Set("Content-Type", "application/json")
		for _, v := range version {
			r.Header.Set("If-Match", fmt.Sprintf(`"%d"`, v))
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		var rec struct{ ID string }
		if w.Code >= 300 || json.Unmarshal(w.Body.Bytes(), &rec) != nil {
			t.Fatalf("POST %s: %d %s", path, w.Code, w.Body)
		}
		return rec.ID
	}
	customers := make([]string, len(companies))
	for i, name := range companies {
		customers[i] = post("/customers", map[string]any{"name": name, "email": fmt.Sprintf("orders%d@example.com", i+1)})
	}
	for i, title := range goods {
		post("/products", map[string]any{"sku": fmt.Sprintf("NW-%04d", 1010+i*7), "title": title, "price": 1290 + i*i*730, "in_stock": i%3 != 0})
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
		id := post("/orders", order)
		if i%3 != 0 {
			post("/orders/"+id+"/pay", map[string]any{}, 1)
		}
		if i%3 == 1 {
			post("/orders/"+id+"/ship", map[string]any{}, 2)
		}
	}
}

// TestTheAppInABrowser runs the browser tests of contrib/ui (contrib/ui/web/e2e, Playwright) against this app: `bin/check --web-e2e` sets
// Z0_WEB_E2E, and any other run of this package skips it. A run is of one browser, on an app of its own: Chromium, with the tests of the theme after the
// others, or WebKit with Z0_WEB_BROWSER=webkit. Z0_UI_PICTURES=<folder> takes the pictures of the screens into that folder instead.
func TestTheAppInABrowser(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	project := []string{"--project=chromium", "--project=theme"}
	switch {
	case os.Getenv("Z0_UI_PICTURES") != "":
		project = []string{"--project=pictures"}
	case os.Getenv("Z0_WEB_BROWSER") == "webkit":
		project = []string{"--project=webkit"}
	}
	args := append([]string{"exec", "playwright", "test"}, project...)
	if only := os.Getenv("Z0_WEB_E2E"); only != "1" { // a part of the title of the tests to run, for the one who writes them
		args = append(args, "--grep", only)
	}
	cmd := exec.CommandContext(t.Context(), "pnpm", args...)
	cmd.Dir = webDir
	cmd.Env = append(os.Environ(), "Z0_E2E_URL="+webApp(t))
	cmd.Stdout, cmd.Stderr = io.Writer(os.Stdout), os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the browser tests: %v", err)
	}
}
