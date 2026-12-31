// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// coreTables is how many permission tables core puts in force for the owners at a start: the entries of its seed document, the one source of
// the count (a new core resource with a table changes the document and no test).
func coreTables(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile("../seeds/decisions.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct{ Resource string }
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// seededApp is the app of the decision tables over PostgreSQL as an operator starts it: the real judge and the seed, nothing let past them.
type seededApp struct {
	ruledApp
	db   *pgx.Conn
	pool *pgxpool.Pool
}

func newSeeded(t *testing.T, owners ...string) seededApp {
	t.Helper()
	db, pool := emptyPG(t, "testdata/schema_decisions.sql")
	a := seededApp{ruledApp: ruledApp{decisionsAPI: decisionsAPI{t: t}}, db: db, pool: pool}
	a.url = a.start(owners...)
	return a
}

// start runs one more instance of the app on the database.
func (a seededApp) start(owners ...string) string {
	a.t.Helper()
	a.t.Setenv("Z0_OWNER", strings.Join(owners, ",")) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		a.t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, z0.WithPool(a.pool), z0.WithAuth(aud, verify, "https://idp.test"))...)
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	a.t.Cleanup(ts.Close)
	return ts.URL
}

// text is the one value of a query.
func (a seededApp) text(query string, args ...any) (s string) {
	a.t.Helper()
	if err := a.db.QueryRow(context.Background(), query, args...).Scan(&s); err != nil {
		a.t.Fatalf("%s: %v", query, err)
	}
	return s
}

func (a seededApp) decisionOf(resource string) string {
	a.t.Helper()
	return a.text(`SELECT id::text FROM decisions WHERE resource = $1 AND deleted_at IS NULL`, resource)
}

func (a seededApp) count(table string) string {
	a.t.Helper()
	return a.text(`SELECT count(*)::text FROM ` + table)
}

// version makes tok's draft of the table and returns its id.
func (a seededApp) version(tok, decision, table string) string {
	a.t.Helper()
	return a.by(tok, 201, "POST", "/decision_versions", versionOf(decision, table))["id"].(string)
}

// The seed of one owner is enough to run an app: no approval is asked, and nobody else gets anything.
//
//testhygiene:serial slog.SetDefault: it reads the process log; t.Setenv: the environment is the process's
func TestSeedOneOwnerRunsTheApp(t *testing.T) {
	logs := captureLog(t)
	a := newSeeded(t, "", "ann")
	if !strings.Contains(logs.String(), "managed by: ann") {
		t.Errorf("no operator line: %s", logs)
	}
	core := coreTables(t)
	want := fmt.Sprintf("%d %[1]d", core)
	if got := a.count("decisions") + " " + a.count("decision_versions"); got != want { // core's tables, one version each
		t.Fatalf("seeded %s, want %s", got, want)
	}
	a.start("ann") // a second start seeds nothing
	if got := a.count("decisions") + " " + a.count("decision_versions"); got != want {
		t.Fatalf("after a restart: %s, want %s", got, want)
	}
	a.by("bob", 403, "GET", "/decisions", "")
	a.by("bob", 403, "POST", "/decisions", `{"name":"mine","resource":"refund"}`)
	a.want(403, "POST", "/refunds", `{"amount":1}`) // no table yet: closed, even to the owner
	d := a.decision("refunds-access", "refund")
	v := a.version("ann", d, permTable("", row("all", "allow", actionIn(crud))))
	if status, got := a.evaluated("bob", d, `{"version_id":"`+v+`","action":"create","new":{"amount":1}}`); status != 403 && status != 404 {
		t.Errorf("evaluate by another: %d %v", status, got)
	}
	if status, got := a.evaluated("ann", d, `{"version_id":"`+v+`","action":"create","new":{"amount":1}}`); status != 200 || got["effect"] != "allow" {
		t.Errorf("evaluate by the owner: %d %v", status, got)
	}
	a.activate(200, "/decision_versions/"+v)
	a.want(201, "POST", "/refunds", `{"amount":1}`)

	// a permission table is never deleted; a value table is
	a.want(403, "DELETE", "/decisions/"+d, "", `"row":"keep-the-permission-tables"`)
	a.want(403, "DELETE", "/decisions/"+a.decisionOf("decision_version"), "", `"row":"keep-the-permission-tables"`)
	a.want(204, "DELETE", "/decisions/"+a.decision("level", ""), "")
}

