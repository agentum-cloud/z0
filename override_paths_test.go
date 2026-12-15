// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
)

// W6-OV (z0-laws OverridePaths): an override runs through one dispatch on REST, MCP's run and /batch, is offered on its row's scope alone,
// binds the Approval-Request it cites to its first write, and a bulk requeue is a /batch of retries. The Go-musts 1 to 9 of the law's header.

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
			case errors.Is(err, model.ErrApprovalRefused):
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
	pool := pgStore(t, schemas, opts...)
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

// Go-musts 1 to 3 (mcp_as_rest, batch_as_alone): a login narrowed to the row's scope gets the dispatch on REST, through MCP (the control is
// offered on its scope alone: the module's Only refuses a client's own question of the row) and as a batch item, alike; one without the row's
// scope is refused on each, naming it, and MCP offers it no control; a batch whose plain item the login lacks is refused, naming that one, and
// commits nothing of the override's Do.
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
		want := 200
		if c.code != 201 {
			want = 403
		}
		if got, scope := problemOf(b); code != want || scope != c.scope || c.scope != "" && got != "insufficient_scope" {
			t.Errorf("a batch with %s: %d %s, want %d naming %q", c.tok, code, b, want, c.scope)
		}
		if n, runs := f.packets()-before, map[bool]int{true: 3, false: 0}[c.code == 201]; n != runs {
			t.Errorf("with %s: %d packets made on the three paths, want %d", c.tok, n, runs)
		}
	}
	// the mark of the override covers no other item: a plain create the login lacks refuses the batch, naming it, and the Do is rolled back
	id, before := f.carrier(""), f.packets()
	v := f.version(id)
	code, b := f.do(with, "POST", "/batch", `{"operations":[{"resource":"carriers","op":"dispatch","id":"`+id+`"},{"resource":"packets","op":"create","body":{"label":"q"}}]}`)
	mustHave(t, "the override with a plain item the login lacks", code, b, 403, "insufficient_scope", `"scope":"packets:create"`, `"index":1`)
	if f.packets() != before || f.version(id) != v {
		t.Errorf("the refused batch left %d packets (want %d) and the carrier at version %d (want %d)", f.packets(), before, f.version(id), v)
	}
}

// Go-musts 3 and 4 (batch_one_isolation): the Do of an override item runs on the batch's transaction, so a later item the rows refuse rolls it
// back (no packet, no dispatch); a retry of an outbox row with any SERIALIZABLE item is refused 400 before anything runs; with an
// Idempotency-Key a batch that holds an override is refused, as its route refuses one.
func TestABatchOverrideRunsOnTheBatchTransaction(t *testing.T) {
	t.Parallel()
	f := ovApp(t, map[string]string{"packet": noPacketNo})
	id, before := f.carrier(""), f.packets()
	v := f.version(id)
	code, b := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"carriers","op":"dispatch","id":"`+id+`"},{"resource":"packets","op":"create","body":{"label":"no"}}]}`)
	mustHave(t, "the override then a write the rows refuse", code, b, 403, `"index":1`)
	if f.packets() != before || f.version(id) != v {
		t.Errorf("the refused batch left %d packets (want %d) and the carrier at version %d (want %d)", f.packets(), before, f.version(id), v)
	}
	code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"carriers","op":"dispatch","id":"`+id+`"}],"dry_run":true}`)
	mustHave(t, "a dry run of the override", code, b, 200, `"dry_run":true`, `"status":201`)
	if f.packets() != before || f.version(id) != v {
		t.Errorf("a dry run kept %d packets or the dispatch", f.packets()-before)
	}
	code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"carriers","op":"dispatch","id":"`+id+`"}]}`, "Idempotency-Key", "k1")
	mustHave(t, "an override in a batch with an Idempotency-Key", code, b, 400, "invalid_header")
	dead := f.row("ghost", "dead")
	carriers := f.rowsIn("carriers")
	code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`"},{"resource":"carriers","op":"create","body":{}}]}`)
	mustHave(t, "a retry with a plain create", code, b, 400, "invalid_batch", "isolations")
	if s, _, _ := f.stateOf(dead); s != "dead" || f.rowsIn("carriers") != carriers {
		t.Errorf("the refused batch left the row %s", s)
	}
}

// Go-must 5 (req_batch_*): a bulk requeue is a batch of retries, judged in one snapshot and run in one READ COMMITTED transaction, all or none.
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
		}, 409, `"index":2`, "not_dead"},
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

// Go-musts 6, 7 and 9 for an outbox move: the request on a dead row is stamped from a View with the row's revision and the requester's get;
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

	// Go-must 9: a batch binds its citations in one transaction: the second cancelled refuses both, and changes no request and no row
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

// Go-must 7 for a Do-based override (override_used_once, override_four_eyes): Alice's agent asks to dispatch, Alice approves, the agent's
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

	// the same through MCP and as a batch item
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
	mustHave(t, "the cited batch item", code, b, 200)
	if f.status(rb) != "used" {
		t.Errorf("the cited batch item left the request %v", f.status(rb))
	}
}

// Go-must 8 (binds_row_write_only): the citation binds the row's own write, once: a later Do that dispatches again, and one that patches the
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
