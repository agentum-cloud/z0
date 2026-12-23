// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// z0-laws OverridePaths: an override runs through one dispatch on REST, MCP's run and /batch, is offered on its row's scope alone,
// binds the Approval-Request it cites to its first write, and a bulk requeue is a /batch of retries. The tests below are the cases 1 to 9 of the law's header.

// ovModes is the mode of the handler of the dispatch of each carrier, by its id: what its Dos write (ovServe).
var ovModes sync.Map

// ovServe is the handler of the override dispatch_carrier. By the carrier's mode: "" a Do that dispatches the carrier then creates a packet
// labelled p; "abort" the same with a packet labelled no (which the packet rows refuse); "other" a first Do as another principal; "packet-first"
// a Do whose first write is the packet; "twice" a second Do that dispatches again; "patch" a second Do that patches the carrier. Its answer is
// 201, 409 approval_refused, the 403 of a scope or of the rows, else 500.
func ovServe(h *Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFrom(r.Context())
		id := r.PathValue("id")
		m, _ := ovModes.Load(model.CanonicalID(id))
		mode, _ := m.(string)
		auth := AsHandlerFor(*h, p)
		dispatch := func(tx Tx) error { _, err := tx.Action("carrier", id, "dispatch", map[string]any{}); return err }
		packet := func(label string) func(tx Tx) error {
			return func(tx Tx) error { _, err := tx.Create("packet", map[string]any{"label": label}); return err }
		}
		var steps [][]func(tx Tx) error // the Dos, each a list of writes
		switch mode {
		case "abort":
			steps = [][]func(tx Tx) error{{dispatch, packet("no")}}
		case "other":
			auth = AsHandlerFor(*h, Principal{Actor: "n-bob", Kind: KindPerson})
			steps = [][]func(tx Tx) error{{packet("p")}}
		case "packet-first":
			steps = [][]func(tx Tx) error{{packet("p"), dispatch}}
		case "twice":
			steps = [][]func(tx Tx) error{{dispatch}, {dispatch}}
		case "patch":
			steps = [][]func(tx Tx) error{{dispatch}, {func(tx Tx) error { _, err := tx.Patch("carrier", id, map[string]any{"label": "x"}); return err }}}
		default:
			steps = [][]func(tx Tx) error{{dispatch, packet("p")}}
		}
		for _, writes := range steps {
			err := Do(r.Context(), auth, func(tx Tx) error {
				for _, write := range writes {
					if err := write(tx); err != nil {
						return err
					}
				}
				return nil
			})
			switch {
			case err == nil:
				continue
			case errors.Is(err, model.ErrApprovalRefused) && errors.Is(err, ErrForbidden): // a refused citation matches both, as Tx.Action promises
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"status":409,"code":"approval_refused"}`)
			case WriteInsufficientScope(w, r, err):
			case errors.Is(err, ErrForbidden):
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"status":403,"code":"forbidden"}`)
			default:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{}`)
	})
}

// ovVerify is apVerify for the REST and the MCP audience, and ovTok's: n-ann, a person whose scopes are checked.
func ovVerify(ctx context.Context, tok string) (Principal, error) {
	if b, ok := strings.CutPrefix(tok, "s."); ok {
		scopes, err := base64.RawURLEncoding.DecodeString(b)
		if err != nil {
			return Principal{}, ErrInvalidToken
		}
		return Principal{Actor: "n-ann", Kind: KindPerson, Audience: bothAud, Scopes: strings.Fields(string(scopes)), CheckScopes: true}, nil
	}
	p, err := apVerify(ctx, tok)
	p.Audience = bothAud
	return p, err
}

// ovTok is the token of n-ann holding the scopes (separated by spaces), checked.
func ovTok(scopes string) string { return "s." + base64.RawURLEncoding.EncodeToString([]byte(scopes)) }

// The tables of the override paths: four eyes on a dispatch (a request cited, with a vote of approve) and on an outbox retry; a patch of a
// carrier that cites no request; a packet labelled no.
const (
	patchCited    = `{"key":"patch-cited","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}}`
	noPacketNo    = `{"key":"no-no","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"label","eq":"no"}]},"then":{"effect":"deny"}}`
	approveVotes  = `[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"}]}}}}]`
	ovCarrierPath = "/carriers/"
)

// fourEyes is the row that refuses the action unless the write cites a request with a vote of approve.
func fourEyes(action string) string {
	return `{"key":"four-eyes","when":{"all":[{"field":"$request.action","eq":"` + action + `"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`
}

// ovApp is an app of carriers, whose dispatch the plugin post serves (ovServe), packets, core's approval tables open and outbox_message, over a
// database the test writes. rows are extra rows of a resource's table (by name), beside the allow-all one; a table with extra rows counts the
// votes of the request cited (approveVotes).
func ovApp(t *testing.T, rows map[string]string) *obFix {
	t.Helper()
	return ovAppWith(t, nil, rows)
}

// ovAppWith is ovApp over a pool whose configuration tune changes.
func ovAppWith(t *testing.T, tune func(*pgxpool.Config), rows map[string]string) *obFix {
	t.Helper()
	var h Handler
	serve := ovServe(&h)
	h, plug := WithPlugin(Plugin{Name: "post", Handler: Handler{Only: dispatchOnly}, Routes: []Route{
		{Method: "POST", Path: "/carriers/{id}/dispatch", ID: "dispatch_carrier", Handler: serve},
	}})
	var tables []map[string]any
	for _, x := range append(openTables(), table{outboxMessage{}, ""}, table{Carrier{}, ""}, table{Packet{}, ""}) {
		r, _, _ := resourceOf(x.of)
		tb := tableOf("[" + allowRow + "]")
		if e := rows[r.Name]; e != "" {
			tb = tableOf("[" + allowRow + "," + e + "]")
			tb["inputs"] = json.RawMessage(approveVotes)
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tb})
	}
	seed, _ := json.Marshal(tables)
	opts := []Option{WithAuth(authRes, ovVerify, "https://idp.example.com"), plug, WithSeed(seed)}
	schemas := []Interface{Carrier{}, Packet{}}
	pool := pgStoreWith(t, tune, schemas, opts...)
	c := newConfig(append([]Option{pool}, opts...))
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	a, err := newApp(t.Context(), rs, os.Getenv, os.Stderr, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return &obFix{&apFix{t, a}, c.pool}
}

// carrier makes a carrier in mode (ovServe) and answers its id.
func (f *obFix) carrier(mode string) string {
	f.t.Helper()
	id := f.make(apAlice, "/carriers", `{}`)
	ovModes.Store(id, mode)
	return id
}

// version is the version of the carrier id, read raw.
func (f *obFix) version(id string) (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT version FROM carriers WHERE id = $1::uuid`, id).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *obFix) packets() int { return f.rowsIn("packets") }

// rowsIn is the number of rows of the table of a resource.
func (f *obFix) rowsIn(table string) (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// dispatch is the route of the dispatch of the carrier id by tok, citing r ("" for none).
func (f *obFix) dispatch(tok, id, r string) (int, string) {
	if r == "" {
		return f.do(tok, "POST", ovCarrierPath+id+"/dispatch", "")
	}
	return f.do(tok, "POST", ovCarrierPath+id+"/dispatch", "", "Approval-Request", r)
}

// request is a request of tok to run op on the record id once, with no input, and answers its id.
func (f *obFix) request(tok, op, id string) string {
	f.t.Helper()
	return f.make(tok, "/approval_requests", `{"operation":"`+op+`","record_id":"`+id+`","input":{},"expires_at":"`+inAnHour()+`"}`)
}

// voted is request whose vote of approve Alice made.
func (f *obFix) voted(tok, op, id string) string {
	f.t.Helper()
	r := f.request(tok, op, id)
	if code, b := f.vote(apAlice, r); code != 201 {
		f.t.Fatalf("Alice's vote: %d %s", code, b)
	}
	return r
}

// mcp_as_rest: a login narrowed to the row's scope gets the dispatch on REST and through MCP (the control is offered on its
// scope alone: the module's Only refuses a client's own question of the row), alike; one without the row's scope is refused on REST, naming
// it, and MCP offers it no control. A batch item of the module's override is refused 400 for both (H-2: a module's override runs on its route
// and on MCP, not in /batch), alone or beside a plain item, and nothing of it runs.
func TestAnOverrideIsAlikeOnEveryPath(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	ts := httptest.NewServer(f.a)
	t.Cleanup(ts.Close)
	with, without := ovTok("carriers:read carriers:dispatch"), ovTok("carriers:read packets:create")
	for _, c := range []struct {
		tok   string
		code  int
		scope string
	}{{with, 201, ""}, {without, 403, "carriers:dispatch"}} {
		id, before := f.carrier(""), f.packets()
		code, b := f.dispatch(c.tok, id, "")
		if got, scope := problemOf(b); code != c.code || scope != c.scope || c.scope != "" && got != "insufficient_scope" {
			t.Errorf("REST with %s: %d %s, want %d naming %q", c.tok, code, b, c.code, c.scope)
		}
		cs := mcpAs(t, ts.URL, c.tok)
		href := hrefOf(t, cs, "/carriers") + "/" + id
		opened, isErr := tool(t, cs, "open", map[string]any{"href": href})
		var rec struct {
			ETag     string
			Document struct {
				Controls map[string]any `json:"_controls"`
			}
		}
		if err := json.Unmarshal([]byte(opened), &rec); isErr || err != nil {
			t.Fatalf("open the carrier: %v %v %s", isErr, err, opened)
		}
		if _, offered := rec.Document.Controls["dispatch"]; offered != (c.code == 201) {
			t.Errorf("MCP with %s: the control dispatch offered %v", c.tok, offered)
		}
		text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "dispatch", "version": rec.ETag})
		if c.code == 201 && (isErr || !strings.Contains(text, `"status":201`)) || c.code != 201 && (!isErr || !strings.Contains(text, "not offered now")) {
			t.Errorf("MCP run with %s: %v %s", c.tok, isErr, text)
		}
		batch := `{"operations":[{"resource":"carriers","op":"dispatch","id":"` + id + `"}]}`
		code, b = f.do(c.tok, "POST", "/batch", batch)
		mustHave(t, "a batch with "+c.tok, code, b, 400, "invalid_batch", "served by a module")
		if n, runs := f.packets()-before, map[bool]int{true: 2, false: 0}[c.code == 201]; n != runs {
			t.Errorf("with %s: %d packets made on the three paths, want %d", c.tok, n, runs)
		}
	}
	id, before := f.carrier(""), f.packets()
	v := f.version(id)
	code, b := f.do(with, "POST", "/batch", `{"operations":[{"resource":"packets","op":"create","body":{"label":"q"}},{"resource":"carriers","op":"dispatch","id":"`+id+`"}]}`)
	mustHave(t, "the override after a plain item", code, b, 400, "invalid_batch", `"index":1`)
	if f.packets() != before || f.version(id) != v {
		t.Errorf("the refused batch left %d packets (want %d) and the carrier at version %d (want %d)", f.packets(), before, f.version(id), v)
	}
}

// batch_one_isolation: a module's override is refused in a batch, a dry run too, and runs nothing; a retry of an outbox row
// with any SERIALIZABLE item is refused 400 before anything runs; with an Idempotency-Key a batch of outbox actions is refused, as their route
// refuses one.
func TestABatchRefusesAModuleOverride(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	id, before := f.carrier(""), f.packets()
	v := f.version(id)
	for _, body := range []string{
		`{"operations":[{"resource":"carriers","op":"dispatch","id":"` + id + `"},{"resource":"packets","op":"create","body":{"label":"q"}}]}`,
		`{"operations":[{"resource":"carriers","op":"dispatch","id":"` + id + `"}],"dry_run":true}`,
	} {
		code, b := f.do(apAlice, "POST", "/batch", body)
		mustHave(t, "a module's override in a batch", code, b, 400, "invalid_batch", "served by a module", `"index":0`)
	}
	if f.packets() != before || f.version(id) != v {
		t.Errorf("the refused batches left %d packets (want %d) and the carrier at version %d (want %d)", f.packets(), before, f.version(id), v)
	}
	dead := f.row("ghost", "dead")
	code, b := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`"}]}`, "Idempotency-Key", "k1")
	mustHave(t, "outbox actions in a batch with an Idempotency-Key", code, b, 400, "invalid_header")
	carriers := f.rowsIn("carriers")
	code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`"},{"resource":"carriers","op":"create","body":{}}]}`)
	mustHave(t, "a retry with a plain create", code, b, 400, "invalid_batch", "isolations")
	if s, _, _ := f.stateOf(dead); s != "dead" || f.rowsIn("carriers") != carriers {
		t.Errorf("the refused batch left the row %s", s)
	}
}

