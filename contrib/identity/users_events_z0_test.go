// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

// The module writes `users` by its own SQL, so it leaves the outbox rows through a z0.Do, in the transaction of each write: a
// handler that matches `user` hears a sign-up, a verified address, a changed address, a second factor added (by the routes of /mfa and by the
// forced enrolment) and removed. The wrote analyzer of internal/z0vet lists the statements on `users`.

// userEvents is a handler of the resource user: it selects every write and keeps the request its Match was given.
type userEvents struct {
	mu   sync.Mutex
	reqs []z0.Request
}

func (u *userEvents) option() z0.Option {
	return identity.WithHandler(z0.Handler{Name: "people", Resources: []string{"user"},
		Func: func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(_ context.Context, r z0.Request) []string {
			u.mu.Lock()
			defer u.mu.Unlock()
			u.reqs = append(u.reqs, r)
			return []string{"heard"}
		}})

}

// last is the newest request of op the handler was asked about.
func (u *userEvents) last(t *testing.T, op z0.Op) z0.Request {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, r := range slices.Backward(u.reqs) {
		if r.Op == op {
			return r
		}
	}
	t.Fatalf("no %s request of a user was given to the handler: %d requests", op, len(u.reqs))
	return z0.Request{}
}

// panicking is a handler that fails in Match on every user write.
func panicking() z0.Option {
	return identity.WithHandler(z0.Handler{Name: "boom", Resources: []string{"user"},
		Func:  func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(_ context.Context, r z0.Request) []string { return []string{r.Old["nothing"].(string)} }})

}

// outRow is a row of z0_outbox about a user.
type outRow struct {
	op, record, actor, request string
	version                    int
	tags                       []string
}

func (r *tokRig) userRows(t *testing.T) (rows []outRow) {
	t.Helper()
	got, err := r.pool.Query(context.Background(), `SELECT op, record_id::text, version, coalesce(actor, ''), coalesce(request_id, ''), coalesce(tags, '{}') FROM z0_outbox
		WHERE resource = 'user' ORDER BY created_at, version`)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	for got.Next() {
		var o outRow
		if err := got.Scan(&o.op, &o.record, &o.version, &o.actor, &o.request, &o.tags); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, o)
	}
	return rows
}

// newest is the one row the last write added to rows already counted, as the check of its op, record, version and actor.
func (r *tokRig) newest(t *testing.T, before int, op, id string, version int, actor string) outRow {
	t.Helper()
	rows := r.userRows(t)
	if len(rows) != before+1 {
		t.Fatalf("%d outbox rows of users, want %d: %+v", len(rows), before+1, rows)
	}
	o := rows[len(rows)-1]
	if o.op != op || o.record != id || o.version != version || o.actor != actor || !slices.Equal(o.tags, []string{"heard"}) || o.request == "" {
		t.Fatalf("the row %+v, want %s of %s at version %d by %s, tagged heard, with a request id", o, op, id, version, actor)
	}
	return o
}

// eventRig is a rig with a mailbox, a key encryption key, and the handler ev (with more handlers when given) on the resource user.
func eventRig(t *testing.T, ev *userEvents, tr pgx.QueryTracer, more ...z0.Option) *mfaRig {
	t.Helper()
	mails := make(inbox, 20)
	opts := append([]z0.Option{ev.option()}, more...)
	return &mfaRig{tokRig: newTracedRig(t, tr, nil, mails.send, opts), mails: mails, email: "ann@example.com", pw: "my own password 1"}
}

// signedUp signs the address of the rig up and proves it by the code of the mail: the user, and the answer of the proof (a login).
func (r *mfaRig) signedUp(t *testing.T) (id, access string) {
	t.Helper()
	ch, code := r.signup(t, r.mails, r.email, r.pw)
	c, out := r.prove(t, ch, r.email, "verify", code, "")
	if c != 200 {
		t.Fatalf("verify: %d %v", c, out)
	}
	return r.userID(t, r.email), s(out, "access_token")
}

