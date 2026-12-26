// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"
)

// The tests of an application that lists the module and gives no table of its resources: the ones the module brings (tables.go) are in force. Every other
// test of the package runs on tables of the test's (testdata/tables.json), which take their place.

const (
	allowWhoMade = `{"key":"own","when":{"any":[{"field":"$request.action","eq":"create"},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	webClientID  = "web"
	webClient    = `{"name":"web","resource":"oauth_client","record":{"client_id":"web","source":"static","name":"Web","redirect_uris":["https://web.example.com/cb"],"allowed_scopes":"openid notes:read","kind_ceiling":"person","signup_mode":"open"}}`
	// flowMails is the one entry an application adds for its invitations to be mailed (docs/identity.md, "Invitations").
	flowMails = `{"name":"mail-of-invitations","resource":"mail","extend":true,"table":{"rows":[{"key":"flow-creates-mail","when":{"all":[{"field":"$actor.id","eq":{"flow":"identity_invitation"}},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}]}}`
)

// ways are the callers no sign-in of these tests makes, each by a token of its name: the owner in person and by what acts for them.
func ways() map[string]z0.Principal {
	login := func(kind string, ago time.Duration) map[string]any {
		return map[string]any{"token_kind": kind, "auth_time": time.Now().Add(-ago).Unix(), "amr": []string{"pwd"}}
	}
	return map[string]z0.Principal{
		"owner":       {Actor: ownerID, Kind: z0.KindPerson, Claims: login("access", 0)},
		"owner-old":   {Actor: ownerID, Kind: z0.KindPerson, Claims: login("access", 8*time.Minute)},
		"owner-agent": {Actor: ownerID, Kind: z0.KindAgent, Via: "assistant", Claims: login("oauth", 0)},
		"owner-proxy": {Actor: ownerID, Kind: z0.KindPerson, Via: "assistant", Claims: login("access", 0)},
		"owner-key":   {Actor: ownerID, Kind: z0.KindAgent, Claims: map[string]any{"token_kind": "key"}},
	}
}

// freshApp is an application that lists the module and the mail plugin, a line for each, on a database of its own: no pool, no scopes and no table for
// either. entries are its seed. A module with an issuer when provider.
func freshApp(t *testing.T, provider bool, entries []string, more ...z0.Option) (*tokRig, inbox) {
	t.Helper()
	pool := identity.NewDB(t, nil, notesDDL)
	cfg := identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: !provider}
	if provider {
		cfg.Issuer = resource
	}
	id, err := identity.New(t.Context(), nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, id.Close)
	mails := make(inbox, 20)
	_, mailPlugin := mail.New(mails.send)
	verify := func(ctx context.Context, tok string) (z0.Principal, error) {
		if p, ok := ways()[tok]; ok {
			p.Audience = []string{resource}
			return p, nil
		}
		return id.Verify(ctx, tok)
	}
	opts := []z0.Option{id.Plugin(), mailPlugin, z0.WithAuth(resource, verify, id.Issuer()), z0.WithSeed([]byte("[" + strings.Join(entries, ",") + "]")), z0.WithPool(pool)}
	app, err := identity.NewApp([]z0.Interface{Note{}}, append(opts, more...)...)
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, app.Close)
	r := &tokRig{pool: pool, m: id, app: app, srv: httptest.NewServer(app)}
	identity.AtEnd(t, r.srv.Close)
	if provider {
		r.signupClient = webClientID
	}
	return r, mails
}

// etagOf is the ETag of the record at path, read as token.
func (r *tokRig) etagOf(t *testing.T, path, token string) string {
	t.Helper()
	c, out, h := r.do(t, "GET", path, token, "")
	if c != 200 {
		t.Fatalf("GET %s: %d %v", path, c, out)
	}
	return h.Get("ETag")
}

// Two lines and the table of the application's own resource: somebody signs up, proves the address by the code of the mail, writes a note and lists it, changes
// the password and is told, and makes a key, which reads the notes, makes none and changes no key, itself included.
func TestAnApplicationWithTheModulesTablesSignsPeopleIn(t *testing.T) {
	t.Parallel()
	r, mails := freshApp(t, false, []string{tableOf("note", "", allowWhoMade)})
	ch, code := r.signup(t, mails, "ann@example.com", "correct horse battery")
	c, out := r.prove(t, ch, "ann@example.com", "verify", code, "")
	if c != 200 {
		t.Fatalf("the code of the mail: %d %v", c, out)
	}
	ann := s(out, "access_token")
	r.call(t, "POST", "/notes", ann, `{"name":"milk"}`, 201, "")
	if got := r.call(t, "GET", "/notes", ann, "", 200, "")["items"].([]any); len(got) != 1 {
		t.Errorf("ann lists her notes: %v", got)
	}
	key := r.call(t, "POST", "/api_keys", ann, `{"name":"k","kind":"agent","scopes":"notes:list notes:create api_keys:read api_keys:patch api_keys:delete","audience":"`+resource+`"}`, 201, "")
	if got := r.call(t, "GET", "/notes", s(key, "digest"), "", 200, "")["items"].([]any); len(got) != 1 {
		t.Errorf("the key lists the notes of its person: %v", got)
	}
	path := "/api_keys/" + s(key, "id")
	for method, body := range map[string]string{"PATCH": `{"name":"the backup"}`, "DELETE": ""} {
		if c, out, _ := r.do(t, method, path, s(key, "digest"), body, "If-Match", r.etagOf(t, path, ann)); c != 403 {
			t.Errorf("a key does %s to itself: %d %v, want 403", method, c, out)
		}
	}
	if c, out, _ := r.do(t, "PATCH", path, ann, `{"name":"the backup"}`, "If-Match", r.etagOf(t, path, ann)); c != 200 {
		t.Errorf("ann renames her key: %d %v", c, out)
	}
	var id string
	if err := r.pool.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email = 'ann@example.com'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/change_password", ann, `{"new":"another good password"}`); c != 204 {
		t.Fatalf("ann changes her password: %d %v", c, out)
	}
	if m := mails.next(t); m.Purpose != identity.PurposePasswordChanged {
		t.Errorf("the mail after the change: %+v", m)
	}
	// a second person sees nothing of the first
	_, tk := r.user(t, "bob@example.com")
	if got := r.call(t, "GET", "/notes", s(tk, "access_token"), "", 200, "")["items"].([]any); len(got) != 0 {
		t.Errorf("bob lists notes of ann's: %v", got)
	}
	for _, path := range []string{"/users/" + id, path} {
		r.call(t, "GET", path, s(tk, "access_token"), "", 404, "")
	}
}

// The scopes of the module are the application's, taken when it opens: those of a plugin that is listed after it too. A list of WithScopes is kept as it is,
// one with no name in it too.
func TestTheScopesAreTheApplicationsUnlessGiven(t *testing.T) {
	t.Parallel()
	_, late := z0.WithPlugin(z0.Plugin{Name: "late", Routes: []z0.Route{{Method: "GET", Path: "/late", ID: "late", Summary: "The last plugin", Handler: http.NotFoundHandler()}}})
	seed := z0.WithSeed([]byte("[" + tableOf("note", "", allowWhoMade) + "]"))
	for name, c := range map[string]struct {
		opts []identity.Option
		want func([]string) []string
	}{
		"none given":          {nil, func(all []string) []string { return all }},
		"two names":           {[]identity.Option{identity.WithScopes("notes:read", "notes:list")}, func([]string) []string { return []string{"notes:list", "notes:read"} }},
		"an empty WithScopes": {[]identity.Option{identity.WithScopes()}, func([]string) []string { return nil }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := identity.NewDB(t, nil, notesDDL)
			id, err := identity.New(t.Context(), nil, identity.Config{Prefix: "/auth", Resource: resource, Issuer: resource}, c.opts...)
			if err != nil {
				t.Fatal(err)
			}
			identity.AtEnd(t, id.Close)
			app, err := identity.NewApp([]z0.Interface{Note{}}, id.Plugin(), late, seed, z0.WithPool(pool), z0.WithAuth(resource, id.Verify, id.Issuer()))
			if err != nil {
				t.Fatal(err)
			}
			identity.AtEnd(t, app.Close)
			all, err := z0.Scopes([]z0.Interface{Note{}}, id.Plugin(), late)
			if err != nil {
				t.Fatal(err)
			}
			all = slices.DeleteFunc(all, func(s string) bool { return strings.HasPrefix(s, "routes:userinfo") }) // who holds openid has them
			for _, name := range []string{"notes:create", "api_keys:create", "routes:late"} {
				if !slices.Contains(all, name) {
					t.Fatalf("z0.Scopes has no %s: %v", name, all)
				}
			}
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest("GET", resource+"/.well-known/openid-configuration", nil))
			var doc struct {
				Scopes []string `json:"scopes_supported"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
				t.Fatalf("%d %s: %v", w.Code, w.Body, err)
			}
			got := slices.DeleteFunc(doc.Scopes, func(s string) bool { return slices.Contains([]string{"openid", "email", "offline_access"}, s) })
			want := slices.Clone(c.want(all))
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, slices.Compact(want)) {
				t.Errorf("the scopes of the module:\n%v\nwant\n%v", got, want)
			}
		})
	}
}

