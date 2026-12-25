// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// The owners of a deploy with identity's lookup: the deploy declares the owners by address (Z0_OWNER), once per set, in the start's
// transaction; the person proves the address by an email code. The set is the Z0_OWNER of the start: the tests are serial and set it with
// t.Setenv (the TestMain of the package sets the one owner the other tests have).

const annMail, bobMail = "ann@example.com", "bob@example.com"

// deployRig is a tokRig whose app was started with the owner set the test gave, and the options to start it again on the same database.
type deployRig struct {
	*tokRig
	mails inbox
	extra []z0.Option
	// the table of user a later start ships: the shipped one, edited (userEdit), or none (noUser)
	userEdit []func([]identity.Row) []identity.Row
	noUser   bool
}

// options is the shipped seed with note's table and extra; the table of user is the shipped one, edited by d.userEdit, or none when d.noUser.
func (d *deployRig) options() []z0.Option {
	var omit []string
	if d.noUser {
		omit = []string{"user"}
	}
	seed := z0.WithSeed([]byte(identity.ShippedSeed(d.m, omit, map[string][]func([]identity.Row) []identity.Row{"user": d.userEdit}, noteTable)))
	return append(append([]z0.Option{seed}, d.extra...), mailOptions(d.mails.send)...) // every instance of the deploy lists the mail plugin
}

// ownersOr is owners, or ownerID when it is empty.
func ownersOr(owners string) string {
	if owners == "" {
		return ownerID
	}
	return owners
}

// newDeploy starts the first app on an empty database with the owner set owners (a comma list; "" leaves the set of ownSeed, ownerID). The
// test is serial: it sets Z0_OWNER for the start, and the variable is put back when it ends.
func newDeploy(t *testing.T, owners string, opts ...z0.Option) *deployRig {
	t.Helper()
	t.Setenv("Z0_OWNER", ownersOr(owners)) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	d := &deployRig{mails: make(inbox, 20), extra: opts}
	d.tokRig = newAppRig(t, nil, d.mails.send, d.extra) // lists the mail plugin, as every instance of the deploy does
	return d
}

// start starts another app (a new deploy, or a replica) on the database of d with the owner set owners.
func (d *deployRig) start(t *testing.T, owners string) (*tokRig, error) {
	t.Setenv("Z0_OWNER", ownersOr(owners)) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	return d.launch(t)
}

// launch starts an app on the database of d with the Z0_OWNER now set; safe to call from several goroutines.
func (d *deployRig) launch(t *testing.T) (*tokRig, error) {
	app, err := identity.NewApp(append(d.m.Resources(), Note{}), append(append([]z0.Option{d.m.Plugin()}, z0.WithPool(d.pool), z0.WithAuth(resource, withOwner(d.m.Verify), d.m.Issuer())), d.options()...)...)
	if err != nil {
		return nil, err
	}
	identity.AtEnd(t, app.Close)
	r := &tokRig{pool: d.pool, m: d.m, app: app, srv: httptest.NewServer(app)}
	identity.AtEnd(t, r.srv.Close)
	return r, nil
}

// restart is start, which fails the test on an error.
func (d *deployRig) restart(t *testing.T, owners string) *tokRig {
	t.Helper()
	r, err := d.start(t, owners)
	if err != nil {
		t.Fatalf("the start with %q: %v", owners, err)
	}
	return r
}

// codeLogin proves email by the code of its mail on the routes of r: the access token of the answer.
func (d *deployRig) codeLogin(t *testing.T, r *tokRig, email string) string {
	t.Helper()
	ch, code := r.ask(t, d.mails, email, "verify")
	c, out := r.prove(t, ch, email, "verify", code, "")
	if c != 200 || s(out, "access_token") == "" {
		t.Fatalf("the email code of %s: %d %v", email, c, out)
	}
	return s(out, "access_token")
}