// A sign-up of a new address leaves one row: a create of the user, at version 1, by the user itself (a person); Match is given the record and no
// password; the sign-up of the same address again leaves none.
func TestSignupEvent(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	r.signup(t, r.mails, r.email, r.pw)
	id := r.userID(t, r.email)
	r.newest(t, 0, "create", id, 1, id)
	req := ev.last(t, z0.OpCreate)
	if req.Resource != "user" || req.Actor != id || req.Kind != z0.KindPerson || req.Old != nil || req.New["email"] != r.email || req.New["id"] != id || req.New["email_verified_at"] != nil {
		t.Errorf("Match was given %+v", req)
	}
	for _, k := range []string{"hash", "password", "code_digest"} {
		if _, has := req.New[k]; has {
			t.Errorf("Match sees %q", k)
		}
	}
	c, out, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"`+r.email+`","password":"`+r.pw+`"}`)
	if c != 202 || len(r.userRows(t)) != 1 {
		t.Errorf("a taken address: %d %v, %d rows, want 202 and still the one", c, out, len(r.userRows(t)))
	}
}

// The code of the mail verifies the address: one row, a patch at version 2, and Match is given the record before (no verification) and after
// (verified).
func TestVerifyEvent(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	ch, code := r.signup(t, r.mails, r.email, r.pw)
	id := r.userID(t, r.email)
	if c, out := r.prove(t, ch, r.email, "verify", code, ""); c != 200 {
		t.Fatalf("verify: %d %v", c, out)
	}
	r.newest(t, 1, "patch", id, 2, "") // the module's own confirmed fact (Handler.Confirms): no actor, the record id names the person
	req := ev.last(t, z0.OpPatch)
	if req.Old["email_verified_at"] != nil || req.New["email_verified_at"] == nil || model(req.Old, "version") != 1 || model(req.New, "version") != 2 || req.Actor != "" {
		t.Errorf("Match was given old %v new %v actor %q", req.Old, req.New, req.Actor)
	}
}

// model reads the version of a record as a number.
func model(rec map[string]any, k string) int64 {
	switch v := rec[k].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case interface{ Int64() (int64, error) }:
		n, _ := v.Int64()
		return n
	}
	return -1
}

// A change of address: the person's request is one row (the action request_email_change, which the rows judged: it names the person and holds no
// address), and the code of the change is one more, a patch with the new address.
func TestEmailChangeEvent(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	id, access := r.signedUp(t)
	before := len(r.userRows(t))
	c, out, _ := r.do(t, "POST", "/auth/email", access, `{"email":"new@example.com"}`)
	if c != 202 {
		t.Fatalf("POST /email: %d %v", c, out)
	}
	r.newest(t, before, "patch", id, 3, id)
	m := r.mails.next(t)
	if c, out := r.prove(t, s(out, "challenge"), "new@example.com", "change", m.Code, ""); c != 204 {
		t.Fatalf("change: %d %v", c, out)
	}
	r.newest(t, before+1, "patch", id, 4, "")
	req := ev.last(t, z0.OpPatch)
	if req.Old["email"] != r.email || req.New["email"] != "new@example.com" || req.New["email_key"] != "new@example.com" {
		t.Errorf("Match was given old %v new %v", req.Old, req.New)
	}
}

// A factor confirmed by POST /users/{id}/confirm_authenticator: one row, the action confirm_authenticator, after which mfa_confirmed_at is set (the database's
// copy, written by the trigger of the factor's row in the same transaction); a factor only enrolled (not confirmed) leaves the one row of the action
// enrol_authenticator (the person's own, judged by the rows), with no stamp.
func TestMFAConfirmEvent(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	id, access := r.signedUp(t)
	before := len(r.userRows(t))
	secret := r.enroll(t, access)
	r.newest(t, before, "patch", id, 3, id)
	if req := ev.last(t, z0.OpPatch); req.New["mfa_confirmed_at"] != nil {
		t.Fatalf("an enrolled factor, not confirmed, has a stamp: %v", req.New)
	}
	r.midStep(t)
	r.call(t, "POST", "/auth/mfa/totp/confirm", access, `{"code":"`+r.code(t, secret, 0)+`"}`, 200, "")
	r.newest(t, before+1, "patch", id, 4, "")
	req := ev.last(t, z0.OpPatch)
	if req.Action != "confirm_authenticator" || req.Actor != "" {
		t.Errorf("Match was given the action %q actor %q", req.Action, req.Actor)
	}
	var on bool // the one copy of "a factor is on" (F11): the column, read by identity.factor_on
	if err := r.pool.QueryRow(context.Background(), `SELECT identity.factor_on($1)`, id).Scan(&on); err != nil || !on {
		t.Errorf("the confirmed factor is not on: %v %v", on, err)
	}
}

// A factor removed by POST /users/{id}/remove_authenticator: one row, the action remove_authenticator; the field is null (the database's copy, written again
// when the factor's row went).
func TestMFARemoveEvent(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	id, access := r.signedUp(t)
	r.midStep(t)
	secret, _ := r.confirmed(t, access)
	r.sql(t, `UPDATE mfa SET last_step = 0`)
	before := len(r.userRows(t))
	r.remove(t, access, r.code(t, secret, 0), 204, "")
	r.newest(t, before, "patch", id, 5, "") // the sign-up and its proof (2), the enrol_authenticator (3), the confirm (4)
	req := ev.last(t, z0.OpPatch)
	if req.Action != "remove_authenticator" {
		t.Errorf("Match was given the action %q", req.Action)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE mfa_confirmed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users still have mfa_confirmed_at", n)
	}
}

// The factor a login is refused for is enrolled and confirmed at the login (S07): the confirm leaves its row, as the route of /mfa does, by the user.
func TestForcedEnrolEvent(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	r.email, r.pw = "ann@example.com", enrolPW
	id, tk := r.user(t, r.email)
	<-r.mails
	r.login = s(tk, "access_token")
	r.setSession(t, needsMFARow, issueRow)
	before := len(r.userRows(t))
	r.midStep(t)
	ch := r.forced(t, enrolPW)
	if n := len(r.userRows(t)); n != before {
		t.Fatalf("a challenge left %d rows", n-before)
	}
	secret := r.secretOf(t, ch)
	r.confirmWith(t, ch, r.code(t, secret, 0), 200, "")
	r.newest(t, before, "patch", id, 2, "")
	if req := ev.last(t, z0.OpPatch); req.Action != "confirm_authenticator" || r.count(t, `SELECT count(*) FROM users WHERE mfa_confirmed_at IS NOT NULL`) != 1 {
		t.Errorf("Match was given the action %q, or the copy is not set", req.Action)
	}
}

// A sign-up whose write fails after the insert leaves no user, no code and no row: the outbox row is in the transaction (here the table refuses it).
func TestSignupRolledBackNoEvent(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a constraint
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	r.sql(t, `ALTER TABLE z0_outbox ADD CONSTRAINT refuses_all CHECK (false) NOT VALID`)
	c, out, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"ann@example.com","password":"my own password 1"}`)
	if c < 500 {
		t.Fatalf("a sign-up whose event cannot be written: %d %v", c, out)
	}
	for _, q := range []string{`SELECT count(*) FROM users`, `SELECT count(*) FROM password`, `SELECT count(*) FROM otp`, `SELECT count(*) FROM z0_outbox`} {
		if n := r.count(t, q); n != 0 {
			t.Errorf("%s: %d, want the transaction rolled back", q, n)
		}
	}
	r.mails.none(t, "a sign-up that was rolled back")
}