// A login made when the module had no scope to give (an application of a release that took none of its own, with no WithScopes) stays the whole login of its
// person when the scopes come, after a refresh too.
func TestALoginOfBeforeTheScopesStaysWhole(t *testing.T) {
	t.Parallel()
	r, _ := freshApp(t, false, []string{tableOf("note", "", allowWhoMade)})
	_, tk := r.user(t, "ann@example.com")
	r.sql(t, `UPDATE token SET scopes = ''`)
	r.call(t, "POST", "/notes", s(tk, "access_token"), `{"name":"milk"}`, 201, "")
	c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(tk, "refresh_token"))
	if c != 200 {
		t.Fatalf("the refresh: %d %v", c, out)
	}
	r.call(t, "GET", "/notes", s(out, "access_token"), "", 200, "")
	r.sql(t, `UPDATE token SET scopes = 'notes:list'`) // the control: a list that is narrower is held to
	r.call(t, "POST", "/notes", s(out, "access_token"), `{"name":"bread"}`, 403, "insufficient_scope")
}

// The owner reads the accounts and the invitations, by a program of theirs too, and invites in person alone. The mail of an invitation is written by a flow, which
// mail's table does not name: with no word of the application nothing is sent, and with the one entry the page tells of, the invited person comes in.
func TestAnInvitationWithTheModulesTables(t *testing.T) {
	t.Parallel()
	for name, mailed := range map[string]bool{"no entry for the flow": false, "the entry of the page": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			entries := []string{tableOf("note", "", allowWhoMade), webClient}
			if mailed {
				entries = append(entries, flowMails)
			}
			r, mails := freshApp(t, true, entries)
			_, tk := r.user(t, "ann@example.com")
			<-mails
			ann := s(tk, "access_token")
			for _, path := range []string{"/users", "/invitations"} {
				r.call(t, "GET", path, ann, "", 403, "")
				for who := range ways() {
					r.call(t, "GET", path, who, "", 200, "")
				}
			}
			for who, want := range map[string]int{ann: 403, "owner-agent": 403, "owner-proxy": 403, "owner-key": 403, "owner-old": 401} {
				r.call(t, "POST", "/invitations", who, `{"email":"new@example.com"}`, want, "")
			}
			out := r.call(t, "POST", "/invitations", "owner", `{"email":"new@example.com"}`, 201, "")
			if !mailed {
				for end := time.Now().Add(pgtest.Patience); r.count(t, `SELECT count(*) FROM flow_runs WHERE status = 'incident'`) == 0; time.Sleep(50 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("the run of the flow did not stop")
					}
				}
				if n := r.count(t, `SELECT count(*) FROM mails WHERE purpose = 'invite'`); n != 0 || len(mails) != 0 {
					t.Errorf("%d invitations were mailed with no word of the application", n)
				}
				return
			}
			m := mails.next(t)
			if m.Purpose != identity.PurposeInvite || m.RecordID != s(out, "id") || m.To != "new@example.com" {
				t.Fatalf("the mail of the invitation: %+v", m)
			}
			r.call(t, "POST", "/auth/invitations/accept", "", `{"token":"`+m.Code+`","password":"correct horse battery"}`, 204, "")
			r.call(t, "POST", "/auth/login", "", `{"email":"new@example.com","password":"correct horse battery"}`, 200, "")
		})
	}
}

