package refund_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/refund"
	"github.com/agentum-cloud/z0/pgtest"
)

// TestMain lets the test binary print the DDL of the app (the example's resources and the ones the scenarios add): the database of a test is made
// from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("REFUND_DDL") != "" {
		opts, err := options()
		if err != nil {
			panic(err)
		}
		z0.Run(allSchemas(), opts...) // exits
	}
	os.Exit(m.Run())
}

func allSchemas() []z0.Interface { return append(refund.Schemas(), scenarioSchemas()...) }

// options are the example's (the owner, policy/seed.json) with the first tables of the scenarios' resources beside its own.
func options() ([]z0.Option, error) {
	opts, err := refund.Options()
	if err != nil {
		return nil, err
	}
	var tables []json.RawMessage // refund.Options seeds policy/seed.json already: WithSeed is a list, and a resource has one first table
	for _, r := range scenarioResources() {
		tables = append(tables, json.RawMessage(fmt.Sprintf(`{"name":"%s-access","resource":%q,"table":%s}`, strings.ReplaceAll(r, "_", "-"), r, tableJSON(peopleRow))))
	}
	merged, _ := json.Marshal(tables)
	return append(opts, z0.WithSeed(merged)), nil
}

const peopleRow = `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`

// tableJSON is a permission table of the rows (a JSON list of rows) and the inputs the rows read ("" for none).
func tableJSON(rows string, inputs ...string) string {
	in := ""
	if len(inputs) > 0 {
		in = `"inputs":[` + strings.Join(inputs, ",") + `],`
	}
	return `{"hit":"PRIORITY",` + in + `"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + rows + `]}`
}

var errNoPostgres = errors.New("no PostgreSQL")

// create makes a database of its own on the PostgreSQL of Z0_TEST_PG with the tables of the app, and points DATABASE_URL at it.
func create() (drop func(), err error) {
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("%w at %s: %v", errNoPostgres, dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return nil, err
	}
	drop = func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return drop, err
	}
	u.Path = "/" + name
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "REFUND_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		return drop, fmt.Errorf("ddl: %w", err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return drop, err
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		return drop, fmt.Errorf("apply the ddl: %w", err)
	}
	_ = os.Setenv("DATABASE_URL", u.String())
	return drop, nil
}

// database is create for a test: dropped with it, fails when no PostgreSQL answers.
func database(t *testing.T) {
	t.Helper()
	drop, err := create()
	if errors.Is(err, errNoPostgres) {
		t.Fatalf("no PostgreSQL: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
}

const aud = "https://refund.test"

// verify is the sign-in of the tests: the token is the actor. Persons: admin (the owner of the tables and the flows), ann, bob, carol, clerk and
// manager; agents: bot and bot2; viabot is ann acting through the agent bot; ann-pwd and ann-mfa are ann after a login by password, and by password
// and a second factor.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "admin", "ann", "bob", "carol", "clerk", "manager":
	case "bot", "bot2":
		p.Kind = z0.KindAgent
	case "viabot":
		p.Actor, p.Via = "ann", "bot"
	case "ann-pwd":
		p.Actor, p.Claims = "ann", map[string]any{"amr": []string{"pwd"}}
	case "ann-mfa":
		p.Actor, p.Claims = "ann", map[string]any{"amr": []string{"pwd", "mfa"}}
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

// world is the example's app on a database of its own, served over HTTP.
type world struct {
	t   *testing.T
	url string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	database(t)
	opts, err := options()
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(allSchemas(), append(opts, z0.WithAuth(aud, verify, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app)
	t.Cleanup(func() { ts.Close(); app.Close() })
	return &world{t: t, url: ts.URL}
}

// do is one request as the token tok; it answers the status, the decoded answer and the headers.
func (w *world) do(tok, method, path, body string, hdr ...string) (int, map[string]any, http.Header) {
	w.t.Helper()
	req, err := http.NewRequest(method, w.url+path, strings.NewReader(body))
	if err != nil {
		w.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.NewDecoder(bytes.NewReader(b)).Decode(&m)
	return resp.StatusCode, m, resp.Header
}

// make creates a record and answers its id; it fails the test when the create is refused.
func (w *world) make(tok, path, body string) string {
	w.t.Helper()
	code, m, _ := w.do(tok, "POST", path, body)
	id, _ := m["id"].(string)
	if code != 201 || id == "" {
		w.t.Fatalf("%s makes %s %s: %d %v", tok, path, body, code, m)
	}
	return id
}

// get is a record as the token tok.
func (w *world) get(tok, path string) map[string]any {
	w.t.Helper()
	code, m, _ := w.do(tok, "GET", path, "")
	if code != 200 {
		w.t.Fatalf("%s reads %s: %d %v", tok, path, code, m)
	}
	return m
}

// move asks the move of a record as tok, with the version of the record now; it answers the status.
func (w *world) move(tok, path, name string) int {
	w.t.Helper()
	_, _, h := w.do(tok, "GET", path, "")
	code, _, _ := w.do(tok, "POST", path+"/"+name, "", "If-Match", h.Get("ETag"))
	return code
}

// activateOn puts the version vid in force on its parent (a decision or a flow, in plural: "decisions", "flows") as admin, with the version of the parent
// now; it answers the status. A version is immutable (RT98): the parent's own activate moves the pointer.
func (w *world) activateOn(plural, pid, vid string) int {
	w.t.Helper()
	_, _, h := w.do("admin", "GET", "/"+plural+"/"+pid, "")
	code, _, _ := w.do("admin", "POST", "/"+plural+"/"+pid+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", h.Get("ETag"))
	return code
}

// patch merges body into the record as tok and answers the status.
func (w *world) patch(tok, path, body string) int {
	w.t.Helper()
	_, _, h := w.do(tok, "GET", path, "")
	code, _, _ := w.do(tok, "PATCH", path, body, "If-Match", h.Get("ETag"))
	return code
}

// items are the records of a list as the token tok.
func (w *world) items(tok, path string) []map[string]any {
	w.t.Helper()
	var out []map[string]any
	for _, x := range w.get(tok, path)["items"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

// eventually waits for f, up to pgtest.Patience.
func (w *world) eventually(what string, f func() bool) {
	w.t.Helper()
	for end := time.Now().Add(pgtest.Patience); !f(); time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("never: %s", what)
		}
	}
}

// flow makes a flow of the definition as admin and answers its id and the id of its version (a draft).
func (w *world) flow(name, def string) (fid, vid string) {
	w.t.Helper()
	fid = w.make("admin", "/flows", `{"name":"`+name+`"}`)
	return fid, w.make("admin", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+def+`}`)
}

// put puts the table (a permission table of tableJSON) in force as a new version of the permission table of the resource, as admin.
func (w *world) put(resource, table string) {
	w.t.Helper()
	_, m, _ := w.do("admin", "GET", "/decisions?resource="+resource, "")
	ds, _ := m["items"].([]any)
	if len(ds) != 1 {
		w.t.Fatalf("the decision of %s: %v", resource, m)
	}
	d, _ := ds[0].(map[string]any)["id"].(string)
	v := w.make("admin", "/decision_versions", `{"decision_id":"`+d+`","table":`+table+`}`)
	if code := w.activateOn("decisions", d, v); code != 200 {
		w.t.Fatalf("activate the table of %s: %d", resource, code)
	}
}

// activate puts the version of a flow in force: its trigger now starts runs.
func (w *world) activate(vid string) {
	w.t.Helper()
	fid, _ := w.get("admin", "/flow_versions/"+vid)["flow_id"].(string)
	if code := w.activateOn("flows", fid, vid); code != 200 {
		w.t.Fatalf("activate the version: %d", code)
	}
}

// runs are the runs of a flow.
func (w *world) runs(fid string) []map[string]any { return w.items("admin", "/flow_runs?flow_id="+fid) }

// theRun waits for the run of the flow that the n-th record started, and answers it.
func (w *world) theRun(fid string, n int) string {
	w.t.Helper()
	var id string
	w.eventually("the run of the flow", func() bool {
		if rs := w.runs(fid); len(rs) >= n {
			id, _ = rs[n-1]["id"].(string)
			return true
		}
		return false
	})
	return id
}

// ends waits for the run to leave running and answers its status.
func (w *world) ends(run string) string {
	w.t.Helper()
	var s string
	w.eventually("the run ends", func() bool {
		s, _ = w.get("admin", "/flow_runs/"+run)["status"].(string)
		return s != "running"
	})
	return s
}

// steps are the steps of a run by node.
func (w *world) steps(run string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, s := range w.items("admin", "/flow_steps?flow_run_id="+run) {
		out[s["node"].(string)] = s
	}
	return out
}

// code is the refusal code a step kept.
func code(step map[string]any) string {
	o, _ := step["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	c, _ := no["code"].(string)
	return c
}

// waitStatus is the status of the one wait of the run ("" for none).
func (w *world) waitStatus(run string) string {
	ws := w.items("admin", "/flow_waits?flow_run_id="+run)
	if len(ws) != 1 {
		return ""
	}
	s, _ := ws[0]["status"].(string)
	return s
}