// With no owner named nothing is seeded and every resource stays closed, with one line that says why.
//
//testhygiene:serial slog.SetDefault: it reads the process log; t.Setenv: the environment is the process's
func TestSeedWithoutAnOwnerStaysClosed(t *testing.T) {
	logs := captureLog(t)
	a := newSeeded(t, "")
	a.want(403, "GET", "/decisions", "")
	a.by("", 401, "GET", "/decisions", "")
	if a.count("decisions") != "0" || !strings.Contains(logs.String(), "no owner (Z0_OWNER, <app> init --owner)") {
		t.Errorf("seeded %s: %s", a.count("decisions"), logs)
	}
}

// mcp calls the tool run or open as tok and returns what the AI reads.
func (a seededApp) mcp(tok, tool, args string) string {
	a.t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
	r, _ := http.NewRequest("POST", a.url+"/mcp", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		a.t.Fatalf("mcp %s %s: %d %s", tool, args, resp.StatusCode, out)
	}
	return string(out)
}

// The refund example and four journeys: the author, the one who waits, the approver and an AI on /mcp.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestRefundJourneys(t *testing.T) {
	a := newSeeded(t, "ann", "bob")
	count := `[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"all":[{"field":"refund_id","eq":{"ref":"$record.id"}},` +
		`{"field":"refund_version","eq":{"ref":"$old.version"}}]}}}}]`
	refunds := permTable(count, row("see", "allow", actionIn(`"get","list","create"`))+","+
		row("small", "allow", `{"all":[{"field":"$request.action","eq":"approve"},{"field":"amount","lte":500},{"field":"$input.approvals","gte":1}]}`)+","+
		row("large", "allow", `{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.approvals","gte":2}]}`)+","+
		row("needs-two-approvals", "deny", `{"all":[{"field":"$request.action","eq":"approve"},{"field":"amount","gt":500},{"field":"$input.approvals","lt":2}]}`))

	// the author: drafts, tries the draft on a refund made up, another approves it, it is activated
	d := a.decision("refunds-access", "refund")
	v := a.version("ann", d, refunds)
	approvals := a.version("ann", a.decision("refund-approvals-access", "refund_approval"), permTable("", row("all", "allow", actionIn(`"get","list","create"`))))
	a.activate(200, "/decision_versions/"+approvals)
	status, got := a.evaluated("ann", d, `{"version_id":"`+v+`","action":"approve","record":{"id":"11111111-1111-4111-8111-111111111111","amount":100,"status":"pending","version":1}}`)
	if near, _ := got["near"].(map[string]any); status != 200 || got["effect"] != "deny" || near["row"] != "small" || !reflect.DeepEqual(near["failed"], []any{"/rows/1/when/all/2"}) {
		t.Fatalf("the draft on a refund that nobody approved: %d %v", status, got)
	}
	a.activate(200, "/decision_versions/"+v)

	// the one who waits
	id := a.by("cal", 201, "POST", "/refunds", `{"amount":800}`)["id"].(string)
	a.by("cal", 403, "POST", "/refunds/"+id+"/approve", "", `"row":"needs-two-approvals"`, `"decision":"refunds-access"`)

	// the approvers
	a.by("bob", 200, "GET", "/refunds?status=pending", "", id)
	yes := fmt.Sprintf(`{"refund_id":%q,"refund_version":%v}`, id, a.by("bob", 200, "GET", "/refunds/"+id, "")["version"])
	a.by("bob", 201, "POST", "/refund_approvals", yes)
	a.by("bob", 403, "POST", "/refunds/"+id+"/approve", "", `"row":"needs-two-approvals"`)
	a.by("ann", 201, "POST", "/refund_approvals", yes)
	a.by("bob", 200, "POST", "/refunds/"+id+"/approve", "")

	// an AI, like a person, over /mcp: it reads the row of a refusal, tries with a dry run, approves and presses
	small := a.by("cal", 201, "POST", "/refunds", `{"amount":100}`)["id"].(string)
	press := `{"href":"/refunds/` + small + `","control":"approve","version":1}`
	if out := a.mcp("bot", "run", press); !strings.Contains(out, "no control approve") { // a control the table refuses is not offered
		t.Fatalf("approve before an approval: %s", out)
	}
	dry := `{"href":"","control":"batch","input":{"dry_run":true,"operations":[{"resource":"refunds","op":"approve","id":"` + small + `","if_match":1}]}}`
	if out := a.mcp("bot", "run", dry); !strings.Contains(out, `\"row\":\"default\"`) || !strings.Contains(out, "refunds-access") {
		t.Fatalf("the refusal the AI reads: %s", out)
	}
	if out := a.mcp("bot", "run", `{"href":"/refund_approvals","control":"create","input":{"refund_id":"`+small+`","refund_version":1}}`); !strings.Contains(out, "201") {
		t.Fatalf("the AI approves: %s", out)
	}
	a.mcp("bot", "run", press)
	if got := a.by("cal", 200, "GET", "/refunds/"+small, ""); got["status"] != "approved" {
		t.Errorf("after the AI: %v", got)
	}
}