func ownerText(t *testing.T, pool *pgxpool.Pool, q string, args ...any) (v string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

// liveID is the id of the live user of email.
func liveID(t *testing.T, pool *pgxpool.Pool, email string) string {
	t.Helper()
	return ownerText(t, pool, `SELECT id::text FROM users WHERE email =$1 AND deleted_at IS NULL`, email)
}

// tablesNaming counts the active versions that let id in as an owner: their table reads $actor.owner, and id is of the newest declaration.
func tablesNaming(t *testing.T, pool *pgxpool.Pool, id string) string {
	t.Helper()
	return ownerText(t, pool, `SELECT count(*)::text FROM decision_versions v JOIN decisions d ON d.active_version_id = v.id WHERE v.deleted_at IS NULL AND v."table"::text LIKE '%$actor.owner%'
		AND (SELECT ids::jsonb ? $1 FROM z0_owner ORDER BY "at" DESC, id DESC LIMIT 1)`, id)
}

// coreTables is how many permission tables core puts in force for the owners at a start, as a string like tablesNaming: the decisions of the
// database whose resource the app does not declare, core's seeded tables (a new core resource with a table changes no test). The app's own
// tables name no owner.
func (d *deployRig) coreTables(t *testing.T) string {
	t.Helper()
	var app []string
	for _, r := range append(d.m.Resources(), Note{}, mail.Mail{}) { // the module's, the test's and the mail plugin's
		app = append(app, z0.ResourceName(r))
	}
	return ownerText(t, d.pool, `SELECT count(*)::text FROM decisions WHERE resource <> ALL($1)`, app)
}

// written is what a declaration writes: the owner rows, the versions and the users, counted.
func written(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	return ownerText(t, pool, `SELECT (SELECT count(*) FROM z0_owner) || ' owners, ' || (SELECT count(*) FROM decision_versions) || ' versions, ' || (SELECT count(*) FROM users) || ' users'`)
}

// manage puts table in force for res through the API of r as token: the status of the create, else of the activate, and the version.
func manage(t *testing.T, r *tokRig, token, res, table string) (int, string) {
	t.Helper()
	d := ownerText(t, r.pool, `SELECT id::text FROM decisions WHERE resource = $1`, res)
	c, out, _ := r.do(t, "POST", "/decision_versions", token, `{"decision_id":"`+d+`","table":`+table+`}`)
	if c != 201 {
		return c, ""
	}
	v := s(out, "id")
	c, _ = activateVersion(t, r, token, d, v)
	return c, v
}

// activateVersion puts version v in force on decision d, as token: the activate action of the decision, with the ETag the decision has now.
func activateVersion(t *testing.T, r *tokRig, token, d, v string) (int, map[string]any) {
	t.Helper()
	_, _, h := r.do(t, "GET", "/decisions/"+d, token, "")
	c, out, _ := r.do(t, "POST", "/decisions/"+d+"/activate", token, `{"active_version_id":"`+v+`"}`, "If-Match", h.Get("ETag"))
	return c, out
}

// notes is the table of note the owners put in force through the API.
var notes = rowsTable("", noteRows...)

// An empty database and Z0_OWNER=ann's address: ann is made unverified with no password, through the engine (her create has its
// event), core's tables name her, one owner row holds her address, the seed's versions have their events; she cannot sign in yet.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestADeployNamesTheOwnerAndStarts(t *testing.T) {
	seen := identity.WithHandler(z0.Handler{Name: "seen", Resources: []string{"user", "decision_version"}, Func: func(context.Context, http.Handler, z0.Event) error { return nil }})
	d := newDeploy(t, annMail, seen)
	ann := liveID(t, d.pool, annMail)
	if n := ownerText(t, d.pool, `SELECT count(*)::text FROM users u WHERE u.id::text = $1 AND u.email_verified_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM password p WHERE p.user_id = u.id)`, ann); n != "1" {
		t.Errorf("ann is not an unverified user with no password")
	}
	if n := tablesNaming(t, d.pool, ann); n != d.coreTables(t) {
		t.Errorf("tables naming ann: %s, want %s", n, d.coreTables(t))
	}
	if got := ownerText(t, d.pool, `SELECT string_agg(owners, ' ') FROM z0_owner`); got != `["ann@example.com"]` {
		t.Errorf("the owner rows: %s", got)
	}
	if n := ownerText(t, d.pool, `SELECT count(*)::text FROM z0_outbox WHERE handler = 'seen' AND op = 'create' AND resource = 'user' AND record_id::text = $1`, ann); n != "1" {
		t.Errorf("events of ann's create: %s, want 1", n)
	}
	if got, want := ownerText(t, d.pool, `SELECT count(*)::text FROM z0_outbox WHERE handler = 'seen' AND op = 'create' AND resource = 'decision_version'`),
		ownerText(t, d.pool, `SELECT count(*)::text FROM decision_versions`); got != want {
		t.Errorf("events of the seed's versions: %s, want %s", got, want)
	}
	if c, _ := d.login(t, annMail, "any password at all"); c != 401 {
		t.Errorf("a password login of the new owner: %d, want 401", c)
	}
}