// question is one thing asked of the rows of an application: an operation of a resource, on the record of the fixture.
type question struct {
	resource, action string
	op               z0.Op
}

// asker is an application of the comparison below: its rig, its handles by name and its records by resource.
type asker struct {
	*tokRig
	handles map[string]z0.Handler
	records map[string]map[string]any
	flow    string // the id of the seed flow
}

const (
	annID = "00000000-0000-4000-8000-0000000000a1"
	bobID = "00000000-0000-4000-8000-0000000000b0"
)

// annsRecords are one record of each resource of the module that has a table, of ann where it has a person, the same in every database. The triggers of the
// module do not run: a record is not the matter here, the rows on it are.
const annsRecords = `SET LOCAL session_replication_role = replica;
	INSERT INTO users (id, version, created_at, updated_at, email, email_verified_at, person, credentials_changed_at) VALUES
		('` + annID + `', 1, now(), now(), 'ann@example.com', now(), true, now() - interval '1 day'), ('` + bobID + `', 1, now(), now(), 'bob@example.com', now(), true, NULL);
	INSERT INTO sessions (id, version, created_at, updated_at, kind, user_id) VALUES ('` + annID + `', 1, now(), now(), 'login', '` + annID + `');
	INSERT INTO invitations (id, version, created_at, updated_at, created_by, email, status, expires_at) VALUES ('` + annID + `', 1, now(), now(), '` + ownerID + `', 'new@example.com', 'pending', now() + interval '1 day');
	INSERT INTO api_keys (id, version, created_at, updated_at, created_by, created_kind, name, scopes, audience, status, kind, digest, minted_by_token, actor_id) VALUES
		('` + annID + `', 1, now(), now(), '` + annID + `', 'person', 'k', 'notes:read', 'http://localhost', 'active', 'agent', 'd', '', '` + annID + `');
	INSERT INTO login_identities (id, version, created_at, updated_at, issuer, subject, user_id) VALUES ('` + annID + `', 1, now(), now(), 'https://idp.example.com', 'x', '` + annID + `');
	INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) VALUES ('` + annID + `', 1, now(), now(), 'phone', '` + annID + `');
	INSERT INTO oauth_clients (id, version, created_at, updated_at, client_id, name, redirect_uris, allowed_scopes, kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source) VALUES
		('` + annID + `', 1, now(), now(), 'c1', 'C1', '["https://c1.example.com/cb"]', 'openid', 'person', 'client_secret_basic', true, false, 'api');
	INSERT INTO oauth_client_secrets (id, version, created_at, updated_at, oauth_client_id, secret) VALUES ('` + annID + `', 1, now(), now(), '` + annID + `', 'd');
	INSERT INTO oauth_grants (id, version, created_at, updated_at, client_id, scopes, audience, consent_kind, actor_id, oauth_client_id) VALUES
		('` + annID + `', 1, now(), now(), 'c1', 'openid', 'http://localhost', 'person', '` + annID + `', '` + annID + `');
	INSERT INTO client_metadata (id, version, created_at, updated_at, url, name, redirect_uris, post_logout_redirect_uris, scopes, fetched_at, expires_at, stale_until, requester) VALUES
		('` + annID + `', 1, now(), now(), 'https://doc.example.com/c', 'Doc', '[]', '[]', 'openid', now(), now(), now(), 'd');
	INSERT INTO mails (id, version, created_at, updated_at, purpose, "to", status) VALUES ('` + annID + `', 1, now(), now(), 'verify', 'ann@example.com', 'queued')`