// W6-OV L-1: the batch body of the OpenAPI document offers what a batch runs: no variant of a module's override (refused 400), and the outbox
// actions with if_match offered, never required (their route takes If-Match when it is sent).
func TestTheBatchBodyOffersNoModuleOverride(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	code, b := f.do(apAlice, "GET", "/openapi.json", "")
	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	var batch map[string]struct {
		RequestBody struct {
			Content map[string]struct {
				Schema struct {
					Properties struct {
						Operations struct {
							Items struct {
								OneOf []struct {
									Properties map[string]struct {
										Const string `json:"const"`
									} `json:"properties"`
									Required []string `json:"required"`
								} `json:"oneOf"`
							} `json:"items"`
						} `json:"operations"`
					} `json:"properties"`
				} `json:"schema"`
			} `json:"content"`
		} `json:"requestBody"`
	}
	if err := json.Unmarshal([]byte(b), &doc); code != 200 || err != nil {
		t.Fatalf("the document: %d %v", code, err)
	}
	if err := json.Unmarshal(doc.Paths["/batch"], &batch); err != nil {
		t.Fatalf("the path /batch: %v", err)
	}
	seen := map[string]bool{}
	for _, v := range batch["post"].RequestBody.Content["application/json"].Schema.Properties.Operations.Items.OneOf {
		op := v.Properties["resource"].Const + "." + v.Properties["op"].Const
		seen[op] = true
		if op == "outbox_messages.retry" || op == "outbox_messages.discard" {
			if _, offered := v.Properties["if_match"]; !offered || slices.Contains(v.Required, "if_match") {
				t.Errorf("%s: if_match offered %v, required %v; want offered and not required", op, offered, v.Required)
			}
		}
	}
	if seen["carriers.dispatch"] || !seen["outbox_messages.retry"] || !seen["carriers.create"] {
		t.Errorf("the batch variants: %v; want no carriers.dispatch, and outbox_messages.retry and carriers.create", seen)
	}
}