// Ann proves her address by the email code and puts a table in force through the API; another person (bob, signed up) is refused.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestTheOwnerVerifiesByEmailCodeAndManagesThePolicy(t *testing.T) {
	d := newDeploy(t, annMail)
	if c, _ := manage(t, d.tokRig, d.codeLogin(t, d.tokRig, annMail), "note", notes); c != 200 {
		t.Errorf("ann's activation: %d", c)
	}
	ch, code := d.signup(t, d.mails, bobMail, "bob's own password 1")
	c, out := d.prove(t, ch, bobMail, "verify", code, "")
	if c != 200 {
		t.Fatalf("bob's proof: %d %v", c, out)
	}
	if c, _ := manage(t, d.tokRig, s(out, "access_token"), "note", notes); c != 403 {
		t.Errorf("bob's create of a version: %d, want 403", c)
	}
}

// Restarts of the same set, before and after ann verifies (another case and blanks too), write nothing, and her API
// edit stays in force.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestARestartChangesNothing(t *testing.T) {
	d := newDeploy(t, annMail)
	before := written(t, d.pool)
	d.restart(t, annMail)
	if now := written(t, d.pool); now != before {
		t.Errorf("a restart before the proof: %s, was %s", now, before)
	}
	c, edit := manage(t, d.tokRig, d.codeLogin(t, d.tokRig, annMail), "note", notes)
	if c != 200 {
		t.Fatalf("ann's edit: %d", c)
	}
	before = written(t, d.pool)
	d.restart(t, " ANN@example.com, ")
	if now := written(t, d.pool); now != before {
		t.Errorf("a restart after the proof: %s, was %s", now, before)
	}
	if got := ownerText(t, d.pool, `SELECT active_version_id FROM decisions WHERE resource = 'note'`); got != edit {
		t.Errorf("the table of note in force: %s, want ann's edit %s", got, edit)
	}
}

// handOver is ann declared, verified, with her edit of note's table in force; then bob's deploy: its app, ann's id and token, and her edit.
func handOver(t *testing.T) (d *deployRig, b *tokRig, ann, annTok, edit string) {
	t.Helper()
	d = newDeploy(t, annMail)
	annTok = d.codeLogin(t, d.tokRig, annMail)
	c, edit := manage(t, d.tokRig, annTok, "note", notes)
	if c != 200 {
		t.Fatalf("ann's edit: %d", c)
	}
	return d, d.restart(t, bobMail), liveID(t, d.pool, annMail), annTok, edit
}

// Bob's deploy hands over: core's tables name bob and not ann, the API table stays, ann's management write is 403
// while her account works, and bob proves his address and manages.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestARedeployHandsOverToTheNewOwner(t *testing.T) {
	d, b, ann, annTok, edit := handOver(t)
	bob := liveID(t, d.pool, bobMail)
	if nb, na := tablesNaming(t, d.pool, bob), tablesNaming(t, d.pool, ann); nb != d.coreTables(t) || na != "0" {
		t.Errorf("after the hand-over %s tables name bob and %s ann, want %s and 0", nb, na, d.coreTables(t))
	}
	if got := ownerText(t, d.pool, `SELECT active_version_id FROM decisions WHERE resource = 'note'`); got != edit {
		t.Errorf("the table of note in force: %s, want ann's edit %s", got, edit)
	}
	if c, _ := manage(t, b, annTok, "note", notes); c != 403 {
		t.Errorf("ann's management write after the hand-over: %d, want 403", c)
	}
	if !b.alive(t, ann, annTok) {
		t.Error("ann's account does not work after the hand-over")
	}
	if c, _ := manage(t, b, d.codeLogin(t, b, bobMail), "note", notes); c != 200 {
		t.Errorf("bob's activation: %d", c)
	}
}

// An old set after a hand-over, its account deleted: the history is read before the resolve, so no user is made for the address.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAnOldSetMakesNoUser(t *testing.T) {
	d, _, ann, _, _ := handOver(t)
	if _, err := d.pool.Exec(t.Context(), `UPDATE users SET deleted_at = now() WHERE id::text = $1`, ann); err != nil {
		t.Fatal(err)
	}
	before := written(t, d.pool)
	d.restart(t, annMail)
	if now := written(t, d.pool); now != before {
		t.Errorf("an old set wrote: %s, was %s", now, before)
	}
}