// stmtLog keeps the statements of a pool in order, with the connection that ran each.
type stmtLog struct {
	mu  sync.Mutex
	seq []struct {
		pid uint32
		sql string
	}
}

func (l *stmtLog) TraceQueryStart(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq = append(l.seq, struct {
		pid uint32
		sql string
	}{c.PgConn().PID(), d.SQL})
	return ctx
}

func (*stmtLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// the engine's writes go in a batch (an announcement and the write): each statement queued is kept, in order
func (l *stmtLog) TraceBatchStart(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	for _, q := range d.Batch.QueuedQueries {
		l.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: q.SQL})
	}
	return ctx
}
func (*stmtLog) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*stmtLog) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

func (l *stmtLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq = nil
}

// txOf is the statements, between its BEGIN and its COMMIT, of the transaction that ran a statement holding marker.
func (l *stmtLog) txOf(t *testing.T, marker string) (stmts []string) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	at := slices.IndexFunc(l.seq, func(s struct {
		pid uint32
		sql string
	}) bool {
		return strings.Contains(strings.ReplaceAll(s.sql, `"users"`, "users"), marker) // the engine quotes its table names
	})
	if at < 0 {
		t.Fatalf("no statement holds %q", marker)
	}
	pid := l.seq[at].pid
	start := at
	for start >= 0 && (l.seq[start].pid != pid || !strings.HasPrefix(strings.ToLower(l.seq[start].sql), "begin")) {
		start--
	}
	if start < 0 {
		t.Fatalf("the statement %q has no BEGIN", marker)
	}
	for _, s := range l.seq[start+1:] {
		if s.pid != pid {
			continue
		}
		if strings.HasPrefix(strings.ToLower(s.sql), "commit") || strings.HasPrefix(strings.ToLower(s.sql), "rollback") {
			break
		}
		stmts = append(stmts, s.sql)
	}
	return stmts
}

