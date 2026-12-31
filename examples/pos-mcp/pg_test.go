package main

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// ownerKey is the owner's own, with which a request of theirs puts in force what the MCP client drafted.
const ownerKey = "the-owners-key"

var (
	//go:embed inputs/policies.json
	policiesJSON string
	//go:embed inputs/checkout.json
	checkoutJSON string
)

// TestMain lets the test binary be the app: with POSMCP_CLI set it runs main (the commands ddl and init of its arguments).
func TestMain(m *testing.M) {
	if os.Getenv("POSMCP_CLI") != "" {
		main() // exits
	}
	os.Exit(m.Run())
}

var errNoPostgres = errors.New("no PostgreSQL")

// cli runs a command of the app (this binary) on the database dsn and answers its output.
func cli(dsn string, args ...string) ([]byte, error) {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "POSMCP_CLI=1", "DATABASE_URL="+dsn)
	cmd.Stderr = io.Discard
	return cmd.Output()
}

// create makes a database of its own on the PostgreSQL of Z0_TEST_PG, with the tables of the app (ddl) and the owner (init), and answers its URL.
func create(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("%v at %s: %v", errNoPostgres, dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	ddl, err := cli(u.String(), "ddl")
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		t.Fatalf("apply the ddl: %v", err)
	}
	if out, err := cli(u.String(), "init", "--owner", owner); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	return u.String()
}

// pos is the app on a database of its own, served over HTTP, with its policies and flow installed through MCP.
type pos struct {
	t    *testing.T
	url  string
	db   *pgx.Conn
	mcp  *mcp.ClientSession
	flow string
}

// newPOS does what replay.py does: the app, then the policy tables and the checkout flow drafted through the tools open and run, and put in force by the owner.
func newPOS(t *testing.T) *pos {
	t.Helper()
	dsn := create(t)
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// The cashier is no actor at all; only the calls of /mcp (the stdio client of replay.py, with Z0_ACTOR) act as the owner.
	asOwner := z0.WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mcp" {
				r = r.WithContext(z0.WithActor(r.Context(), owner))
			}
			next.ServeHTTP(w, r)
		})
	})
	app, err := z0.New(schemas(), append(options(ownerKey), asOwner, z0.WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app)
	t.Cleanup(func() { ts.Close(); app.Close() })
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "pos-test", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	p := &pos{t: t, url: ts.URL, db: db, mcp: cs}
	p.install()
	return p
}

func uuid4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// tool calls a tool of the app's MCP server and decodes its answer.
func (p *pos) tool(name string, args map[string]any) map[string]any {
	p.t.Helper()
	res, err := p.mcp.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		p.t.Fatalf("%s %v: %v", name, args, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		p.t.Fatalf("%s %v: %s", name, args, text)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		p.t.Fatalf("%s %v: %v: %s", name, args, err, text)
	}
	return out
}

// create makes a record through run and answers it.
func (p *pos) create(path string, body any) map[string]any {
	p.t.Helper()
	doc, _ := p.tool("run", map[string]any{"href": path, "control": "create", "input": body})["document"].(map[string]any)
	if doc == nil {
		p.t.Fatalf("create %s: no document", path)
	}
	return doc
}

// activate puts the version vid in force on its parent (path: "/decisions/<id>", "/flows/<id>"), by a request of the owner: the etag it needs is the one open answers
// for the parent. A version is immutable: the parent's own activate moves the pointer.
func (p *pos) activate(path, vid string) {
	p.t.Helper()
	b, _ := json.Marshal(map[string]any{"active_version_id": vid})
	req, err := http.NewRequest("POST", p.url+path+"/activate", bytes.NewReader(b))
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Pos-Owner-Key", ownerKey)
	req.Header.Set("If-Match", fmt.Sprint(p.tool("open", map[string]any{"href": path})["etag"]))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		out, _ := io.ReadAll(resp.Body)
		p.t.Fatalf("activate %s: %d %s", path, resp.StatusCode, out)
	}
}