// 19.13b L-1: the batch node of /catalogue.json is made from the same overrides as the batch body of /openapi.json: the same variants, each
// with the same required members, so no module override is offered and the outbox actions do not require if_match.
func TestTheCatalogueBatchNodeIsTheDocumentsBatchBody(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	type variants struct {
		OneOf []struct {
			Properties map[string]struct {
				Const string `json:"const"`
			} `json:"properties"`
			Required []string `json:"required"`
		} `json:"oneOf"`
	}
	type body struct {
		Properties struct {
			Operations struct {
				Items variants `json:"items"`
			} `json:"operations"`
		} `json:"properties"`
	}
	shape := func(b body) map[string][]string { // "resource.op" to its required members, sorted
		out := map[string][]string{}
		for _, v := range b.Properties.Operations.Items.OneOf {
			out[v.Properties["resource"].Const+"."+v.Properties["op"].Const] = slices.Sorted(slices.Values(v.Required))
		}
		return out
	}
	code, b := f.do(apAlice, "GET", "/openapi.json", "")
	var doc struct {
		Paths map[string]struct {
			Post struct {
				RequestBody struct {
					Content map[string]struct {
						Schema body `json:"schema"`
					} `json:"content"`
				} `json:"requestBody"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(b), &doc); code != 200 || err != nil {
		t.Fatalf("the document: %d %v", code, err)
	}
	want := shape(doc.Paths["/batch"].Post.RequestBody.Content["application/json"].Schema)
	code, b = f.do(apAlice, "GET", "/catalogue.json", "")
	var cat struct {
		Operations []struct {
			ID          string `json:"id"`
			InputSchema body   `json:"input_schema"`
		} `json:"operations"`
	}
	if err := json.Unmarshal([]byte(b), &cat); code != 200 || err != nil {
		t.Fatalf("the catalogue: %d %v", code, err)
	}
	var got map[string][]string
	for _, o := range cat.Operations {
		if o.ID == "batch" {
			got = shape(o.InputSchema)
		}
	}
	if len(want) == 0 || !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("the catalogue's batch node holds %v, the document's batch body %v", got, want)
	}
	if _, offered := got["carriers.dispatch"]; offered || slices.Contains(got["outbox_messages.retry"], "if_match") {
		t.Errorf("the catalogue's batch node offers a module override, or requires if_match of a retry: %v", got)
	}
}

// req_batch_*: a bulk requeue is a batch of retries, judged in one snapshot and run in one READ COMMITTED transaction, all or none.
func TestABulkRequeueIsABatchOfRetries(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, "["+allowRow+","+denyMail+"]")
	batch := func(ids ...string) string {
		var ops []string
		for _, id := range ids {
			ops = append(ops, `{"resource":"outbox_messages","op":"retry","id":"`+id+`"}`)
		}
		return `{"operations":[` + strings.Join(ops, ",") + `]}`
	}
	a, b, c := f.row("ghost", "dead"), f.row("ghost", "dead"), f.row("ghost", "dead")
	code, body := f.do(apAlice, "POST", "/batch", batch(a, b, c))
	mustHave(t, "three dead rows", code, body, 200, `"status":204`)
	for _, id := range []string{a, b, c} {
		if s, n, _ := f.stateOf(id); s != "pending" || n != 0 {
			t.Errorf("after the bulk requeue the row is %s with %d attempts, want pending with 0", s, n)
		}
	}
	for name, c := range map[string]struct {
		ids   func() []string
		code  int
		index string
		has   string
	}{
		"two dead and one pending": {func() []string {
			return []string{f.row("ghost", "dead"), f.row("ghost", "dead"), f.row("ghost", "pending")}
		}, 409, `"index":2`, "action_refused"},
		"the same row twice":  {func() []string { d := f.row("ghost", "dead"); return []string{d, d} }, 409, `"index":1`, "stale"},
		"a row the get hides": {func() []string { return []string{f.row("ghost", "dead"), f.row("mail", "dead")} }, 404, `"index":1`, "not_found"},
		"a dry run":           {func() []string { return []string{f.row("ghost", "dead")} }, 200, `"dry_run":true`, `"status":204`},
	} {
		ids := c.ids()
		was := make([]string, len(ids))
		for i, id := range ids {
			was[i] = f.snap(id)
		}
		body := batch(ids...)
		if name == "a dry run" {
			body = strings.TrimSuffix(body, "}") + `,"dry_run":true}`
		}
		code, b := f.do(apAlice, "POST", "/batch", body)
		mustHave(t, name, code, b, c.code, c.index, c.has)
		for i, id := range ids {
			if f.snap(id) != was[i] {
				t.Errorf("%s: the row %d changed: %s into %s", name, i, was[i], f.snap(id))
			}
		}
	}
	// item 3: each item asks for its own scope: a retry and a discard by a token that holds the retry's alone is 403 naming the discard's
	scoped := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: restAud, Scopes: []string{"outbox_messages:" + tok}, CheckScopes: true}, nil
	}
	g := obApp(t, scoped, allowAll())
	x, y := g.row("ghost", "dead"), g.row("ghost", "dead")
	code, body = g.do("retry", "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+x+`"},{"resource":"outbox_messages","op":"discard","id":"`+y+`"}]}`)
	mustHave(t, "a retry and a discard with the retry's scope", code, body, 403, "insufficient_scope", "outbox_messages:discard", `"index":1`)
	if s, _, _ := g.stateOf(x); s != "dead" {
		t.Errorf("the refused batch left the retried row %s", s)
	}
}

// Cases 6, 7 and 9 for an outbox move: the request on a dead row is stamped from a View with the row's revision and the requester's get;
// a cited retry binds it in a SERIALIZABLE transaction that reads no outbox row, then requeues; a request whose row was requeued and died
// again, and a batch whose second request is cancelled, are refused and leave every request and row as it was.
func TestACitedOutboxRetryBindsItsRevision(t *testing.T) {
	t.Parallel()
	f := ovApp(t, map[string]string{"outbox_message": fourEyes("retry") + "," + denyMail})
	open, err := f.db.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable}) // keeps the predicate locks of the others visible
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.Rollback(t.Context()) }()
	if _, err := open.Exec(t.Context(), `SELECT txid_current()`); err != nil {
		t.Fatal(err)
	}
	dead := f.row("ghost", "dead")
	r := f.voted(apAgentAlice, "retry_outbox_message", dead)
	var rev int64
	if err := f.db.QueryRow(t.Context(), `SELECT revision FROM z0_outbox WHERE message_id = $1::uuid`, dead).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	if got := f.get(apAlice, "/approval_requests/"+r)["record_version"]; got != float64(rev) {
		t.Errorf("the request is stamped at %v, want the row's revision %d", got, rev)
	}
	code, b := f.do(apAgentAlice, "POST", "/outbox_messages/"+dead+"/retry", "")
	mustHave(t, "an uncited retry under four eyes", code, b, 403)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "Approval-Request", r)
	mustHave(t, "the cited retry", code, b, 204)
	if s, _, _ := f.stateOf(dead); s != "pending" || f.status(r) != "used" {
		t.Errorf("after the cited retry the row is %s and the request %v, want pending and used", s, f.status(r))
	}
	if n := f.siLocks(); n != 0 {
		t.Errorf("%d predicate locks on z0_outbox after the cited path", n)
	}
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "Approval-Request", r)
	mustHave(t, "the same request again", code, b, 409, "approval_refused")

	// a request on a row the requester's get hides is answered as one on a row that is not there
	answers := map[string]string{}
	for name, id := range map[string]string{"a hidden row": f.row("mail", "dead"), "a missing row": model.NewID()} {
		code, b := f.do(apAgentAlice, "POST", "/approval_requests", `{"operation":"retry_outbox_message","record_id":"`+id+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		mustHave(t, name, code, b, 422, `"code":"unknown_reference"`)
		answers[name] = b
	}
	if answers["a hidden row"] != answers["a missing row"] {
		t.Errorf("a hidden row is answered %s, a missing one %s: want one answer", answers["a hidden row"], answers["a missing row"])
	}

	// the row is requeued by someone else and dies again before the run: the approval is of a revision that is gone
	again := f.row("ghost", "dead")
	r2 := f.voted(apAgentAlice, "retry_outbox_message", again)
	for _, set := range []string{`status = 'pending', attempts = 0`, `status = 'dead', attempts = 3`} {
		if _, err := f.db.Exec(t.Context(), `UPDATE z0_outbox SET `+set+` WHERE message_id = $1::uuid`, again); err != nil {
			t.Fatal(err)
		}
	}
	was := f.snap(again)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+again+"/retry", "", "Approval-Request", r2)
	mustHave(t, "a request of a revision that is gone", code, b, 409, "approval_refused")
	if f.snap(again) != was || f.status(r2) != "open" {
		t.Errorf("the refused run changed the row or left the request %v", f.status(r2))
	}

	// the binding asks the action's question with the votes of the request: a request no one approved is refused, the row dead, the request
	// open
	bare := f.row("ghost", "dead")
	rb := f.request(apAgentAlice, "retry_outbox_message", bare)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+bare+"/retry", "", "Approval-Request", rb)
	mustHave(t, "a retry citing a request with no vote", code, b, 403)
	if s, _, _ := f.stateOf(bare); s != "dead" || f.status(rb) != "open" {
		t.Errorf("the refused run left the row %s and the request %v, want dead and open", s, f.status(rb))
	}

	// a request on an outbox row is made by a route, which reads the row first: a Do that makes one is refused, with no answer about the row
	err = Do(f.a.Context(t.Context()), As(Principal{Actor: "n-alice", Kind: KindPerson}), func(tx Tx) error {
		_, err := tx.Create("approval_request", map[string]any{"operation": "retry_outbox_message", "record_id": bare, "input": map[string]any{}, "expires_at": inAnHour()})
		return err
	})
	if err == nil || Code(err) == "unknown_reference" || !strings.Contains(err.Error(), "never in a Do") {
		t.Errorf("a Do that makes a request on an outbox row: %v", err)
	}

	// M-1: a dry run checks the citation and uses nothing: the request stays open, the row dead, and the real run then binds it
	dry := f.row("ghost", "dead")
	rd := f.voted(apAgentAlice, "retry_outbox_message", dry)
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dry+`","approval_request":"`+rd+`"}],"dry_run":true}`)
	mustHave(t, "a dry run of a cited retry", code, b, 200, `"dry_run":true`)
	if s, _, _ := f.stateOf(dry); s != "dead" || f.status(rd) != "open" {
		t.Errorf("the dry run left the row %s and the request %v, want dead and open", s, f.status(rd))
	}
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+dry+"/retry", "", "Approval-Request", rd)
	mustHave(t, "the run after the dry run", code, b, 204)

	// 19.13b M-1: a cited item's If-Match is checked after the action's question, inside the binding's transaction: a request no one approved is
	// 403 whatever the If-Match; a voted one with another revision is 412 on the route and as a batch item, and the binding rolls back (the
	// request stays open, the row dead); the row's own revision runs
	unvoted := f.row("ghost", "dead")
	ru := f.request(apAgentAlice, "retry_outbox_message", unvoted)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+unvoted+"/retry", "", "Approval-Request", ru, "If-Match", `"99"`)
	mustHave(t, "a cited retry the votes do not allow, with a wrong If-Match", code, b, 403)
	stale := f.row("ghost", "dead")
	rs := f.voted(apAgentAlice, "retry_outbox_message", stale)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+stale+"/retry", "", "Approval-Request", rs, "If-Match", `"99"`)
	mustHave(t, "a cited retry with a wrong If-Match", code, b, 412, "precondition_failed")
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+stale+`","approval_request":"`+rs+`","if_match":99}]}`)
	mustHave(t, "a cited batch retry with a wrong if_match", code, b, 412, "precondition_failed", `"index":0`)
	if s, _, _ := f.stateOf(stale); s != "dead" || f.status(rs) != "open" {
		t.Errorf("the refused 412 left the row %s and the request %v, want dead and open", s, f.status(rs))
	}
	var srev int64
	if err := f.db.QueryRow(t.Context(), `SELECT revision FROM z0_outbox WHERE message_id = $1::uuid`, stale).Scan(&srev); err != nil {
		t.Fatal(err)
	}
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+stale+"/retry", "", "Approval-Request", rs, "If-Match", fmt.Sprintf(`"%d.z0"`, srev))
	mustHave(t, "a cited retry with the row's revision", code, b, 204)

	// Case 9: a batch binds its citations in one transaction: the second cancelled refuses both, and changes no request and no row
	x, y := f.row("ghost", "dead"), f.row("ghost", "dead")
	rx, ry := f.voted(apAgentAlice, "retry_outbox_message", x), f.voted(apAgentAlice, "retry_outbox_message", y)
	if code, b := f.do(apAgentAlice, "POST", "/approval_requests/"+ry+"/cancel", "", "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("cancel: %d %s", code, b)
	}
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+x+`","approval_request":"`+rx+`"},{"resource":"outbox_messages","op":"retry","id":"`+y+`","approval_request":"`+ry+`"}]}`)
	mustHave(t, "a batch whose second request is cancelled", code, b, 409, "approval_refused", `"index":1`)
	if sx, _, _ := f.stateOf(x); sx != "dead" || f.status(rx) != "open" || f.status(ry) != "cancelled" {
		t.Errorf("the refused batch left the row %s and the requests %v and %v", sx, f.status(rx), f.status(ry))
	}
	ry2 := f.voted(apAgentAlice, "retry_outbox_message", y)
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+x+`","approval_request":"`+rx+`"},{"resource":"outbox_messages","op":"retry","id":"`+y+`","approval_request":"`+ry2+`"}]}`)
	mustHave(t, "a batch of two voted requests", code, b, 200)
	if sx, _, _ := f.stateOf(x); sx != "pending" || f.status(rx) != "used" || f.status(ry2) != "used" {
		t.Errorf("the batch left the row %s and the requests %v and %v", sx, f.status(rx), f.status(ry2))
	}
}

