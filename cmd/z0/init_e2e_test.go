// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

// quickstart is the steps of the first application of docs/schema.md after `go get`: this file runs each of them (init through z0's own run,
// the two piped ones as `go run`, the last as the built binary), and TestTheQuickstartIsWhatTheEndToEndRuns keeps the document to it.
var quickstart = []string{
	"go tool z0 init",
	"go mod tidy",
	"go generate ./...",
	`go run . ddl | psql "$DATABASE_URL"`,
	"go run . init --owner ann",
	"DEV_LOGIN=1 go run .",
}

// ddlStep is the step of quickstart that prints the tables of the app.
const ddlStep = 3

// sqlOf runs the left side of a documented `cmd | psql` step in dir and returns what it prints.
func sqlOf(t *testing.T, dir, step string) string {
	t.Helper()
	left, _, _ := strings.Cut(step, " | ")
	f := strings.Fields(left)
	c := exec.Command(f[0], f[1:]...)
	var errb bytes.Buffer
	c.Dir, c.Env, c.Stderr = dir, append(os.Environ(), "GOPROXY=off", "GOFLAGS="), &errb
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%s: %v: %s", step, err, errb.String())
	}
	return string(out)
}

// loginTest is a test of the trial login put into the package of the app init wrote, for what no request to the served app can show: a caller
// of another machine (the app listens on loopback only) and each form of an address.
const loginTest = `package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLogin(t *testing.T) {
	for _, c := range []struct {
		login, listen string
		options       int
		refused       bool
	}{
		{"", "", 0, false}, {"", "0.0.0.0:80", 0, false}, {"0", "", 0, true}, {"true", "", 0, true},
		{"1", "", 2, false}, {"1", "localhost:80", 2, false}, {"1", "127.0.0.1:80", 2, false}, {"1", "[::1]:80", 2, false},
		{"1", ":80", 0, true}, {"1", "0.0.0.0:80", 0, true}, {"1", "[::]:80", 0, true}, {"1", "192.0.2.1:80", 0, true},
		{"1", "localhost.example.com:80", 0, true}, {"1", "80", 0, true},
	} {
		opts, err := trialLogin(func(k string) string { return map[string]string{"DEV_LOGIN": c.login, "Z0_LISTEN": c.listen}[k] })
		if len(opts) != c.options || (err != nil) != c.refused {
			t.Errorf("DEV_LOGIN=%q Z0_LISTEN=%q: %d options, %v", c.login, c.listen, len(opts), err)
		}
	}
	for _, c := range []struct {
		remote, header string
		want           int
	}{
		{"127.0.0.1:5000", "Accept", 200}, {"[::1]:5000", "Accept", 200}, {"192.0.2.1:5000", "Accept", 403}, {"", "Accept", 403},
		{"127.0.0.1:5000", "Forwarded", 403}, {"127.0.0.1:5000", "X-Forwarded-For", 403}, {"127.0.0.1:5000", "X-Real-IP", 403},
	} {
		r, w := httptest.NewRequest("GET", "/", nil), httptest.NewRecorder()
		r.RemoteAddr = c.remote
		r.Header.Add(c.header, "") // an empty value is a forwarded request too
		thisMachineOnly(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("a request of %q with %s: %d, want %d", c.remote, c.header, w.Code, c.want)
		}
	}
}
`

// newShop makes the module of a new app in dir that uses this checkout of z0. Its go.mod gets the dependencies of z0 (a file that imports
// it lets tidy add them, and goes before init). It returns a go runner for dir.
func newShop(t *testing.T, dir string) (gocmd func(args ...string)) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "github.com/agentum-cloud/z0"
	gomod := fmt.Sprintf("module example.com/shop\n\ngo 1.27\n\nrequire %s v0.0.0\n\nreplace %s => %s\n", pkg, pkg, root)
	// the built app needs the dependencies of z0 in go.mod: a file that imports it lets tidy add them, and goes before init.
	stub := "package main\n\nimport _ \"" + pkg + "\"\n\nfunc main() {}\n"
	for name, content := range map[string]string{"go.mod": gomod, "go.sum": string(sum), "stub.go": stub} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// z0 is this checkout by the replace above; what else tidy asks for (the go.mod files of the tests of z0's dependencies) may not be in a
	// new machine's module cache, so the proxy is on for the first tidy, and off after it: an app of init that imports a module z0 does not have fails.
	goEnv := append(os.Environ(), "GOFLAGS=")
	gocmd = func(args ...string) {
		t.Helper()
		c := exec.Command("go", args...)
		c.Dir, c.Env = dir, goEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	gocmd("mod", "tidy")
	goEnv = append(goEnv, "GOPROXY=off")
	if err := os.Remove(filepath.Join(dir, "stub.go")); err != nil {
		t.Fatal(err)
	}
	return gocmd
}

