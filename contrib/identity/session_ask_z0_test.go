// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

// The rows of the resource session decide who gets a login, asked on every path that issues one, in the transaction that issues.

// issueRow is the module's seed row that lets a create of a session through (the question of an issue, and the module's own record).
var issueRow = identity.RigRow("session", "issue")

const (
	denyAllRow  = `{"key":"none","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"}]},"then":{"effect":"deny"}}`
	needsMFARow = `{"key":"persons-need-mfa","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},{"field":"$request.amr","lacks":"mfa"}]},"then":{"effect":"deny"}}`
)

func denyActorRow(id string) string {
	return `{"key":"no-` + id + `","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"$actor.id","eq":"` + id + `"}]},"then":{"effect":"deny"}}`
}

// moduleWritesSession are the two rows the module's own writes of a session need (its Needs): the create of the module as handler, before any deny row
// (the record of a login), and its delete (Prune of the records whose family lapsed). The question of an issue is another request (no handler), so a
// deny row still refuses a login before the record is written.
var moduleWritesSession = identity.RigRow("session", "identity-writes-session") + "," + identity.RigRow("session", "module-ends-sessions")

// setSession puts a new table of session in force through the API, as the owner of the tables does: the module's row first, then rows.
func (r *tokRig) setSession(t *testing.T, rows ...string) {
	t.Helper()
	setTable(t, r.srv.URL, "session", rowsTable("", append([]string{moduleWritesSession}, rows...)...))
}

func (r *tokRig) tokens(t *testing.T) int { return r.count(t, `SELECT count(*) FROM token`) }

// pairsOf counts the rows a login issues (an enrolment challenge is none).
func (r *tokRig) pairsOf(t *testing.T) int {
	return r.count(t, `SELECT count(*) FROM token WHERE kind IN ('access', 'refresh', 'browser', 'code')`)
}

// With no table of session in force the module's own record of a login has no row (its Need): the app refuses to start, naming the missing one,
// so no login is ever asked of a closed resource and nothing is written.
func TestSessionNoTableRefusesLogin(t *testing.T) {
	t.Parallel()
	pool := identity.NewDB(t, nil)
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, m.Close)
	app, err := identity.NewApp(m.Resources(), append(m.OptionsWithoutSeed(), z0.WithPool(pool), platformtest.Fixture([]byte(`[`+tableOf("api_key", "", moduleEndsKeys)+`,`+tableOf("user", "", moduleWritesUser, moduleReadsUsers)+`]`)), z0.WithAuth(resource, verify, "https://idp.example"))...)
	if err == nil {
		app.Close()
		t.Fatal("the app started with no row that lets the module make the record of a login")
	}
	if !strings.Contains(err.Error(), "session") || !strings.Contains(err.Error(), "create") {
		t.Errorf("the refusal does not name the missing row (session, create): %v", err)
	}
}

