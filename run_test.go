// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/storetest"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// scratch makes a database of its own on the PostgreSQL of Z0_TEST_PG (the test is skipped when none answers), drops it with the test, and returns its URL.
func scratch(t *testing.T) string { return scratchWith(t, "") }

// scratchWith is scratch with options of CREATE DATABASE.
func scratchWith(t *testing.T, options string) string {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		storetest.NoPostgres(t, dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" "+options); err != nil {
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
	return u.String()
}

func exec(t *testing.T, dbURL string, stmts ...string) {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	for _, s := range stmts {
		if _, err := c.Exec(ctx, s); err != nil {
			t.Fatalf("%.60s: %v", s, err)
		}
	}
}

func envOf(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

// do runs a command that ends by itself.
func do(t *testing.T, getenv func(string) string, schemas []Interface, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var seed []Option
	if len(args) == 0 || args[0] == "serve" || args[0] == "mcp" { // a command that serves has the tables of its resources; ddl and migrate print the schema alone
		seed = allowAllSeed(schemas)
	}
	code = run(ctx, args, getenv, nil, &o, &e, schemas, seed...)
	return code, o.String(), e.String()
}

// app is a running serve.
type app struct {
	base   string
	stderr *syncBuffer
	cancel context.CancelFunc
	done   chan int
}

func start(t *testing.T, getenv func(string) string, schemas []Interface, opts ...Option) *app {
	t.Helper()
	var o, e syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	a := &app{stderr: &e, cancel: cancel, done: make(chan int, 1)}
	g := func(k string) string {
		if k == "PORT" {
			return "0"
		}
		return getenv(k)
	}
	go func() { a.done <- run(ctx, nil, g, nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...) }()
	t.Cleanup(func() { cancel() })
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s := o.String(); strings.Contains(s, "serving on") {
			a.base = "http://127.0.0.1:" + s[strings.LastIndex(s, ":")+1:]
			a.base = strings.TrimSpace(a.base)
			return a
		}
		select {
		case code := <-a.done:
			t.Fatalf("serve ended with %d: %s", code, e.String())
		default:
		}
	}
	t.Fatalf("serve did not start: %s", e.String())
	return nil
}

func (a *app) stop(t *testing.T) int {
	t.Helper()
	a.cancel()
	select {
	case code := <-a.done:
		return code
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not end")
		return -1
	}
}

func (a *app) post(t *testing.T, path, body string) int {
	t.Helper()
	r, err := http.Post(a.base+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	return r.StatusCode
}

// applied is a scratch database with the tables of the DDL that ddl printed.
func applied(t *testing.T) string {
	t.Helper()
	u := scratch(t)
	exec(t, u, seededDDL(t, []Interface{Order{}}))
	return u
}

func TestServeRefusesAnEmptyDatabaseAndSaysWhatToDo(t *testing.T) {
	t.Parallel()
	code, out, errs := do(t, envOf("DATABASE_URL", scratch(t)), []Interface{Order{}})
	if code != 1 || out != "" {
		t.Fatalf("%d %q", code, out)
	}
	for _, want := range []string{`table "orders" is missing`, "ddl", "migrate diff"} {
		if !strings.Contains(errs, want) {
			t.Errorf("no %q in\n%s", want, errs)
		}
	}
}

func TestServeOnTheTablesOfTheDDL(t *testing.T) {
	t.Parallel()
	a := start(t, envOf("DATABASE_URL", applied(t)), []Interface{Order{}})
	if c := a.post(t, "/orders", `{"number":"A1"}`); c != 201 {
		t.Errorf("POST: %d", c)
	}
	r, err := http.Get(a.base + "/orders")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if r.StatusCode != 200 || !strings.Contains(string(b), `"A1"`) {
		t.Errorf("GET: %d %s", r.StatusCode, b)
	}
	if c := a.stop(t); c != 0 {
		t.Errorf("exit %d: %s", c, a.stderr)
	}
}

func TestAnExtraColumnWarnsAndServes(t *testing.T) {
	t.Parallel()
	u := applied(t)
	exec(t, u, `ALTER TABLE orders ADD COLUMN extra int`, `DROP INDEX orders_paid_created_at_id_idx`)
	a := start(t, envOf("DATABASE_URL", u), []Interface{Order{}})
	for _, want := range []string{"warning", `column "extra"`, `index "orders_paid_created_at_id_idx"`} {
		if !strings.Contains(a.stderr.String(), want) {
			t.Errorf("no %q in\n%s", want, a.stderr)
		}
	}
	if c := a.post(t, "/orders", `{"number":"A1"}`); c != 201 {
		t.Errorf("POST: %d", c)
	}
}

func TestAChangedTypeBlocksUnlessTheCheckIsWarn(t *testing.T) {
	t.Parallel()
	u := applied(t)
	exec(t, u, `ALTER TABLE orders ALTER COLUMN total TYPE text`)
	code, _, errs := do(t, envOf("DATABASE_URL", u), []Interface{Order{}})
	if code != 1 || !strings.Contains(errs, `column "total" of table "orders" differs: the type is text`) || !strings.Contains(errs, "migrate diff") {
		t.Fatalf("%d %s", code, errs)
	}
	a := start(t, envOf("DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"), []Interface{Order{}})
	if !strings.Contains(a.stderr.String(), "warning: column \"total\"") {
		t.Errorf("the difference is not a warning:\n%s", a.stderr)
	}
}

func TestDriftBlocks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		sql  []string
		want string
	}{
		{"a removed field whose column refuses null", []string{`ALTER TABLE orders ADD COLUMN gone text NOT NULL DEFAULT ''`, `ALTER TABLE orders ALTER COLUMN gone DROP DEFAULT`}, `column "gone" of table "orders" is not declared and is NOT NULL without a default`},
		{"a required field with a null in it", []string{`ALTER TABLE orders ALTER COLUMN number DROP NOT NULL`, `INSERT INTO orders (id, version, created_at, updated_at) VALUES (gen_random_uuid(), 1, now(), now())`}, `column "number" of table "orders" holds nulls`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			u := applied(t)
			exec(t, u, c.sql...)
			code, _, errs := do(t, envOf("DATABASE_URL", u), []Interface{Order{}})
			if code != 1 || !strings.Contains(errs, c.want) {
				t.Fatalf("%d %s", code, errs)
			}
			a := start(t, envOf("DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"), []Interface{Order{}})
			if !strings.Contains(a.stderr.String(), "warning: ") {
				t.Errorf("not a warning:\n%s", a.stderr)
			}
		})
	}
}

