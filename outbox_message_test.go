// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/pgtest"
)

// obFix is an app of core's tables open to every request but the table of outbox_message, which a test gives, over a database it can write.
type obFix struct {
	*apFix
	db *pgxpool.Pool
}

// denyMail is the row of a policy that hides the rows of the handler "mail".
const denyMail = `{"key":"no-mail","when":{"field":"handler","eq":"mail"},"then":{"effect":"deny"}}`

func obApp(t *testing.T, v Verifier, rows string, more ...table) *obFix {
	t.Helper()
	opts := append([]Option{WithAuth(authRes, v, "https://idp.example.com")}, seedTables(append(append(openTables(), table{outboxMessage{}, rows}), more...)...)...)
	schemas := []Interface{Bare{}}
	for _, m := range more { // the app's own schemas of the test
		schemas = append(schemas, m.of)
	}
	pool := pgStore(t, schemas, opts...)
	c := newConfig(append([]Option{pool}, opts...))
	rs, err := c.resources(schemas) // as New: newEnv lists the schemas alone, and core's outbox_message is joined by config.resources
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

// row writes a row of z0_outbox for handler in status and answers its message_id. A handler this app does not run ("ghost", "mail") has no
// runner that claims it, and its row is an orphan unless another live instance runs it (runs).
func (f *obFix) row(handler, status string) string {
	f.t.Helper()
	var id string
	err := f.db.QueryRow(f.t.Context(), `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at, last_error, message_id)
		VALUES (gen_random_uuid(), $1::text, 'bare', gen_random_uuid(), 'create', 1, now(), $2::text, CASE WHEN $2::text = 'pending' THEN 0 ELSE 3 END, now(),
		CASE WHEN $2::text = 'dead' THEN 'boom' END, gen_random_uuid()) RETURNING message_id::text`, handler, status).Scan(&id)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

// runs writes the entry of another instance of the deployment, live now and running handlers (its heartbeat): no runner of this app takes
// their rows, and the rows are no orphans.
func (f *obFix) runs(handlers ...string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.t.Context(), `INSERT INTO z0_outbox_instances (id, handlers, beat_at) VALUES (gen_random_uuid(), $1::text[], now())`, handlers); err != nil {
		f.t.Fatal(err)
	}
}

// stateOf is the status and attempts of a row, and false when it is gone.
func (f *obFix) stateOf(id string) (status string, attempts int, ok bool) {
	f.t.Helper()
	err := f.db.QueryRow(f.t.Context(), `SELECT status, attempts FROM z0_outbox WHERE message_id = $1::uuid`, id).Scan(&status, &attempts)
	return status, attempts, err == nil
}

func (f *obFix) count(where string) (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT count(*) FROM z0_outbox WHERE `+where).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// A dead row is listed and got as a record. A policy that denies the handler "mail" hides its row: a get and an action are 404, and it is not
// in the list.
func TestOutboxMessageIsReadAndHiddenByThePolicy(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, "["+allowRow+","+denyMail+"]")
	dead, mail := f.row("ghost", "dead"), f.row("mail", "dead")
	code, b := f.do(apAlice, "GET", "/outbox_messages/"+dead, "")
	mustHave(t, "a dead row", code, b, 200, `"handler":"ghost"`, `"status":"dead"`, `"attempts":3`, `"last_error":"boom"`, `"id":"`+dead+`"`)
	if code, b = f.do(apAlice, "GET", "/outbox_messages/"+mail, ""); code != 404 {
		t.Errorf("a hidden row: %d %s, want 404", code, b)
	}
	code, b = f.do(apAlice, "GET", "/outbox_messages", "")
	if code != 200 || !strings.Contains(b, dead) || strings.Contains(b, mail) {
		t.Errorf("the list: %d %s, want the ghost row and not the mail row", code, b)
	}
	for _, act := range []string{"retry", "discard"} {
		if code, b = f.do(apAlice, "POST", "/outbox_messages/"+mail+"/"+act, ""); code != 404 {
			t.Errorf("%s of a hidden row: %d %s, want 404", act, code, b)
		}
	}
	if s, _, ok := f.stateOf(mail); !ok || s != "dead" {
		t.Errorf("the hidden row is %q (there %v), want dead and untouched", s, ok)
	}
}

// Retry puts a dead row back to pending with no attempt (204); a row that is not dead, and one that is not there, is refused; the action writes
// no outbox row, so no handler hears of it.
func TestRetryPutsADeadRowBack(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	dead, pending, delivered := f.row("ghost", "dead"), f.row("ghost", "pending"), f.row("z0_flow", "delivered")
	before := f.count("true")
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", ""); code != 204 {
		t.Fatalf("retry of a dead row: %d %s", code, b)
	}
	if s, n, _ := f.stateOf(dead); s != "pending" || n != 0 {
		t.Errorf("after a retry the row is %s with %d attempts, want pending with 0", s, n)
	}
	for _, id := range []string{dead, pending, delivered} { // pending now, pending, delivered
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+id+"/retry", "")
		mustHave(t, "a retry of a row that is not dead", code, b, 409, `"code":"action_refused"`)
	}
	_, b := f.do(apAlice, "GET", "/catalogue.json", "") // the rows that answer it list it
	var cat struct {
		Operations []struct {
			ID     string   `json:"id"`
			Errors []string `json:"errors"`
		} `json:"operations"`
	}
	if err := json.Unmarshal([]byte(b), &cat); err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, o := range cat.Operations {
		if slices.Contains(o.Errors, model.CodeActionRefused) && slices.Contains(o.Errors, model.CodeStale) {
			list = append(list, o.ID)
		}
	}
	slices.Sort(list)
	if want := []string{"batch", "discard_outbox_message", "retry_outbox_message"}; !slices.Equal(list, want) {
		t.Errorf("the rows that list action_refused and stale: %v, want %v", list, want)
	}
	if s, _, _ := f.stateOf(delivered); s != "delivered" {
		t.Errorf("a refused retry changed the row to %s", s)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/00000000-0000-4000-8000-000000000001/retry", ""); code != 404 {
		t.Errorf("retry of no row: %d %s, want 404", code, b)
	}
	if f.count("resource = 'outbox_message'") != 0 || f.count("true") != before {
		t.Errorf("an outbox row was written by a retry: %d rows of %d", f.count("true"), before)
	}
}

// Discard deletes a dead row; a row of a handler this app runs that is not dead is 409 and stays; so is a pending row of a handler that another
// live instance runs (no orphan).
func TestDiscardDeletesADeadRowOnly(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	f.runs("ghost")
	dead, pending, delivered := f.row("ghost", "dead"), f.row("ghost", "pending"), f.row("z0_flow", "delivered")
	before := f.count("true")
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/discard", ""); code != 204 {
		t.Fatalf("discard of a dead row: %d %s", code, b)
	}
	if code, b := f.do(apAlice, "GET", "/outbox_messages/"+dead, ""); code != 404 {
		t.Errorf("get after a discard: %d %s, want 404", code, b)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", ""); code != 404 {
		t.Errorf("retry after a discard: %d %s, want 404", code, b)
	}
	for _, id := range []string{pending, delivered} {
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+id+"/discard", "")
		mustHave(t, "a discard of a live row", code, b, 409, `"code":"action_refused"`)
		if _, _, ok := f.stateOf(id); !ok {
			t.Errorf("a refused discard deleted the row %s", id)
		}
	}
	if f.count("true") != before-1 || f.count("resource = 'outbox_message'") != 0 {
		t.Errorf("%d rows after a discard of one of %d, or an outbox row was written", f.count("true"), before)
	}
}

// Each operation has its own scope: a token that holds the scope of one is refused the other (403 insufficient_scope), and the one it holds
// runs; a batch item of each is held to the same scope.
func TestEachOutboxActionHasItsOwnScope(t *testing.T) {
	t.Parallel()
	scoped := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: restAud, Scopes: []string{"outbox_messages:" + tok}, CheckScopes: true}, nil
	}
	f := obApp(t, scoped, allowAll())
	for _, c := range []struct{ tok, run, other string }{{"get", "", "retry"}, {"retry", "retry", "discard"}, {"discard", "discard", "retry"}} {
		id := f.row("ghost", "dead")
		code, b := f.do(c.tok, "POST", "/outbox_messages/"+id+"/"+c.other, "")
		mustHave(t, "the other action", code, b, 403, "insufficient_scope", "outbox_messages:"+c.other)
		if s, _, ok := f.stateOf(id); !ok || s != "dead" {
			t.Errorf("token %s: a refused %s changed the row to %q (there %v)", c.tok, c.other, s, ok)
		}
		if c.run != "" {
			if code, b = f.do(c.tok, "POST", "/outbox_messages/"+id+"/"+c.run, ""); code != 204 {
				t.Errorf("token %s: %s: %d %s, want 204", c.tok, c.run, code, b)
			}
		}
	}
	// W6-OV: a batch runs each action as its route does, held to its own scope
	id := f.row("ghost", "dead")
	code, b := f.do("retry", "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"discard","id":"`+id+`"}]}`)
	mustHave(t, "a batch of discard with the retry's scope", code, b, 403, "insufficient_scope", "outbox_messages:discard")
	if s, _, ok := f.stateOf(id); !ok || s != "dead" {
		t.Errorf("a refused batch changed the row to %q (there %v)", s, ok)
	}
	code, b = f.do("retry", "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+id+`","if_match":1}]}`)
	mustHave(t, "a batch of retry with its scope", code, b, 200)
	if s, _, _ := f.stateOf(id); s != "pending" {
		t.Errorf("a batch of retry left the row %q, want pending", s)
	}
}

// W6-OV L-5 (RFC 9110 13.1.1): an outbox action evaluates the If-Match it is sent, on its route and as a batch item's if_match: another
// revision, or a validator z0 did not issue, is 412 and the row stays; the row's own runs; none runs as before.
func TestAnOutboxMoveHonoursIfMatch(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	dead := f.row("ghost", "dead")
	for _, tag := range []string{`"2"`, `W/"1"`, `"x"`, ""} { // an empty If-Match is a list no row's tag is in (never 428: the route needs no If-Match)
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "If-Match", tag)
		mustHave(t, "a retry with If-Match "+strconv.Quote(tag), code, b, 412, "precondition_failed")
	}
	code, b := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`","if_match":2}]}`)
	mustHave(t, "a batch retry with if_match 2", code, b, 412, "precondition_failed", `"index":0`)
	if s, _, _ := f.stateOf(dead); s != "dead" {
		t.Fatalf("a refused action left the row %s", s)
	}
	if code, b = f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "If-Match", `"1.z0"`); code != 204 {
		t.Fatalf("a retry with the row's own ETag: %d %s", code, b)
	}
	other := f.row("ghost", "dead")
	if code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"discard","id":"`+other+`","if_match":1}]}`); code != 200 {
		t.Errorf("a batch discard with the row's if_match: %d %s", code, b)
	}
	// 19.13b L-2 (RFC 9110 13.1.1): * is true for a row that exists, so no condition (not 428: the route needs no If-Match); a row that is not there is 404
	third := f.row("ghost", "dead")
	if code, b = f.do(apAlice, "POST", "/outbox_messages/"+third+"/discard", "", "If-Match", "*"); code != 204 {
		t.Errorf("a discard with If-Match *: %d %s, want 204", code, b)
	}
	if _, _, ok := f.stateOf(third); ok {
		t.Error("a discard with If-Match * left the row")
	}
	code, b = f.do(apAlice, "POST", "/outbox_messages/"+third+"/discard", "", "If-Match", "*")
	mustHave(t, "a discard with If-Match * of a row that is gone", code, b, 404, "not_found")
	fourth := f.row("ghost", "dead")
	if code, b = f.do(apAlice, "POST", "/outbox_messages/"+fourth+"/discard", ""); code != 204 {
		t.Errorf("a discard with no If-Match: %d %s", code, b)
	}
}

// 19.13b M-1 (RFC 9110 13.2.1: a server ignores the preconditions of a request it would refuse): a policy that allows the get and denies
// retry answers 403 to a retry with a wrong If-Match, on the route and as a /batch item, as it does with none; the row stays dead. An item that
// cites an approval_request is asked first too (BindOutside), and its 412 rolls the binding back: the request stays unused.
func TestAnOutboxMoveRefusedByThePolicyIsNever412(t *testing.T) {
	t.Parallel()
	noRetry := `{"key":"no-retry","when":{"field":"$request.action","eq":"retry"},"then":{"effect":"deny"}}`
	f := obApp(t, apVerify, "["+noRetry+","+allowRow+"]")
	dead := f.row("ghost", "dead")
	for _, tag := range []string{"", `"2"`, `W/"1"`, `"1.z0"`} {
		var hdr []string
		if tag != "" {
			hdr = []string{"If-Match", tag}
		}
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+dead+"/retry", "", hdr...)
		mustHave(t, "a retry the policy denies, If-Match "+tag, code, b, 403, `"code":"forbidden"`)
	}
	code, b := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`","if_match":2}]}`)
	mustHave(t, "a batch retry the policy denies, if_match 2", code, b, 403, `"index":0`)
	if s, _, _ := f.stateOf(dead); s != "dead" {
		t.Fatalf("a refused retry left the row %s", s)
	}
	// the policy allows it, and the If-Match is wrong: 412, as before
	g := obApp(t, apVerify, allowAll())
	row := g.row("ghost", "dead")
	code, b = g.do(apAlice, "POST", "/outbox_messages/"+row+"/retry", "", "If-Match", `"2"`)
	mustHave(t, "a retry the policy allows, If-Match 2", code, b, 412, "precondition_failed")
}

