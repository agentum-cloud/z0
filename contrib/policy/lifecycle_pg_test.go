// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

var lcScopes = []string{
	"policy_versions:read", "policy_versions:create", "policy_versions:update", "policy_versions:check", "policy_versions:activate",
	"policy_versions:discard", "policy_head:read", "policy_approvals:read", "policy_approvals:create", "policy_activations:read",
	"orders:read", "orders:create", "tags:read",
}

// verifyLC: ann, bob and cat are persons; bot is an agent with a token of its own; viaann is ann acting through bot; unk has no kind.
func verifyLC(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Scopes: lcScopes, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "ann", "bob", "cat":
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "bot":
		p.Kind = z0.KindAgent
	case "unk":
		p.Kind = z0.KindUnknown
	case "sys":
		p.Kind = z0.KindSystem
	case "noscope":
		p.Scopes = nil
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

const (
	// the one-person default: every class decided by one approval of anyone, the writer included
	metaOne = `{"classes":{
 "ordinary":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "narrows":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "widens":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "meta":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]}}}`
	// four eyes: widening and meta changes need two persons, neither a writer
	metaFour = `{"classes":{
 "ordinary":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "narrows":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "widens":{"need":2,"apart":true,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "meta":{"need":2,"apart":true,"moves":["policy.approve","policy.activate","policy.acknowledge"]}},"person_only":["policy.approve","policy.activate","policy.acknowledge"]}`
)

func docOf(meta, rows string) string {
	return fmt.Sprintf(`{"schema":1,"tables":[{"key":"orders","resource":"order","hit":"PRIORITY","outputs":%s,"rows":%s}],"meta":%s}`, outputsJSON, rows, meta)
}

const (
	rowA = `{"key":"a","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`
	rowB = `{"key":"b","when":{"all":[{"field":"$request.action","eq":"update"}]},"then":{"effect":"allow"}}`
	rowD = `{"key":"d","when":{"all":[{"field":"$request.kind","eq":"service"}]},"then":{"effect":"deny"}}`
)

type lc struct {
	t   *testing.T
	url string
	db  *pgx.Conn
}

// theEngine is the engine of the app newLC started last: the tests change its population and seed through it.
var theEngine *engine

func setPopulation(t *testing.T, f Population) {
	t.Helper()
	theEngine.mu.Lock()
	theEngine.pop = f
	theEngine.mu.Unlock()
}

func seedCtx(ctx context.Context) context.Context { return withEngine(ctx, theEngine) }

func people() ([]lifecycle.Present, error) {
	return []lifecycle.Present{{Actor: "ann", Kind: z0.KindPerson}, {Actor: "bob", Kind: z0.KindPerson}, {Actor: "cat", Kind: z0.KindPerson}, {Actor: "bot", Kind: z0.KindAgent}}, nil
}

// newLC starts an app over PostgreSQL with the seed document in force.
func newLC(t *testing.T, seed string) *lc {
	t.Helper()
	return newLCWith(t, seed, "testdata/schema_app.sql", []z0.Interface{Order{}, Tag{}, Membership{}})
}

// newLCWith is newLC for an app of other resources, whose tables are in ddlFile.
func newLCWith(t *testing.T, seed, ddlFile string, resources []z0.Interface) *lc {
	t.Helper()
	db := newPG(t)
	app, err := os.ReadFile(ddlFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(context.Background(), string(app)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_SCHEMA_CHECK", "warn") // the two indexes of the module's SQL are not declarations of z0
	resetCatalogue()
	theEngine = newEngine(WithPopulation(func(context.Context) ([]lifecycle.Present, error) { return people() }))
	schemas, err := Schemas(resources)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	if seed != "" {
		if err := Seed(seedCtx(ctx), tx, []byte(seed), "the first policy"); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := z0.New(schemas, append(theEngine.options(), z0.WithAuth(aud, verifyLC, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	return &lc{t: t, url: ts.URL, db: db}
}

func (l *lc) do(tok, method, path, body string, hdr ...string) (int, string) {
	l.t.Helper()
	code, out, _ := send(l.t, tok, method, l.url+path, body, hdr...)
	return code, out
}

func (l *lc) get(tok, path string) (int, map[string]any, string) {
	l.t.Helper()
	code, body, h := send(l.t, tok, "GET", l.url+path, "")
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	return code, m, h.Get("ETag")
}

// propose writes a draft with the document and returns its id.
func (l *lc) propose(tok, doc string) string {
	l.t.Helper()
	code, out := l.do(tok, "POST", "/policy_versions", `{"title":"v","reason":"why","document":`+doc+`}`)
	if code != 201 {
		l.t.Fatalf("propose by %s: %d %s", tok, code, out)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	return m["id"].(string)
}

// move makes the move of the version as tok and answers the status code.
func (l *lc) move(tok, id, name string) (int, string) {
	l.t.Helper()
	body := `{}`
	if name == "activate" { // these tests are about the approvals and the moves: the widening a document carries is acknowledged
		body = `{"acknowledge":["widens","may_widen","incomplete"]}`
	}
	return l.moveWith(tok, id, name, body)
}

func (l *lc) approve(tok, id string) int {
	l.t.Helper()
	code, _ := l.do(tok, "POST", "/policy_approvals", `{"policy_version_id":"`+id+`","reason":"read it"}`)
	return code
}

func (l *lc) status(id string) string {
	l.t.Helper()
	var s string
	if err := l.db.QueryRow(context.Background(), `SELECT status FROM policy_versions WHERE id = $1`, id).Scan(&s); err != nil {
		l.t.Fatal(err)
	}
	return s
}

func (l *lc) head() string {
	l.t.Helper()
	var s *string
	if err := l.db.QueryRow(context.Background(), `SELECT active_id::text FROM policy_head`).Scan(&s); err != nil || s == nil {
		l.t.Fatalf("head: %v", err)
	}
	return *s
}

func TestLifecycleOnePersonDefaultOnThenOffByTheSamePerson(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v2 := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("ann", v2, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	if code, out := l.move("ann", v2, "activate"); code == 200 {
		t.Fatalf("activated with no approval: %s", out)
	}
	if code := l.approve("ann", v2); code != 201 {
		t.Fatalf("approve by the writer under the one-person default: %d", code)
	}
	if code, out := l.move("ann", v2, "activate"); code != 200 {
		t.Fatalf("activate: %d %s", code, out)
	}
	if l.head() != v2 || l.status(v2) != StatusActive {
		t.Fatalf("head %s status %s", l.head(), l.status(v2))
	}
}

const metaWho = `{"who":["ann","bob"],"classes":{
 "ordinary":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "narrows":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "widens":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]},
 "meta":{"need":1,"apart":false,"moves":["policy.approve","policy.activate","policy.acknowledge"]}}}`

// ship makes a version of the document by tok, checks it, has each of approvers approve it and activates it as tok; it answers the last code.
// A check the document fails (422: the lock-out refuses at the check) ends it there with that code, and the version stays a draft.
func (l *lc) ship(tok, doc string, approvers ...string) (string, int) {
	l.t.Helper()
	id := l.propose(tok, doc)
	if code, out := l.move(tok, id, "check"); code == 422 {
		if l.status(id) != StatusDraft {
			l.t.Fatalf("a refused check changed the version: %s", l.status(id))
		}
		return id, code
	} else if code != 200 {
		l.t.Fatalf("check: %d %s", code, out)
	}
	for _, a := range approvers {
		if code := l.approve(a, id); code != 201 {
			l.t.Fatalf("approve by %s: %d", a, code)
		}
	}
	// the activation acknowledges a may_lock_out the document can carry (three persons under four eyes): the tests of the class are about the approvals
	_, _, etag := l.get("ann", "/policy_versions/"+id)
	code, _ := l.do(tok, "POST", "/policy_versions/"+id+"/activate", `{"acknowledge":["may_lock_out","widens","may_widen","incomplete"]}`, "If-Match", etag)
	return id, code
}

func (l *lc) want(code int, tok, method, path, body string) {
	l.t.Helper()
	if got, out := l.do(tok, method, path, body); got != code {
		l.t.Fatalf("%s %s by %s: %d, want %d: %s", method, path, tok, got, code, out)
	}
}

func TestLifecycleJudgedByThePredecessor(t *testing.T) {
	l := newLC(t, docOf(metaFour, `[`+rowA+`]`))
	// the candidate weakens the meta rows to the one-person default: it is still decided by the rows in force (a meta change: two persons, apart)
	v2 := l.propose("ann", docOf(metaOne, `[`+rowA+`]`))
	if code, out := l.move("ann", v2, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.approve("ann", v2) != 403 {
		t.Fatal("the writer approved under rows that keep the confirmers apart")
	}
	if l.approve("bob", v2) != 201 {
		t.Fatal("bob")
	}
	if code, _ := l.move("ann", v2, "activate"); code == 200 {
		t.Fatal("one approval activated a meta change that needs two")
	}
	if l.approve("cat", v2) != 201 {
		t.Fatal("cat")
	}
	if code, out := l.move("ann", v2, "activate"); code != 200 {
		t.Fatalf("activate with two approvals: %d %s", code, out)
	}
	// now the rows in force are the weak ones: the next change needs one approval, from anyone
	if _, code := l.ship("bob", docOf(metaOne, `[`+rowA+`,`+rowB+`]`), "bob"); code != 200 {
		t.Fatalf("the one-person default: %d", code)
	}
}

func TestLifecycleTheMetaRowsEvaluateEveryDecision(t *testing.T) {
	l := newLC(t, docOf(metaFour, `[`+rowA+`]`))
	doc := docOf(metaFour, `[`+rowA+`,`+rowB+`]`)
	for _, tok := range []string{"unk", "sys"} {
		l.want(403, tok, "POST", "/policy_versions", `{"title":"v","reason":"why","document":`+doc+`}`)
	}
	v := l.propose("ann", doc)
	if code, out := l.move("ann", v, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	for _, tok := range []string{"unk", "sys", "bot", "viaann", "noscope"} { // not a person for themselves, no kind, no scope
		if l.approve(tok, v) != 403 {
			t.Fatalf("%s approved a change whose approval is kept to persons", tok)
		}
	}
	if l.approve("bob", v) != 201 {
		t.Fatal("bob is a person apart from the writer")
	}
}

func TestLifecycleTheClassIsComputedByTheServer(t *testing.T) {
	l := newLC(t, docOf(metaFour, `[`+rowA+`]`))
	l.want(400, "ann", "POST", "/policy_versions", `{"title":"v","reason":"why","class":"narrows","document":`+docOf(metaFour, `[`+rowA+`,`+rowB+`]`)+`}`)
	// no analyzer reads a change of the tables: a deny row more is judged as widening, like an allow row more, and needs two
	if _, code := l.ship("ann", docOf(metaFour, `[`+rowA+`,`+rowD+`]`), "bob"); code == 200 {
		t.Fatal("a deny row more activated with one approval")
	}
	if _, code := l.ship("ann", docOf(metaFour, `[`+rowA+`,`+rowD+`,`+rowB+`]`), "bob"); code == 200 {
		t.Fatal("a widening activated with one approval")
	}
}

func TestLifecycleTheWriterWithdrawsWhateverTheMetaRowsSay(t *testing.T) {
	l := newLC(t, docOf(metaWho, `[`+rowA+`]`))
	pending := l.propose("bob", docOf(metaWho, `[`+rowA+`,`+rowB+`]`))
	// a change that takes bob out of the meta rows' who
	narrow := strings_replace(metaWho, `["ann","bob"]`, `["ann"]`)
	if _, code := l.ship("ann", docOf(narrow, `[`+rowA+`]`), "ann"); code != 200 {
		t.Fatalf("who narrowed: %d", code)
	}
	l.want(403, "bob", "GET", "/policy_versions", "")
	if code, _ := l.move("bob", pending, "check"); code == 200 {
		t.Fatalf("bob, no longer named, checked: %d", code)
	}
	if code, _ := l.move("cat", pending, "discard"); code == 200 {
		t.Fatalf("a stranger discarded: %d", code)
	}
	if code, out := l.move("bob", pending, "discard"); code != 200 {
		t.Fatalf("the writer withdrew: %d %s", code, out)
	}
}

func strings_replace(s, old, new string) string { return strings.Replace(s, old, new, 1) }

func TestLifecycleReadsAreByScopeAndWhoNeverByKind(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v := l.propose("bot", docOf(metaOne, `[`+rowA+`,`+rowB+`]`)) // an agent writes a draft ...
	l.want(200, "bot", "GET", "/policy_versions/"+v, "")         // ... and reads it
	l.want(200, "bot", "GET", "/policy_head", "")
	l.want(403, "noscope", "GET", "/policy_versions", "")
	l.want(403, "unk", "GET", "/policy_versions", "")
}

func TestLifecycleDistinctActorsAreCounted(t *testing.T) {
	two := strings_replace(metaOne, `"widens":{"need":1`, `"widens":{"need":2`)
	l := newLC(t, docOf(two, `[`+rowA+`]`))
	v := l.propose("bob", docOf(two, `[`+rowA+`,`+rowB+`]`))
	if code, out := l.move("bob", v, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	if l.approve("ann", v) != 201 || l.approve("viaann", v) == 201 { // the same actor through an agent: one approval
		t.Fatal("ann twice")
	}
	if code, _ := l.move("bob", v, "activate"); code == 200 {
		t.Fatal("two approvals of one actor activated a change that needs two")
	}
	if l.approve("cat", v) != 201 {
		t.Fatal("cat")
	}
	if code, out := l.move("bob", v, "activate"); code != 200 {
		t.Fatalf("activate: %d %s", code, out)
	}
}

func TestLifecycleNoLockOutAtActivate(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	five := strings_replace(metaOne, `"widens":{"need":1`, `"widens":{"need":5`) // five persons are never present
	if _, code := l.ship("ann", docOf(five, `[`+rowA+`]`), "ann"); code != 422 { // the check refuses it: lock_out
		t.Fatalf("a document nobody present can change: %d, want the check's 422", code)
	}
	if _, code := l.ship("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`), "ann"); code != 200 {
		t.Fatalf("a refused change froze the next one: %d", code)
	}
	setPopulation(t, nil) // no population given: nothing is activated
	if _, code := l.ship("ann", docOf(metaOne, `[`+rowA+`]`), "bob"); code == 200 {
		t.Fatal("activated with no population")
	}
}

func TestLifecycleTheSeedOnlyOnAnEmptyHeadAndNeverWithALockOut(t *testing.T) {
	l := newLC(t, "")
	ctx := context.Background()
	seed := func(doc string) error {
		tx, err := l.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		if err := Seed(seedCtx(ctx), tx, []byte(doc), "first"); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		return tx.Commit(ctx)
	}
	five := strings_replace(metaOne, `"widens":{"need":1`, `"widens":{"need":5`)
	if seed(docOf(five, `[`+rowA+`]`)) == nil {
		t.Fatal("seeded a document nobody present can change")
	}
	l.want(403, "ann", "POST", "/policy_versions", `{"title":"v","reason":"why","document":`+docOf(metaOne, `[`+rowA+`]`)+`}`) // the head is empty: closed
	l.want(403, "ann", "GET", "/policy_versions", "")
	if err := seed(docOf(metaOne, `[`+rowA+`]`)); err != nil {
		t.Fatal(err)
	}
	if err := seed(docOf(metaOne, `[`+rowA+`,`+rowB+`]`)); err != ErrNotEmpty {
		t.Fatalf("a second seed: %v", err)
	}
	l.want(200, "ann", "GET", "/policy_versions", "")
}

// The lock-out population is the admins: four eyes with one admin (or two, a writer needing two others) is refused at the seed although
// three persons are present, and with three admins it is seeded.
func TestLifecycleTheSeedCountsTheAdminsNotEveryPerson(t *testing.T) {
	l := newLC(t, "")
	ctx := context.Background()
	seed := func(who string) error {
		tx, err := l.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		meta := strings_replace(metaFour, `{"classes"`, `{"who":`+who+`,"classes"`)
		if err := Seed(seedCtx(ctx), tx, []byte(docOf(meta, `[`+rowA+`]`)), "first"); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		return tx.Commit(ctx)
	}
	for _, who := range []string{`["ann"]`, `["ann","bob"]`} {
		if seed(who) == nil {
			t.Fatalf("seeded four eyes with the admins %s", who)
		}
	}
	if err := seed(`["ann","bob","cat"]`); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleADanglingHeadIsClosed(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v2, code := l.ship("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`), "ann")
	if code != 200 {
		t.Fatalf("v2: %d", code)
	}
	v1 := ""
	if err := l.db.QueryRow(context.Background(), `SELECT id::text FROM policy_versions WHERE status = 'retired'`).Scan(&v1); err != nil {
		t.Fatal(err)
	}
	l.want(200, "ann", "GET", "/policy_versions", "")
	if _, err := l.db.Exec(context.Background(), `UPDATE policy_head SET active_id = $1`, v1); err != nil {
		t.Fatal(err)
	}
	l.want(403, "ann", "GET", "/policy_versions", "") // the head names a retired version: nothing is in force
	_ = v2
}

func TestLifecycleEveryChangeIsReachableAndTheSwitchReverses(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	on := docOf(metaOne, `[`+rowA+`,`+rowB+`]`)
	if _, code := l.ship("ann", on, "ann"); code != 200 {
		t.Fatalf("on: %d", code)
	}
	if _, code := l.ship("ann", docOf(metaOne, `[`+rowA+`]`), "ann"); code != 200 {
		t.Fatalf("off by the same person: %d", code)
	}
}

func TestLifecycleARollbackIsAnApplyAndApprovalsAreBoundToTheReport(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	ctx := context.Background()
	v1 := l.head()
	v2, code := l.ship("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`), "ann")
	if code != 200 {
		t.Fatalf("v2: %d", code)
	}
	// v3 and v4 are both checked and approved against v2; v3 goes first, so v4's check is stale
	v3 := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowD+`]`))
	v4 := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowD+`,`+rowB+`]`))
	for _, v := range []string{v3, v4} {
		if code, out := l.move("ann", v, "check"); code != 200 {
			t.Fatalf("check: %d %s", code, out)
		}
		if l.approve("ann", v) != 201 {
			t.Fatal("approve")
		}
	}
	if code, out := l.move("ann", v3, "activate"); code != 200 {
		t.Fatalf("v3: %d %s", code, out)
	}
	if code, _ := l.move("ann", v4, "activate"); code == 200 {
		t.Fatal("activated on a report made against a version no longer in force")
	}
	_, _, etag := l.get("ann", "/policy_versions/"+v4)
	if code, out := l.do("ann", "PATCH", "/policy_versions/"+v4, `{}`, "If-Match", etag); code != 200 {
		t.Fatalf("re-check of a checked version: %d %s", code, out)
	}
	if code, _ := l.move("ann", v4, "activate"); code == 200 {
		t.Fatal("the approval of the old report counted")
	}
	if l.approve("ann", v4) != 201 {
		t.Fatal("approve again")
	}
	if code, out := l.move("ann", v4, "activate"); code != 200 {
		t.Fatalf("v4 after a new approval: %d %s", code, out)
	}
	// the rollback of v1: a re-check of a retired version, an approval of the new report, the ordinary activation
	if code, out := l.move("ann", v1, "check"); code != 200 || l.status(v1) != StatusChecked {
		t.Fatalf("re-check of a retired version: %d %s %s", code, out, l.status(v1))
	}
	if code, _ := l.move("ann", v1, "activate"); code == 200 {
		t.Fatal("a rollback with no approval")
	}
	if l.approve("ann", v1) != 201 {
		t.Fatal("approve the rollback")
	}
	if code, out := l.move("ann", v1, "activate"); code != 200 {
		t.Fatalf("rollback: %d %s", code, out)
	}
	if l.head() != v1 || l.status(v4) != StatusRetired {
		t.Fatal("the head did not return to v1")
	}
	rows, err := l.db.Query(ctx, `SELECT seq, policy_version_id::text, coalesce(from_version_id::text,''), kind, coalesce(created_by,''), coalesce(actor_kind,''), coalesce(via,''),
		(SELECT digest FROM policy_versions WHERE id = policy_version_id), coalesce(report_digest,''), reason, coalesce(request_id,''), coalesce(acknowledged,''), coalesce(prev_hash,''), hash
		FROM policy_activations ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var trail []lifecycle.TrailRow
	var kinds []string
	for rows.Next() {
		var r lifecycle.TrailRow
		if err := rows.Scan(&r.Seq, &r.Version, &r.From, &r.Kind, &r.Actor, &r.ActorKind, &r.Via, &r.Digest, &r.ReportDigest, &r.Reason, &r.RequestID, &r.Acknowledged, &r.PrevHash, &r.Hash); err != nil {
			t.Fatal(err)
		}
		trail = append(trail, r)
		kinds = append(kinds, r.Kind)
	}
	if got := fmt.Sprint(kinds); got != "[seed activate activate activate rollback]" {
		t.Fatalf("the trail: %s", got)
	}
	if err := lifecycle.VerifyTrail(trail); err != nil {
		t.Fatalf("the Go hash does not match the database's: %v", err)
	}
	_ = v2
}

func TestLifecycleTheEngineWritesNothingForARequest(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	l.want(403, "ann", "POST", "/policy_activations", `{"kind":"activate","reason":"r","policy_version_id":"`+v+`"}`)
	l.want(403, "ann", "POST", "/policy_head", `{"active_id":"`+v+`"}`)
	if code, _ := l.move("ann", v, "retire"); code == 200 {
		t.Fatal("a direct retire")
	}
}