// A handler whose Match panics on a user write cannot make the sign-up answer 500 for a new address only: the new and the taken address get the
// same status, the same body (the challenge apart) and the same number of statements in the transaction; the new address's other handler has its
// row and the panicking one has none.
func TestSignupMatchPanicSameAnswer(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	log := &stmtLog{}
	r := eventRig(t, ev, log, panicking())
	// the one user exists already (made by the script's statement: the engine's sign-up of a handler that fails makes none)
	r.sql(t, `INSERT INTO users (id, version, created_at, updated_at, email, email_key, person) VALUES (gen_random_uuid(), 1, now(), now(), 'taken@example.com', 'taken@example.com', true)`)
	body := `{"email":"ann@example.com","password":"my own password 1"}`
	taken := `{"email":"taken@example.com","password":"my own password 1"}`

	log.reset()
	cNew, outNew, _ := r.do(t, "POST", "/auth/signup", "", body)
	newTx := log.txOf(t, "INSERT INTO users")
	rowsNew := len(r.userRows(t))
	log.reset()
	cTaken, outTaken, _ := r.do(t, "POST", "/auth/signup", "", taken)
	takenTx := log.txOf(t, "INSERT INTO users")
	rowsTaken := len(r.userRows(t))

	// The sign-up is a write through the engine, which refuses a write whose Match fails, as it does for every write of the API: the sign-up fails,
	// loudly, and it fails the same for the new and the taken address (the Match runs for both), so the failure says nothing of who exists.
	if cNew != 503 || cTaken != 503 {
		t.Fatalf("the sign-up of a new address answered %d %v, of a taken one %d %v: want 503 for both", cNew, outNew, cTaken, outTaken)
	}
	if len(outNew) != len(outTaken) || outNew["code"] != outTaken["code"] || outNew["detail"] != outTaken["detail"] {
		t.Errorf("the bodies differ: %v and %v", outNew, outTaken)
	}
	if len(newTx) != len(takenTx) || len(newTx) < 2 {
		t.Errorf("the transaction of a new address ran %d statements, of a taken one %d", len(newTx), len(takenTx))
	}
	if rowsNew != 0 || rowsTaken != 0 {
		t.Errorf("rows of users in the outbox: %d after the new address, %d after the taken one, want none (nothing was committed)", rowsNew, rowsTaken)
	}
	if n := r.count(t, `SELECT count(*) FROM users`); n != 1 {
		t.Errorf("%d users after a sign-up that failed, want the one that was there", n)
	}
}