// 19.9 L2, 19.13b L-3: an action's route answers an error as /batch answers the item (rest.Refuse is the one writer): contention is 409
// contention, a write past its time 503 timeout with its Retry-After, a commit whose connection was lost 503 outcome_unknown; none of those
// and no client that went away logs an Error line; any other error is the server's 500 and an Error line.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAnOutboxMoveAnswersAnErrorAsEveryRoute(t *testing.T) {
	logs := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	serial := &pgconn.PgError{Code: "40001"}
	for _, c := range []struct {
		err        error
		code       int
		want       string
		retryAfter bool
		error      bool
	}{
		{fmt.Errorf("%w: %w", model.ErrContention, serial), 409, `"code":"contention"`, false, false},
		{fmt.Errorf("%w: %w", model.ErrTimeout, serial), 503, `"code":"timeout"`, true, false},
		{fmt.Errorf("%w: %w", model.ErrContention, model.ErrTimeout), 503, `"code":"timeout"`, true, false},
		{fmt.Errorf("commit: %w", model.ErrOutcomeUnknown), 503, `"code":"outcome_unknown"`, false, false},
		{context.Canceled, 500, `"code":"internal_error"`, false, false},
		{errors.New("boom"), 500, `"code":"internal_error"`, false, true},
	} {
		before := strings.Count(logs.String(), "level=ERROR")
		w := httptest.NewRecorder()
		rest.Refuse(w, httptest.NewRequest("POST", "/outbox_messages/x/retry", nil), model.ResOutboxMessage, c.err)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.want) || (w.Header().Get("Retry-After") != "") != c.retryAfter {
			t.Errorf("%v: %d %s (Retry-After %q), want %d %s, Retry-After %v", c.err, w.Code, w.Body.String(), w.Header().Get("Retry-After"), c.code, c.want, c.retryAfter)
		}
		if errs := strings.Count(logs.String(), "level=ERROR") - before; (errs > 0) != c.error {
			t.Errorf("%v: %d Error lines, want any: %v", c.err, errs, c.error)
		}
	}
}