// A NOT NULL column that fills itself is not a reason to stop: every create works.
func TestAColumnThatFillsItselfWarnsOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, sql string }{
		{"identity", `ADD COLUMN seq bigint GENERATED ALWAYS AS IDENTITY`},
		{"serial", `ADD COLUMN ser bigserial`},
		{"generated", `ADD COLUMN gen text GENERATED ALWAYS AS (id::text) STORED NOT NULL`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			u := applied(t)
			exec(t, u, `ALTER TABLE orders `+c.sql)
			a := start(t, envOf("DATABASE_URL", u), []Interface{Order{}})
			if errs := a.stderr.String(); !strings.Contains(errs, "warning: ") || !strings.Contains(errs, "is not declared") || strings.Contains(errs, "NOT NULL without a default") {
				t.Errorf("not a warning only:\n%s", errs)
			}
		})
	}
}

type Sku struct{ Schema }

func (Sku) Fields() []Field { return []Field{String("code").MaxLen(50).Unique()} }

// A missing unique index blocks the start even with Z0_SCHEMA_CHECK=warn.
func TestAMissingUniqueIndexBlocksEvenWhenTheCheckIsWarn(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	_, ddl, _ := do(t, envOf(), []Interface{Sku{}}, "ddl")
	exec(t, u, ddl)
	exec(t, u, `DROP INDEX skus_code_key`)
	for _, env := range [][]string{{"DATABASE_URL", u}, {"DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"}} {
		code, _, errs := do(t, envOf(env...), []Interface{Sku{}})
		if code != 1 || !strings.Contains(errs, `unique index "skus_code_key" of table "skus" is missing`) {
			t.Errorf("%v: %d %s", env, code, errs)
		}
	}
}