// newAsker is an application of entries with the records above.
func newAsker(t *testing.T, entries ...string) *asker {
	t.Helper()
	other, plug := z0.WithPlugin(z0.Plugin{Name: "other"}) // a module that is neither identity nor mail
	r, _ := freshApp(t, true, entries, plug)
	a := &asker{tokRig: r, handles: map[string]z0.Handler{"identity": r.m.Self(), "other": other}, records: map[string]map[string]any{}}
	if err := pgx.BeginFunc(t.Context(), r.pool, func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), annsRecords); return err }); err != nil {
		t.Fatal(err)
	}
	for resource, table := range map[string]string{"user": "users", "session": "sessions", "invitation": "invitations", "api_key": "api_keys", "login_identity": "login_identities", "passkey": "passkeys",
		"oauth_client": "oauth_clients", "oauth_client_secret": "oauth_client_secrets", "oauth_grant": "oauth_grants", "client_metadata": "client_metadata", "mail": "mails", "signing_key": "signing_keys"} {
		var rec map[string]any // without its digests: no reader has them
		if err := r.pool.QueryRow(t.Context(), `SELECT jsonb_strip_nulls(to_jsonb(x) - '{digest,secret,requester,private_enc,code}'::text[]) FROM `+table+` x ORDER BY id = '`+annID+`' DESC LIMIT 1`).Scan(&rec); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		a.records[resource] = rec
	}
	if err := r.pool.QueryRow(t.Context(), `SELECT id::text FROM flows WHERE name = 'identity_invitation'`).Scan(&a.flow); err != nil {
		t.Fatal(err)
	}
	return a
}

