// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// An agent acting for a person, on issued tokens (z0-laws Delegation.lean, round tables 105 and 106). David keeps the books, Anna is HR. A is one
// agent client of ceiling agent: each of them consented to it by a code grant, and each minted an agent key. finbot is a standing agent: a machine
// client whose actor is the user finbot. The ledger L is read by David and finbot; a payslip by its employee, and Anna reads every one (PA is
// Anna's, PD David's). The scopes ledgers:read and payslips:read are the law's ledger:read and payslip:read.

// Ledger is the ledger of the delegation tests.
type Ledger struct{ z0.Schema }

func (Ledger) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }

// Payslip is a payslip; employee is the id of the user it pays.
type Payslip struct{ z0.Schema }

func (Payslip) Fields() []z0.Field { return []z0.Field{z0.String("employee").MaxLen(36)} }

const (
	ledgerRead  = "ledgers:read"
	payslipRead = "payslips:read"
	agentCB     = "http://127.0.0.1:8765/agent"
	// systemCols are the columns z0 writes on every record of a resource.
	systemCols = `id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL, created_by text,
		created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text`
)

// The rows of tA (Delegation.david_anna): the ledger for the accounting rows, a payslip for its employee and for HR. Only get: the law's tables.
func ledgerRow(ids ...string) string {
	return `{"key":"accounting","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.id","in":["` + strings.Join(ids, `","`) + `"]}]},"then":{"effect":"allow"}}`
}

const ownSlip = `{"key":"own-slip","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"employee","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`

func hrRow(id string) string {
	return `{"key":"hr","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.id","eq":"` + id + `"}]},"then":{"effect":"allow"}}`
}

type delegation struct {
	r                    *tokRig
	david, anna          string
	finbot               string
	davidTok, annaTok    string            // their own logins
	client               string            // the agent A
	grants               map[string]string // the grant of each person to A
	ledger, slipA, slipD string            // the paths of L, PA and PD
}

// newDelegation is the provider's app of the rig with the ledger and the payslips, the three users, A and the three records; the tables of the two
// resources have no row until the test puts tA (or its own) in force.
func newDelegation(t *testing.T) *delegation {
	t.Helper()
	r := buildRig(t, rigSpec{
		edit:    func(c *identity.Config) { c.Issuer = "http://localhost" },
		schemas: []z0.Interface{Ledger{}, Payslip{}},
		ddl:     `CREATE TABLE ledgers (` + systemCols + `, name text NOT NULL); CREATE TABLE payslips (` + systemCols + `, employee text NOT NULL)`,
		app:     []z0.Option{z0.WithSeed([]byte("[" + tableOf("ledger", "") + "," + tableOf("payslip", "") + "]"))},
		opts:    []identity.Option{identity.WithScopes(ledgerRead, "ledgers:list", payslipRead, "payslips:list")},
	})
	d := &delegation{r: r, grants: map[string]string{}}
	var tk map[string]any
	d.david, tk = r.user(t, "david@example.com")
	d.davidTok = s(tk, "access_token")
	d.anna, tk = r.user(t, "anna@example.com")
	d.annaTok = s(tk, "access_token")
	d.finbot, _ = r.user(t, "finbot@example.com")
	var err error
	if d.client, _, err = identity.AddClient(context.Background(), r.pool, identity.ClientSpec{Name: "Finance agent", RedirectURIs: []string{agentCB},
		Scopes: []string{ledgerRead, payslipRead, "notes:create"}, Ceiling: "agent"}); err != nil {
		t.Fatal(err)
	}
	insert := func(q string, args ...any) string {
		var id string
		if err := r.pool.QueryRow(context.Background(), q, args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	d.ledger = "/ledgers/" + insert(`INSERT INTO ledgers (id, version, created_at, updated_at, name) VALUES (gen_random_uuid(), 1, now(), now(), 'L') RETURNING id::text`)
	slip := `INSERT INTO payslips (id, version, created_at, updated_at, employee) VALUES (gen_random_uuid(), 1, now(), now(), $1) RETURNING id::text`
	d.slipA, d.slipD = "/payslips/"+insert(slip, d.anna), "/payslips/"+insert(slip, d.david)
	return d
}

// tA puts the David/Anna tables in force, with extra rows on the payslips.
func (d *delegation) tA(t *testing.T, slipRows ...string) {
	t.Helper()
	setTable(t, d.r.srv.URL, "ledger", rowsTable("", ledgerRow(d.david, d.finbot)))
	setTable(t, d.r.srv.URL, "payslip", rowsTable("", append([]string{ownSlip, hrRow(d.anna)}, slipRows...)...))
}

// key is an agent key the login mints, with the scopes: the key and its id.
func (d *delegation) key(t *testing.T, login string, scopes ...string) (key, id string) {
	t.Helper()
	out := d.r.mint(t, login, `{"name":"a","kind":"agent","scopes":["`+strings.Join(scopes, `","`)+`"],"audience":["`+resource+`"]}`, 201)
	return s(out, "key"), s(out, "id")
}

// consent is the access token POST /token issues to A for a code of user's grant, the code asking scopes (separated by spaces). The grant is
// written once per person, as the consent page leaves it (the kind agent: A's ceiling); the code as /authorize leaves it, with a PKCE challenge.
func (d *delegation) consent(t *testing.T, user, scopes string) string {
	t.Helper()
	ctx := context.Background()
	gid, ok := d.grants[user]
	if !ok {
		if err := d.r.pool.QueryRow(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind, oauth_client_id)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, $3, $4, 'agent', (SELECT id FROM oauth_clients WHERE client_id = $2)) RETURNING id::text`,
			user, d.client, ledgerRead+" "+payslipRead+" notes:create", resource).Scan(&gid); err != nil {
			t.Fatal(err)
		}
		d.grants[user] = gid
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	code := "z0cd_" + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(codeVerifier))
	d.r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id, grant_id, redirect_uri, code_challenge)
		VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'code', gen_random_uuid()::text, $2::uuid, $3, $4, now(), 'pwd', now() + interval '1 hour', 'person', $5, $6::uuid, $7, $8)`,
		code, user, scopes, resource, d.client, gid, agentCB, base64.RawURLEncoding.EncodeToString(sum[:]))
	c, out, _ := d.r.do(t, "POST", "/token", "", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {agentCB}, "code_verifier": {codeVerifier},
		"client_id": {d.client}}.Encode())
	if c != 200 || s(out, "access_token") == "" {
		t.Fatalf("the redemption of %s's code: %d %v", user, c, out)
	}
	return s(out, "access_token")
}