// A start of ann's set after bob's (an old replica) writes nothing; bob hands back through the API: a table of decision that
// names ann, after which ann creates a decision and bob does not.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAnOldReplicaChangesNothing(t *testing.T) {
	d, b, ann, annTok, _ := handOver(t)
	bobTok := d.codeLogin(t, b, bobMail)
	before := written(t, d.pool)
	d.restart(t, annMail)
	if now := written(t, d.pool); now != before {
		t.Errorf("the old replica wrote: %s, was %s", now, before)
	}
	if na := tablesNaming(t, d.pool, ann); na != "0" {
		t.Errorf("tables naming ann after the old replica: %s", na)
	}
	if c, _ := manage(t, b, bobTok, "decision", rowsTable("", `{"key":"owners","when":{"field":"$actor.id","in":["`+ann+`"]},"then":{"effect":"allow"}}`)); c != 200 {
		t.Fatalf("bob's hand-back: %d", c)
	}
	if c, out, _ := b.do(t, "POST", "/decisions", annTok, `{"name":"by-ann"}`); c != 201 {
		t.Errorf("ann's create of a decision after the hand-back: %d %v", c, out)
	}
	if c, _, _ := b.do(t, "POST", "/decisions", bobTok, `{"name":"by-bob"}`); c != 403 {
		t.Errorf("bob's create of a decision after the hand-back: %d, want 403", c)
	}
}

// Two replicas start together with a set never declared: one owner row, one user, one version per table.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestReplicasStartingTogetherWriteOnce(t *testing.T) {
	d := newDeploy(t, "")
	before := ownerText(t, d.pool, `SELECT (count(*) + `+d.coreTables(t)+`)::text FROM decision_versions`) // the new set's declaration puts core's tables in force again
	var wg sync.WaitGroup
	errs := make([]error, 2)
	t.Setenv("Z0_OWNER", annMail) //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	for i := range errs {
		wg.Go(func() { _, errs[i] = d.launch(t) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := ownerText(t, d.pool, `SELECT (SELECT count(*) FROM z0_owner) || ' ' || (SELECT count(*) FROM users) || ' ' || (SELECT count(*) FROM decision_versions)`); got != "2 1 "+before {
		t.Errorf("owner rows, users, versions: %s, want 2 1 %s", got, before)
	}
	if n := tablesNaming(t, d.pool, liveID(t, d.pool, annMail)); n != d.coreTables(t) {
		t.Errorf("tables naming ann: %s, want %s", n, d.coreTables(t))
	}
}

// A stranger signed up with ann's address and a password, unverified: the start that declares ann is refused and
// writes nothing.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAPreHijackedAddressIsRefused(t *testing.T) {
	d := newDeploy(t, "")
	d.signup(t, d.mails, annMail, "the stranger's password")
	before := written(t, d.pool)
	if _, err := d.start(t, annMail); err == nil || !strings.Contains(err.Error(), "pre-hijacked") {
		t.Errorf("the start: %v, want the pre-hijack refused", err)
	}
	if now := written(t, d.pool); now != before {
		t.Errorf("a refused start wrote: %s, was %s", now, before)
	}
}

// The set is keyed by its normalized addresses: Ann@Example.COM is stored as ann@example.com; the same set in another case, with blanks or
// in another order, writes nothing.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestTheOwnerSetIsKeyedByItsNormalizedAddresses(t *testing.T) {
	d := newDeploy(t, "Ann@Example.COM")
	if got := ownerText(t, d.pool, `SELECT owners FROM z0_owner`); got != `["ann@example.com"]` {
		t.Errorf("the stored set: %s", got)
	}
	before := written(t, d.pool)
	d.restart(t, " ann@example.com , ANN@EXAMPLE.COM,")
	if now := written(t, d.pool); now != before {
		t.Errorf("the same set in another case: %s, was %s", now, before)
	}
	d.restart(t, "bob@example.com,Ann@Example.COM")
	before = written(t, d.pool)
	d.restart(t, "ann@example.com,BOB@example.com")
	if now := written(t, d.pool); now != before {
		t.Errorf("the same set in another order: %s, was %s", now, before)
	}
}

