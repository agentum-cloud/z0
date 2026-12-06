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
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// seededApp is the app of the decision tables over PostgreSQL as an operator starts it: the real judge and the seed, nothing let past them.
type seededApp struct {
	ruledApp
	db *pgx.Conn
}

func newSeeded(t *testing.T, owners ...string) seededApp {
	t.Helper()
	db := emptyPG(t, "testdata/schema_decisions.sql")
	a := seededApp{ruledApp: ruledApp{decisionsAPI: decisionsAPI{t: t}}, db: db}
	a.url = a.start(owners...)
	return a
}

// start runs one more instance of the app on the database.
func (a seededApp) start(owners ...string) string {
	a.t.Helper()
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}, withOwners(owners...))
	if err != nil {
		a.t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, z0.WithAuth(aud, verify, "https://idp.test"))...)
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

// approve is tok's approval of the content of the record they read.
func (a seededApp) approve(tok string, status int, version string, texts ...string) {
	a.t.Helper()
	read := a.by("ann", 200, "GET", "/decision_versions/"+version, "")["version"]
	a.by(tok, status, "POST", "/decision_approvals", fmt.Sprintf(`{"decision_version_id":%q,"record_version":%v}`, version, read), texts...)
}

// edit changes the words of tok's draft, which is new content to approve.
func (a seededApp) edit(tok, version string, status int, texts ...string) {
	a.t.Helper()
	a.by(tok, status, "PATCH", "/decision_versions/"+version, `{"reason":"edited"}`, texts...)
}

// The seed of one owner is enough to run an app (O4 = A): no approval is asked, and nobody else gets anything.
func TestSeedOneOwnerRunsTheApp(t *testing.T) {
	logs := captureLog(t)
	a := newSeeded(t, "", "ann")
	if !strings.Contains(logs.String(), "managed by: ann") {
		t.Errorf("no operator line: %s", logs)
	}
	if got := a.count("decisions") + " " + a.count("decision_versions"); got != "8 8" { // the three decision tables and the five of the flows
		t.Fatalf("seeded %s, want 8 8", got)
	}
	a.start("ann") // a second start seeds nothing
	if got := a.count("decisions") + " " + a.count("decision_versions"); got != "8 8" {
		t.Fatalf("after a restart: %s", got)
	}
	a.by("bob", 403, "GET", "/decisions", "")
	a.by("bob", 403, "POST", "/decisions", `{"name":"mine","resource":"refund"}`)
	a.want(403, "POST", "/refunds", `{"amount":1}`) // no table yet: closed, even to the owner
	d := a.decision("refunds-access", "refund")
	v := a.version("ann", d, permTable("", row("all", "allow", actionIn(crud))))
	if status, got := a.evaluated("bob", d, `{"version_id":"`+v+`","action":"create"}`); status != 403 && status != 404 {
		t.Errorf("evaluate by another: %d %v", status, got)
	}
	if status, got := a.evaluated("ann", d, `{"version_id":"`+v+`","action":"create"}`); status != 200 || got["effect"] != "allow" {
		t.Errorf("evaluate by the owner: %d %v", status, got)
	}
	a.want(200, "POST", "/decision_versions/"+v+"/activate", "")
	a.want(201, "POST", "/refunds", `{"amount":1}`)

	// a permission table is never deleted; a value table is
	a.want(403, "DELETE", "/decisions/"+d, "", `"row":"keep-the-permission-tables"`)
	a.want(403, "DELETE", "/decisions/"+a.decisionOf("decision_version"), "", `"row":"keep-the-permission-tables"`)
	a.want(204, "DELETE", "/decisions/"+a.decision("level", ""), "")
}

// With no owner named nothing is seeded and every resource stays closed, with one line that says why.
func TestSeedWithoutAnOwnerStaysClosed(t *testing.T) {
	logs := captureLog(t)
	a := newSeeded(t, "")
	a.want(403, "GET", "/decisions", "")
	a.by("", 401, "GET", "/decisions", "")
	if a.count("decisions") != "0" || !strings.Contains(logs.String(), "z0.WithDecisionTables") {
		t.Errorf("seeded %s: %s", a.count("decisions"), logs)
	}
}