// The OpenAPI row of each action is the override's: its operationId, its path and its two conflicts.
func TestTheOutboxActionsAreInTheOpenAPIDocument(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	code, b := f.do(apAlice, "GET", "/openapi.json", "")
	mustHave(t, "the document", code, b, 200, `"retry_outbox_message"`, `"discard_outbox_message"`, `/outbox_messages/{id}/retry`, `/outbox_messages/{id}/discard`, "action_refused",
		"the row changed since the If-Match version")
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	type param struct {
		Name     string `json:"name"`
		Required bool   `json:"required"`
	}
	for _, action := range []string{"retry", "discard"} { // W6-OV L-5: If-Match is taken when it is sent, never needed
		var op struct{ Parameters []param }
		if err := json.Unmarshal(doc.Paths["/outbox_messages/{id}/"+action]["post"], &op); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(op.Parameters, param{"If-Match", false}) {
			t.Errorf("%s: the parameters %+v have no If-Match that is not required", action, op.Parameters)
		}
	}
}

// hearAll is a handler of every write that does nothing: the start's writes leave rows for it.
func hearAll() Option {
	_, opt := plugHandler(Handler{Name: "hear_all", Func: func(context.Context, http.Handler, Event) error { return nil }})
	return opt
}

// regApp is an app with the handler hear_all over a database whose z0_outbox refuses a row written while z0_outbox_instances is empty; it
// answers the app, its config, the pool and what the app wrote on stderr. tune is the test seams of the app (its heartbeat).
func regApp(t *testing.T, tune *tuning) (*App, config, *pgxpool.Pool, *syncBuffer) {
	t.Helper()
	pgtest.Own(t) // the test adds a trigger
	opts := append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com"), hearAll(), withTuning(tune)}, seedTables(append(openTables(), table{outboxMessage{}, allowAll()})...)...)
	schemas := []Interface{Bare{}}
	c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
	if _, err := c.pool.Exec(t.Context(), `CREATE FUNCTION no_instance() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM z0_outbox_instances) THEN RAISE EXCEPTION 'an outbox row before the first heartbeat'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER no_instance BEFORE INSERT ON z0_outbox FOR EACH ROW EXECUTE FUNCTION no_instance()`); err != nil {
		t.Fatal(err)
	}
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	a, err := newApp(t.Context(), rs, os.Getenv, &stderr, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, c, c.pool, &stderr
}

// entries is the handlers of each entry of z0_outbox_instances.
func entries(t *testing.T, pool *pgxpool.Pool) (out [][]string) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT handlers FROM z0_outbox_instances`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var hs []string
		if err := rows.Scan(&hs); err != nil {
			t.Fatal(err)
		}
		out = append(out, hs)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// W6-OR must 3 (Instances.live_instance_keeps_row with the first heartbeat): the start beats once before its first write that can enqueue, so
// every row the start writes finds the instance's entry (the trigger of regApp refuses one that does not, and the start writes rows of hear_all);
// after it the registry holds the one entry of the instance, with exactly the names of the app's handlers.
func TestTheInstanceBeatsBeforeTheStartWrites(t *testing.T) {
	t.Parallel()
	_, c, pool, _ := regApp(t, tuneOf(t))
	var names []string
	for _, h := range c.outboxHandlers() {
		names = append(names, h.Name)
	}
	if got := entries(t, pool); len(got) != 1 || !slices.Equal(got[0], names) {
		t.Errorf("the registry after the start: %v, want one entry %v", got, names)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = 'hear_all'`).Scan(&n); err != nil || n == 0 {
		t.Errorf("the start wrote %d rows of hear_all (%v): the trigger saw no write", n, err)
	}
}