// Ann's account is deleted and her address recreated (verified, with a password) after bob's hand-over; a redeploy of ann's old set writes
// nothing: the set is keyed by the address, so the new account is not its owner.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestARecreatedAccountDoesNotArmAnOldSet(t *testing.T) {
	d, b, ann, _, _ := handOver(t)
	if _, err := d.pool.Exec(context.Background(), `UPDATE users SET deleted_at = now() WHERE id::text = $1`, ann); err != nil {
		t.Fatal(err)
	}
	ch, code := b.signup(t, d.mails, annMail, "a new owner of the address")
	if c, out := b.prove(t, ch, annMail, "verify", code, ""); c != 200 {
		t.Fatalf("the new account's proof: %d %v", c, out)
	}
	again := liveID(t, d.pool, annMail)
	before := written(t, d.pool)
	d.restart(t, annMail)
	if now := written(t, d.pool); now != before {
		t.Errorf("the old set wrote: %s, was %s", now, before)
	}
	if n := tablesNaming(t, d.pool, again); n != "0" {
		t.Errorf("tables naming the recreated account: %s, want 0", n)
	}
}

// Ann's account is deleted and a stranger signs her address up with a password, unverified; a new set that holds ann is refused.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestARecreatedAddressWithAPasswordIsRefused(t *testing.T) {
	d := newDeploy(t, annMail+",carol@example.com") // carol, a live owner, lets ann's account go (the last live owner is never deleted)
	if _, err := d.pool.Exec(context.Background(), `UPDATE users SET deleted_at = now() WHERE email =$1`, annMail); err != nil {
		t.Fatal(err)
	}
	d.signup(t, d.mails, annMail, "the stranger's password")
	before := written(t, d.pool)
	if _, err := d.start(t, annMail+","+bobMail); err == nil || !strings.Contains(err.Error(), "pre-hijacked") {
		t.Errorf("the start: %v, want the pre-hijack refused", err)
	}
	if now := written(t, d.pool); now != before {
		t.Errorf("a refused start wrote: %s, was %s", now, before)
	}
}

// Every owner resolves to the id of a live user, made at the start or there before: the tables in force for the new one and the verified
// one pass the check, the start runs, and each id is named by core's tables.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAStartCreatedOwnerPassesTheCheck(t *testing.T) {
	d := newDeploy(t, "")
	ch, code := d.signup(t, d.mails, bobMail, "bob's own password 1")
	if c, out := d.prove(t, ch, bobMail, "verify", code, ""); c != 200 {
		t.Fatalf("bob's proof: %d %v", c, out)
	}
	d.restart(t, annMail+","+bobMail)
	for _, mail := range []string{annMail, bobMail} {
		if id := liveID(t, d.pool, mail); id == "" || tablesNaming(t, d.pool, id) != d.coreTables(t) {
			t.Errorf("%s: id %q named by %s tables, want %s", mail, id, tablesNaming(t, d.pool, id), d.coreTables(t))
		}
	}
}

// `init --owner` with an address runs the declaration with identity's lookup (here in a child process, the app's binary);
// a start with that address in Z0_OWNER then writes nothing.
//
//testhygiene:serial writes os.Args, the process's; t.Setenv of Z0_OWNER: the environment is the process's
func TestInitOwnerIsTheDeclaration(t *testing.T) {
	if db := os.Getenv("Z0_TEST_INIT_DB"); db != "" { // the child: the app's binary runs init --owner
		cfg, err := pgxpool.ParseConfig(os.Getenv("Z0_TEST_INIT_URL"))
		if err != nil {
			t.Fatal(err)
		}
		cfg.ConnConfig.Database = db
		pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true}, identity.WithScopes("notes:read", "notes:write"))
		if err != nil {
			t.Fatal(err)
		}
		os.Args = []string{"app", "init", "--owner", "Ann@Example.com"}
		z0.Run(append(m.Resources(), Note{}), m.Plugin(), z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()), z0.WithSeed([]byte(identity.ShippedSeed(m, nil, nil, noteTable))))
	}
	d := newDeploy(t, "")
	child := exec.Command(os.Args[0], "-test.run=^TestInitOwnerIsTheDeclaration$")
	child.Env = append(os.Environ(), "Z0_TEST_INIT_DB="+d.pool.Config().ConnConfig.Database, "Z0_TEST_INIT_URL="+d.pool.Config().ConnString())
	out, err := child.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ann@example.com declared") {
		t.Fatalf("init --owner: %v %s", err, out)
	}
	ann := liveID(t, d.pool, annMail)
	if n := tablesNaming(t, d.pool, ann); n != d.coreTables(t) {
		t.Errorf("tables naming ann after init: %s, want %s", n, d.coreTables(t))
	}
	before := written(t, d.pool)
	d.restart(t, annMail)
	if now := written(t, d.pool); now != before {
		t.Errorf("the start after init wrote: %s, was %s", now, before)
	}
}