// What an application says of a question: its rows refused, it was let through, or something else than a row had its say (a Hook, a body that lacks a member).
const (
	refused = "refused"
	letIn   = "let through"
	other   = "not the rows'"
)

// answerOf is the answer that err, of an operation that was tried or asked, stands for.
func answerOf(err error) string {
	switch {
	case err == nil:
		return letIn
	case errors.Is(err, z0.ErrForbidden) || errors.Is(err, z0.ErrNotFound):
		return refused
	}
	return other
}

// asked is what the rows say of q by who (z0.Allowed).
func (a *asker) asked(q question, who z0.Principal) string {
	if who.Actor == "the flow" {
		who.Actor = a.flow
	}
	req := z0.Request{Resource: q.resource, Op: q.op, Action: q.action}
	rec := a.records[q.resource]
	switch q.op {
	case z0.OpList:
	case z0.OpCreate:
		req.New = maps.Clone(rec)
	case z0.OpUpdate, z0.OpPatch:
		req.Old, req.New = maps.Clone(rec), maps.Clone(rec)
	default:
		req.Old = maps.Clone(rec)
	}
	return answerOf(z0.Allowed(a.app.Context(context.Background()), req, who))
}

// tried is what comes of the write q of the module handler, for the person who when there is one: it is rolled back.
func (a *asker) tried(q question, handler string, who *z0.Principal) string {
	auth := z0.AsHandler(a.handles[handler])
	if who != nil {
		auth = z0.AsHandlerFor(a.handles[handler], *who)
	}
	back := errors.New("rolled back")
	rec := a.records[q.resource]
	id, _ := rec["id"].(string)
	var said error
	err := z0.Do(a.app.Context(context.Background()), auth, func(tx z0.Tx) error {
		switch {
		case q.action != "":
			_, said = tx.Action(q.resource, id, q.action, nil)
		case q.op == z0.OpCreate:
			body := map[string]any{}
			for _, k := range []string{"name", "purpose", "to", "kind", "scopes", "audience", "consent_kind", "actor_id", "client_id", "oauth_client_id"} {
				if v, ok := rec[k]; ok {
					body[k] = v
				}
			}
			for k, v := range map[string]string{"email": "eve@example.com", "issuer": "https://other.example.com", "subject": "y", "user_id": annID} { // another record: a key that is taken is not the rows' matter
				if _, ok := rec[k]; ok {
					body[k] = v
				}
			}
			_, said = tx.Create(q.resource, body)
		case q.op == z0.OpDelete:
			_, said = tx.Delete(q.resource, id)
		default:
			body := map[string]any{}
			for _, k := range []string{"name", "purpose"} {
				if _, ok := rec[k]; ok {
					body[k] = "another"
					break
				}
			}
			_, said = tx.Patch(q.resource, id, body)
		}
		return errors.Join(said, back)
	})
	if said == nil && !errors.Is(err, back) { // the run never began, or was cut
		return "no answer: " + fmt.Sprint(err)
	}
	return answerOf(said)
}

