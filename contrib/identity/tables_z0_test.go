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
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

// The tests of an application that lists the module and gives no table of its resources: the ones the module brings (tables.go) are in force. Every other
// test of the package runs on tables of the test's (testdata/tables.json), which take their place.

const (
	allowWhoMade = `{"key":"own","when":{"any":[{"field":"$request.action","eq":"create"},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	webClientID  = "web"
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

// appOfOwner is the owner through an application they consented to, with a token of the scope that makes keys.
func appOfOwner() z0.Principal {
	return z0.Principal{Actor: ownerID, Kind: z0.KindPerson, Via: "web", Scopes: []string{"api_keys:create"}, CheckScopes: true,
		Claims: map[string]any{"token_kind": "access", "token_id": annID, "client_id": "web", "auth_time": time.Now().Unix(), "amr": []string{"pwd"}}}
}

// freshApp is openApp on a new database.
func freshApp(t *testing.T, provider bool, entries []string, more ...z0.Option) (*tokRig, inbox) {
	t.Helper()
	return openApp(t, identity.NewDB(t, nil, notesDDL), provider, entries, more...)
}

// openApp is an application on pool that lists the module and the mail plugin, a line for each: no pool, no scopes and no table for either. entries are its
// tables. A module with an issuer and a web client when provider.
func openApp(t *testing.T, pool *pgxpool.Pool, provider bool, entries []string, more ...z0.Option) (*tokRig, inbox) {
	t.Helper()
	r, mails := startApp(t, pool, provider, entries, more...)
	if provider {
		r.signupClient = webClientID
		if err := r.m.PutClient(identity.ClientSpec{ID: webClientID, Name: "Web", RedirectURIs: []string{"https://web.example.com/cb"}, Scopes: []string{"openid", "notes:read"}, Ceiling: "person", Signup: "open"}); err != nil {
			t.Fatal(err)
		}
	}
	return r, mails
}

func startApp(t *testing.T, pool *pgxpool.Pool, provider bool, entries []string, more ...z0.Option) (*tokRig, inbox) {
	t.Helper()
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
		p, ok := ways()[tok]
		if tok == "owner-app" {
			p, ok = appOfOwner(), true
		}
		if p.Audience = []string{resource}; ok {
			return p, nil
		}
		return id.Verify(ctx, tok)
	}
	opts := []z0.Option{id.Plugin(), mailPlugin, z0.WithAuth(resource, withOwner(verify), id.Issuer()), platformtest.Fixture([]byte("[" + strings.Join(entries, ",") + "]")), z0.WithPool(pool)}
	app, err := identity.NewApp([]z0.Interface{Note{}}, append(opts, more...)...)
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, app.Close)
	r := &tokRig{pool: pool, m: id, app: app, srv: httptest.NewServer(app)}
	identity.AtEnd(t, r.srv.Close)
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
	seed := platformtest.Fixture([]byte("[" + tableOf("note", "", allowWhoMade) + "]"))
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
	r.sql(t, `UPDATE token SET whole = NULL, scopes = ''`)
	r.call(t, "POST", "/notes", s(tk, "access_token"), `{"name":"milk"}`, 201, "")
	c, out, _ := r.do(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(tk, "refresh_token"))
	if c != 200 {
		t.Fatalf("the refresh: %d %v", c, out)
	}
	r.call(t, "GET", "/notes", s(out, "access_token"), "", 200, "")
	r.sql(t, `UPDATE token SET whole = NULL, scopes = 'notes:list'`) // the control: a list that is narrower is held to
	r.call(t, "POST", "/notes", s(out, "access_token"), `{"name":"bread"}`, 403, "insufficient_scope")
}

// handled waits until every event of an invitation has been delivered to the handler of the module.
func (r *tokRig) handled(t *testing.T) {
	t.Helper()
	const open = `SELECT count(*) FROM z0_outbox WHERE handler = 'identity' AND resource = 'invitation' AND status NOT IN ('delivered', 'discarded')`
	for end := time.Now().Add(pgtest.Patience); r.count(t, open) > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			var why string
			_ = r.pool.QueryRow(t.Context(), `SELECT string_agg(status || ' ' || coalesce(last_error, ''), '; ') FROM z0_outbox WHERE handler = 'identity'`).Scan(&why)
			t.Fatalf("the event of an invitation is not delivered: %s", why)
		}
	}
}

// The owner reads the accounts and the invitations, by a program of theirs too, and invites in person alone. With nothing said by the application the module mails
// the invitation, once; whoever opens it comes in, and the run of the flow, which waits, ends with it.
func TestAnInvitationWithTheModulesTables(t *testing.T) {
	t.Parallel()
	r, mails := freshApp(t, true, []string{tableOf("note", "", allowWhoMade)})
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
	m := mails.next(t)
	if m.Purpose != identity.PurposeInvite || m.RecordID != s(out, "id") || m.To != "new@example.com" || len(m.Code) != 43 {
		t.Fatalf("the mail of the invitation: %+v", m)
	}
	r.call(t, "POST", "/auth/invitations/accept", "", `{"token":"`+m.Code+`","password":"correct horse battery"}`, 204, "")
	r.call(t, "POST", "/auth/login", "", `{"email":"new@example.com","password":"correct horse battery"}`, 200, "")
	for end := time.Now().Add(pgtest.Patience); r.count(t, `SELECT count(*) FROM flow_runs WHERE status = 'completed'`) != 1; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the run of the flow did not end with the invitation")
		}
	}
	r.handled(t)
	if n := r.count(t, `SELECT count(*) FROM mails WHERE purpose = 'invite'`); n != 1 || r.count(t, `SELECT count(*) FROM flow_runs`) != 1 {
		t.Errorf("%d mails of one invitation", n)
	}
}

// The outbox delivers an event at least once: however often the event of an invitation comes, and two at once, one mail goes out. An invitation that was taken back
// or deleted before its event is not sent.
func TestAnInvitationIsMailedOnceHoweverOftenItsEventComes(t *testing.T) {
	t.Parallel()
	r, mails := freshApp(t, true, nil)
	add := func(status, deleted string) (id string) { // by SQL: the event of a create would send it
		t.Helper()
		if err := r.pool.QueryRow(t.Context(), `INSERT INTO invitations (id, version, created_at, updated_at, email, status, expires_at, deleted_at)
			VALUES (gen_random_uuid(), 1, now(), now(), 'new@example.com', $1, now() + interval '1 day', `+deleted+`) RETURNING id::text`, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ctx := r.app.Context(t.Context())
	id := add("pending", "NULL")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := r.m.SendInvitation(ctx, id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, over := range []string{id, add("revoked", "NULL"), add("pending", "now()"), "00000000-0000-4000-8000-0000000000ff"} {
		if err := r.m.SendInvitation(ctx, over); err != nil {
			t.Error(err)
		}
	}
	if m := mails.next(t); m.RecordID != id {
		t.Errorf("the mail: %+v", m)
	}
	if n := r.count(t, `SELECT count(*) FROM mails`); n != 1 {
		t.Errorf("%d mails, want one", n)
	}
	// a refusal of the rows is said and not tried again; what the rows did not refuse is the outbox's to try again
	setTable(t, r.srv.URL, "invitation", rowsTable(""))
	id = add("pending", "NULL")
	if err := r.m.SendInvitation(ctx, id); err != nil {
		t.Errorf("under a table that lets the module send nothing: %v, want it said and done with", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := r.m.SendInvitation(gone, id); err == nil {
		t.Error("an error that is no refusal is swallowed")
	}
	if n := r.count(t, `SELECT count(*) FROM mails`); n != 1 {
		t.Errorf("%d mails, want still one", n)
	}
}

// Memo is a resource the application has from a later release on.
type Memo struct{ z0.Schema }

func (Memo) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }

// Who was signed in when the application had no memo has the memos at once, as the rows say, and after a refresh too.
func TestALoginMeetsANewResourceAtOnce(t *testing.T) {
	t.Parallel()
	entries := []string{tableOf("note", "", allowWhoMade)}
	pool := identity.NewDB(t, nil, notesDDL, strings.ReplaceAll(notesDDL, "TABLE notes", "TABLE memos"))
	before, _ := openApp(t, pool, false, entries)
	_, tk := before.user(t, "ann@example.com")
	_, memos := z0.WithPlugin(z0.Plugin{Name: "memos", Schemas: []z0.Interface{Memo{}}, Rules: platform.Of([]byte("[" + tableOf("memo", "", allowWhoMade) + "]"))})
	r, _ := openApp(t, pool, false, entries, memos)
	r.call(t, "GET", "/notes", s(tk, "access_token"), "", 200, "")
	r.call(t, "GET", "/memos", s(tk, "access_token"), "", 200, "")
	tk = r.call(t, "POST", "/auth/token", "", "grant_type=refresh_token&refresh_token="+s(tk, "refresh_token"), 200, "")
	r.call(t, "GET", "/memos", s(tk, "access_token"), "", 200, "")
}

// A client that makes itself known may name the whole of scopes_supported, and holds what it named; one that names none holds all of it (docs/identity.md, "Scopes in
// a row"), the scope that makes keys among them. Its token makes no key all the same: the rows and the module want the person's own login.
func TestAClientMadeByItselfHoldsWhatItNamedAndMakesNoKey(t *testing.T) {
	t.Parallel()
	r, _ := freshApp(t, true, []string{identity.ShippedWith("oauth_client", visitorRow)})
	r.m.SetRegistration(true, 100, 100)
	w := httptest.NewRecorder()
	r.app.ServeHTTP(w, httptest.NewRequest("GET", resource+"/.well-known/openid-configuration", nil))
	var doc struct {
		Scopes []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	slices.Sort(doc.Scopes)
	all := strings.Join(doc.Scopes, " ")
	if len(all) <= 2000 || !slices.Contains(doc.Scopes, "api_keys:create") {
		t.Fatalf("%d bytes of scopes: %s", len(all), all)
	}
	for named, want := range map[string]string{"": all, `,"scope":"` + all + `"`: all, `,"scope":"notes:list unknown:scope"`: "notes:list"} {
		c, out, _ := r.do(t, "POST", "/register", "", `{"redirect_uris":["https://app.example.com/cb"],"client_name":"Notes","grant_types":["authorization_code","refresh_token"]`+named+`}`)
		if c != 201 {
			t.Fatalf("%.60s: %d %v", named, c, out)
		}
		var stored string
		if err := r.pool.QueryRow(t.Context(), `SELECT allowed_scopes FROM oauth_clients WHERE client_id = $1`, s(out, "client_id")).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		for _, got := range []string{stored, s(out, "scope")} {
			held := strings.Fields(got)
			slices.Sort(held)
			if strings.Join(held, " ") != want {
				t.Errorf("%.60s: the client holds %.200s, want %.200s", named, got, want)
			}
		}
	}
	if c, _, _ := r.do(t, "POST", "/register", "", `{"redirect_uris":["https://app.example.com/cb"],"client_name":"Notes","scope":"`+strings.Repeat("notes:list ", 700)+`"}`); c != 400 {
		t.Errorf("a list longer than any there is: %d, want 400", c)
	}
	r.call(t, "POST", "/api_keys", "owner-app", `{"name":"k","kind":"agent","scopes":"notes:list","audience":"`+resource+`"}`, 403, "forbidden")
}

// With no pool the module has no database until an application opens: it says so, and denies nobody by it.
func TestAModuleThatNoApplicationHasOpened(t *testing.T) {
	t.Parallel()
	id, err := identity.New(t.Context(), nil, identity.Config{Prefix: "/auth", Resource: resource, Issuer: resource})
	if err != nil {
		t.Fatal(err)
	}
	linked := id.Linked(func(context.Context, string) (z0.Principal, error) {
		return z0.Principal{Claims: map[string]any{"iss": "https://idp.example.com", "sub": "x", "iat": time.Now().Unix()}}, nil
	})
	for name, verify := range map[string]z0.Verifier{"Verify": id.Verify, "the session of a page": id.Session().Verify, "Linked": linked} {
		prefix := map[bool]string{true: "z0bs_", false: "z0at_"}[name == "the session of a page"]
		_, err := verify(t.Context(), prefix+strings.Repeat("A", 43))
		if err == nil || errors.Is(err, z0.ErrInvalidToken) || !strings.Contains(err.Error(), "the application has not opened yet") {
			t.Errorf("%s: %v", name, err)
		}
	}
	id.Close()
}

// The provider is added without a client. The owner makes one in person,
// as in docs/identity.md, and puts the flow in force. Then people sign up.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestThePagesAreAddedToAnApplicationThatRuns(t *testing.T) {
	doc, err := os.ReadFile("../../docs/identity.md")
	if err != nil {
		t.Skipf("the page is not here (the module outside its repository): %v", err)
	}
	_, rest, _ := strings.Cut(string(doc), "**The pages, added to an application that runs already.**")
	blocks := strings.Split(rest, "```json\n")
	if len(blocks) < 2 {
		t.Fatal("the page has no client")
	}
	client, _, _ := strings.Cut(blocks[1], "```")

	pool := identity.NewDB(t, nil, notesDDL)
	seed := tableOf("note", "", allowWhoMade)
	before, err := z0.New([]z0.Interface{Note{}}, platformtest.Fixture([]byte("["+seed+"]")), z0.WithPool(pool), z0.WithAuth(resource, withOwner(verify), "https://idp.example"))
	if err != nil {
		t.Fatal(err)
	}
	before.Close()
	t.Setenv("Z0_OWNER", "owner@example.com") //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	r, mails := startApp(t, pool, true, []string{seed})
	signup := `{"client_id":"web","email":"ann@example.com","password":"correct horse battery"}`
	r.call(t, "POST", "/auth/signup", "", signup, 404, "")
	ch, code := r.ask(t, mails, "owner@example.com", "reset")
	c, out := r.prove(t, ch, "owner@example.com", "reset", code, "correct horse battery")
	if c != 200 {
		t.Fatalf("the owner's way in: %d %v", c, out)
	}
	owner := s(out, "access_token")
	out = r.call(t, "POST", "/oauth_clients", owner, client, 201, "")
	signup = strings.Replace(signup, `"web"`, `"`+s(out, "client_id")+`"`, 1)
	if s(out, "client_id") == "" || out["signup_mode"] != "open" {
		t.Fatalf("the client: %v", out)
	}
	c, out, _ = r.do(t, "POST", "/auth/signup", "", signup)
	if c != 202 {
		t.Fatalf("ann signs up through the client: %d %v", c, out)
	}
	m := mails.next(t)
	for m.Purpose != identity.PurposeVerify { // the notice of the owner's password
		m = mails.next(t)
	}
	if c, out = r.prove(t, s(out, "challenge"), "ann@example.com", "verify", m.Code, ""); c != 200 {
		t.Fatalf("ann's code: %d %v", c, out)
	}
	ann := s(out, "access_token")
	r.call(t, "POST", "/notes", ann, `{"name":"milk"}`, 201, "")
	r.call(t, "POST", "/oauth_clients", ann, client, 403, "")

	flow := r.call(t, "GET", "/flows?name=identity_invitation", owner, "", 200, "")["items"].([]any)[0].(map[string]any)
	if flow["active_version_id"] != nil {
		t.Fatalf("the flow is in force: %v", flow)
	}
	path := "/flows/" + s(flow, "id")
	version := r.call(t, "GET", "/flow_versions?flow_id="+s(flow, "id"), owner, "", 200, "")["items"].([]any)[0].(map[string]any)
	if c, out, _ := r.do(t, "POST", path+"/activate", owner, `{"active_version_id":"`+s(version, "id")+`"}`, "If-Match", r.etagOf(t, path, owner)); c != 200 {
		t.Fatalf("the owner puts the flow in force: %d %v", c, out)
	}
	r.call(t, "POST", "/invitations", owner, `{"email":"new@example.com"}`, 201, "")
	for m = mails.next(t); m.Purpose != identity.PurposeInvite; {
		m = mails.next(t)
	}
	if m.To != "new@example.com" {
		t.Errorf("the mail of the invitation: %+v", m)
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
// program, as themselves and for somebody. What is wider is said: a module of the program writes a mail, and an owner reads the clients and, in person, says who
// may join through one (TestAnOwnerSaysWhoMayJoin has what of it).
func TestTheModulesTablesRefuseWhatTheExampleRefused(t *testing.T) {
	t.Parallel()
	seed, err := os.ReadFile("testdata/v0.7.0/seed.json") // examples/identity/seed.json of the tag, whole
	if err != nil {
		t.Fatal(err)
	}
	var old, ours *asker
	old = newAsker(t, previousTables(t, seed))
	ours = newAsker(t, tableOf("note", "", allowWhoMade))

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
	both := func(q question, by string, wider bool, ask func(*asker) string) {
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
		if was == refused && now != refused && !mails && !wider {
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
			fresh, _ := p.Claims["auth_time"].(int64)
			clients := q.resource == "oauth_client" && p.Actor == ownerID &&
				(q.op == z0.OpGet || q.op == z0.OpList || (q.op == z0.OpCreate || q.op == z0.OpPatch) && p.Kind == z0.KindPerson && p.Via == "" && time.Since(time.Unix(fresh, 0)) < 5*time.Minute)
			work <- func() { both(q, fmt.Sprintf("%+v", p), clients, func(a *asker) string { return a.asked(q, p) }) }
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
				work <- func() { both(q, by, false, func(a *asker) string { return a.tried(q, handler, p) }) }
			}
		}
	}
	close(work)
	wg.Wait()
	// else the comparison says nothing. The secret of a client is nobody's; the signing keys are the module's alone, whose own create the
	// Hook takes only as the start makes it: that start is the proof of the row (the first key).
	for resource := range ours.records {
		if nobody := slices.Contains([]string{"oauth_client_secret", "signing_key"}, resource); nobody != (let[resource] == 0) {
			t.Errorf("the table of %s let %d requests through", resource, let[resource])
		}
	}
	t.Logf("%d questions by %d callers; let through: %v", len(qs), len(who), let)
}

// The rows where the module's tables are narrower than the example's were: an application that acts for a person renames or ends none of their keys and withdraws
// none of their consents, nor does a run of a flow, whose token is no sign-in; and the module ends a consent as itself, or one that a new password or a reset has
// ended already, and none for somebody else. The person does all of it in person.
func TestTheRowsThatAreNarrowerThanTheExamples(t *testing.T) {
	t.Parallel()
	a := newAsker(t, tableOf("note", "", allowWhoMade))
	login := map[string]any{"token_kind": "access", "auth_time": time.Now().Unix(), "amr": []string{"pwd"}}
	for who, c := range map[string]struct {
		p    z0.Principal
		want string
	}{
		"ann in person":                {z0.Principal{Actor: annID, Kind: z0.KindPerson, Claims: login}, letIn},
		"an application of ann's":      {z0.Principal{Actor: annID, Kind: z0.KindPerson, Via: "web", Claims: login}, refused},
		"a token of ann's of no login": {z0.Principal{Actor: annID, Kind: z0.KindPerson, Claims: map[string]any{"token_kind": "run"}}, refused},
		"a key of ann's":               {z0.Principal{Actor: annID, Kind: z0.KindAgent, Claims: map[string]any{"token_kind": "key"}}, refused},
		"bob in person":                {z0.Principal{Actor: bobID, Kind: z0.KindPerson, Claims: login}, refused},
		"the owner in person":          {z0.Principal{Actor: ownerID, Kind: z0.KindPerson, Claims: login}, refused},
	} {
		for _, q := range []question{{resource: "api_key", op: z0.OpUpdate}, {resource: "api_key", op: z0.OpPatch}, {resource: "api_key", op: z0.OpDelete}, {resource: "oauth_grant", op: z0.OpDelete}} {
			if got := a.asked(q, c.p); got != c.want {
				t.Errorf("%s of %s by %s: %s, want %s", q.op, q.resource, who, got, c.want)
			}
		}
	}
	end := question{resource: "oauth_grant", op: z0.OpDelete}
	for who, p := range map[string]*z0.Principal{"bob": {Actor: bobID, Kind: z0.KindPerson}, "the owner": {Actor: ownerID, Kind: z0.KindPerson}, "an agent of ann's": {Actor: annID, Kind: z0.KindAgent, Via: "assistant"}} {
		if got := a.tried(end, "identity", p); got != refused {
			t.Errorf("the module ends ann's live consent for %s: %s", who, got)
		}
	}
	for who, p := range map[string]*z0.Principal{"itself": nil, "ann": {Actor: annID, Kind: z0.KindPerson}} {
		if got := a.tried(end, "identity", p); got != letIn {
			t.Errorf("the module ends ann's consent for %s: %s", who, got)
		}
	}
	for who, p := range map[string]z0.Principal{"the owner in person": {Actor: ownerID, Kind: z0.KindPerson, Claims: login}, "the flow": {Actor: "the flow", Kind: z0.KindService}} { // the module sends an invitation, and nobody by hand
		if got := a.asked(question{"invitation", "send", z0.OpPatch}, p); got != refused {
			t.Errorf("%s sends an invitation: %s", who, got)
		}
	}
	a.sql(t, `UPDATE users SET factors_reset_at = now() WHERE id = $1`, annID)
	if got := a.tried(end, "identity", &z0.Principal{Actor: ownerID, Kind: z0.KindPerson}); got != letIn {
		t.Errorf("the module ends what a reset of the factors has ended, for the owner who did it: %s", got)
	}
	// the erase is asked by core's hourly pass alone, so what the row reads is held here and what the input counts by TestTheConsentsInputHoldsARowAConsentStandsOn
	var rows string
	if err := a.pool.QueryRow(t.Context(), `SELECT v."table"::text FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id WHERE d.resource = 'client_metadata'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	var table struct {
		Rows []struct {
			Key  string
			When struct{ All []map[string]any }
		}
	}
	if err := json.Unmarshal([]byte(rows), &table); err != nil {
		t.Fatal(err)
	}
	held := false
	for _, r := range table.Rows {
		for _, c := range r.When.All {
			held = held || r.Key == "identity-erases-documents" && c["field"] == "$input.consents" && fmt.Sprint(c["eq"]) == "0"
		}
	}
	if !held {
		t.Errorf("a document a consent stands on may be erased: %s", rows)
	}
}

// previousTables reads the old example for comparison with the tables of today.
// Keep the invitation rows beside the module's own rows, and omit the client record.
func previousTables(t *testing.T, seed []byte) string {
	t.Helper()
	var entries []map[string]any
	if err := json.Unmarshal(seed, &entries); err != nil {
		t.Fatal(err)
	}
	var tables []string
	for _, e := range entries {
		if e["record"] != nil {
			continue
		}
		if e["resource"] == "invitation" {
			rows := jsonOfAny(e["table"].(map[string]any)["rows"])
			tables = append(tables, identity.ShippedWith("invitation", rows[1:len(rows)-1]))
		} else {
			tables = append(tables, jsonOfAny(e))
		}
	}
	return strings.Join(tables, ",")
}

// The tables of a database of v0.7.0 still load and keep their rows.
func TestTheSeedOfV070Starts(t *testing.T) {
	t.Parallel()
	seed, err := os.ReadFile("testdata/v0.7.0/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := freshApp(t, true, []string{previousTables(t, seed)})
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
	seed := platformtest.Fixture([]byte("[" + tableOf("note", "", allowWhoMade) + "]"))
	before, err := z0.New([]z0.Interface{Note{}}, seed, z0.WithPool(pool), z0.WithAuth(resource, withOwner(verify), "https://idp.example"))
	if err != nil {
		t.Fatal(err)
	}
	before.Close()
	r, mails := openApp(t, pool, false, []string{tableOf("note", "", allowWhoMade)})
	ch, code := r.signup(t, mails, "ann@example.com", "correct horse battery")
	c, out := r.prove(t, ch, "ann@example.com", "verify", code, "")
	if c != 200 {
		t.Fatalf("the code of the mail: %d %v", c, out)
	}
	r.call(t, "POST", "/notes", s(out, "access_token"), `{"name":"milk"}`, 201, "")
}