// A handler whose Match reads from the write's transaction (as the flow engine's does) makes a new address ask the database more than a bare
// padding would give a taken one: the taken address runs the same Matches (padding), so the statements are equal whatever a Match reads,
// by construction. The more a Match reads, the more both cases run, and the taken one leaves no row.
func TestSignupMatchReadsSameStatements(t *testing.T) {
	t.Parallel()
	for _, reads := range []int{0, 1, 3} {
		ev := &userEvents{}
		log := &stmtLog{}
		r := eventRig(t, ev, log, reading(reads))
		body := `{"email":"ann@example.com","password":"my own password 1"}`

		log.reset()
		if c, out, _ := r.do(t, "POST", "/auth/signup", "", body); c != 202 {
			t.Fatalf("%d reads: a new address answered %d %v", reads, c, out)
		}
		newTx := log.txOf(t, "INSERT INTO users")
		rowsNew := len(r.userRows(t))
		log.reset()
		if c, out, _ := r.do(t, "POST", "/auth/signup", "", body); c != 202 {
			t.Fatalf("%d reads: a taken address answered %d %v", reads, c, out)
		}
		takenTx := log.txOf(t, "INSERT INTO users")
		if len(newTx) != len(takenTx) {
			t.Errorf("%d reads in a Match: the transaction of a new address ran %d statements, of a taken one %d", reads, len(newTx), len(takenTx))
		}
		if n := len(r.userRows(t)); n != rowsNew {
			t.Errorf("%d reads: the taken address left %d rows more", reads, n-rowsNew)
		}
		if rowsNew != 2 {
			t.Errorf("%d reads: %d rows after the new address, want 2 (people, reader)", reads, rowsNew)
		}
	}
}

// A Match that reads one statement more only when req.New holds the address (a Match whose work depends on a field) does the same work for a
// new and a taken address: the taken one's pad is given the sign-up's own address and a placeholder for every other field of user.
func TestSignupMatchReadsAField(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	log := &stmtLog{}
	var withEmail, without atomic.Int32 // the calls whose New holds a non-empty email, and those that do not
	r := eventRig(t, ev, log, identity.WithHandler(z0.Handler{Name: "mailer", Resources: []string{"user"},
		Func: func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(ctx context.Context, req z0.Request) []string {
			if e, _ := req.New["email"].(string); e != "" {
				withEmail.Add(1)
				if _, err := z0.ReaderFrom(ctx).List("user", 1); err != nil {
					panic(err)
				}
			} else {
				without.Add(1)
			}
			return []string{"mail"}
		}}))
	body := `{"email":"ann@example.com","password":"my own password 1"}`
	log.reset()
	if c, out, _ := r.do(t, "POST", "/auth/signup", "", body); c != 202 {
		t.Fatalf("a new address answered %d %v", c, out)
	}
	newTx := log.txOf(t, "INSERT INTO users")
	log.reset()
	if c, out, _ := r.do(t, "POST", "/auth/signup", "", body); c != 202 {
		t.Fatalf("a taken address answered %d %v", c, out)
	}
	takenTx := log.txOf(t, "INSERT INTO users")
	if len(newTx) != len(takenTx) {
		t.Errorf("the transaction of a new address ran %d statements, of a taken one %d", len(newTx), len(takenTx))
	}
	if withEmail.Load() != 2 || without.Load() != 0 {
		t.Errorf("the Match saw an address %d times and none %d times, want 2 and 0 (the new and the taken)", withEmail.Load(), without.Load())
	}
}