// A row that denies one actor refuses them on /login and /otp/verify and nobody else; a row on the kind and the amr is the example of the docs.
func TestSessionDenyRowRefusesLogin(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	x, _ := r.user(t, "x@example.com")
	<-mails
	r.user(t, "y@example.com")
	<-mails
	r.sql(t, `DELETE FROM token`)
	r.setSession(t, denyActorRow(x), issueRow)
	body := func(e string) string { return `{"email":"` + e + `","password":"correct horse battery"}` }
	r.sql(t, `DELETE FROM attempt`)
	r.call(t, "POST", "/auth/login", "", body("x@example.com"), 403, "forbidden")
	if n := r.tokens(t); n != 0 {
		t.Fatalf("a refused login left %d token rows", n)
	}
	r.call(t, "POST", "/auth/login", "", body("y@example.com"), 200, "")
	// a code of a mail (a reset): the password is changed, the login is refused all the same for x and given to y
	reset := func(email string) int {
		t.Helper()
		r.sql(t, `DELETE FROM attempt`)
		c, out, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"`+email+`","purpose":"reset"}`)
		if c != 202 {
			t.Fatal(c, out)
		}
		var code string
		for code == "" {
			code = mails.next(t).Code
		}
		c, _, _ = r.do(t, "POST", "/auth/otp/verify", "", `{"challenge":"`+s(out, "challenge")+`","email":"`+email+`","purpose":"reset","code":"`+code+`","password":"a brand new password"}`)
		return c
	}
	before := r.tokens(t)
	if c := reset("x@example.com"); c != 403 {
		t.Errorf("x at /otp/verify: %d", c)
	}
	if n := r.tokens(t); n != before {
		t.Errorf("a refused /otp/verify left %d token rows, were %d", n, before)
	}
	if c := reset("y@example.com"); c != 200 {
		t.Errorf("y at /otp/verify: %d", c)
	}
	// "every person needs MFA": a person with no factor gets no token but the challenge of an enrolment
	r.setSession(t, needsMFARow, issueRow)
	r.sql(t, `DELETE FROM attempt`)
	before = r.pairsOf(t)
	r.call(t, "POST", "/auth/login", "", `{"email":"y@example.com","password":"a brand new password"}`, 401, "mfa_enrolment_required")
	if n := r.pairsOf(t); n != before {
		t.Errorf("a login that needs a factor issued %d tokens", n-before)
	}
}

// A reset by a code whose login the rows of session refuse (a deny row that no factor lifts) answers 403 and keeps its proof (verify.go, refused):
// the new password is set and the code is spent. Once the rows allow, the new password logs in, and the same code is the 401 of a used code.
func TestSessionDenyRowKeepsTheResetOfACode(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	x, _ := r.user(t, "x@example.com")
	<-mails
	r.setSession(t, denyActorRow(x), issueRow)
	out := r.call(t, "POST", "/auth/otp", "", `{"email":"x@example.com","purpose":"reset"}`, 202, "")
	var code string
	for code == "" {
		code = mails.next(t).Code
	}
	verify := `{"challenge":"` + s(out, "challenge") + `","email":"x@example.com","purpose":"reset","code":"` + code + `","password":"a brand new password"}`
	r.call(t, "POST", "/auth/otp/verify", "", verify, 403, "forbidden")
	r.setSession(t, issueRow)
	r.call(t, "POST", "/auth/login", "", `{"email":"x@example.com","password":"a brand new password"}`, 200, "")
	r.call(t, "POST", "/auth/otp/verify", "", verify, 401, "invalid_code")
}

// A question that cannot be answered (the rows of session cannot be read: not a refusal, no "no" of the rows) is the 503 of every route that issues,
// never a login and never a 403: nothing is issued, and the same login goes through once the rows answer.
func TestSessionAskThatFailsIs503AndIssuesNothing(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	r.user(t, "ann@example.com")
	r.sql(t, `DELETE FROM attempt`)
	before := r.tokens(t)
	body := `{"email":"ann@example.com","password":"correct horse battery"}`
	r.m.FailIssues(errors.New("the store is down"))
	r.call(t, "POST", "/auth/login", "", body, 503, "unavailable")
	if n := r.tokens(t); n != before {
		t.Errorf("a login whose question failed left %d token rows, were %d", n, before)
	}
}

// A user with a confirmed factor gets the second step first, under an allow-all table; the question is put after it and sees the joined amr.
func TestSessionEnrolledAsksSecondStepFirst(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	var mu sync.Mutex
	var asked []z0.Principal
	r.m.Spy(func(req z0.Request, p z0.Principal) {
		if req.Resource == "session" {
			mu.Lock()
			asked = append(asked, p)
			mu.Unlock()
		}
	})
	r.midStep(t)
	ch := r.password(t)
	mu.Lock()
	n := len(asked)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("the first factor alone put %d questions", n)
	}
	r.second(t, ch, "code", r.code(t, r.secret, 0), 200)
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 1 {
		t.Fatalf("the second step put %d questions", len(asked))
	}
	if amr, _ := asked[0].Claims["amr"].([]string); !slices.Equal(amr, []string{"pwd", "otp", "mfa"}) || asked[0].Kind != z0.KindPerson || asked[0].Actor != r.id {
		t.Errorf("the question: %+v", asked[0])
	}
}

// A second step the rows refuse leaves the challenge, the code and the recovery code as they were: the same challenge works once the rows allow.
func TestSessionRefusedKeepsPendingRow(t *testing.T) {
	t.Parallel()
	r := enrolledUser(t)
	r.midStep(t)
	ch := r.password(t)
	r.setSession(t, denyAllRow)
	before := r.pairs(t)
	r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+ch+`","code":"`+r.code(t, r.secret, 0)+`"}`, 403, "forbidden")
	r.call(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+ch+`","recovery_code":"`+r.codes[0]+`"}`, 403, "forbidden")
	if n := r.pairs(t); n != before {
		t.Errorf("a refused second step left %d token rows, were %d", n, before)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'mfa' AND used_at IS NULL AND attempts = 0`); n != 1 {
		t.Errorf("the pending row was changed: %d unspent with no attempt", n)
	}
	if n := r.count(t, `SELECT count(*) FROM recovery WHERE used_at IS NOT NULL`); n != 0 {
		t.Errorf("%d recovery codes spent by a refused login", n)
	}
	r.setSession(t, issueRow)
	r.second(t, ch, "code", r.code(t, r.secret, 0), 200)
}

// The question's instant is the transaction's now(): the instant the token is stamped with, and the login's age is 0 at it.
func TestSessionAtIsTxNow(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	r.user(t, "ann@example.com")
	var mu sync.Mutex
	var req z0.Request
	var who z0.Principal
	r.m.Spy(func(q z0.Request, p z0.Principal) {
		if q.Resource == "session" {
			mu.Lock()
			req, who = q, p
			mu.Unlock()
		}
	})
	r.sql(t, `DELETE FROM attempt`)
	out := r.call(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`, 200, "")
	mu.Lock()
	defer mu.Unlock()
	var same bool
	if err := r.pool.QueryRow(context.Background(), `SELECT auth_time = $2 FROM token WHERE digest = $1`, z0.DigestOf(s(out, "access_token")), req.At).Scan(&same); err != nil || !same {
		t.Errorf("At %v is not the auth_time of the token: %v %v", req.At, same, err)
	}
	if got, _ := who.Claims["auth_time"].(int64); got != req.At.Unix() {
		t.Errorf("auth_time %v, At %v", who.Claims["auth_time"], req.At)
	}
}