// The owner ann activates a table of user without the module's row (identity-writes-user): the activation is refused with a 422
// naming the handler and the Need, and the table in force stays. A version that keeps the row activates. The hand-over to a new address
// and to an existing verified user both start: an old owner cannot block the recovery.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAnActivationThatDropsAHandlersNeedIsRefused(t *testing.T) {
	d := newDeploy(t, annMail)
	annTok := d.codeLogin(t, d.tokRig, annMail)
	before := ownerText(t, d.pool, `SELECT active_version_id FROM decisions WHERE resource = 'user'`)
	d0 := ownerText(t, d.pool, `SELECT id::text FROM decisions WHERE resource = 'user'`)
	c, out, _ := d.do(t, "POST", "/decision_versions", annTok, `{"decision_id":"`+d0+`","table":`+rowsTable("", ownUserRow)+`}`)
	if c != 201 {
		t.Fatalf("ann's draft: %d %v", c, out)
	}
	c, out = activateVersion(t, d.tokRig, annTok, d0, s(out, "id"))
	if c != 422 || !strings.Contains(fmt.Sprint(out), `the handler "identity" has no row`) || !strings.Contains(fmt.Sprint(out), "user admits it to create") {
		t.Errorf("the activation without the module's row: %d %v, want 422 naming identity and user create", c, out)
	}
	if now := ownerText(t, d.pool, `SELECT active_version_id FROM decisions WHERE resource = 'user'`); now != before {
		t.Errorf("the table of user in force: %s, was %s", now, before)
	}
	if c, _ := manage(t, d.tokRig, annTok, "user", rowsTable("", moduleWritesUser, moduleReadsUsers, ownUserRow)); c != 200 {
		t.Errorf("the activation that keeps the row: %d, want 200", c)
	}
	d.restart(t, bobMail) // (b) a new address
	ch, code := d.signup(t, d.mails, "carol@example.com", "carol's own password 1")
	if c, out := d.prove(t, ch, "carol@example.com", "verify", code, ""); c != 200 {
		t.Fatalf("carol's proof: %d %v", c, out)
	}
	d.restart(t, "carol@example.com") // (c) an existing verified user
}

// deniedWithKey is a deny of a create that carries an email: the module's Need check asks a create with no record, so it passes the
// activation, and the module's own create of a user is refused by it.
const deniedWithKey = `{"key":"deny-keyed-create","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"email","ne":null}]},"then":{"effect":"deny"}}`

// poisoned is ann declared and verified, her live table of user holding the module's row and deniedWithKey, and the app of bob's deploy.
func poisoned(t *testing.T) (d *deployRig, b *tokRig, ann, annTok string) {
	t.Helper()
	d = newDeploy(t, annMail)
	annTok = d.codeLogin(t, d.tokRig, annMail)
	if c, _ := manage(t, d.tokRig, annTok, "user", rowsTable("", moduleWritesUser, moduleReadsUsers, ownUserRow, deniedWithKey)); c != 200 {
		t.Fatalf("ann's activation of the table with the deny: %d, want 200", c)
	}
	ann = liveID(t, d.pool, annMail)
	return d, d.restart(t, bobMail), ann, annTok
}

// Ann edits the live table of user so that the module's create of an address is denied; the deploy that names bob is judged by the
// shipped table (the app's WithSeed, which admits the create), so it is not blocked: bob is made, core's tables name him and not ann, and
// ann's management write is 403.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAHandOverIsJudgedByTheShippedTableNotTheLiveOne(t *testing.T) {
	d, b, ann, annTok := poisoned(t)
	bob := liveID(t, d.pool, bobMail)
	if nb, na := tablesNaming(t, d.pool, bob), tablesNaming(t, d.pool, ann); nb != d.coreTables(t) || na != "0" {
		t.Errorf("after the hand-over %s tables name bob and %s ann, want %s and 0", nb, na, d.coreTables(t))
	}
	if c, _ := manage(t, b, annTok, "note", notes); c != 403 {
		t.Errorf("ann's management write after the hand-over: %d, want 403", c)
	}
}