// A Match that branches on a field the sign-up leaves NULL (req.New["email_verified_at"] == nil, and the same for disabled_at and
// mfa_confirmed_at) does the same work for a new and a taken address: the pad has no value for them, as the stored row has none, where a
// placeholder for every field would send the taken address down the other branch.
func TestSignupMatchReadsNullField(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	log := &stmtLog{}
	var null, set atomic.Int32 // the calls that saw every NULL field as nil, and those that saw a value
	r := eventRig(t, ev, log, identity.WithHandler(z0.Handler{Name: "nulls", Resources: []string{"user"},
		Func: func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(ctx context.Context, req z0.Request) []string {
			if req.New["email_verified_at"] == nil && req.New["disabled_at"] == nil && req.New["mfa_confirmed_at"] == nil {
				null.Add(1)
				if _, err := z0.ReaderFrom(ctx).List("user", 1); err != nil {
					panic(err)
				}
			} else {
				set.Add(1)
			}
			return []string{"nulls"}
		}}))
	body := `{"email":"ann@example.com","password":"my own password 1"}`
	log.reset()
	if c, out, _ := r.do(t, "POST", "/auth/signup", "", body); c != 202 {
		t.Fatalf("a new address answered %d %v", c, out)
	}
	newTx := log.txOf(t, "INSERT INTO users")
	log.reset()
	if c, out, _ := r.do(t, "POST", "/auth/signup", "", body); c != 202 {
		t.Fatalf("a taken address answered %d %v", c, out)
	}
	takenTx := log.txOf(t, "INSERT INTO users")
	if len(newTx) != len(takenTx) {
		t.Errorf("the transaction of a new address ran %d statements, of a taken one %d", len(newTx), len(takenTx))
	}
	if null.Load() != 2 || set.Load() != 0 {
		t.Errorf("the Match saw the NULL fields as nil %d times and a value %d times, want 2 and 0 (the new and the taken)", null.Load(), set.Load())
	}
}

// The structural test of the sign-up's pad: whatever field a Match may read, the made-up user of a taken address has the KEYS of the real one of
// a new address, and a value of the same KIND for each (a string, a number, a bool), the values apart. A field the real row has and the pad lacks
// (a system stamp, a column the INSERT sets), or the reverse, fails here, so no Match can tell the two by the presence of a field.
func TestSignupPadHasTheShapeOfTheRealRow(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	body := `{"email":"ann@example.com","password":"my own password 1"}`
	for _, what := range []string{"a new address", "a taken address"} {
		if c, out, _ := r.do(t, "POST", "/auth/signup", "", body); c != 202 {
			t.Fatalf("%s answered %d %v", what, c, out)
		}
	}
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if len(ev.reqs) != 2 {
		t.Fatalf("the handler was asked %d times, want 2 (the new address and the taken one)", len(ev.reqs))
	}
	real, pad := ev.reqs[0], ev.reqs[1]
	kind := func(v any) string { return fmt.Sprintf("%T", v) }
	for k, v := range real.New {
		if p, has := pad.New[k]; !has {
			t.Errorf("the real user has the key %q (%s), the pad has none", k, kind(v))
		} else if kind(p) != kind(v) {
			t.Errorf("the key %q is a %s in the real user and a %s in the pad", k, kind(v), kind(p))
		}
	}
	for k, v := range pad.New {
		if _, has := real.New[k]; !has {
			t.Errorf("the pad has the key %q (%s), the real user has none", k, kind(v))
		}
	}
	if real.Resource != pad.Resource || real.Op != pad.Op || real.Kind != pad.Kind || real.Via != pad.Via || real.Anonymous != pad.Anonymous || real.Action != pad.Action || (real.Old == nil) != (pad.Old == nil) || (real.Actor == "") != (pad.Actor == "") {
		t.Errorf("the requests differ beyond their values: real %+v, pad %+v", real, pad)
	}
}

// reading is a handler of user whose Match reads n times from the transaction of the write and selects the write.
func reading(n int) z0.Option {
	return identity.WithHandler(z0.Handler{Name: "reader", Resources: []string{"user"},
		Func: func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(ctx context.Context, _ z0.Request) []string {
			for range n {
				if _, err := z0.ReaderFrom(ctx).List("user", 1); err != nil {
					panic(err)
				}
			}
			return []string{"read"}
		}})

}