// The ask is put inside the issuing transaction (a z0.Do) and reads the rows of its snapshot: a table activated while the transaction is open
// does not change its answer, the login is ordered before that activation (SERIALIZABLE); the next login is refused by it.
func TestSessionAskedInsideTheIssuingTx(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	r.user(t, "ann@example.com")
	r.sql(t, `DELETE FROM attempt`)
	var once sync.Once
	inside, hold := make(chan int), make(chan struct{})
	var release sync.Once
	free := func() { release.Do(func() { close(hold) }) }
	t.Cleanup(free) // a failed step must not leave the login held: the server's Close would wait for it
	r.m.Spy(func(q z0.Request, _ z0.Principal) {
		if q.Resource != "session" {
			return
		}
		once.Do(func() {
			var open int
			_ = r.pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'idle in transaction'`).Scan(&open)
			inside <- open
			<-hold
		})
	})
	done := r.loginAsync()
	select {
	case open := <-inside:
		if open < 1 {
			t.Errorf("the question was put with no issuing transaction open (%d)", open)
		}
	case c := <-done:
		t.Fatalf("the login ended (%d) without a question", c)
	case <-time.After(pgtest.Patience):
		t.Fatal("no question was put")
	}
	r.setSession(t, denyAllRow) // commits while the transaction of the login is open
	free()
	if c := <-done; c != 200 {
		t.Errorf("a table activated while the login's transaction was open changed its answer: %d", c)
	}
	if c := <-r.loginAsync(); c != 403 {
		t.Errorf("a login begun after the table was activated: %d, want 403", c)
	}
}

// loginAsync is the password login of ann@example.com in the background: the channel gets the status (-1 when the request failed).
func (r *tokRig) loginAsync() chan int {
	done := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("POST", r.srv.URL+"/auth/login", strings.NewReader(`{"email":"ann@example.com","password":"correct horse battery"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- -1
			return
		}
		_ = res.Body.Close()
		done <- res.StatusCode
	}()
	return done
}

// The question is put again on every run of the issuing transaction: the first run is made to fail with 40001 (a trigger on the token rows
// raises it once), the table in force is replaced while the first run is open (its snapshot still says yes), and the retry, which begins
// after the commit of the table, is refused. An answer kept from the first run would let the login in, and would put one question only.
func TestSessionAskedAgainOnEachRetry(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	r := newTokRig(t)
	r.user(t, "ann@example.com")
	r.sql(t, `DELETE FROM attempt`)
	r.sql(t, `CREATE SEQUENCE force_40001`)
	r.sql(t, `CREATE FUNCTION force_40001() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF nextval('force_40001') = 1 THEN RAISE EXCEPTION 'forced' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`)
	r.sql(t, `CREATE TRIGGER force_40001 BEFORE INSERT ON token FOR EACH ROW EXECUTE FUNCTION force_40001()`)
	before := r.tokens(t)
	var mu sync.Mutex
	asks := 0
	retry, hold := make(chan struct{}), make(chan struct{})
	var release sync.Once
	free := func() { release.Do(func() { close(hold) }) }
	t.Cleanup(free) // a failed step must not leave the login held: the server's Close would wait for it
	r.m.Spy(func(q z0.Request, _ z0.Principal) {
		if q.Resource != "session" {
			return
		}
		mu.Lock()
		asks++
		n := asks
		mu.Unlock()
		if n == 1 { // the first run is open and has asked: the table is replaced now, before the forced 40001 sends the run to a fresh snapshot
			close(retry)
			<-hold
		}
	})
	done := r.loginAsync()
	select {
	case <-retry:
	case c := <-done:
		t.Fatalf("the login ended (%d) before its first question", c)
	case <-time.After(pgtest.Patience):
		t.Fatal("no first question")
	}
	r.setSession(t, denyAllRow)
	free()
	if c := <-done; c != 403 {
		t.Errorf("the retry was answered %d, want 403: the question was not put again against the table now in force", c)
	}
	mu.Lock()
	defer mu.Unlock()
	if asks != 3 { // one per run, and the refused retry asks the question the enrolment would lift (a user with no factor)
		t.Errorf("%d questions, want 3: one per run (2) and the one that decides whether to offer the enrolment", asks)
	}
	if n := r.tokens(t); n != before {
		t.Errorf("%d token rows after the refused retry, were %d", n, before)
	}
	var fired int64
	if err := r.pool.QueryRow(context.Background(), `SELECT last_value FROM force_40001`).Scan(&fired); err != nil || fired < 1 {
		t.Errorf("the 40001 was never raised: %d %v", fired, err)
	}
}