// Who may create or delete an approval is rows; an approval is never updated; only a draft's creator edits it.
func TestSeedApprovalRows(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "bot", "svc")
	d := a.decision("level", "")
	v := a.version("ann", d, levelTable)
	a.edit("bob", v, 403, `"row":"only-its-creator-edits"`)
	a.by("bob", 403, "DELETE", "/decision_versions/"+v, "", `"row":"only-its-creator-edits"`)
	a.edit("ann", v, 200)

	a.approve("svc", 403, v, `"row":"people-and-agents-approve"`) // the account of a flow
	a.approve("cal", 403, v)                                      // not an owner
	a.approve("bot", 201, v)
	a.approve("bob", 201, v)
	id := a.text(`SELECT id::text FROM decision_approvals WHERE created_by = 'bob'`)
	a.by("ann", 403, "DELETE", "/decision_approvals/"+id, "", `"row":"only-its-creator-withdraws"`)
	a.by("bob", 405, "PATCH", "/decision_approvals/"+id, `{"reason":"changed"}`, "method_not_allowed") // Immutable
	a.by("bob", 204, "DELETE", "/decision_approvals/"+id, "")
}

// Two approvals of one content by one actor, sent at once, leave one; two actors both pass.
func TestApprovalsConcurrent(t *testing.T) {
	a := newSeeded(t, "ann", "bob")
	d := a.decision("level", "")
	for round := range 5 {
		v := a.version("ann", d, levelTable)
		body := `{"decision_version_id":"` + v + `","record_version":1}`
		var wg sync.WaitGroup
		codes := make([]int, 8)
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i], _, _ = send(t, []string{"ann", "bob"}[i%2], "POST", a.url+"/decision_approvals", body)
			}()
		}
		wg.Wait()
		made := a.text(`SELECT count(*) || ' ' || count(DISTINCT created_by) FROM decision_approvals WHERE decision_version_id::text = $1`, v)
		ok := 0
		for _, c := range codes {
			if c == 201 {
				ok++
			} else if c != 409 {
				t.Errorf("round %d: %d", round, c)
			}
		}
		if made != "2 2" || ok != 2 {
			t.Fatalf("round %d: %s approvals, %d accepted: %v", round, made, ok, codes)
		}
	}
}

// One actor approves one content once, by the unique index (decision_version, record_version, created_by), with no read of the Hook: a
// second approval is the 409 of any unique index, and eight sent at once by one actor leave one. A withdrawn one holds nothing.
func TestApprovalOncePerActor(t *testing.T) {
	a := newSeeded(t, "ann", "bob")
	d := a.decision("level", "")
	v := a.version("ann", d, levelTable)
	body := `{"decision_version_id":"` + v + `","record_version":1}`
	first := a.by("bob", 201, "POST", "/decision_approvals", body)["id"].(string)
	a.by("bob", 409, "POST", "/decision_approvals", body, "unique_conflict")
	a.by("bob", 204, "DELETE", "/decision_approvals/"+first, "")
	a.by("bob", 201, "POST", "/decision_approvals", body)

	v = a.version("ann", d, levelTable)
	body = `{"decision_version_id":"` + v + `","record_version":1}`
	codes := make([]int, 8)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i], _, _ = send(t, "bob", "POST", a.url+"/decision_approvals", body) })
	}
	wg.Wait()
	if slices.Sort(codes); codes[0] != 201 || codes[1] != 409 || codes[len(codes)-1] != 409 {
		t.Errorf("eight approvals of one content by one actor at once: %v", codes)
	}
	if n := a.text(`SELECT count(*)::text FROM decision_approvals WHERE decision_version_id::text = $1`, v); n != "1" {
		t.Errorf("%s approvals stored, want 1", n)
	}
}

// fourEyes puts the documented example in force: the rows of testdata/examples/decisions-four-eyes.json added to the table of versions
// that is in force, by one owner (the seed asks nobody else).
func (a seededApp) fourEyes() {
	a.t.Helper()
	d := a.decisionOf("decision_version")
	var table, more map[string]any
	raw, err := os.ReadFile("testdata/examples/decisions-four-eyes.json")
	if err == nil {
		err = json.Unmarshal(raw, &more)
	}
	if err == nil {
		err = json.Unmarshal([]byte(a.text(`SELECT "table"::text FROM decision_versions WHERE decision_id::text = $1 AND status = 'active'`, d)), &table)
	}
	if err != nil {
		a.t.Fatal(err)
	}
	table["inputs"] = more["inputs"]
	table["rows"] = append(table["rows"].([]any), more["rows"].([]any)...)
	b, _ := json.Marshal(table)
	a.want(200, "POST", "/decision_versions/"+a.version("ann", d, string(b))+"/activate", "")
}