// TestSeedFile: the fixture's tables are put in force beside the platform's, only while there is no decision, and a fault stops the start.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestSeedFile(t *testing.T) {
	db, pool := emptyPG(t, "testdata/schema_decisions.sql")
	a := seededApp{ruledApp: ruledApp{decisionsAPI: decisionsAPI{t: t}}, db: db, pool: pool}
	var file []byte
	write := func(rows string) {
		file = []byte(`[{"name":"refunds","resource":"refund","table":` + permTable("", rows) + `}]`)
	}
	write(`{"key":"all","when":{"field":"$actor.id","in":["@nobody"]},"then":{"effect":"maybe"}}`)
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}, withSeed(file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := z0.New(schemas, append(opts, z0.WithPool(pool), z0.WithAuth(aud, verify, "https://idp.test"))...); err == nil {
		t.Fatal("started with a faulty seed file")
	}
	write(`{"key":"owners","when":{"field":"$actor.id","in":["ann"]},"then":{"effect":"allow"}}`)
	a.url = a.start("ann")
	a.url = a.startSeeded(file, "ann")
	a.want(403, "POST", "/refunds", `{"amount":1}`) // the app had decisions already: the file is not read
	if _, err := db.Exec(context.Background(), `TRUNCATE decisions, decision_versions, z0_owner CASCADE`); err != nil {
		t.Fatal(err)
	}
	a.url = a.startSeeded(file, "ann")
	a.want(201, "POST", "/refunds", `{"amount":1}`)
	a.by("bob", 403, "POST", "/refunds", `{"amount":1}`)
	a.want(200, "GET", "/decisions", "", `"refunds"`)
}

// TestSeedOnePath: the start runs one seed through core's store, on PostgreSQL: the tables in force (core's three for the owners, and
// the test fixture's); a start of an app that has had a decision seeds nothing and declares nothing.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestSeedOnePath(t *testing.T) {
	seed := []byte(`[{"name":"refunds","resource":"refund","table":` + permTable("", anyRow) + `}]`)
	j, err := judgeOf([]z0.Interface{Refund{}, RefundApproval{}}, platformtest.Fixture(seed),
		z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	db, pool := emptyPG(t, "testdata/schema_decisions.sql")
	a := seededApp{ruledApp: ruledApp{decisionsAPI: decisionsAPI{t: t}}, db: db, pool: pool}
	a.url = a.startSeeded(seed, "ann")
	a.want(200, "GET", "/decisions", "", `"refunds"`, `"decisions-access"`) // the app start seeded the store
	a.by("bob", 403, "GET", "/decisions", "")
	pg, err := postgres.New(context.Background(), pool, slices.Collect(maps.Values(j.App().Resources)), model.OwnerTable)
	if err != nil {
		t.Fatal(err)
	}
	logged := 0
	run := func(f func(ctx context.Context, tx model.Tx) error) string {
		t.Helper()
		ctx := model.WithAt(context.Background())
		var tables string
		if err := pg.Do(ctx, func(tx model.Tx) error {
			if err := f(ctx, countingTx{tx, &logged}); err != nil {
				return err
			}
			tables, err = inForceTables(tx)
			return err
		}); err != nil {
			t.Fatalf("postgres: %v", err)
		}
		return tables
	}
	start := func(ctx context.Context, tx model.Tx) error { // the declaration of the start with the same set, then its compile
		if _, _, err := j.Declare(ctx, tx, []string{"ann"}, nil, func(_ context.Context, key string) (string, error) { return key, nil }); err != nil {
			return err
		}
		_, err := j.Start(tx)
		return err
	}
	const inForce = `SELECT count(*) FILTER (WHERE active_version_id IS NOT NULL) || ' ' || (SELECT count(*) FROM decision_versions) FROM decisions`
	before := a.text(inForce)
	was := run(start) // the app start above seeded it already
	if logged != 0 {
		t.Errorf("postgres: a start after the seed declared %d owners", logged)
	}
	if now := run(start); now != was {
		t.Errorf("postgres: a second start changed the tables: %s, was %s", now, was)
	}
	if got := a.text(inForce); got != before {
		t.Errorf("postgres: in force and versions after a second start: %s, want %s", got, before)
	}
}