// CreateUser, called with the context of a request of the app, leaves the row of a create by the principal of that context.
func TestCreateUserEvent(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	var mod atomic.Pointer[identity.Identity]
	r := newAppRig(t, nil, nil, []z0.Option{ev.option(), makeRoute(&mod)}) // POST /mk makes the user from the request's context
	mod.Store(r.m)
	ann, tk := r.user(t, "ann@example.com")
	before := len(r.userRows(t))
	if c, out, _ := r.do(t, "POST", "/mk?email=dan@example.com", s(tk, "access_token"), ""); c != 201 {
		t.Fatal(c, out)
	}
	dan := r.userID(t, "dan@example.com")
	r.newest(t, before, "create", dan, 1, ann)
	if req := ev.last(t, z0.OpCreate); req.New["email"] != "dan@example.com" || req.Actor != ann || req.Kind != z0.KindPerson {
		t.Errorf("Match was given %+v", req)
	}
}

// mfa_confirmed_at is the module's: a write of the API that sets or clears it is refused, though the rows allow every write of the user (and one
// that leaves it alone goes through); a create that carries it is refused.
func TestMFAConfirmedAtReadOnly(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	r.confirmed(t, access)
	var at string
	if err := r.pool.QueryRow(context.Background(), `SELECT mfa_confirmed_at::text FROM users WHERE id = $1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	_, _, hdr := r.do(t, "GET", "/users/"+id, access, "")
	etag := hdr.Get("ETag")
	for name, body := range map[string]string{
		"clear it": `{"mfa_confirmed_at":null}`,
		"set it":   `{"mfa_confirmed_at":"2001-01-01T00:00:00Z"}`,
	} {
		c, out, _ := r.do(t, "PATCH", "/users/"+id, access, body, "If-Match", etag)
		if c < 400 || c >= 500 {
			t.Errorf("%s: %d %v, want a refusal", name, c, out)
		}
	}
	if c, out, _ := r.do(t, "PATCH", "/users/"+id, access, `{"email":"ann@example.com"}`, "If-Match", etag); c != 200 {
		t.Errorf("a patch that leaves it alone: %d %v", c, out)
	}
	var now string
	if err := r.pool.QueryRow(context.Background(), `SELECT mfa_confirmed_at::text FROM users WHERE id = $1`, id).Scan(&now); err != nil || now != at {
		t.Errorf("mfa_confirmed_at changed through the API: %q, was %q (%v)", now, at, err)
	}
	if c, out, _ := r.do(t, "POST", "/users", access, `{"email":"eve@example.com","email_key":"eve@example.com","mfa_confirmed_at":"2001-01-01T00:00:00Z"}`); c < 400 || c >= 500 {
		t.Errorf("a create that carries it: %d %v", c, out)
	}
}

// A row of session reads mfa_confirmed_at, the one copy of "a factor is on" (F11), through count(user ...): the user whose factor is confirmed is let in
// after the second step, the one with none is not.
// Law: IdentityPredicates.factor_column_exact
func TestSessionRowReadsMFAConfirmedAt(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	_, tk := r.user(t, "with@example.com")
	secret, _ := r.confirmed(t, s(tk, "access_token"))
	r.user(t, "without@example.com")
	input := `{"name":"factor","value":{"count":{"resource":"user","where":{"all":[{"field":"id","eq":{"ref":"$actor.id"}},{"field":"mfa_confirmed_at","ne":null}]}}}}`
	needs := `{"key":"needs-factor","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"$input.factor","eq":0}]},"then":{"effect":"deny"}}`
	setTable(t, r.srv.URL, "session", rowsTable(input, moduleWritesSession, needs, issueRow))
	r.sql(t, `UPDATE mfa SET last_step = 0`) // the code of the confirm is accepted again as the second step
	if c, out := r.login(t, "with@example.com", "correct horse battery"); c != 401 || s(out, "challenge") == "" {
		t.Fatalf("a user whose factor is confirmed: %d %v, want the second step", c, out)
	} else if out := r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+s(out, "challenge")+`","code":"`+r.code(t, secret, 0)+`"}`, 200, ""); s(out, "access_token") == "" {
		t.Errorf("the second step of a user whose factor is confirmed: %v", out)
	}
	if c, out := r.login(t, "without@example.com", "correct horse battery"); c != 403 || s(out, "access_token") != "" {
		t.Errorf("a user with no factor: %d %v", c, out)
	}
}
