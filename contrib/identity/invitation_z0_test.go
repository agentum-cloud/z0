// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// The invitation: the seed flow identity_invite mails the token of a pending invitation and waits; POST /auth/invitations/accept makes the
// verified user. Law: z0-laws Z0laws/Invite.lean (invite_once, invite_final, invite_answer_independent, token_ni).

// inviteFlowRows are the rows the module seeds for the flow (the app's table keeps them when it adds its own).
const inviteFlowRows = `{"key":"flow-sends-and-expires","when":{"all":[{"field":"$actor.id","eq":{"flow":"identity_invite"}},{"field":"$request.action","in":["send","expire"]}]},"then":{"effect":"allow"}},` +
	`{"key":"flow-reads","when":{"all":[{"field":"$actor.id","eq":{"flow":"identity_invite"}},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow","fields":["state","expires_at"]}}`

// inviteAdminRow is the app's: a person invites, reads and cancels (never sends: that is the flow's).
const inviteAdminRow = `{"key":"people-manage","when":{"all":[{"field":"$request.action","in":["create","get","list","revoke","patch","update","delete","restore"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

type invRig struct {
	*tokRig
	mails inbox
	admin string
}

// newInviteRig is an app with the identity module and (withMail) the mail plugin; the rows of invitation are the flow's and a person's.
func newInviteRig(t *testing.T, withMail bool, extra ...string) *invRig {
	t.Helper()
	mails := make(inbox, 20)
	var send mail.Transport
	tables := extra
	if withMail {
		send = mails.send
		tables = append([]string{inviteMailTable}, extra...)
	}
	r := &invRig{mails: mails}
	r.tokRig = newAppRig(t, nil, send, nil)
	narrow(t, r.srv.URL, tables...)
	_, tk := r.user(t, "admin@example.com")
	r.admin = s(tk, "access_token")
	setTable(t, r.srv.URL, "invitation", rowsTable("", inviteFlowRows, inviteAdminRow))
	return r
}

const (
	moduleWritesMail = `{"key":"identity-creates-mail","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	mailEnds         = `{"key":"mail-ends-mail","when":{"all":[{"field":"$request.handler","eq":"mail"},{"field":"$request.action","in":["patch","update"]}]},"then":{"effect":"allow"}}`
)

// inviteMailTable is the table of mail of an app that sends invitations: the module's and the flow's creates, a person's reads, the plugin's end.
var inviteMailTable = tableOf("mail", "", moduleWritesMail,
	`{"key":"flow-creates-mail","when":{"all":[{"field":"$actor.id","eq":{"flow":"identity_invite"}},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`,
	`{"key":"people-read-mail","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`, mailEnds)

// invite makes an invitation as the admin and returns its id and the token the mail carried.
func (r *invRig) invite(t *testing.T, email string) (id, token string) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/invitations", r.admin, `{"email":"`+email+`"}`)
	if c != 201 {
		t.Fatalf("invite %s: %d %v", email, c, out)
	}
	m := r.mails.next(t)
	for m.Purpose == "verify" { // the sign-ups of the test's own users
		m = r.mails.next(t)
	}
	if m.To != email || m.Purpose != "invite" || m.Ref != s(out, "id") || len(m.Code) != 43 || m.ExpiresIn <= 0 {
		t.Fatalf("the Transport got %+v", m)
	}
	return s(out, "id"), m.Code
}