// install drafts and activates the seven policy tables of inputs/policies.json (the flow's identity is the one id they name) and the flow.
func (p *pos) install() {
	p.t.Helper()
	p.flow, _ = p.create("/flows", map[string]any{"name": "pos-checkout"})["id"].(string) // z0 draws the id of a flow: the tables name it after
	var tables map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.ReplaceAll(policiesJSON, `"@flow"`, `"`+p.flow+`"`)), &tables); err != nil {
		p.t.Fatal(err)
	}
	resources := make([]string, 0, len(tables))
	for r := range tables {
		resources = append(resources, r)
	}
	slices.Sort(resources)
	for _, r := range resources {
		d := p.create("/decisions", map[string]any{"name": "pos-" + r, "resource": r})
		v := p.create("/decision_versions", map[string]any{"decision_id": d["id"], "table": tables[r]})
		warnings, _ := v["warnings"].([]any)
		for _, item := range warnings {
			if w, ok := item.(map[string]any); ok && w["code"] == "row_idle" {
				p.t.Errorf("%s: %v", r, w)
			}
		}
		p.activate("/decisions/"+d["id"].(string), v["id"].(string))
	}
	v := p.create("/flow_versions", map[string]any{"flow_id": p.flow, "definition": json.RawMessage(checkoutJSON)})
	p.activate("/flows/"+p.flow, v["id"].(string))
}