// The shipped-table key changes no other question: after the hand-over a sign-up (the module's create of a user outside the declaration)
// is judged by the live table, and ann's deny refuses it.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestTheShippedTableKeyChangesNoOtherQuestion(t *testing.T) {
	d, b, _, _ := poisoned(t)
	c, out, _ := b.do(t, "POST", "/auth/signup", "", jsonOf(map[string]string{"email": "carol@example.com", "password": "carol's own password 1"}))
	if c == 202 {
		c, out = b.prove(t, s(out, "challenge"), "carol@example.com", "verify", d.mails.next(t).Code, "")
	}
	if c != 503 {
		t.Errorf("a sign-up under ann's deny: %d %v, want 503", c, out)
	}
}

// The live table of user admits the module's create (the first deploy's seed), but the app that now deploys ships
// a table that denies it, or none: a new address is refused ("forbidden", closed with no fallback to the live table) and nothing is written;
// an existing user is not asked of the table, so the hand-over to carol starts. (The same start with ann's set again is no declaration.)
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAHandOverIsRefusedWhenTheShippedTableDeniesTheCreate(t *testing.T) {
	for name, ship := range map[string]func(*deployRig){
		"a shipped table that denies": func(d *deployRig) { d.userEdit = []func([]identity.Row) []identity.Row{identity.After(deniedWithKey)} },
		"no shipped table of user":    func(d *deployRig) { d.noUser = true },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDeploy(t, annMail)
			ship(d)
			before := written(t, d.pool)
			if _, err := d.start(t, bobMail); err == nil || !strings.Contains(err.Error(), "forbidden") {
				t.Errorf("the start with a new address: %v, want forbidden", err)
			}
			if now := written(t, d.pool); now != before {
				t.Errorf("a refused start wrote: %s, was %s", now, before)
			}
			ch, code := d.signup(t, d.mails, "carol@example.com", "carol's own password 1")
			if c, out := d.prove(t, ch, "carol@example.com", "verify", code, ""); c != 200 {
				t.Fatalf("carol's proof: %d %v", c, out)
			}
			d.restart(t, "carol@example.com")
			if n := tablesNaming(t, d.pool, liveID(t, d.pool, "carol@example.com")); n != d.coreTables(t) {
				t.Errorf("tables naming carol: %s, want %s", n, d.coreTables(t))
			}
		})
	}
}

// An unverified user with one credential set by SQL (its sign-up's password removed), and a disabled verified user, by its
// address and by its id in upper case: each refuses the start that declares it, and nothing is written. With no credential, or a token that
// has expired, the user starts as the owner.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestEveryCredentialOfAnUnverifiedOwnerRefusesTheStart(t *testing.T) {
	const token = `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at)
		VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), '%s', gen_random_uuid()::text, $1::uuid, '', '', now(), 'pwd', now() + interval '%s')`
	const disabled = `UPDATE users SET email_verified_at = now(), disabled_at = now() WHERE id = $1::uuid`
	byMail := func(string) string { return annMail }
	cases := []struct {
		name, sql, refused string
		owner              func(id string) string
	}{
		{"no credential", ``, "", byMail},
		{"an expired token", fmt.Sprintf(token, "access", "-1 hour"), "", byMail},
		{"a token", fmt.Sprintf(token, "access", "1 hour"), "pre-hijacked", byMail},
		{"a live session", fmt.Sprintf(token, "browser", "1 hour"), "pre-hijacked", byMail},
		{"a key", `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor_id, scopes, audience, status, minted_by_token)
			VALUES (gen_random_uuid(), 1, now(), now(), 'k', $1, '', '', 'active', '')`, "pre-hijacked", byMail},
		{"a link", `INSERT INTO login_identities (id, version, created_at, updated_at, issuer, subject, user_id)
			VALUES (gen_random_uuid(), 1, now(), now(), 'https://idp.example', 'sub-1', $1::uuid)`, "pre-hijacked", byMail},
		{"a confirmed factor", `INSERT INTO mfa (user_id, secret, confirmed_at) VALUES ($1::uuid, 'sealed', now())`, "pre-hijacked", byMail},
		{"disabled", disabled, "disabled", byMail},
		{"disabled, by its id in upper case", disabled, "disabled", strings.ToUpper},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDeploy(t, "")
			d.signup(t, d.mails, annMail, "the stranger's password")
			id := liveID(t, d.pool, annMail)
			if _, err := d.pool.Exec(context.Background(), `DELETE FROM password WHERE user_id = $1::uuid`, id); err != nil {
				t.Fatal(err)
			}
			if c.sql != "" {
				if _, err := d.pool.Exec(context.Background(), c.sql, id); err != nil {
					t.Fatal(err)
				}
			}
			before := written(t, d.pool)
			_, err := d.start(t, c.owner(id))
			if c.refused == "" {
				if err != nil || tablesNaming(t, d.pool, id) != d.coreTables(t) {
					t.Errorf("the start: %v, want ann declared", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("the start: %v, want %q", err, c.refused)
			}
			if now := written(t, d.pool); now != before {
				t.Errorf("a refused start wrote: %s, was %s", now, before)
			}
		})
	}
}