// accept is POST /auth/invitations/accept; it never fails the test, so goroutines may call it.
func (r *invRig) accept(token string) (int, map[string]any, http.Header) {
	req, _ := http.NewRequest("POST", r.srv.URL+"/auth/invitations/accept", strings.NewReader(`{"token":"`+token+`"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, map[string]any{"err": err.Error()}, nil
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out, res.Header
}

func (r *invRig) state(t *testing.T, id string) (state string, hashed bool) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT state, token_hash IS NOT NULL FROM invitations WHERE id = $1`, id).Scan(&state, &hashed); err != nil {
		t.Fatal(err)
	}
	return state, hashed
}

// act is an action of an invitation as the admin: the version is read first (an action wants If-Match).
func (r *invRig) act(t *testing.T, id, action string) int {
	t.Helper()
	return r.write(t, "POST", id, "/"+action, "")
}

// write is a write of the invitation id as the admin, with the If-Match of its stored version (a write needs it, a deleted record included).
func (r *invRig) write(t *testing.T, method, id, suffix, body string) int {
	t.Helper()
	var v int
	if err := r.pool.QueryRow(context.Background(), `SELECT version FROM invitations WHERE id = $1`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	c, _, _ := r.do(t, method, "/invitations/"+id+suffix, r.admin, body, "If-Match", fmt.Sprintf(`"%d"`, v))
	return c
}

func (r *invRig) users(t *testing.T, email string) int {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM users WHERE email_key = '`+email+`' AND deleted_at IS NULL`)
}

// Law: Invite.invite_once, Invite.accept_no_role. The token of the mail makes the verified user once: 204, no session, no password, no token;
// the second use of it is the one 401; the invitation is accepted and its digest gone; the flow's run ended done.
func TestInviteAcceptMakesAVerifiedUserOnce(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	id, token := r.invite(t, "new@example.com")
	if st, h := r.state(t, id); st != "pending" || !h {
		t.Fatalf("after the send: %s, hashed %v", st, h)
	}
	c, out, hdr := r.accept(token)
	if c != 204 || len(out) != 0 || hdr.Get("Set-Cookie") != "" || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("accept: %d %v %v", c, out, hdr)
	}
	if st, h := r.state(t, id); st != "accepted" || h {
		t.Errorf("after the accept: %s, hashed %v", st, h)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = 'new@example.com' AND email_verified_at IS NOT NULL`); n != 1 {
		t.Errorf("verified users: %d", n)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.password p JOIN users u ON u.id = p.user_id WHERE u.email_key = 'new@example.com'`) +
		r.count(t, `SELECT count(*) FROM identity.token t JOIN users u ON u.id = t.actor::uuid WHERE u.email_key = 'new@example.com'`) +
		r.count(t, `SELECT count(*) FROM api_keys k JOIN users u ON u.id = k.actor_id WHERE u.email_key = 'new@example.com'`); n != 0 {
		t.Errorf("a credential, a token or a key was made: %d", n)
	}
	if c, _, _ := r.accept(token); c != 401 {
		t.Errorf("the token was used twice: %d", c)
	}
	if r.users(t, "new@example.com") != 1 {
		t.Error("two users")
	}
	var run string
	for range 200 { // the run's wait sees the state leave pending
		_ = r.pool.QueryRow(context.Background(), `SELECT status FROM flow_runs ORDER BY created_at DESC LIMIT 1`).Scan(&run)
		if run == "done" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if run != "done" {
		t.Errorf("the run of the flow: %q", run)
	}
}

// Law: Invite.token_ni. The clear token is in the Transport's message and nowhere else: no column of any table, once the mail is delivered (and
// its code wiped), and the digest only in invitations.token_hash; no read of the API shows either.
func TestInviteTokenLivesOnlyInTheMailCode(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	id, token := r.invite(t, "tok@example.com")
	var hash string
	if err := r.pool.QueryRow(context.Background(), `SELECT token_hash FROM invitations WHERE id = $1`, id).Scan(&hash); err != nil || len(hash) != 64 {
		t.Fatalf("hash %q %v", hash, err)
	}
	for range 200 { // the mail handler wipes the code once it is delivered
		if r.count(t, `SELECT count(*) FROM mails WHERE code IS NOT NULL`) == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	rows, err := r.pool.Query(context.Background(), `SELECT schemaname, tablename FROM pg_tables WHERE schemaname IN ('public', 'identity')`)
	if err != nil {
		t.Fatal(err)
	}
	var tables [][2]string
	for rows.Next() {
		var sch, tab string
		_ = rows.Scan(&sch, &tab)
		tables = append(tables, [2]string{sch, tab})
	}
	rows.Close()
	holdsHash := 0
	for _, tb := range tables {
		for needle, name := range map[string]string{token: "the token", hash: "the hash"} {
			n := r.count(t, fmt.Sprintf(`SELECT count(*) FROM %s.%s x WHERE x::text LIKE '%%%s%%'`, tb[0], tb[1], needle))
			switch {
			case n == 0:
			case name == "the hash" && tb[1] == "invitations":
				holdsHash++
			default:
				t.Errorf("%s is in %s.%s", name, tb[0], tb[1])
			}
		}
	}
	if holdsHash != 1 {
		t.Errorf("the digest is in %d rows of invitations", holdsHash)
	}
	for _, path := range []string{"/invitations/" + id, "/invitations"} {
		c, out, _ := r.do(t, "GET", path, r.admin, "", "Accept", "application/vnd.z0+json")
		b, _ := json.Marshal(out)
		if c != 200 || out["token_hash"] != nil || strings.Contains(string(b), `"token_hash":`) || strings.Contains(string(b), hash) || strings.Contains(string(b), token) {
			t.Errorf("GET %s: %d %s", path, c, b)
		}
	}
}

// Law: Invite.token_ni. Only the mail handler reads the Secret member of the mail: the admin who may read mails sees no code, the Transport got it.
func TestInviteMailCodeReadByTheHandlerOnly(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	_, token := r.invite(t, "who@example.com")
	var mailID string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM mails WHERE purpose = 'invite'`).Scan(&mailID); err != nil {
		t.Fatal(err)
	}
	c, out, _ := r.do(t, "GET", "/mails/"+mailID, r.admin, "")
	b, _ := json.Marshal(out)
	if c != 200 || strings.Contains(string(b), token) || out["code"] != nil {
		t.Errorf("the admin read the mail: %d %s", c, b)
	}
}

// Law: Invite.invite_answer_independent. A create answers the same for an address a live user holds, a disabled user holds and nobody holds,
// and the table has no unique index on the address: the inviter learns nothing of who exists.
func TestInviteCreateAnswerIndependentOfAddress(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	r.user(t, "live@example.com")
	r.user(t, "gone@example.com")
	if _, err := r.pool.Exec(context.Background(), `UPDATE users SET disabled_at = now() WHERE email_key = 'gone@example.com'`); err != nil {
		t.Fatal(err)
	}
	var shapes []string
	for _, e := range []string{"live@example.com", "gone@example.com", "nobody@example.com"} {
		c, out, _ := r.do(t, "POST", "/invitations", r.admin, `{"email":"`+e+`"}`)
		keys := []string{}
		for k := range out {
			keys = append(keys, k)
		}
		shapes = append(shapes, fmt.Sprint(c, len(keys), out["state"]))
		if c != 201 {
			t.Errorf("create for %s: %d %v", e, c, out)
		}
	}
	if shapes[0] != shapes[1] || shapes[1] != shapes[2] {
		t.Errorf("the answers differ: %v", shapes)
	}
	if n := r.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'invitations' AND indexdef LIKE 'CREATE UNIQUE%' AND indexdef LIKE '%email%'`); n != 0 {
		t.Errorf("a unique index on the address: %d", n)
	}
}

// Law: Invite.accept_refusal_uniform. Every refusal of a token is the same 401 (status, headers, body): unknown, malformed, used, revoked,
// expired, of a deleted invitation; the acceptance of a new, a verified and an unverified address is the same 204.
func TestInviteRefusalsAreOneAnswer(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	_, used := r.invite(t, "used@example.com")
	r.accept(used)
	idRev, revoked := r.invite(t, "rev@example.com")
	idExp, expired := r.invite(t, "exp@example.com")
	idDel, deleted := r.invite(t, "del@example.com")
	if c := r.act(t, idRev, "revoke"); c != 200 && c != 204 {
		t.Fatalf("revoke: %d", c)
	}
	if _, err := r.pool.Exec(context.Background(), `UPDATE invitations SET expires_at = now() - interval '1 minute' WHERE id = $1`, idExp); err != nil {
		t.Fatal(err)
	}
	if c := r.write(t, "DELETE", idDel, "", ""); c != 204 && c != 200 {
		t.Fatalf("delete: %d", c)
	}
	var first map[string]any
	var firstHdr http.Header
	for name, tok := range map[string]string{"unknown": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "malformed": "x", "empty": "", "used": used, "revoked": revoked, "expired": expired, "deleted": deleted} {
		c, out, hdr := r.accept(tok)
		if c != 401 {
			t.Errorf("%s: %d %v", name, c, out)
			continue
		}
		if first == nil {
			first, firstHdr = out, hdr
		} else if !reflect.DeepEqual(first, out) || firstHdr.Get("Content-Type") != hdr.Get("Content-Type") || firstHdr.Get("Cache-Control") != hdr.Get("Cache-Control") {
			t.Errorf("%s answers otherwise: %v %v", name, out, hdr)
		}
	}
	if st, _ := r.state(t, idDel); st != "pending" {
		t.Errorf("the deleted one: %s", st)
	}
	// the same 204 for a new address, a verified user and an unverified user (the sign-up's password is deleted, like a code of otp/verify)
	r.user(t, "ver@example.com")
	if c, _, _ := r.do(t, "POST", "/auth/signup", "", `{"email":"unv@example.com","password":"correct horse battery"}`); c != 202 {
		t.Fatal(c)
	}
	for _, e := range []string{"fresh@example.com", "ver@example.com", "unv@example.com"} {
		_, tok := r.invite(t, e)
		if c, out, _ := r.accept(tok); c != 204 || len(out) != 0 {
			t.Errorf("accept %s: %d %v", e, c, out)
		}
		if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = '`+e+`' AND email_verified_at IS NOT NULL`); n != 1 {
			t.Errorf("%s is not one verified user: %d", e, n)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM identity.password p JOIN users u ON u.id = p.user_id WHERE u.email_key = 'unv@example.com'`); n != 0 {
		t.Errorf("the password of the unverified user stays: %d", n)
	}
	_ = idRev
}

// Law: Invite.accept_refusal_uniform (throttle before lookup). Wrong tokens are counted before anything is read: after enough of them the
// right one is refused too (429) and the invitation is untouched.
func TestInviteThrottleBeforeLookup(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	id, token := r.invite(t, "thr@example.com")
	limited := false
	for i := range 400 {
		if c, _, _ := r.accept(fmt.Sprintf("%043d", i)); c == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("no 429 after 400 wrong tokens")
	}
	if c, _, _ := r.accept(token); c != 429 {
		t.Errorf("the right token after the flood: %d", c)
	}
	if st, h := r.state(t, id); st != "pending" || !h {
		t.Errorf("the invitation changed: %s %v", st, h)
	}
}

// Law: Invite.invite_once. Of two accepts of one token the loser finds no pending invitation: one 204, one 401, one user. Two invitations to one
// new address accepted at once make one user and both answer 204.
func TestInviteTwoAcceptsOne(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	_, token := r.invite(t, "race@example.com")
	_, a := r.invite(t, "same@example.com")
	_, b := r.invite(t, "same@example.com")
	codes := make([]int, 4)
	var wg sync.WaitGroup
	for i, tok := range []string{token, token, a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i], _, _ = r.accept(tok) }()
	}
	wg.Wait()
	if (codes[0] != 204 || codes[1] != 401) && (codes[0] != 401 || codes[1] != 204) {
		t.Errorf("two accepts of one token: %v", codes[:2])
	}
	if codes[2] != 204 || codes[3] != 204 {
		t.Errorf("two invitations to one address: %v", codes[2:])
	}
	if r.users(t, "race@example.com") != 1 || r.users(t, "same@example.com") != 1 {
		t.Error("not one user each")
	}
}

// Law: Invite.accept_needs_live_token. A token is dead at expires_at, whether or not the flow has marked the record: 401, the record still pending.
func TestInviteLateAcceptRefused(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	id, token := r.invite(t, "late@example.com")
	if _, err := r.pool.Exec(context.Background(), `UPDATE invitations SET expires_at = now() - interval '1 second' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := r.accept(token); c != 401 {
		t.Errorf("a late accept: %d", c)
	}
	if st, _ := r.state(t, id); st != "pending" || r.users(t, "late@example.com") != 0 {
		t.Errorf("the late accept wrote: %s", st)
	}
}

// Law: Invite.invite_once. The lookup asks for the pending state itself: a digest left on a final record (the Hook clears it, so only a write
// outside the API leaves one) is no token.
func TestInviteDigestOnAFinalRecordIsNoToken(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	id, token := r.invite(t, "left@example.com")
	if _, err := r.pool.Exec(context.Background(), `UPDATE invitations SET state = 'revoked' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := r.accept(token); c != 401 {
		t.Errorf("a revoked record still holding its digest: %d", c)
	}
	if r.users(t, "left@example.com") != 0 {
		t.Error("a user was made")
	}
}

// Law: Invite.accept_refusal_uniform. A disabled user's address is refused with nothing written: the invitation stays pending with its digest,
// the user's row is the same version.
func TestInviteDisabledUserRefusedWritesNothing(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	uid, _ := r.user(t, "off@example.com")
	if _, err := r.pool.Exec(context.Background(), `UPDATE users SET disabled_at = now() WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	id, token := r.invite(t, "off@example.com")
	var before int
	_ = r.pool.QueryRow(context.Background(), `SELECT version FROM users WHERE id = $1`, uid).Scan(&before)
	if c, _, _ := r.accept(token); c != 401 {
		t.Errorf("a disabled address: %d", c)
	}
	var after int
	_ = r.pool.QueryRow(context.Background(), `SELECT version FROM users WHERE id = $1`, uid).Scan(&after)
	if st, h := r.state(t, id); st != "pending" || !h || before != after {
		t.Errorf("something was written: %s %v, version %d to %d", st, h, before, after)
	}
}

// Law: Invite.invite_final. A revoke clears the digest and is final; the module's accept is its alone (core's route is 403 even for a person
// whose rows allow every action); a delete does not revoke and a restore is refused.
func TestInviteFinalStaysFinal(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	id, token := r.invite(t, "fin@example.com")
	if c := r.act(t, id, "revoke"); c != 200 && c != 204 {
		t.Fatalf("revoke: %d", c)
	}
	if st, h := r.state(t, id); st != "revoked" || h {
		t.Fatalf("after the revoke: %s hashed %v", st, h)
	}
	if c, _, _ := r.accept(token); c != 401 {
		t.Errorf("accept after revoke: %d", c)
	}
	if c := r.act(t, id, "revoke"); c < 400 {
		t.Errorf("a second revoke: %d", c)
	}
	if c := r.write(t, "PATCH", id, "", `{"state":"pending"}`); c < 400 {
		t.Errorf("revoked back to pending: %d", c)
	}
	id2, token2 := r.invite(t, "fin2@example.com")
	setTable(t, r.srv.URL, "invitation", rowsTable("", inviteFlowRows, `{"key":"all","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`))
	if c := r.act(t, id2, "accept"); c != 403 {
		t.Errorf("core's accept route: %d", c)
	}
	if c := r.write(t, "DELETE", id2, "", ""); c >= 400 {
		t.Fatalf("delete: %d", c)
	}
	if c := r.write(t, "POST", id2, "/restore", ""); c < 400 {
		t.Errorf("a restore: %d", c)
	}
	if c, _, _ := r.accept(token2); c != 401 {
		t.Errorf("accept after a delete: %d", c)
	}
}

// Law: Invite.invite_final. The server sets the members it owns: a body that names state, token_hash, sent_at or expires_at is refused on a
// create and on a patch, and nothing it named is stored.
func TestInviteServerSetFieldsRefused(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	for _, f := range []string{`"state":"accepted"`, `"token_hash":"` + strings.Repeat("a", 64) + `"`, `"sent_at":"2020-01-01T00:00:00Z"`, `"expires_at":"2099-01-01T00:00:00Z"`} {
		if c, out, _ := r.do(t, "POST", "/invitations", r.admin, `{"email":"srv@example.com",`+f+`}`); c < 400 || c > 499 {
			t.Errorf("create naming %s: %d %v", f, c, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM invitations`); n != 0 {
		t.Errorf("a refused create stored %d", n)
	}
	id, _ := r.invite(t, "srv2@example.com")
	for _, f := range []string{`"state":"accepted"`, `"token_hash":"` + strings.Repeat("a", 64) + `"`, `"sent_at":"2020-01-01T00:00:00Z"`, `"expires_at":"2099-01-01T00:00:00Z"`} {
		if c := r.write(t, "PATCH", id, "", `{`+f+`}`); c != 400 && (c != 403 || !strings.HasPrefix(f, `"state"`)) { // a state by patch is the move to accepted: the module's alone
			t.Errorf("patch naming %s: %d", f, c)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM invitations WHERE token_hash LIKE 'aaaa%' OR state <> 'pending' OR sent_at < '2021-01-01' OR expires_at > '2090-01-01'`); n != 0 {
		t.Errorf("a refused write was stored: %d", n)
	}
	if c := r.act(t, id, "send"); c < 400 {
		t.Errorf("a person sent: %d", c)
	}
}

// An app that lists no mail plugin refuses the create (422): no invitation is made that could never be mailed, and the answer does not depend
// on the address.
func TestInviteCreateRefusedWithNoMailPlugin(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, false)
	r.user(t, "there@example.com")
	for _, e := range []string{"there@example.com", "nobody@example.com"} {
		if c, out, _ := r.do(t, "POST", "/invitations", r.admin, `{"email":"`+e+`"}`); c != 422 {
			t.Errorf("create for %s: %d %v", e, c, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM invitations`); n != 0 {
		t.Errorf("stored %d", n)
	}
}

// The setting moves the end: expires_at is the create's instant plus identity.invite.ttl, 7 days by default; the mail says so.
func TestInviteTTLIsTheSetting(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	before := time.Now()
	id, _ := r.invite(t, "ttl@example.com")
	var end time.Time
	if err := r.pool.QueryRow(context.Background(), `SELECT expires_at FROM invitations WHERE id = $1`, id).Scan(&end); err != nil {
		t.Fatal(err)
	}
	if d := end.Sub(before); d < 7*24*time.Hour-time.Minute || d > 7*24*time.Hour+time.Minute {
		t.Errorf("expires_at is %v from now", d)
	}
}

// The flow's wait ends the invitation: when the deadline has passed the run expires it and the token dies with the digest. The wait row is
// moved to the past and the record is written once (a wake), as the clock would do.
func TestInviteFlowExpiresAnUnansweredInvitation(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	id, token := r.invite(t, "wait@example.com")
	for range 200 {
		if r.count(t, `SELECT count(*) FROM flow_waits WHERE status = 'waiting'`) == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var same bool // the wait ends when the invitation does: its deadline is expires_at, so the flow and the accept agree
	if err := r.pool.QueryRow(context.Background(), `SELECT w.deadline = i.expires_at FROM flow_waits w JOIN invitations i ON i.id = $1 WHERE w.status = 'waiting'`, id).Scan(&same); err != nil || !same {
		t.Fatalf("the deadline of the wait is not expires_at: %v %v", same, err)
	}
	if _, err := r.pool.Exec(context.Background(), `UPDATE flow_waits SET deadline = now() - interval '1 second' WHERE status = 'waiting'`); err != nil {
		t.Fatal(err)
	}
	r.write(t, "PATCH", id, "", `{"email":"wait@example.com"}`) // a write that settles nothing: the wait looks again
	var st string
	for range 300 {
		st, _ = r.state(t, id)
		if st == "expired" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st != "expired" {
		t.Fatalf("the invitation is %s", st)
	}
	if _, h := r.state(t, id); h {
		t.Error("the digest of an expired invitation stays")
	}
	if c, _, _ := r.accept(token); c != 401 {
		t.Errorf("accept after the expiry: %d", c)
	}
}

// revokeRaw is POST /invitations/{id}/revoke as the admin with the If-Match of version v; it never fails the test, so goroutines may call it.
func (r *invRig) revokeRaw(id string, v int) int {
	req, _ := http.NewRequest("POST", r.srv.URL+"/invitations/"+id+"/revoke", strings.NewReader(""))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.admin)
	req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, v))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	_ = res.Body.Close()
	return res.StatusCode
}

// Law: Invite.invite_final. An accept and a revoke of one invitation, started together (the revoke's If-Match read first), end in one of two
// ways and never a mix: the accept wins (204, accepted, one verified user, the revoke refused) or the revoke wins (2xx, revoked, the accept 401, no user).
func TestInviteAcceptRacesRevoke(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	for i := range 8 {
		email := fmt.Sprintf("race%d@example.com", i)
		id, token := r.invite(t, email)
		var v int
		if err := r.pool.QueryRow(context.Background(), `SELECT version FROM invitations WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		var accept, revoke int
		gate := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-gate
			if i%4 == 1 { // odd rounds: one side starts late, either one
				time.Sleep(rand.N(30 * time.Millisecond))
			}
			accept, _, _ = r.accept(token)
		}()
		go func() {
			defer wg.Done()
			<-gate
			if i%4 == 3 {
				time.Sleep(rand.N(30 * time.Millisecond))
			}
			revoke = r.revokeRaw(id, v)
		}()
		close(gate)
		wg.Wait()
		st, hashed := r.state(t, id)
		users := r.users(t, email)
		switch {
		case accept == 204 && revoke/100 != 2 && st == "accepted" && !hashed && users == 1:
		case revoke/100 == 2 && accept == 401 && st == "revoked" && !hashed && users == 0:
		default:
			t.Errorf("round %d: accept %d, revoke %d, state %s, hashed %v, users %d", i, accept, revoke, st, hashed, users)
		}
	}
}

// Law: Invite.token_ni. The token and its digest are in no log line, through the invite, the delivery, the accept and a second accept (401).
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestInviteTokenIsInNoLog(t *testing.T) {
	out := identity.CaptureLogs(t)
	r := newInviteRig(t, true)
	id, token := r.invite(t, "nolog@example.com")
	var hash string
	if err := r.pool.QueryRow(context.Background(), `SELECT token_hash FROM invitations WHERE id = $1`, id).Scan(&hash); err != nil || hash == "" {
		t.Fatalf("hash %q %v", hash, err)
	}
	if c, _, _ := r.accept(token); c != 204 {
		t.Fatalf("accept: %d", c)
	}
	if c, _, _ := r.accept(token); c != 401 {
		t.Fatalf("the second accept: %d", c)
	}
	if l := out.String(); strings.Contains(l, token) || strings.Contains(l, hash) {
		t.Fatalf("the log holds the token or its digest:\n%s", l)
	}
}