// A unique index is found by its columns and its predicate: a renamed one starts the app, a not partial one blocks even with warn.
func TestARenamedUniqueIndexStartsTheAppAndANotPartialOneBlocks(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, []Interface{Sku{}}), `ALTER INDEX skus_code_key RENAME TO skus_code_unique`)
	a := start(t, envOf("DATABASE_URL", u), []Interface{Sku{}})
	if errs := a.stderr.String(); strings.Contains(errs, "skus_code") {
		t.Errorf("a renamed index is a difference:\n%s", errs)
	}
	exec(t, u, `DROP INDEX skus_code_unique`, `CREATE UNIQUE INDEX skus_code_unique ON skus (code)`)
	for _, env := range [][]string{{"DATABASE_URL", u}, {"DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"}} {
		code, _, errs := do(t, envOf(env...), []Interface{Sku{}})
		if code != 1 || !strings.Contains(errs, `unique index "skus_code_key" of table "skus" is missing`) {
			t.Errorf("%v: %d %s", env, code, errs)
		}
	}
}

// The store writes its SQL with no schema, so the start check must read the table the store will use: a table of the same name
// in a schema earlier in the search_path, or no "public" in it, is refused, with warn too, and the schema is named.
func TestASearchPathThatHidesATableIsRefused(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, []Interface{Sku{}}), `CREATE SCHEMA decoy`, `CREATE TABLE decoy.skus (LIKE public.skus INCLUDING ALL)`, `CREATE SCHEMA elsewhere`)
	with := func(path string) string {
		return u + map[bool]string{true: "&", false: "?"}[strings.Contains(u, "?")] + "search_path=" + path
	}
	if a := start(t, envOf("DATABASE_URL", with("public,decoy")), []Interface{Sku{}}); strings.Contains(a.stderr.String(), "search_path") {
		t.Errorf("public first is the rule:\n%s", a.stderr)
	}
	for path, want := range map[string]string{
		"decoy,public": `table "skus" resolves to the schema "decoy"`,
		"elsewhere":    `table "skus" is not on the search_path`,
	} {
		for _, env := range [][]string{{"DATABASE_URL", with(path)}, {"DATABASE_URL", with(path), "Z0_SCHEMA_CHECK", "warn"}} {
			code, _, errs := do(t, envOf(append(env, "Z0_LISTEN", "127.0.0.1:0")...), []Interface{Sku{}}) // a free port: no other reason to exit 1
			if code != 1 || !strings.Contains(errs, "the database does not match the declarations") || !strings.Contains(errs, want) {
				t.Errorf("%s %v: %d %s", path, env, code, errs)
			}
		}
	}
}

func TestADatabaseThatIsNotUTF8IsRefusedUnlessTheCheckIsWarn(t *testing.T) {
	t.Parallel()
	u := scratchWith(t, "WITH ENCODING 'LATIN1' TEMPLATE template0 LC_COLLATE 'C' LC_CTYPE 'C'")
	code, _, errs := do(t, envOf("DATABASE_URL", u), []Interface{Order{}})
	if code != 1 || !strings.Contains(errs, "the database encoding is LATIN1, z0 needs UTF8") {
		t.Fatalf("%d %s", code, errs)
	}
	// the tables are missing too, so the start still fails later; what matters is that the encoding is a warning
	_, _, errs = do(t, envOf("DATABASE_URL", u, "Z0_SCHEMA_CHECK", "warn"), []Interface{Order{}})
	if !strings.Contains(errs, "z0: warning: the database encoding is LATIN1") || strings.Contains(errs, "does not match the declarations") {
		t.Errorf("not a warning:\n%s", errs)
	}
}