// The binding of a cited item that PostgreSQL could not serialize is run again; when that try cannot begin (the pool hands out no connection), the
// /batch answers the error as its own, never as the item's: no index. Nothing is bound and the row stays dead. The pool's error is one the API has
// an answer for: an unknown one is a bare 500, which names no item either way.
func TestABindingWhoseRetryCannotBeginNamesNoItem(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // it adds a trigger
	var armed atomic.Bool
	f := ovAppWith(t, func(c *pgxpool.Config) {
		c.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
			if !armed.Load() {
				return true, nil
			}
			var fired bool // the first try's trigger ran: a sequence is not rolled back
			if err := conn.QueryRow(ctx, `SELECT is_called FROM fired`).Scan(&fired); err != nil || fired {
				return true, errors.Join(err, fmt.Errorf("the pool hands out no connection: %w", model.ErrContention))
			}
			return true, nil
		}
	}, map[string]string{"outbox_message": fourEyes("retry")})
	dead := f.row("ghost", "dead")
	r := f.voted(apAgentAlice, "retry_outbox_message", dead)
	if _, err := f.db.Exec(t.Context(), `CREATE SEQUENCE fired;
		CREATE FUNCTION clash() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM nextval('fired'); RAISE EXCEPTION 'a clash' USING ERRCODE = '40001'; END$$;
		CREATE TRIGGER clash BEFORE UPDATE ON approval_requests FOR EACH ROW EXECUTE FUNCTION clash()`); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	code, b := f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`","approval_request":"`+r+`"}]}`)
	armed.Store(false)
	mustHave(t, "a binding whose retry cannot begin", code, b, 409, "contention")
	if strings.Contains(b, `"index"`) {
		t.Errorf("the batch answers the failed BEGIN as an item's: %s", b)
	}
	var fired bool
	if err := f.db.QueryRow(t.Context(), `SELECT is_called FROM fired`).Scan(&fired); err != nil || !fired {
		t.Fatalf("the binding never ran: %v %v", fired, err)
	}
	if s, _, _ := f.stateOf(dead); s != "dead" || f.status(r) != "open" {
		t.Errorf("the row is %s and the request %v, want dead and open", s, f.status(r))
	}
}

