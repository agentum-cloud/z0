// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/postgres"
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
// runner that claims it, and a row written now is newer than the start of the app, so it is no orphan.
func (f *obFix) row(handler, status string) string {
	f.t.Helper()
	var id string
	err := f.db.QueryRow(f.t.Context(), `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at, last_error, message_id, enqueued_at)
		VALUES (gen_random_uuid(), $1::text, 'bare', gen_random_uuid(), 'create', 1, now(), $2::text, CASE WHEN $2::text = 'pending' THEN 0 ELSE 3 END, now(),
		CASE WHEN $2::text = 'dead' THEN 'boom' END, gen_random_uuid(), clock_timestamp()) RETURNING message_id::text`, handler, status).Scan(&id)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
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
		mustHave(t, "a retry of a row that is not dead", code, b, 409, `"code":"not_dead"`)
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

// Discard deletes a dead row; a row of a handler this app runs that is not dead is 409 and stays; so is a pending row of another handler that
// was written after the app started (no orphan).
func TestDiscardDeletesADeadRowOnly(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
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
		mustHave(t, "a discard of a live row", code, b, 409, `"code":"not_dead"`)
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

// The OpenAPI row of each action is the override's: its operationId, its path and its two conflicts.
func TestTheOutboxActionsAreInTheOpenAPIDocument(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	code, b := f.do(apAlice, "GET", "/openapi.json", "")
	mustHave(t, "the document", code, b, 200, `"retry_outbox_message"`, `"discard_outbox_message"`, `/outbox_messages/{id}/retry`, `/outbox_messages/{id}/discard`, "not_dead")
}

// The instance's start is read from the database's clock, once, and the handlers are the app's own.
func TestTheStartIsTheDatabaseClock(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	st := f.a.store.(*postgres.Store)
	var now time.Time
	if err := f.db.QueryRow(t.Context(), `SELECT now()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	if st.Started.IsZero() || st.Started.After(now) || now.Sub(st.Started) > time.Minute {
		t.Errorf("Started %v, the database's now() %v: want the instant of the start, before now", st.Started, now)
	}
	if len(st.Handlers) == 0 {
		t.Errorf("Handlers is empty: the flow engine is a handler of every app")
	}
}