func TestADatabaseAndAMemoryStoreAreRefused(t *testing.T) {
	t.Parallel()
	code, _, errs := do(t, envOf("DATABASE_URL", scratch(t), "Z0_STORE", "memory"), []Interface{Order{}})
	if code != 2 || !strings.Contains(errs, "choose one") {
		t.Errorf("%d %s", code, errs)
	}
	if code, _, errs := do(t, envOf(), []Interface{Order{}}); code != 2 || !strings.Contains(errs, "no store") {
		t.Errorf("no store: %d %s", code, errs)
	}
}

func TestDDLPrintsTheDDLAndNothingElse(t *testing.T) {
	t.Parallel()
	code, out, errs := do(t, envOf(), []Interface{Order{}}, "ddl")
	want, err := os.ReadFile("testdata/order.sql")
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || out != string(want) || errs != "" {
		t.Errorf("%d, stderr %q, stdout equal to the golden: %t", code, errs, out == string(want))
	}
}

func TestUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"nope"}, {"serve", "extra"}, {"serve", "-bogus"}, {"ddl", "x"}, {"migrate"}, {"migrate", "up"}, {"migrate", "diff"}, {"migrate", "check", "x"}, {"migrate", "lint", "-bogus"}, {"migrate", "hash", "-bogus"}, {"migrate", "hash", "x"}} {
		code, out, errs := do(t, envOf(), []Interface{Order{}}, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "usage:") {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
}

type Product struct{ Schema }

func (Product) Fields() []Field { return []Field{String("sku").MaxLen(100).Unique()} }

// The names sort the files that one second would give the same version.
func TestMigrateDiffThenCheckThenLint(t *testing.T) {
	t.Parallel()
	dev := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	g := envOf("Z0_DEV_DATABASE_URL", dev)
	both := []Interface{Order{}, Product{}}
	if code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir); code != 1 {
		t.Errorf("check before any migration: %d %s", code, errs)
	}
	code, out, errs := do(t, g, both, "migrate", "diff", "-dir", dir, "a_create")
	if code != 0 || !strings.Contains(out, "a_create.sql") {
		t.Fatalf("diff: %d %q %s", code, out, errs)
	}
	if _, err := os.Stat(strings.TrimSpace(out)); err != nil {
		t.Errorf("the file it names: %v", err)
	}
	if code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir); code != 0 {
		t.Errorf("check after diff: %d %s", code, errs)
	}
	if code, out, _ := do(t, g, both, "migrate", "diff", "-dir", dir, "again"); code != 0 || strings.TrimSpace(out) != "no changes" {
		t.Errorf("diff again: %d %q", code, out)
	}
	if code, out, _ := do(t, g, both, "migrate", "lint", "-dir", dir); code != 0 || out != "" {
		t.Errorf("lint of the first file: %d %q", code, out)
	}
	// the declarations lose a resource: check fails, and the migration that drops its table is destructive
	one := []Interface{Order{}}
	if code, _, _ := do(t, g, one, "migrate", "check", "-dir", dir); code != 1 {
		t.Errorf("check after a change of the declarations: %d", code)
	}
	if code, _, errs := do(t, g, one, "migrate", "diff", "-dir", dir, "b_drop"); code != 0 {
		t.Fatalf("diff drop: %d %s", code, errs)
	}
	code, out, errs = do(t, g, one, "migrate", "lint", "-dir", dir)
	if code != 1 || !strings.Contains(out, "b_drop.sql:") || !strings.Contains(out, "DS102") {
		t.Errorf("lint of a destructive file: %d %q %s", code, out, errs)
	}
}

// A hand-written file (what Atlas cannot write: an extension, a trigger, a policy) fails check until hash blesses the directory;
// hash writes atlas.sum alone, and diff after it writes only what the declarations still lack.
// readSQL maps the name of each .sql file of dir to its content.
func readSQL(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no .sql file in %s (%v)", dir, err)
	}
	m := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m[filepath.Base(f)] = string(b)
	}
	return m
}