// W6-OR must 4 (Instances.restart_changed_set): Close stops the heartbeat, then deletes the instance's entry, and no beat puts it back; a pending
// row of a handler only that instance ran, 409 before, is then an orphan at once (a beat in flight at Close is let finish, never cancelled: a
// cancelled one could commit after the leave). A heartbeat and a leave that succeed write nothing on stderr.
func TestCloseLeavesTheRegistry(t *testing.T) {
	t.Parallel()
	tune := tuneOf(t)
	tune.instanceBeat.Set(5 * time.Millisecond)
	a, _, pool, stderr := regApp(t, tune)
	var id string
	if err := pool.QueryRow(t.Context(), `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at)
		VALUES (gen_random_uuid(), 'hear_all', 'bare', gen_random_uuid(), 'create', 1, now(), 'pending', 0, now() + interval '1 day') RETURNING message_id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	st, err := postgres.New(t.Context(), pool, nil, model.OutboxTable, model.OutboxInstancesTable) // another process's store, which serves the discard
	if err != nil {
		t.Fatal(err)
	}
	judged := func() postgres.OutboxJudged {
		j, due := postgres.OutboxJudged{MessageID: id}, time.Time{}
		if err := pool.QueryRow(t.Context(), `SELECT status, attempts, last_error, due_at, revision FROM z0_outbox WHERE message_id = $1::uuid`, id).Scan(&j.Status, &j.Attempts, &j.LastError, &due, &j.Revision); err != nil {
			t.Fatal(err)
		}
		j.Due = model.TimeText(due)
		return j
	}
	if err := st.Discard(t.Context(), judged()); !errors.Is(err, postgres.ErrOutboxNotDead) {
		t.Fatalf("discard of a pending row of hear_all while the app runs: %v, want ErrOutboxNotDead", err)
	}
	j := judged()
	time.Sleep(30 * time.Millisecond) // a few heartbeats of the app
	a.Close()
	if got := entries(t, pool); len(got) != 0 {
		t.Fatalf("the registry after Close: %v, want no entry", got)
	}
	time.Sleep(50 * time.Millisecond) // ten periods of the heartbeat
	if got := entries(t, pool); len(got) != 0 {
		t.Fatalf("a heartbeat after Close put back %v", got)
	}
	if err := st.Discard(t.Context(), j); err != nil {
		t.Errorf("discard of the pending row of hear_all after Close: %v, want it deleted", err)
	}
	if s := stderr.String(); strings.Contains(s, "<nil>") { // (a beat slower than its bound under load is a true line, with its error)
		t.Errorf("a heartbeat or the leave that succeeded wrote on stderr:\n%s", s)
	}
}

// W6-OR must 4 on a start that fails after its first heartbeat (here the backfill of the folded text, which a trigger refuses): the start stops
// the heartbeat and leaves the registry as Close does, so a process that never served leaves no entry that keeps its handlers' rows for B.
func TestAStartThatFailsAfterItsFirstHeartbeatLeaves(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	tune := tuneOf(t)
	tune.instanceBeat.Set(5 * time.Millisecond)
	schemas := []Interface{Mug{}}
	opts := append([]Option{hearAll(), withTuning(tune)}, allowAllSeed(schemas)...)
	c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
	if _, err := c.pool.Exec(t.Context(), `INSERT INTO mugs (id, version, created_at, updated_at, name, rank) VALUES (gen_random_uuid(), 1, now(), now(), 'old', 1);
		CREATE FUNCTION no_fold() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no fold'; END $$;
		CREATE TRIGGER no_fold BEFORE UPDATE ON mugs FOR EACH ROW EXECUTE FUNCTION no_fold()`); err != nil {
		t.Fatal(err)
	}
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	if a, err := newApp(t.Context(), rs, os.Getenv, &stderr, c); err == nil || !strings.Contains(err.Error(), "folded text") {
		if a != nil {
			a.Close()
		}
		t.Fatalf("a start whose backfill the trigger refuses: %v, want its error", err)
	}
	if got := entries(t, c.pool); len(got) != 0 {
		t.Fatalf("the registry after the failed start: %v, want no entry", got)
	}
	time.Sleep(50 * time.Millisecond) // ten periods of the heartbeat
	if got := entries(t, c.pool); len(got) != 0 {
		t.Fatalf("a heartbeat after the failed start put back %v", got)
	}
}

// W6-NIGHT2: the start sets every field of the Store before its first heartbeat and before the heartbeat goroutine starts, which reads them (a
// field written after it raced each beat, under -race). A trigger records the idle timeout of each beat's transaction, in order: the first beat,
// then the beats of the goroutine, carry the app's.
func TestEveryHeartbeatRunsWithTheAppsIdleTimeout(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a table and a trigger
	tune := tuneOf(t)
	tune.instanceBeat.Set(time.Millisecond)
	schemas := []Interface{Bare{}}
	opts := append([]Option{hearAll(), withTuning(tune), WithIdleInTransactionTimeout(7 * time.Second)}, allowAllSeed(schemas)...)
	c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
	if _, err := c.pool.Exec(t.Context(), `CREATE TABLE beat_idles (n bigserial PRIMARY KEY, idle text NOT NULL);
		CREATE FUNCTION idle_of_beat() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		INSERT INTO beat_idles (idle) VALUES (current_setting('idle_in_transaction_session_timeout')); RETURN NEW; END $$;
		CREATE TRIGGER idle_of_beat BEFORE INSERT ON z0_outbox_instances FOR EACH ROW EXECUTE FUNCTION idle_of_beat()`); err != nil {
		t.Fatal(err)
	}
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	a, err := newApp(t.Context(), rs, os.Getenv, &stderr, c)
	if err != nil {
		t.Fatalf("the start (its first beat): %v", err)
	}
	t.Cleanup(a.Close)
	var idles []string
	for deadline := time.Now().Add(10 * time.Second); len(idles) < 3; time.Sleep(5 * time.Millisecond) { // the first beat and two of the goroutine
		if time.Now().After(deadline) {
			t.Fatalf("the beats in 10 s: %v, want three; stderr:\n%s", idles, stderr.String())
		}
		if err := c.pool.QueryRow(t.Context(), `SELECT coalesce(array_agg(idle ORDER BY n), '{}') FROM beat_idles`).Scan(&idles); err != nil {
			t.Fatal(err)
		}
	}
	if idles[0] != "7s" {
		t.Errorf("the first beat ran at idle_in_transaction_session_timeout %s, want the app's 7s", idles[0])
	}
	if i := slices.IndexFunc(idles[1:], func(s string) bool { return s != "7s" }); i >= 0 {
		t.Errorf("a beat of the goroutine ran at idle_in_transaction_session_timeout %s, want the app's 7s (all: %v)", idles[1+i], idles)
	}
}