// An only owner who has lost the one passkey is not let in by their mail or their password, and there is no administrator: the road of docs/identity.md,
// "When every factor is lost". The deploy declares a second owner beside the first, who proves the address and resets the factors: the table of user has
// a row for whoever is an owner ($actor.owner), so it lets them with no edit. Then the first owner's password signs in, and a new passkey is registered.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestAnOnlyOwnerWhoLostThePasskeyComesBackThroughASecondOwner(t *testing.T) {
	d := newDeploy(t, annMail)
	d.codeLogin(t, d.tokRig, annMail)
	if c, out := d.resetByMail(t, d.mails, annMail, "ann's own password 1"); c != 200 {
		t.Fatalf("ann's first password: %d %v", c, out)
	}
	ann := liveID(t, d.pool, annMail)
	_, tk := d.login(t, annMail, "ann's own password 1")
	const owners = `{"key":"owners-offboard","when":{"all":[{"field":"$request.action","in":["get","list","reset_factors"]},{"field":"$actor.owner","eq":true}]},"then":{"effect":"allow"}}`
	if c, _ := manage(t, d.tokRig, s(tk, "access_token"), "user", identity.Shipped("user", identity.After(owners))); c != 200 {
		t.Fatalf("the table of user with a row for the owners: %d", c)
	}
	d.mustAddPasskey(t, ann, s(tk, "access_token"), webauthntest.New(webauthntest.ES256, handleOf(t, ann)))
	c, out := d.resetByMail(t, d.mails, annMail, "ann's own password 2") // the passkey is lost: the mail and the password are not enough
	secondStepAsked(t, "ann's reset", c, out)

	r := d.restart(t, annMail+","+bobMail)
	if c, out := r.resetByMail(t, d.mails, bobMail, "bob's own password 1"); c != 200 {
		t.Fatalf("bob proves the address with a password: %d %v", c, out)
	}
	_, tk = r.login(t, bobMail, "bob's own password 1")
	_, _, h := r.do(t, "GET", "/users/"+ann, s(tk, "access_token"), "")
	if c, out, _ := r.do(t, "POST", "/users/"+ann+"/reset_factors", s(tk, "access_token"), `{}`, "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("bob resets ann's factors: %d %v", c, out)
	}
	c, tk = r.login(t, annMail, "ann's own password 2")
	if c != 200 {
		t.Fatalf("ann's password after it: %d %v", c, tk)
	}
	fresh := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
	r.mustAddPasskey(t, ann, s(tk, "access_token"), fresh)
	r.alone(t, "ann's new passkey", fresh, 200)
}

// The activation key (internal/decision, set only for the Needs callback of the table being activated) changes no other question: a version
// that is refused at its activation is never read by a request. With the candidate (no row for the module) refused, a sign-up outside the
// activation, the module's create of a user on the same resource, is judged by the table in force and is accepted; the candidate would deny it.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestTheActivationKeyChangesNoOtherQuestion(t *testing.T) {
	d := newDeploy(t, annMail)
	annTok := d.codeLogin(t, d.tokRig, annMail)
	d0 := ownerText(t, d.pool, `SELECT id::text FROM decisions WHERE resource = 'user'`)
	c, out, _ := d.do(t, "POST", "/decision_versions", annTok, `{"decision_id":"`+d0+`","table":`+rowsTable("", ownUserRow)+`}`)
	if c != 201 {
		t.Fatalf("ann's draft: %d %v", c, out)
	}
	if c, out = activateVersion(t, d.tokRig, annTok, d0, s(out, "id")); c != 422 {
		t.Fatalf("the activation without the module's row: %d %v, want 422", c, out)
	}
	ch, code := d.signup(t, d.mails, "carol@example.com", "carol's own password 1") // fatal unless 202
	if c, out := d.prove(t, ch, "carol@example.com", "verify", code, ""); c != 200 {
		t.Errorf("carol's proof under the table in force: %d %v", c, out)
	}
}