// countingTx counts the owner declarations its writes make (a set declared before makes none).
type countingTx struct {
	model.Tx
	n *int
}

func (c countingTx) DeclareOwners(r model.OwnerRow) (bool, bool, error) {
	inserted, last, err := c.Tx.DeclareOwners(r)
	if inserted {
		*c.n++
	}
	return inserted, last, err
}

// inForceTables is each resource with a decision, and the table of its version in force, sorted.
func inForceTables(tx model.Tx) (string, error) {
	ds, err := tx.List(model.ResDecision, model.Query{SortField: "created_at", SortType: model.Time, Limit: 100})
	if err != nil {
		return "", err
	}
	var out []string
	for _, d := range ds {
		v, _, err := tx.Get(model.ResDecisionVersion, versionlife.Str(d, "active_version_id"))
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(v["table"])
		out = append(out, versionlife.Str(d, "resource")+"="+string(b))
	}
	slices.Sort(out)
	return strings.Join(out, ";"), nil
}

// startSeeded is start with the fixture's tables.
func (a seededApp) startSeeded(file []byte, owners ...string) string {
	a.t.Helper()
	a.t.Setenv("Z0_OWNER", strings.Join(owners, ",")) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}, withSeed(file))
	if err != nil {
		a.t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, z0.WithPool(a.pool), z0.WithAuth(aud, verify, "https://idp.test"))...)
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	a.t.Cleanup(ts.Close)
	return ts.URL
}

// A hand-over restores core's tables. The start names every changed table,
// including the version it replaced. Declaring the same set changes nothing.
//
//testhygiene:serial slog.SetDefault: it reads the process log; t.Setenv: the environment is the process's
func TestNewOwnersAreToldWhatIsReplaced(t *testing.T) {
	a := newSeeded(t, "ann")
	was := map[string]string{}
	for _, resource := range []string{"approval", "approval_request"} {
		d := a.decisionOf(resource)
		table := a.text(`SELECT jsonb_set(v."table", '{rows,0,key}', '"edited"')::text
			FROM decisions d JOIN decision_versions v ON d.active_version_id=v.id WHERE d.id=$1`, d)
		v := a.version("ann", d, table)
		a.activate(200, "/decision_versions/"+v)
		was[resource] = v
	}
	logs := captureLog(t)
	const note = "the new owners replace"
	a.start("ann")
	if strings.Contains(logs.String(), note) {
		t.Fatalf("the same owners: %s", logs)
	}
	a.start("bob")
	if strings.Count(logs.String(), note) != len(was) {
		t.Errorf("the new owners: %s", logs)
	}
	for resource, v := range was {
		if !strings.Contains(logs.String(), v) || !strings.Contains(logs.String(), resource) {
			t.Errorf("the start did not name %s, version %s: %s", resource, v, logs)
		}
		if id := a.text("SELECT active_version_id::text FROM decisions WHERE resource=$1", resource); id == v {
			t.Errorf("%s still has %s in force", resource, v)
		}
	}
}