// post is one request of the cashier (no actor) and answers the status and the decoded answer.
func (p *pos) post(path string, body any, key string) (int, map[string]any) {
	p.t.Helper()
	b, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", p.url+path, bytes.NewReader(b))
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

// make creates a record as the cashier and answers it.
func (p *pos) make(path string, body map[string]any) map[string]any {
	p.t.Helper()
	code, m := p.post(path, body, "")
	if code != 201 {
		p.t.Fatalf("create %s: %d %v", path, code, m)
	}
	return m
}

// count is the number of rows of a table (soft-deleted ones included).
func (p *pos) count(table string) (n int) {
	p.t.Helper()
	if err := p.db.QueryRow(context.Background(), `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
		p.t.Fatal(err)
	}
	return n
}

// tables are the tables a refused checkout must leave as they were.
var tables = []string{"sales", "sale_items", "loyalty_credits", "receipts", "flow_runs", "z0_outbox"}

// counts are the rows of tables now.
func (p *pos) counts() map[string]int {
	out := map[string]int{}
	for _, tb := range tables {
		out[tb] = p.count(tb)
	}
	return out
}

// shop is the catalogue of the replay: a customer, coffee (4 in stock) and bread (1).
type shop struct{ customer, coffee, bread map[string]any }

func (p *pos) shop() shop {
	p.t.Helper()
	return shop{
		customer: p.make("/customers", map[string]any{"name": "Mai", "email": "mai@example.test"}),
		coffee: p.make("/products", map[string]any{"name": "Coffee", "sku": "CF", "barcode": "893100001", "category": "Drinks",
			"price_cents": 500, "cost_cents": 200, "stock_received": 4}),
		bread: p.make("/products", map[string]any{"name": "Bread", "sku": "BR", "barcode": "893100002", "category": "Bakery",
			"price_cents": 125, "cost_cents": 30, "stock_received": 1}),
	}
}

// line is a product and a quantity of a sale.
type line struct {
	product map[string]any
	qty     int
}

// checkout is the POST /batch of the cashier: the sale, its lines and the submit. It answers the sale's id, the status and the answer.
func (p *pos) checkout(s shop, lines []line, subtotal, tax, cost, points int) (string, int, map[string]any) {
	p.t.Helper()
	sale := uuid4()
	ops := []any{map[string]any{"resource": "sales", "op": "create", "body": map[string]any{
		"id": sale, "customer_id": s.customer["id"], "method": "cash", "day": time.Now().UTC().Format(time.DateOnly),
		"subtotal_cents": subtotal, "tax_cents": tax, "total_cents": subtotal + tax, "cost_cents": cost, "points": points,
	}}}
	for _, l := range lines {
		price, unitCost := int(l.product["price_cents"].(float64)), int(l.product["cost_cents"].(float64))
		ops = append(ops, map[string]any{"resource": "sale_items", "op": "create", "body": map[string]any{
			"sale_id": sale, "product_id": l.product["id"], "quantity": l.qty, "unit_price_cents": price, "unit_cost_cents": unitCost,
			"subtotal_cents": l.qty * price, "cost_cents": l.qty * unitCost,
		}})
	}
	// The sale is at version 1 after its create and one more for each line.
	ops = append(ops, map[string]any{"resource": "sales", "op": "submit", "id": sale, "if_match": 1 + len(lines)})
	code, m := p.post("/batch", map[string]any{"operations": ops}, "checkout:"+sale)
	return sale, code, m
}

// refused checks that the batch was answered 403 at the operation index and that every table is as it was (before: empty, as no sale was made).
func (p *pos) refused(code int, m map[string]any, index int, before map[string]int) {
	p.t.Helper()
	errs, _ := m["errors"].([]any)
	if code != 403 || len(errs) == 0 || errs[0].(map[string]any)["index"] != float64(index) {
		p.t.Fatalf("the batch: %d %v, want 403 at index %d", code, m, index)
	}
	for tb, n := range before {
		if n != 0 {
			p.t.Fatalf("%s has %d rows before the batch, want none", tb, n)
		}
	}
	for tb, n := range p.counts() {
		if n != 0 {
			p.t.Errorf("%s has %d rows after the refused batch, want none", tb, n)
		}
	}
}

// A two-line checkout with tax (8%) and loyalty (one point per dollar): the batch commits, the flow marks the sale paid, credits the points
// once and issues the receipt; the run is done.
func TestCheckoutWithTaxAndLoyalty(t *testing.T) {
	t.Parallel()
	p := newPOS(t)
	s := p.shop()
	sale, code, m := p.checkout(s, []line{{s.coffee, 2}, {s.bread, 1}}, 1125, 90, 430, 12)
	if code != 200 {
		t.Fatalf("the batch: %d %v", code, m)
	}
	deadline := time.Now().Add(pgtest.Patience)
	var status string
	for time.Now().Before(deadline) {
		_ = p.db.QueryRow(context.Background(), `SELECT status FROM flow_runs`).Scan(&status)
		if status == "completed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if status != "completed" {
		t.Fatalf("the flow run is %q, want completed", status)
	}
	var paid string
	if err := p.db.QueryRow(context.Background(), `SELECT status FROM sales WHERE id = $1`, sale).Scan(&paid); err != nil || paid != "paid" {
		t.Errorf("the sale is %q (%v), want paid", paid, err)
	}
	var points int
	if err := p.db.QueryRow(context.Background(), `SELECT points FROM loyalty_credits WHERE sale_id = $1`, sale).Scan(&points); err != nil || points != 12 {
		t.Errorf("the credit is %d points (%v), want one of 12", points, err)
	}
	if n, r := p.count("loyalty_credits"), p.count("receipts"); n != 1 || r != 1 {
		t.Errorf("%d credits and %d receipts, want one of each", n, r)
	}
}

// Two bread with one in stock: the policy of the sale item refuses the line, and the whole batch (the sale and the first line) is rolled back.
func TestStockTooLowRollsTheBatchBack(t *testing.T) {
	t.Parallel()
	p := newPOS(t)
	s := p.shop()
	before := p.counts()
	_, code, m := p.checkout(s, []line{{s.coffee, 1}, {s.bread, 2}}, 750, 60, 260, 8)
	p.refused(code, m, 2, before)
	// the paired control: the same cart with one bread (the one in stock) is answered 200
	if _, code, m := p.checkout(s, []line{{s.coffee, 1}, {s.bread, 1}}, 625, 50, 230, 6); code != 200 {
		t.Errorf("the same cart with bread 1: %d %v, want 200", code, m)
	}
}

// A tax of 0 on 500: the sale policy refuses the sale (its tax is not 8% half-up), and nothing is written.
func TestForgedTaxIsRefused(t *testing.T) {
	t.Parallel()
	p := newPOS(t)
	s := p.shop()
	before := p.counts()
	_, code, m := p.checkout(s, []line{{s.coffee, 1}}, 500, 0, 200, 5)
	p.refused(code, m, 2, before)
	// the paired control: the same cart with the tax of 8% (40) is answered 200
	if _, code, m := p.checkout(s, []line{{s.coffee, 1}}, 500, 40, 200, 5); code != 200 {
		t.Errorf("the same cart with tax 40: %d %v, want 200", code, m)
	}
}