// initShop runs the real z0 init in a new module that uses this checkout of z0; the app is what init wrote, with nothing added.
func initShop(t *testing.T) (dir string, gocmd func(args ...string)) {
	t.Helper()
	dir = t.TempDir()
	gocmd = newShop(t, dir)
	var out bytes.Buffer
	if code := run([]string{"init", dir}, &out, os.Stderr); code != 0 {
		t.Fatalf("init: exit %d", code)
	}
	gocmd("mod", "tidy")
	return dir, gocmd
}

// builtInit is initShop built: its directory and executable.
func builtInit(t *testing.T) (dir, exe string) {
	t.Helper()
	dir, gocmd := initShop(t)
	gocmd("build", "-o", "app", ".")
	return dir, filepath.Join(dir, "app")
}

// pgFor makes a new database with the tables of the app (pgtest.FromDDL), and returns its URL.
func pgFor(t *testing.T, dir string) string {
	t.Helper()
	return pgtest.FromDDL(t, sqlOf(t, dir, quickstart[ddlStep]))
}

type api struct {
	t    *testing.T
	base string
}

// do sends one request as the bearer token tok ("" sends none) and returns the status, the body and the ETag.
func (a api) do(tok, method, path, body string, hdr ...string) (int, string, string) {
	a.t.Helper()
	req, err := http.NewRequest(method, a.base+path, strings.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header.Get("ETag")
}

func (a api) want(code int, tok, method, path, body string, hdr ...string) string {
	a.t.Helper()
	got, out, _ := a.do(tok, method, path, body, hdr...)
	if got != code {
		a.t.Fatalf("%s %s as %q: %d, want %d: %s", method, path, tok, got, code, out)
	}
	return out
}

const anInvoice = `{"number":"A-1","issued":"2026-01-02","amount":"10.00"}`

// TestInitThenStartIsClosed: the app as init wrote it, started with no owner declared and DEV_LOGIN not set, refuses every request: the name
// of a trial user opens nothing. The first start puts the table of policy/seed.json in force, says that nobody owns the tables, and with
// the trial login on, nobody reads or changes them (an owner comes with init --owner). It needs a PostgreSQL, and the network when the module cache is empty.
func TestInitThenStartIsClosed(t *testing.T) {
	t.Parallel()
	dir, exe := builtInit(t)
	dsn := pgFor(t, dir)
	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn", "DEV_LOGIN=")
	defer stop()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	var seeded string
	if err := db.QueryRow(ctx, `SELECT string_agg(resource, ',') FROM decisions`).Scan(&seeded); err != nil || seeded != "invoice" {
		t.Fatalf("tables seeded with no owner: %q, %v", seeded, err)
	}
	a := api{t, url}
	for _, who := range []string{"ann", "bob", ""} {
		for _, path := range []string{"/invoices", "/decisions", "/decision_versions"} {
			a.want(403, who, "GET", path, "")
		}
		a.want(403, who, "POST", "/invoices", anInvoice)
	}
	if out := stop(); !strings.Contains(out, "no owner") {
		t.Errorf("the start does not say that the tables have no owner:\n%s", out)
	}
	url, stop = startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn", "DEV_LOGIN=1")
	defer stop()
	for _, who := range []string{"ann", "bob"} {
		api{t, url}.want(403, who, "GET", "/decision_versions", "")
	}
}

// TestInitOwnerThenStartServes: after the app's own `init --owner ann` (the actor id as given: the generated app has no user module), the
// trial login lets ann create an invoice and list it, and manage the tables; bob, the other user, reaches neither her invoice nor the
// tables. A request a proxy forwarded and an unknown token are refused. It needs a PostgreSQL, and the network when the module cache is empty.
func TestInitOwnerThenStartServes(t *testing.T) {
	t.Parallel()
	dir, exe := builtInit(t)
	dsn := pgFor(t, dir)
	initApp := exec.Command(exe, "init", "--owner", "ann")
	initApp.Dir, initApp.Env = dir, append(os.Environ(), "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn")
	if out, err := initApp.CombinedOutput(); err != nil || !strings.Contains(string(out), "owner: ann") {
		t.Fatalf("init --owner ann: %v\n%s", err, out)
	}
	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn", "DEV_LOGIN=1")
	defer stop()
	a := api{t, url}
	if page := a.want(200, "", "GET", "/_explorer", ""); !strings.Contains(page, `name="z0-auth"`) {
		t.Error("the explorer asks for no token")
	}
	var inv struct{ ID string }
	if err := json.Unmarshal([]byte(a.want(201, "ann", "POST", "/invoices", anInvoice)), &inv); err != nil || inv.ID == "" {
		t.Fatalf("the invoice has no id: %v", err)
	}
	if list := a.want(200, "ann", "GET", "/invoices", ""); !strings.Contains(list, inv.ID) {
		t.Errorf("ann does not see her invoice: %s", list)
	}
	if list := a.want(200, "bob", "GET", "/invoices", ""); strings.Contains(list, inv.ID) {
		t.Errorf("bob sees ann's invoice: %s", list)
	}
	a.want(404, "bob", "GET", "/invoices/"+inv.ID, "")
	a.want(200, "ann", "GET", "/decision_versions", "")
	a.want(403, "bob", "GET", "/decision_versions", "")
	a.want(401, "eve", "GET", "/invoices", "")
	a.want(401, "", "GET", "/invoices", "")
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Real-IP"} {
		a.want(403, "ann", "GET", "/invoices", "", h, "203.0.113.9")
	}
	if out := stop(); strings.Contains(out, "no owner") {
		t.Errorf("the start says the tables have no owner after init --owner:\n%s", out)
	}
	// with the login off no table lets a request with no user in, core's own included
	_, stop = startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn", "DEV_LOGIN=")
	if out := stop(); strings.Contains(out, "no user in") {
		t.Errorf("a start with no sign-in after init --owner:\n%s", out)
	}
	// the trial login beyond loopback, or with a value that is not 1, starts nothing
	for name, env := range map[string][]string{"loopback": {"DEV_LOGIN=1", "Z0_LISTEN=0.0.0.0:0"}, "the only value is 1": {"DEV_LOGIN=0", "Z0_LISTEN=127.0.0.1:0"}} {
		ctx, cancel := context.WithTimeout(t.Context(), pgtest.Patience)
		c := exec.CommandContext(ctx, exe)
		c.Dir, c.Env = dir, append(append(os.Environ(), "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=warn"), env...)
		out, _ := c.CombinedOutput()
		cancel()
		if c.ProcessState.ExitCode() != 2 || !strings.Contains(string(out), name) {
			t.Errorf("%v: exit %d, want 2 naming %q:\n%s", env, c.ProcessState.ExitCode(), name, out)
		}
	}
}