// cells are the answers to a get of L, PA and PD with tok: yes, no (403 or 404), or scope (403 insufficient_scope that names payslips:read).
func (d *delegation) cells(t *testing.T, tok string) [3]string {
	t.Helper()
	var out [3]string
	for i, path := range []string{d.ledger, d.slipA, d.slipD} {
		c, body, h := d.r.do(t, "GET", path, tok, "")
		switch {
		case c == 200:
			out[i] = "yes"
		case c == 403 && body["code"] == "insufficient_scope" && strings.Contains(h.Get("WWW-Authenticate"), payslipRead):
			out[i] = "scope"
		case c == 403 && body["code"] != "insufficient_scope", c == 404:
			out[i] = "no"
		default:
			t.Fatalf("GET %s: %d %v %q", path, c, body, h.Get("WWW-Authenticate"))
		}
	}
	return out
}

// matches says got is want, where a want "-" is a refusal of either kind: the table refuses and the scopes do too (the law's deny; Go asks the
// token after the rows have made a filter of the get, so it may name the scope).
func matches(got, want [3]string) bool {
	for i := range got {
		if got[i] != want[i] && (want[i] != "-" || got[i] == "yes") {
			return false
		}
	}
	return true
}

// Go-must 1 (Delegation.david_anna, round table 105 §1): one agent of two persons, on issued tokens. Through A, by a key or by a consent, each
// person gets exactly their own answers (P's table ∧ A's scopes): the same cells as their own login. With A's scopes {ledger} David keeps the
// ledger and his slip is cut by the scope, and Anna keeps nothing. The key is the person with Via the key, the consent the person with Via the
// client for both persons, both of kind agent; the consent's token kind is access, the same as a login's, so a row tells the consent from the
// login by $actor.via or the kind, never by $request.token. A write through A records the person and A.
// Law: Delegation.via_eq_meet
func TestAnAgentOfTwoPersonsAnswersEachByTheirRowsAndItsScopes(t *testing.T) {
	t.Parallel()
	d := newDelegation(t)
	d.tA(t)
	setTable(t, d.r.srv.URL, "note", rowsTable("", `{"key":"people-write","when":{"all":[{"field":"$request.action","in":["create","get","list"]},{"field":"$actor.id","in":["`+d.david+`","`+d.anna+`"]}]},"then":{"effect":"allow"}}`))
	ctx := context.Background()
	both := []string{ledgerRead, payslipRead, "notes:create"}
	davidKey, davidKeyID := d.key(t, d.davidTok, both...)
	annaKey, annaKeyID := d.key(t, d.annaTok, both...)
	davidCut, _ := d.key(t, d.davidTok, ledgerRead)
	annaCut, _ := d.key(t, d.annaTok, ledgerRead)
	davidConsent, annaConsent := d.consent(t, d.david, strings.Join(both, " ")), d.consent(t, d.anna, strings.Join(both, " "))
	davidConsentCut, annaConsentCut := d.consent(t, d.david, ledgerRead), d.consent(t, d.anna, ledgerRead)
	david, anna := [3]string{"yes", "no", "yes"}, [3]string{"no", "yes", "yes"}
	for _, c := range []struct {
		name string
		tok  string
		want [3]string
	}{
		{"David's login", d.davidTok, david}, {"Anna's login", d.annaTok, anna},
		{"David's key", davidKey, david}, {"Anna's key", annaKey, anna},
		{"David's consent", davidConsent, david}, {"Anna's consent", annaConsent, anna},
		{"David's key {ledger}", davidCut, [3]string{"yes", "-", "scope"}}, {"Anna's key {ledger}", annaCut, [3]string{"no", "scope", "scope"}},
		{"David's consent {ledger}", davidConsentCut, [3]string{"yes", "-", "scope"}}, {"Anna's consent {ledger}", annaConsentCut, [3]string{"no", "scope", "scope"}},
	} {
		if got := d.cells(t, c.tok); !matches(got, c.want) {
			t.Errorf("%s reads L, PA, PD: %v, want %v", c.name, got, c.want)
		}
	}
	for _, c := range []struct {
		name, tok, actor, via, token string
		kind                         z0.Kind
	}{
		{"David's login", d.davidTok, d.david, "", "access", z0.KindPerson},
		{"David's key", davidKey, d.david, davidKeyID, "key", z0.KindAgent},
		{"Anna's key", annaKey, d.anna, annaKeyID, "key", z0.KindAgent},
		{"David's consent", davidConsent, d.david, d.client, "access", z0.KindAgent},
		{"Anna's consent", annaConsent, d.anna, d.client, "access", z0.KindAgent},
	} {
		p, err := d.r.m.Verify(ctx, c.tok)
		if err != nil || p.Actor != c.actor || p.Via != c.via || p.Kind != c.kind || p.Claims["token_kind"] != c.token {
			t.Errorf("%s: %+v %v, want actor %s, via %q, kind %s, token %s", c.name, p, err, c.actor, c.via, c.kind, c.token)
		}
	}
	// a write through A: the person is the actor, A is the one behind
	for name, c := range map[string]struct{ tok, actor, via string }{
		"by-davids-key": {davidKey, d.david, davidKeyID}, "by-annas-key": {annaKey, d.anna, annaKeyID},
		"by-davids-grant": {davidConsent, d.david, d.client}, "by-annas-grant": {annaConsent, d.anna, d.client},
	} {
		if code, out, _ := d.r.do(t, "POST", "/notes", c.tok, `{"name":"`+name+`"}`); code != 201 {
			t.Fatalf("%s: %d %v", name, code, out)
		}
		if n := d.r.count(t, `SELECT count(*) FROM notes WHERE name = '`+name+`' AND created_by = '`+c.actor+`' AND created_via = '`+c.via+`' AND created_kind = 'agent'`); n != 1 {
			t.Errorf("the note %s does not record the person %s through %s", name, c.actor, c.via)
		}
	}
}