func TestMigrateHashBlessesAHandWrittenFile(t *testing.T) {
	t.Parallel()
	dev := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	g := envOf("Z0_DEV_DATABASE_URL", dev)
	both := []Interface{Order{}, Product{}}
	if code, _, errs := do(t, g, both, "migrate", "diff", "-dir", dir, "a_create"); code != 0 {
		t.Fatalf("diff: %d %s", code, errs)
	}
	hand := "-- an extension and a policy of the team\nCREATE EXTENSION IF NOT EXISTS pg_trgm;\nALTER TABLE orders ENABLE ROW LEVEL SECURITY;\n"
	p := filepath.Join(dir, "99990101000000_hand.sql")
	if err := os.WriteFile(p, []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir)
	if code != 1 || !strings.Contains(errs, "checksum") {
		t.Fatalf("check with a hand file: %d %s", code, errs)
	}
	sqlBefore := readSQL(t, dir)
	code, out, errs := do(t, g, both, "migrate", "hash", "-dir", dir)
	if code != 0 || strings.TrimSpace(out) != "atlas.sum: written" {
		t.Fatalf("hash: %d %q %s", code, out, errs)
	}
	if got := readSQL(t, dir); !maps.Equal(got, sqlBefore) || got[filepath.Base(p)] != hand {
		t.Errorf("hash changed a SQL file:\n%q\nwas\n%q", got, sqlBefore)
	}
	if code, _, errs := do(t, g, both, "migrate", "check", "-dir", dir); code != 0 {
		t.Errorf("check after hash: %d %s", code, errs)
	}
	// the declarations change: diff writes only the difference, over the hand file's effect
	one := []Interface{Order{}}
	if code, out, errs := do(t, g, one, "migrate", "diff", "-dir", dir, "b_drop"); code != 0 || !strings.Contains(out, "b_drop.sql") {
		t.Errorf("diff after hash: %d %q %s", code, out, errs)
	}
	if code, out, errs := do(t, g, one, "migrate", "hash", "-dir", filepath.Join(dir, "missing")); code != 1 || out != "" || errs == "" {
		t.Errorf("hash of a directory that is not there: %d %q %q", code, out, errs)
	}
}

func TestMigrateNeedsTheDevelopmentDatabase(t *testing.T) {
	t.Parallel()
	code, _, errs := do(t, envOf("DATABASE_URL", "postgres://x"), []Interface{Order{}}, "migrate", "check", "-dir", t.TempDir())
	if code != 2 || !strings.Contains(errs, "Z0_DEV_DATABASE_URL") {
		t.Errorf("%d %s", code, errs)
	}
}