// seed_no_self_approval, on the documented example: an activation needs an approval of the current content by another than the creator.
func TestSeedNoSelfApproval(t *testing.T) {
	a := newSeeded(t, "ann", "bob", "svc")
	a.fourEyes()
	d := a.decision("level", "")
	const refused = `"row":"another-must-approve"`
	v := a.version("ann", d, levelTable)
	activate := func(tok string, status int, texts ...string) {
		t.Helper()
		a.by(tok, status, "POST", "/decision_versions/"+v+"/activate", "", texts...)
	}
	activate("ann", 403, refused)
	a.approve("ann", 201, v) // the creator's own approval counts for nothing
	activate("ann", 403, refused)
	a.approve("viaann", 409, v, "unique_conflict") // their agent is the same actor
	activate("viaann", 403, refused)
	a.approve("svc", 403, v) // the account of a flow cannot approve
	a.edit("bob", v, 403, `"row":"only-its-creator-edits"`)

	// an approval is of the content read: an edit leaves it behind, and one of content that is gone is refused
	a.approve("bob", 201, v)
	a.edit("ann", v, 200)
	activate("ann", 403, refused)
	a.by("bob", 409, "POST", "/decision_approvals", `{"decision_version_id":"`+v+`","record_version":1}`, "stale_record")
	a.approve("bob", 201, v)
	activate("ann", 200)

	// a version that was in force needs a new approval
	first := v
	v = a.version("ann", d, levelTable)
	a.approve("bob", 201, v)
	activate("ann", 200)
	v = first
	activate("ann", 403, refused)
	a.approve("bob", 201, v)
	activate("ann", 200)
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

// The refund example of the draft §4 and the four journeys of round table 54, under the four-eyes example: the author, the one who waits,
// the approver and an AI on /mcp.
func TestRefundJourneys(t *testing.T) {
	a := newSeeded(t, "ann", "bob")
	a.fourEyes()
	count := `[{"name":"approvals","value":{"count":{"resource":"refund_approval","where":{"all":[{"field":"refund_id","eq":{"ref":"$record.id"}},` +
		`{"field":"refund_version","eq":{"ref":"$old.version"}}]}}}}]`
	refunds := permTable(count, row("see", "allow", actionIn(`"get","list","create"`))+","+
		row("small", "allow", `{"all":[{"field":"$request.action","eq":"approve"},{"field":"amount","lte":500},{"field":"$input.approvals","gte":1}]}`)+","+
		row("large", "allow", `{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.approvals","gte":2}]}`)+","+
		row("needs-two-approvals", "deny", `{"all":[{"field":"$request.action","eq":"approve"},{"field":"amount","gt":500},{"field":"$input.approvals","lt":2}]}`))

	// the author: drafts, tries the draft on given data, another approves it, it is activated
	d := a.decision("refunds-access", "refund")
	v := a.version("ann", d, refunds)
	if status, got := a.evaluated("ann", d, `{"version_id":"`+v+`","action":"approve","record":{"amount":100},"old":{"version":1},"inputs":{"approvals":1}}`); status != 200 || got["row"] != "small" {
		t.Fatalf("evaluate the draft: %d %v", status, got)
	}
	a.want(403, "POST", "/decision_versions/"+v+"/activate", "", `"row":"another-must-approve"`)
	a.approve("bob", 201, v)
	a.want(200, "POST", "/decision_versions/"+v+"/activate", "")
	approvals := a.version("ann", a.decision("refund-approvals-access", "refund_approval"), permTable("", row("all", "allow", actionIn(`"get","list","create"`))))
	a.approve("bob", 201, approvals)
	a.want(200, "POST", "/decision_versions/"+approvals+"/activate", "")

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

// force-activate puts the seed's three tables back whatever is in force, for the owners of the app.
func TestDecisionsForceActivate(t *testing.T) {
	a := newSeeded(t, "ann")
	versions := a.decisionOf("decision_version")
	v := a.version("ann", versions, permTable("", row("see", "allow", actionIn(`"get","list"`))))
	a.want(200, "POST", "/decision_versions/"+v+"/activate", "")
	a.want(403, "POST", "/decision_versions", versionOf(versions, permTable("", anyRow))) // locked out
	force := func(version string, owners ...string) (string, error) {
		t.Helper()
		return forceOf(t, owners)(version, "locked out")
	}
	if _, err := force("3", "ann"); err == nil {
		t.Error("a version was accepted")
	}
	if _, err := force(decision.SeedVersion); err == nil {
		t.Error("the tables were put back for no owner")
	}
	e, err := force(decision.SeedVersion, "ann")
	if err != nil || e == "" || a.text(`SELECT action || ' ' || key FROM z0_operator_log ORDER BY at DESC LIMIT 1`) != "policy.force_activate seed" {
		t.Fatalf("force: %+v %v", e, err)
	}
	a.want(201, "POST", "/decision_versions", versionOf(versions, permTable("", anyRow)))
	if got := a.text(`SELECT count(*) FILTER (WHERE status = 'active') || ' ' || count(*) FILTER (WHERE status = 'retired') FROM decision_versions`); got != "8 9" {
		t.Errorf("active and retired: %s, want 8 9", got)
	}
}

// forceOf is the force-activate of the judge of an app of refunds, for the owners and the seed data, over the database of the test
// (DATABASE_URL) through core's store: what `policy force-activate` runs.
func forceOf(t *testing.T, owners []string, seed ...byte) func(version, reason string) (string, error) {
	t.Helper()
	app, j, err := assemble([]z0.Interface{Refund{}, RefundApproval{}}, z0.InMemory(), z0.WithDecisionTables(owners), z0.WithSeed(seed))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st, err := postgres.New(ctx, pool, slices.Collect(maps.Values(j.App().Resources)), model.OperatorLogTable)
	if err != nil {
		t.Fatal(err)
	}
	return func(version, reason string) (d string, err error) {
		wctx := model.WithAt(ctx)
		err = st.Do(wctx, func(tx model.Tx) (err error) { d, err = j.Force(wctx, tx, version, reason); return err })
		return d, err
	}
}

// The way back works when a live decision already holds the name the seed would give the new permission table.
func TestForceActivateWithTheNameTaken(t *testing.T) {
	a := newSeeded(t, "ann")
	name := a.text(`SELECT name FROM decisions WHERE resource = 'decision_version'`)
	a.text(`UPDATE decisions SET deleted_at = now() WHERE resource = 'decision_version' RETURNING id::text`)
	a.want(201, "POST", "/decisions", `{"name":"`+name+`"}`)
	if _, err := forceOf(t, []string{"ann"})(decision.SeedVersion, "the table was deleted"); err != nil {
		t.Fatalf("force: %v", err)
	}
	a.want(201, "POST", "/decision_versions", versionOf(a.decisionOf("decision_version"), permTable("", anyRow)))
}

// TestSeedFile: the app's own first tables are put in force beside the module's, only while there is no decision, and a fault stops the start.
func TestSeedFile(t *testing.T) {
	db := emptyPG(t, "testdata/schema_decisions.sql")
	a := seededApp{ruledApp: ruledApp{decisionsAPI: decisionsAPI{t: t}}, db: db}
	var file []byte
	write := func(rows string) {
		file = []byte(`[{"name":"refunds","resource":"refund","table":` + permTable("", rows) + `}]`)
	}
	write(`{"key":"all","when":{"field":"$actor.id","in":["@nobody"]},"then":{"effect":"maybe"}}`)
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}, withSeed(file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := z0.New(schemas, append(opts, z0.WithAuth(aud, verify, "https://idp.test"))...); err == nil {
		t.Fatal("started with a faulty seed file")
	}
	write(`{"key":"owners","when":{"field":"$actor.id","in":["ann"]},"then":{"effect":"allow"}}`)
	a.url = a.start("ann")
	a.url = a.startSeeded(file, "ann")
	a.want(403, "POST", "/refunds", `{"amount":1}`) // the app had decisions already: the file is not read
	if _, err := db.Exec(context.Background(), `TRUNCATE decisions, decision_versions CASCADE`); err != nil {
		t.Fatal(err)
	}
	a.url = a.startSeeded(file, "ann")
	a.want(201, "POST", "/refunds", `{"amount":1}`)
	a.by("bob", 403, "POST", "/refunds", `{"amount":1}`)
	a.want(200, "GET", "/decisions", "", `"refunds"`)
}

// TestSeedOnePath: the start and `policy force-activate` run one seed through core's store, on the memory store and on PostgreSQL: the
// same tables in force (core's three for the owners, and the app's of WithSeed) and one row of the operator log each; a start of an app
// that has had a decision seeds nothing.
func TestSeedOnePath(t *testing.T) {
	seed := []byte(`[{"name":"refunds","resource":"refund","table":` + permTable("", anyRow) + `}]`)
	app, j, err := assemble([]z0.Interface{Refund{}, RefundApproval{}}, z0.InMemory(), z0.WithDecisionTables([]string{"ann"}), z0.WithSeed(seed),
		z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	mem := ruledApp{decisionsAPI: decisionsAPI{t: t, url: ts.URL}}
	mem.want(200, "GET", "/decisions", "", `"refunds"`, `"decisions-access"`) // the app start seeded the memory store
	mem.by("bob", 403, "GET", "/decisions", "")

	db := emptyPG(t, "testdata/schema_decisions.sql")
	a := seededApp{ruledApp: ruledApp{decisionsAPI: decisionsAPI{t: t}}, db: db}
	a.url = a.startSeeded(seed, "ann")
	if got := a.text(`SELECT count(*) || ' ' || string_agg(action || ' ' || key, ',') FROM z0_operator_log`); got != "1 policy.seed seed" {
		t.Fatalf("the start logged %q", got)
	}
	pool, err := pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	pg, err := postgres.New(context.Background(), pool, slices.Collect(maps.Values(j.App().Resources)), model.OperatorLogTable)
	if err != nil {
		t.Fatal(err)
	}
	for name, st := range map[string]model.Store{"memory": memstore.New(slices.Collect(maps.Values(j.App().Resources))...), "postgres": pg} {
		logged := 0
		run := func(f func(ctx context.Context, tx model.Tx) error) string {
			t.Helper()
			ctx := model.WithAt(context.Background())
			var tables string
			if err := st.Do(ctx, func(tx model.Tx) error {
				if err := f(ctx, countingTx{tx, &logged}); err != nil {
					return err
				}
				tables, err = inForceTables(tx)
				return err
			}); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return tables
		}
		start := func(ctx context.Context, tx model.Tx) error { _, err := j.Start(ctx, tx); return err }
		force := func(ctx context.Context, tx model.Tx) error {
			_, err := j.Force(ctx, tx, decision.SeedVersion, "locked out")
			return err
		}
		if name == "memory" {
			if first := run(start); logged != 1 || !strings.Contains(first, "refund=") {
				t.Fatalf("memory start: %d rows logged, tables %s", logged, first)
			}
		}
		was := run(start) // PostgreSQL: the app start above seeded it already
		if logged != map[string]int{"memory": 1, "postgres": 0}[name] {
			t.Errorf("%s: a start after the seed logged %d", name, logged)
		}
		if now := run(force); now != was || logged != map[string]int{"memory": 2, "postgres": 1}[name] {
			t.Errorf("%s: force-activate left %s (was %s), logged %d", name, now, was, logged)
		}
	}
	if got := a.text(`SELECT count(*) FILTER (WHERE status = 'active') || ' ' || count(*) FILTER (WHERE status = 'retired') FROM decision_versions`); got != "9 9" {
		t.Errorf("postgres: active and retired after the force: %s, want 9 9", got)
	}
}

// countingTx counts the rows of the operator log its writes append.
type countingTx struct {
	model.Tx
	n *int
}

func (c countingTx) AppendOperatorLog(r model.OperatorLogRow) error {
	*c.n++
	return c.Tx.AppendOperatorLog(r)
}

// inForceTables is each resource with a decision, and the table of its version in force, sorted.
func inForceTables(tx model.Tx) (string, error) {
	ds, err := tx.List(decision.ResDecision, model.Query{SortField: "created_at", SortType: model.Time, Limit: 100})
	if err != nil {
		return "", err
	}
	var out []string
	for _, d := range ds {
		v, _, err := tx.Get(decision.ResVersion, decision.Str(d, "active_version_id"))
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(v["table"])
		out = append(out, decision.Str(d, "resource")+"="+string(b))
	}
	slices.Sort(out)
	return strings.Join(out, ";"), nil
}

// startSeeded is start with the app's seed data.
func (a seededApp) startSeeded(file []byte, owners ...string) string {
	a.t.Helper()
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}, withOwners(owners...), withSeed(file))
	if err != nil {
		a.t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, z0.WithAuth(aud, verify, "https://idp.test"))...)
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	a.t.Cleanup(ts.Close)
	return ts.URL
}