// Go-must 2 (Delegation.standing_ignores_asker, ex_deputy): the confused deputy of round table 105 §1. A standing agent's client_credentials token
// is finbot's: z0 sees no asker, so the runtime that answers David and the one that answers Anna with it get the same answers, finbot's: L yes, PA
// and PD no. Anna, who may not read the ledger by her login or through A, reads it through finbot. The Principal is finbot with no Via.
// Law: Delegation.standing_ignores_asker
func TestAStandingAgentAnswersEveryAskerAlike(t *testing.T) {
	t.Parallel()
	d := newDelegation(t)
	d.tA(t)
	cid, secret, err := identity.AddClient(context.Background(), d.r.pool, identity.ClientSpec{Name: "finbot", Method: "client_secret_post",
		Scopes: []string{ledgerRead, payslipRead}, Actor: d.finbot, Ceiling: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	c, out, _ := d.r.do(t, "POST", "/token", "", url.Values{"grant_type": {"client_credentials"}, "client_id": {cid}, "client_secret": {secret}}.Encode())
	bot := s(out, "access_token")
	if c != 200 || bot == "" {
		t.Fatalf("the bot's token: %d %v", c, out)
	}
	if p, err := d.r.m.Verify(context.Background(), bot); err != nil || p.Actor != d.finbot || p.Via != "" || p.Kind != z0.KindAgent {
		t.Fatalf("the bot's Principal: %+v %v, want finbot, no Via, an agent", p, err)
	}
	want := [3]string{"yes", "no", "no"}
	for _, asker := range []string{"David", "Anna"} { // the request carries no asker: each turn sends the same token
		if got := d.cells(t, bot); got != want {
			t.Errorf("%s's turn through finbot reads L, PA, PD: %v, want %v", asker, got, want)
		}
	}
	annaKey, _ := d.key(t, d.annaTok, ledgerRead, payslipRead)
	if got := d.cells(t, d.annaTok)[0] + d.cells(t, annaKey)[0]; got != "nono" {
		t.Errorf("Anna reads the ledger by her login and through A: %s, want no and no", got)
	}
}

// Go-must 3: a count row whose where reads $actor.via, on a table of its own (the notes), the agent's budget of one note: an exists cell whose
// answer depends on the request. Through A it counts the notes that name A (a second note through A is refused; another agent of David, B, has
// none), and directly ($actor.via is []) it counts none, so David writes as many as he likes. Such a table is not blind (Delegation.
// count_via_not_blind): the count sits on a deny row, so what David may do through A he may do directly, and not the other way round.
// Law: Delegation.via_le_direct
func TestACountOfTheAgentsNotesCountsNoneDirectly(t *testing.T) {
	t.Parallel()
	d := newDelegation(t)
	through := `{"name":"through","value":{"count":{"resource":"note","where":{"field":"created_via","intersects":{"ref":"$actor.via"}}}}}`
	setTable(t, d.r.srv.URL, "note", rowsTable(through,
		`{"key":"agent-budget","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$input.through","gte":1}]},"then":{"effect":"deny"}}`,
		`{"key":"david-writes","when":{"all":[{"field":"$request.action","in":["create","get","list"]},{"field":"$actor.id","eq":"`+d.david+`"}]},"then":{"effect":"allow"}}`))
	a, aID := d.key(t, d.davidTok, "notes:create")
	b, _ := d.key(t, d.davidTok, "notes:create")
	write := func(tok, name string) int {
		c, _, _ := d.r.do(t, "POST", "/notes", tok, `{"name":"`+name+`"}`)
		return c
	}
	for i, c := range []struct {
		tok, name string
		want      int
	}{
		{a, "a1", 201}, {a, "a2", 403}, {d.davidTok, "d1", 201}, {d.davidTok, "d2", 201}, {b, "b1", 201}, {d.davidTok, "d3", 201},
	} {
		if got := write(c.tok, c.name); got != c.want {
			t.Errorf("write %d (%s): %d, want %d", i, c.name, got, c.want)
		}
	}
	if n := d.r.count(t, `SELECT count(*) FROM notes WHERE created_via = '`+aID+`'`); n != 1 {
		t.Errorf("%d notes name A, want 1", n)
	}
}

// Go-must 4 and 5: a row on the kind is the owner's data. The needs-approval shape (a deny row on $request.kind ne person, Delegation.ex_safe_strict)
// keeps the bound and narrows it: David reads his slip by his login and not through A. Probe B (Delegation.kind_allow_widens, Calvin's Q1): an
// allow row on $request.kind eq agent rewards the delegation, and David's agent reads Anna's slip, which David cannot; the table is then not
// antitone and no law bounds the agent by David. z0 refuses neither table: the save warning delegation_widens is deferred (docs/deferred.md).
// Law: Delegation.via_le_direct
func TestARowOnTheKindNarrowsOrWidensTheAgent(t *testing.T) {
	t.Parallel()
	d := newDelegation(t)
	key, _ := d.key(t, d.davidTok, ledgerRead, payslipRead)
	d.tA(t, `{"key":"needs-person","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}}`)
	if login, agent := d.cells(t, d.davidTok)[2], d.cells(t, key)[2]; login != "yes" || agent != "no" {
		t.Errorf("under needs-person David reads PD by his login %s and through A %s, want yes and no", login, agent)
	}
	d.tA(t, `{"key":"agents-read","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.kind","eq":"agent"}]},"then":{"effect":"allow"}}`)
	if login, agent := d.cells(t, d.davidTok)[1], d.cells(t, key)[1]; login != "no" || agent != "yes" {
		t.Errorf("under agents-read David reads PA by his login %s and through A %s, want no and yes", login, agent)
	}
}