// TestTheTrialLoginOfInit runs loginTest in the package of the app init wrote: DEV_LOGIN is off, or 1 on a loopback address, and the middleware
// refuses a caller of another machine and a forwarded request.
func TestTheTrialLoginOfInit(t *testing.T) {
	t.Parallel()
	dir, gocmd := initShop(t)
	if err := os.WriteFile(filepath.Join(dir, "login_test.go"), []byte(loginTest), 0o644); err != nil {
		t.Fatal(err)
	}
	gocmd("test", "-count=1", "-run", "^TestLogin$", ".")
}

// TestAgentsMDIsWhatAnInitAppRuns: the AGENTS.md init writes leads to the guide of the z0 the app uses, and an agent that follows the guide on
// a quickstart app, already started once, gets what it says: its resource, the migration that holds that table alone, its seed entry and its
// test, which passes; the next start keeps the new table as a version not in force, and the owner's activation opens the resource.
func TestAgentsMDIsWhatAnInitAppRuns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the migration changes the schema
	dir, gocmd := initShop(t)
	pointer, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, cmd, _ := strings.Cut(string(pointer), "\n    ")
	where := exec.Command("sh", "-c", cmd)
	where.Dir, where.Env = dir, append(os.Environ(), "GOPROXY=off", "GOFLAGS=")
	at, err := where.Output()
	if err != nil {
		t.Fatalf("%q: %v", cmd, err)
	}
	guide, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(at)), "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := map[string][]string{}
	for _, m := range regexp.MustCompile("(?s)```(go|json)\n(.*?)```").FindAllStringSubmatch(string(guide), -1) {
		blocks[m[1]] = append(blocks[m[1]], m[2])
	}
	if len(blocks["go"]) != 2 || len(blocks["json"]) != 3 {
		t.Fatalf("the guide has %d Go and %d JSON blocks, want a resource, a test, a table and what a rule on the invoice and one on the writers add to it", len(blocks["go"]), len(blocks["json"]))
	}

	dsn, dev, exe := pgFor(t, dir), pgtest.Scratch(t, ""), filepath.Join(dir, "app")
	app := func(args ...string) string {
		t.Helper()
		c := exec.Command(exe, args...)
		c.Dir, c.Env = dir, append(os.Environ(), "DATABASE_URL="+dsn, "Z0_DEV_DATABASE_URL="+dev, "Z0_SCHEMA_CHECK=")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gocmd("build", "-o", "app", ".")
	app("init", "--owner", "ann")
	app("migrate", "diff", "initial")

	seedFile := filepath.Join(dir, "policy", "seed.json")
	seed, err := os.ReadFile(seedFile)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		filepath.Join(dir, "z0", "schema", "payment.go"): blocks["go"][0],
		filepath.Join(dir, "payment_test.go"):            blocks["go"][1],
		seedFile:                                         strings.TrimSuffix(strings.TrimSpace(string(seed)), "]") + "," + blocks["json"][0] + "]",
	} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if code := run([]string{"generate", filepath.Join(dir, "z0", "schema")}, io.Discard, os.Stderr); code != 0 {
		t.Fatalf("generate: exit %d", code)
	}
	gocmd("build", "-o", "app", ".")
	file, err := os.ReadFile(filepath.Join(dir, app("migrate", "diff", "payment")))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(file), "CREATE TABLE"); n != 1 || !strings.Contains(string(file), `CREATE TABLE "payments"`) {
		t.Fatalf("the migration after the initial one makes %d tables, want payments alone:\n%s", n, file)
	}
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(t.Context(), string(file))
	_ = db.Close(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	app("migrate", "lint")
	app("migrate", "check")
	gocmd("test", "-count=1", ".")

	url, stop := startBinary(t, dir, exe, "DATABASE_URL="+dsn, "Z0_SCHEMA_CHECK=", "DEV_LOGIN=1")
	defer stop()
	a := api{t, url}
	a.want(403, "ann", "GET", "/payments", "")
	type rec struct {
		ID, Resource string
		Active       string `json:"active_version_id"`
	}
	list := func(path string) []rec {
		t.Helper()
		var l struct{ Items []rec }
		if err := json.Unmarshal([]byte(a.want(200, "ann", "GET", path, "")), &l); err != nil {
			t.Fatal(err)
		}
		return l.Items
	}
	decisions := list("/decisions")
	i := slices.IndexFunc(decisions, func(d rec) bool { return d.Resource == "payment" })
	if i < 0 || decisions[i].Active != "" {
		t.Fatalf("the next start does not keep the new table as a version not in force: %+v", decisions)
	}
	self := "/decisions/" + decisions[i].ID
	versions := list("/decision_versions?decision_id=" + decisions[i].ID)
	if len(versions) != 1 {
		t.Fatalf("the decision has %d versions, want the one of the seed", len(versions))
	}
	_, _, etag := a.do("ann", "GET", self, "")
	a.want(200, "ann", "POST", self+"/activate", `{"active_version_id":"`+versions[0].ID+`"}`, "If-Match", etag)
	a.want(200, "ann", "GET", "/payments", "")

	// the second JSON block of the guide, added to the table: whoever wrote the invoice records no payment of it
	invoices, lastInvoice := 0, ""
	pay := func(want int, payer, writer string) string {
		t.Helper()
		var inv struct{ ID string }
		invoices++
		number := fmt.Sprintf(`{"number":"B-%d","issued":"2026-01-02","amount":"10.00"}`, invoices)
		if err := json.Unmarshal([]byte(a.want(201, writer, "POST", "/invoices", number)), &inv); err != nil {
			t.Fatal(err)
		}
		lastInvoice = inv.ID
		return a.want(want, payer, "POST", "/payments", `{"amount":"10.00","invoice_id":"`+inv.ID+`"}`)
	}
	// addTo puts the table of a seed entry in force with these inputs and, before its own rows, these rows
	addTo := func(entry string, inputs, rows []any) {
		t.Helper()
		var e struct {
			Resource string
			Table    map[string]any
		}
		if err := json.Unmarshal([]byte(entry), &e); err != nil {
			t.Fatal(err)
		}
		e.Table["rows"] = append(rows, e.Table["rows"].([]any)...)
		if inputs != nil {
			e.Table["inputs"] = inputs
		}
		id := decisions[slices.IndexFunc(decisions, func(d rec) bool { return d.Resource == e.Resource })].ID
		body, err := json.Marshal(map[string]any{"decision_id": id, "table": e.Table})
		if err != nil {
			t.Fatal(err)
		}
		var version rec
		if err := json.Unmarshal([]byte(a.want(201, "ann", "POST", "/decision_versions", string(body))), &version); err != nil {
			t.Fatal(err)
		}
		_, _, etag := a.do("ann", "GET", "/decisions/"+id, "")
		a.want(200, "ann", "POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+version.ID+`"}`, "If-Match", etag)
	}
	pay(201, "ann", "ann")
	var more struct{ Inputs, Rows []any }
	var entries []json.RawMessage
	if err := errors.Join(json.Unmarshal([]byte(blocks["json"][1]), &more), json.Unmarshal(seed, &entries)); err != nil {
		t.Fatal(err)
	}
	addTo(blocks["json"][0], more.Inputs, more.Rows)
	if refused := pay(403, "ann", "ann"); !strings.Contains(refused, `"not-my-invoice"`) {
		t.Errorf("another row refused the payment: %s", refused)
	}
	pay(400, "ann", "bob") // unknown_reference: she cannot read his invoice
	addTo(string(entries[0]), nil, []any{map[string]any{"key": "read", "then": map[string]any{"effect": "allow"},
		"when": map[string]any{"field": "$request.action", "eq": "get"}}})
	pay(201, "ann", "bob") // the rule is about the invoice named, though ann has written others
	pay(403, "bob", "bob")

	// the check of the first Go block, and the third JSON block: whoever wrote the payment does not refund it
	a.want(422, "ann", "POST", "/payments", `{"amount":"0.00","invoice_id":"`+lastInvoice+`"}`)
	refund := func(want int, who string) string {
		t.Helper()
		var p struct{ ID string }
		if err := json.Unmarshal([]byte(a.want(201, "ann", "POST", "/payments", `{"amount":"10.00","invoice_id":"`+lastInvoice+`"}`)), &p); err != nil {
			t.Fatal(err)
		}
		return a.want(want, who, "POST", "/payments/"+p.ID+"/refund", `{}`, "If-Match", `"1"`)
	}
	refund(200, "ann")
	var writers struct{ Rows []any }
	if err := json.Unmarshal([]byte(blocks["json"][2]), &writers); err != nil {
		t.Fatal(err)
	}
	addTo(blocks["json"][0], nil, writers.Rows)
	refund(200, "bob") // the row that lets another person refund
	if refused := refund(403, "ann"); !strings.Contains(refused, `"not-your-own"`) {
		t.Errorf("another row refused the refund: %s", refused)
	}
}

// shBlock is the first sh block of a document of this repository.
func shBlock(t *testing.T, doc string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", doc))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "```sh\n")
	block, _, ok2 := strings.Cut(rest, "```")
	if !ok || !ok2 {
		t.Fatalf("no sh block in %s", doc)
	}
	return block
}

// TestTheQuickstartIsWhatTheEndToEndRuns: the first sh block of docs/schema.md holds, in order, every step this file runs, and the README
// shows the same block.
func TestTheQuickstartIsWhatTheEndToEndRuns(t *testing.T) {
	t.Parallel()
	block := shBlock(t, "docs/schema.md")
	if readme := shBlock(t, "README.md"); readme != block {
		t.Errorf("the quickstart of README.md is not the one of docs/schema.md:\n%s", readme)
	}
	var lines []string
	for _, l := range strings.Split(block, "\n") {
		l, _, _ = strings.Cut(l, "  #")
		lines = append(lines, strings.TrimSpace(l))
	}
	i := 0
	for _, step := range quickstart {
		for i < len(lines) && lines[i] != step {
			i++
		}
		if i == len(lines) {
			t.Fatalf("docs/schema.md first block lacks %q (in order): %q", step, lines)
		}
		i++
	}
}

// TestBinQuickstart: bin/quickstart --test lists the sh block of docs/schema.md and starts nothing. A real run whose app fails exits non-zero
// and removes the containers of its own label alone; it publishes no port. A script stands for docker and logs each call.
func TestBinQuickstart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	stub := `#!/bin/sh
echo "$*" >>"` + log + `"
case "$1" in
run) case " $* " in *" -d "*) echo pg-of-this-run ;; *) [ -z "$STUB_WAITS" ] || exec sleep 60; exit 7 ;; esac ;;
ps) echo pg-of-this-run ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	quick := func(args ...string) (string, int) {
		c := exec.Command("../../bin/quickstart", args...)
		c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "TMPDIR=" + dir}
		out, _ := c.CombinedOutput()
		return string(out), c.ProcessState.ExitCode()
	}
	out, code := quick("--test")
	if want := shBlock(t, "docs/schema.md") + "GET /_explorer\nPOST /invoices as ann\nGET /invoices as ann\n"; code != 0 || out != want {
		t.Errorf("--test: exit %d\n%s\nwant\n%s", code, out, want)
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("--test called docker")
	}
	if _, code := quick("--nope"); code != 2 {
		t.Errorf("an unknown flag: exit %d, want 2", code)
	}
	if out, code = quick(); code != 7 {
		t.Fatalf("a run whose app fails: exit %d, want 7\n%s", code, out)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(calls) != 4 {
		t.Fatalf("the calls of docker: %q", calls)
	}
	_, label, _ := strings.Cut(calls[2], "--filter label=")
	if label == "" || !strings.Contains(calls[0], "--label "+label+" ") || !strings.Contains(calls[1], "--label "+label+" ") || calls[3] != "rm -fv pg-of-this-run" {
		t.Errorf("the run does not remove the containers of its label: %q", calls)
	}
	for _, c := range calls[:2] {
		if strings.Contains(c, " -p ") || strings.Contains(c, "publish") {
			t.Errorf("a port is published: %s", c)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "tmp.*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	// what cannot be taken away does not change how the run ended
	if err := os.WriteFile(filepath.Join(dir, "rm"), []byte("#!/bin/sh\n/bin/rm \"$@\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code = quick(); code != 7 {
		t.Errorf("a run whose app fails and whose folder cannot be removed: exit %d, want 7\n%s", code, out)
	}
	if err := os.Remove(filepath.Join(dir, "rm")); err != nil {
		t.Fatal(err)
	}

	// an interrupt ends the run at once, and the containers of its label are removed
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("../../bin/quickstart")
	c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "TMPDIR=" + dir, "STUB_WAITS=1"}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = c.Wait(); close(ended) }()
	logged := func() string { b, _ := os.ReadFile(log); return string(b) }
	for start := time.Now(); strings.Count(logged(), "run ") < 2 && time.Since(start) < 20*time.Second; {
		time.Sleep(20 * time.Millisecond)
	}
	if err := c.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		_ = c.Process.Kill()
		t.Fatal("an interrupted run goes on")
	}
	if code := c.ProcessState.ExitCode(); code != 130 || !strings.HasSuffix(logged(), "rm -fv pg-of-this-run\n") {
		t.Errorf("an interrupted run: exit %d, want 130\n%s", code, logged())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "tmp.*")); len(left) != 0 {
		t.Errorf("an interrupted run left behind: %v", left)
	}
}