// The tables of the module refuse whatever the example of v0.7.0 refused, which every application copied: over each operation of each resource, asked by
// people, agents, services, a flow and a visitor, with each kind of token and age of a login, on their own record and on another's, and by the modules of the
// program, as themselves and for somebody. The one thing that is wider is said: a module of the program writes a mail.
func TestTheModulesTablesRefuseWhatTheExampleRefused(t *testing.T) {
	t.Parallel()
	seed, err := os.ReadFile("testdata/v0.7.0/seed.json") // examples/identity/seed.json of the tag, whole
	if err != nil {
		t.Fatal(err)
	}
	var old, ours *asker
	old = newAsker(t, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(seed)), "["), "]"), webClient)
	ours = newAsker(t, tableOf("note", "", allowWhoMade), webClient)

	ops, err := z0.Operations(append(ours.m.Resources(), mail.Mail{}))
	if err != nil {
		t.Fatal(err)
	}
	var qs []question
	for _, o := range ops {
		q := question{resource: o.Resource, op: o.Op}
		if ours.records[o.Resource] == nil || o.Op == "" || o.Op == z0.OpRestore || o.Op == z0.OpErase {
			continue
		}
		if !slices.Contains([]string{"get", "list", "create", "update", "patch", "delete"}, o.Name) {
			q.action = o.Name
		}
		qs = append(qs, q)
	}
	if len(qs) < 70 {
		t.Fatalf("%d questions: %v", len(qs), qs)
	}
	who := []z0.Principal{{}, {Actor: "the flow", Kind: z0.KindService}}
	for _, actor := range []string{annID, bobID, ownerID} {
		for _, kind := range []z0.Kind{z0.KindPerson, z0.KindAgent, z0.KindService} {
			for _, via := range []string{"", "assistant"} {
				for _, token := range []string{"access", "session", "key", "oauth"} {
					for _, age := range []time.Duration{0, 8 * time.Minute, time.Hour} {
						claims := map[string]any{"token_kind": token}
						if token != "key" {
							claims["auth_time"], claims["amr"] = time.Now().Add(-age).Unix(), []string{"pwd", "otp", "mfa"}
						} else if age != 0 {
							continue
						}
						who = append(who, z0.Principal{Actor: actor, Via: via, Kind: kind, Claims: claims})
					}
				}
			}
		}
	}

	var mu sync.Mutex
	let := map[string]int{} // by resource, what the module's tables let through
	// both asks the two applications and holds the module's to the example's
	both := func(q question, by string, ask func(*asker) string) {
		was, now := ask(old), ask(ours)
		mu.Lock()
		defer mu.Unlock()
		if now == letIn {
			let[q.resource]++
		}
		for _, says := range []string{was, now} {
			if strings.HasPrefix(says, "no answer") {
				t.Errorf("%+v by %s: %s", q, by, says)
			}
		}
		mails := q.resource == "mail" && q.op == z0.OpCreate && strings.HasPrefix(by, "the module ")
		if was == refused && now != refused && !mails {
			t.Errorf("%+v by %s: the example refused it, and with the module's table it is %s", q, by, now)
		}
		if mails && now != letIn {
			t.Errorf("%s writes a mail: %s", by, now)
		}
	}
	work := make(chan func())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for f := range work {
				f()
			}
		})
	}
	for _, q := range qs {
		for _, p := range who {
			work <- func() { both(q, fmt.Sprintf("%+v", p), func(a *asker) string { return a.asked(q, p) }) }
		}
		if q.op == z0.OpGet || q.op == z0.OpList { // the reads of a module's own Do are no question to the rows
			continue
		}
		for handler := range ours.handles {
			for _, p := range []*z0.Principal{nil, {Actor: annID, Kind: z0.KindPerson}, {Actor: bobID, Kind: z0.KindPerson}, {Actor: ownerID, Kind: z0.KindPerson}, {Actor: annID, Kind: z0.KindAgent, Via: "assistant"}} {
				by := "the module " + handler
				if p != nil {
					by += fmt.Sprintf(" for %+v", *p)
				}
				work <- func() { both(q, by, func(a *asker) string { return a.tried(q, handler, p) }) }
			}
		}
	}
	close(work)
	wg.Wait()
	// else the comparison says nothing. The secret of a client is nobody's; the clients and the signing keys are the module's alone, whose own creates the
	// Hook takes only as the start and a registration make them: that start is the proof of those two rows (the record of the seed, the first key).
	for resource := range ours.records {
		if nobody := slices.Contains([]string{"oauth_client", "oauth_client_secret", "signing_key"}, resource); nobody != (let[resource] == 0) {
			t.Errorf("the table of %s let %d requests through", resource, let[resource])
		}
	}
	t.Logf("%d questions by %d callers; let through: %v", len(qs), len(who), let)
}