// Case 7 for a Do-based override (override_used_once, override_four_eyes): Alice's agent asks to dispatch, Alice approves, the agent's
// dispatch citing the request runs once on each path and uses it; an uncited one, a second one, an aborted Do, a first Do as another principal
// and a first write that is not the row's own are refused with the request left as it was.
func TestAnOverrideBindsItsCitation(t *testing.T) {
	t.Parallel()
	f := ovApp(t, map[string]string{"carrier": fourEyes("dispatch"), "packet": noPacketNo})
	ts := httptest.NewServer(f.a)
	t.Cleanup(ts.Close)
	id, before := f.carrier(""), f.packets()
	r := f.voted(apAgentAlice, "dispatch_carrier", id)
	code, b := f.dispatch(apAgentAlice, id, "")
	mustHave(t, "an uncited dispatch under four eyes", code, b, 403)
	code, b = f.dispatch(apAgentAlice, id, r)
	mustHave(t, "the cited dispatch", code, b, 201)
	if f.status(r) != "used" || f.packets() != before+1 {
		t.Errorf("the cited dispatch left the request %v and made %d packets", f.status(r), f.packets()-before)
	}
	code, b = f.dispatch(apAgentAlice, id, r)
	mustHave(t, "the same request again", code, b, 409, "approval_refused")
	if f.packets() != before+1 {
		t.Errorf("a second run made a packet")
	}

	for _, mode := range []string{"abort", "other", "packet-first"} {
		c, n := f.carrier(mode), f.packets()
		v := f.version(c)
		rc := f.voted(apAgentAlice, "dispatch_carrier", c)
		code, b := f.dispatch(apAgentAlice, c, rc)
		want := map[string]int{"abort": 403, "other": 409, "packet-first": 409}[mode]
		mustHave(t, "the mode "+mode, code, b, want)
		if f.status(rc) != "open" || f.packets() != n || f.version(c) != v {
			t.Errorf("%s: the request %v, %d packets made, the carrier at %d (was %d): want it open and nothing written", mode, f.status(rc), f.packets()-n, f.version(c), v)
		}
	}

	// two concurrent runs of one request: one effect
	c := f.carrier("")
	rc, n := f.voted(apAgentAlice, "dispatch_carrier", c), f.packets()
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = f.dispatch(apAgentAlice, c, rc)
		}()
	}
	wg.Wait()
	if codes[0]+codes[1] != 201+409 || f.packets() != n+1 {
		t.Errorf("two concurrent runs: %v and %d packets, want one 201, one 409 and one packet", codes, f.packets()-n)
	}

	// the same through MCP; a batch item is refused (H-2) and leaves the request open
	cs := mcpAs(t, ts.URL, apAgentAlice)
	cm := f.carrier("")
	rm := f.voted(apAgentAlice, "dispatch_carrier", cm)
	href := hrefOf(t, cs, "/carriers") + "/" + cm
	opened, isErr := tool(t, cs, "open", map[string]any{"href": href})
	var rec struct{ ETag string }
	if err := json.Unmarshal([]byte(opened), &rec); isErr || err != nil {
		t.Fatalf("open: %v %v %s", isErr, err, opened)
	}
	text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "dispatch", "version": rec.ETag, "approval_request": rm})
	if isErr || !strings.Contains(text, `"status":201`) || f.status(rm) != "used" {
		t.Errorf("MCP's cited run: %v %s, the request %v", isErr, text, f.status(rm))
	}
	cb := f.carrier("")
	rb := f.voted(apAgentAlice, "dispatch_carrier", cb)
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"carriers","op":"dispatch","id":"`+cb+`","approval_request":"`+rb+`"}]}`)
	mustHave(t, "the cited batch item", code, b, 400, "invalid_batch")
	if f.status(rb) != "open" {
		t.Errorf("the refused batch item left the request %v", f.status(rb))
	}
}

// H-1: the create of an approval_request on an outbox row reads the row before its transaction opens, so four times as many creates at once
// as the pool has connections are all answered: none holds a connection while it waits for a second (the deadline is only the bound of a
// failure, never reached when the code is right).
func TestRequestsOnAnOutboxRowNeverWaitOnASecondConnection(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	dead := f.row("ghost", "dead")
	body := `{"operation":"retry_outbox_message","record_id":"` + dead + `","input":{},"expires_at":"` + inAnHour() + `"}`
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	codes := make([]int, 4*testdb.MaxConns)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			req := httptest.NewRequestWithContext(ctx, "POST", "/approval_requests", strings.NewReader(body))
			req.Host = "localhost"
			req.Header.Set("Authorization", "Bearer "+apAgentAlice)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.a.ServeHTTP(w, req)
			codes[i] = w.Code
		})
	}
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusCreated {
			t.Errorf("create %d of %d at once: %d, want 201 (all: %v)", i, len(codes), c, codes)
			break
		}
	}
}

// Case 8 (binds_row_write_only): the citation binds the row's own write, once: a later Do that dispatches again, and one that patches the
// carrier under a row that asks for a request, are refused; the first write stays, and the request is used once.
func TestACitationBindsOneWrite(t *testing.T) {
	t.Parallel()
	f := ovApp(t, map[string]string{"carrier": fourEyes("dispatch") + "," + patchCited})
	for _, mode := range []string{"twice", "patch"} {
		c := f.carrier(mode)
		v := f.version(c)
		r := f.voted(apAgentAlice, "dispatch_carrier", c)
		code, b := f.dispatch(apAgentAlice, c, r)
		mustHave(t, "the mode "+mode, code, b, 403)
		if f.status(r) != "used" || f.version(c) != v+1 {
			t.Errorf("%s: the request %v and the carrier at version %d, want used and %d (the first write only)", mode, f.status(r), f.version(c), v+1)
		}
	}
}