// A request that is half read when the signal comes is answered before the program ends. The handler says it is reading the
// body by answering 100 Continue, and the end of the shutdown begun is seen when the listener refuses a connection.
func TestAShutdownAnswersTheRequestInFlight(t *testing.T) {
	t.Parallel()
	a := start(t, envOf("Z0_STORE", "memory"), []Interface{Order{}})
	conn, err := net.Dial("tcp", strings.TrimPrefix(a.base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	body := `{"number":"A1"}`
	_, _ = fmt.Fprintf(conn, "POST /orders HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", len(body))
	reader := bufio.NewReader(conn)
	if c, err := http.ReadResponse(reader, nil); err != nil || c.StatusCode != 100 {
		t.Fatalf("the handler did not ask for the body: %v %v", c, err)
	}
	_, _ = io.WriteString(conn, body[:5])
	a.cancel()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, err := net.Dial("tcp", strings.TrimPrefix(a.base, "http://"))
		if err != nil {
			break
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			t.Fatal("the listener did not close")
		}
	}
	select {
	case code := <-a.done:
		t.Fatalf("the program ended with %d with a request in flight", code)
	default:
	}
	_, _ = io.WriteString(conn, body[5:])
	r, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 201 {
		t.Errorf("the request in flight: %d", r.StatusCode)
	}
	select {
	case code := <-a.done:
		if code != 0 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the program did not end")
	}
}

// The root links the explorer and the OpenAPI document; a browser (Accept: text/html) is sent to the explorer, a client that
// names z0 Hypermedia is not, and without the explorer nothing is linked or redirected.
func TestTheRootLinksTheExplorerAndOpenAPIAndSendsABrowserToTheExplorer(t *testing.T) {
	t.Parallel()
	get := func(a *app, accept string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", a.base+"/", nil)
		req.Header.Set("Accept", accept)
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		b, _ := io.ReadAll(r.Body)
		return r, string(b)
	}
	const browser = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	a := start(t, envOf("Z0_STORE", "memory"), []Interface{Order{}})
	if r, _ := get(a, browser); r.StatusCode != 303 || r.Header.Get("Location") != "/_explorer" {
		t.Errorf("a browser: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	if r, _ := get(a, "application/json, text/html;q=0.1"); r.StatusCode != 406 {
		t.Errorf("a client that prefers JSON to HTML: %d", r.StatusCode)
	}
	r, body := get(a, "application/vnd.z0+json")
	if r.StatusCode != 200 || !strings.Contains(body, `"service-doc":{"href":"/_explorer"}`) || !strings.Contains(body, `"service-desc":{"href":"/openapi.json"}`) {
		t.Errorf("the entry: %d %s", r.StatusCode, body)
	}
	if r, _ := get(a, "text/html,application/vnd.z0+json"); r.StatusCode != 200 {
		t.Errorf("a client that names z0 Hypermedia: %d", r.StatusCode)
	}
	b := start(t, envOf("Z0_STORE", "memory"), []Interface{Order{}}, WithoutExplorer())
	if r, body := get(b, browser); r.StatusCode != 200 || strings.Contains(body, "explorer") {
		t.Errorf("without the explorer: %d %s", r.StatusCode, body)
	}
}

// The start prints one line for each timeout of the role that is 0, with the statement that bounds it, and nothing once all three are bounded.
func TestUnboundedTimeoutsOfTheRoleAreWarnedAboutAtStart(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	_, ddl, _ := do(t, envOf(), []Interface{Sku{}}, "ddl")
	exec(t, u, ddl)
	pu, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	role, db := pu.User.Username(), strings.TrimPrefix(pu.Path, "/")
	start := func() string {
		rs, err := resources([]Interface{Sku{}})
		if err != nil {
			t.Fatal(err)
		}
		var e syncBuffer
		a, err := newApp(context.Background(), rs, envOf("DATABASE_URL", u), &e, newConfig(nil))
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
		return e.String()
	}
	errs := start()
	for _, name := range []string{"statement_timeout", "idle_in_transaction_session_timeout", "lock_timeout"} {
		want := fmt.Sprintf(`z0: warning: %s is 0 (unbounded): ALTER ROLE "%s" IN DATABASE "%s" SET %s = '30s'`, name, role, db, name)
		if !strings.Contains(errs, want) {
			t.Errorf("no line %q in\n%s", want, errs)
		}
	}
	exec(t, u, fmt.Sprintf(`ALTER DATABASE "%s" SET statement_timeout = '30s'`, db))
	if errs = start(); strings.Contains(errs, "statement_timeout is 0") || !strings.Contains(errs, "lock_timeout is 0") {
		t.Errorf("one bounded, two not:\n%s", errs)
	}
	exec(t, u, fmt.Sprintf(`ALTER DATABASE "%s" SET idle_in_transaction_session_timeout = '1min'`, db), fmt.Sprintf(`ALTER DATABASE "%s" SET lock_timeout = '5s'`, db))
	if errs = start(); strings.Contains(errs, "timeout is 0") {
		t.Errorf("all bounded, still a warning:\n%s", errs)
	}
}