// The program of an application of v0.7.0 starts as it is: its tables of the module's resources take the place of the module's, and the rows it added to the
// table of invitation stand beside the module's.
func TestTheSeedOfV070Starts(t *testing.T) {
	t.Parallel()
	seed, err := os.ReadFile("testdata/v0.7.0/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := freshApp(t, true, []string{strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(seed)), "["), "]")})
	for resource, row := range map[string]string{"user": "owners-read-users", "api_key": "own-change", "mail": "identity-creates-mail", "oauth_grant": "own-grants", "invitation": "owners-invite", "session": "issue"} {
		if n := r.count(t, `SELECT count(*) FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id WHERE d.resource = '`+resource+`' AND v."table"->'rows' @> '[{"key":"`+row+`"}]'`); n != 1 {
			t.Errorf("the row %s of %s is not in force", row, resource)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'user'`); n != 1 {
		t.Errorf("%d versions of the table of user, want the application's alone", n)
	}
}

// The module is added to an application that runs without it: the next start puts its tables, and the mail plugin's, in force, and people sign up.
func TestTheModulesAreAddedToAnApplicationThatRuns(t *testing.T) {
	t.Parallel()
	pool := identity.NewDB(t, nil, notesDDL)
	seed := z0.WithSeed([]byte("[" + tableOf("note", "", allowWhoMade) + "]"))
	before, err := z0.New([]z0.Interface{Note{}}, seed, z0.WithPool(pool), z0.WithAuth(resource, withOwner(verify), "https://idp.example"))
	if err != nil {
		t.Fatal(err)
	}
	before.Close()
	id, err := identity.New(t.Context(), nil, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, id.Close)
	mails := make(inbox, 20)
	_, mailPlugin := mail.New(mails.send)
	app, err := identity.NewApp([]z0.Interface{Note{}}, id.Plugin(), mailPlugin, seed, z0.WithPool(pool), z0.WithAuth(resource, id.Verify, id.Issuer()))
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, app.Close)
	r := &tokRig{pool: pool, m: id, app: app, srv: httptest.NewServer(app)}
	identity.AtEnd(t, r.srv.Close)
	ch, code := r.signup(t, mails, "ann@example.com", "correct horse battery")
	c, out := r.prove(t, ch, "ann@example.com", "verify", code, "")
	if c != 200 {
		t.Fatalf("the code of the mail: %d %v", c, out)
	}
	r.call(t, "POST", "/notes", s(out, "access_token"), `{"name":"milk"}`, 201, "")
}
