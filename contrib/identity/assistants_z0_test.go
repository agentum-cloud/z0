// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/contrib/identity"
)

type observedBearer struct {
	bearer
	status atomic.Int32
}

func (b *observedBearer) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := b.bearer.RoundTrip(req)
	if res != nil && req.Method == http.MethodPost {
		b.status.Store(int32(res.StatusCode))
	}
	return res, err
}

// One server, two people and two live connections each.
func TestTwoUsersTwoAssistants(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := t.Context()
	setTable(t, r.srv.URL, "note", rowsTable("",
		`{"key":"add","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}`,
		`{"key":"mine","when":{"all":[{"field":"$request.action","in":["list","get"]},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`))
	type connection struct {
		label, user, keyID, login, secret string
		session                           *mcp.ClientSession
		transport                         *observedBearer
	}
	var all []connection
	for _, u := range []string{"ann", "bob"} {
		uid, tk := r.user(t, u+"@example.com")
		for _, assistant := range []string{"one", "two"} {
			scope := "notes:read notes:list notes:create"
			if u == "bob" && assistant == "two" {
				scope = "notes:read notes:list"
			}
			login := s(tk, "access_token")
			k := r.mint(t, login, `{"name":"`+assistant+`","kind":"agent","scopes":"`+scope+`","audience":"`+resource+`/mcp"}`, 201)
			secret := s(k, "key")
			transport := &observedBearer{bearer: bearer{secret}}
			cs, err := mcp.NewClient(&mcp.Implementation{Name: assistant, Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: transport}}, nil)
			if err != nil {
				t.Fatalf("connect %s/%s failed", u, assistant)
			}
			t.Cleanup(func() { _ = cs.Close() })
			all = append(all, connection{u + "-" + assistant, uid, s(k, "id"), login, secret, cs, transport})
		}
	}
	call := func(c connection, tool string, in map[string]any) (string, bool) {
		t.Helper()
		result, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in})
		if err != nil || len(result.Content) == 0 {
			t.Fatalf("%s %s transport failure", c.label, tool)
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	for i, c := range all {
		args := map[string]any{"href": "/notes", "control": "create", "input": map[string]any{"name": c.label}}
		if i == 3 {
			c.transport.status.Store(0)
			_, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: "run", Arguments: args})
			if err == nil || c.transport.status.Load() != 403 || !strings.Contains(err.Error(), "insufficient_scope") {
				t.Fatal("expected insufficient scope, HTTP 403")
			}
			t.Log(c.label, "create, HTTP 403 insufficient_scope")
			continue
		}
		body, bad := call(c, "run", args)
		var out struct{ Status int }
		_ = json.Unmarshal([]byte(body), &out)
		t.Logf("%s create, HTTP %d, tool error %v", c.label, out.Status, bad)
		if bad || out.Status != 201 {
			t.Fatalf("create failed for %s", c.label)
		}
		var matches bool
		err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notes WHERE name=$1 AND created_by=$2 AND created_kind='agent' AND created_via=$3)`, c.label, c.user, c.keyID).Scan(&matches)
		if err != nil || !matches {
			t.Fatal("wrong attribution for " + c.label)
		}
	}
	if r.count(t, "SELECT count(*) FROM notes") != 3 {
		t.Fatal("expected 3 notes")
	}
	list := func(c connection) {
		t.Helper()
		body, bad := call(c, "open", map[string]any{"href": "/notes"})
		if bad || !strings.Contains(body, `"status":200`) {
			t.Fatal("list refused for " + c.label)
		}
		for i, d := range all {
			if strings.Contains(body, `"name":"`+d.label+`"`) != (d.user == c.user && i < 3) {
				t.Fatalf("wrong visibility for %s on %s", c.label, d.label)
			}
		}
	}
	for _, c := range all {
		for _, d := range all[:3] {
			var id string
			if err := r.pool.QueryRow(ctx, "SELECT id FROM notes WHERE name=$1", d.label).Scan(&id); err != nil {
				t.Fatal(err)
			}
			body, bad := call(c, "open", map[string]any{"href": "/notes/" + id})
			if (c.user == d.user) != (!bad && strings.Contains(body, d.label)) || c.user != d.user && !strings.Contains(body, `"status":404`) {
				t.Fatalf("direct lookup %s by %s", d.label, c.label)
			}
		}
		list(c)
	}
	t.Log("all four lists match their users, all three writes carry the user and key IDs")
	c := all[0]
	path := "/api_keys/" + c.keyID
	_, _, h := r.do(t, "GET", path, c.login, "")
	race := make(chan error, 1)
	go func() {
		_, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/notes"}})
		race <- err
	}()
	if code, _, _ := r.do(t, "DELETE", path, c.login, "", "If-Match", h.Get("ETag")); code != 204 {
		t.Fatalf("delete %d", code)
	}
	raced := <-race
	if raced != nil && c.transport.status.Load() != 401 {
		t.Fatalf("racing call: HTTP %d, %v", c.transport.status.Load(), raced)
	}
	if code, _, _ := r.do(t, "GET", "/mcp", c.secret, ""); code != 401 {
		t.Fatalf("revoked key got %d", code)
	}
	if raced == nil { // a racing call that got the 401 has closed the client already: it sends nothing more
		c.transport.status.Store(0)
		if _, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/notes"}}); err == nil || c.transport.status.Load() != 401 {
			t.Fatalf("revoked client: HTTP %d, %v", c.transport.status.Load(), err)
		}
	}
	for _, c := range all[1:] {
		list(c)
	}
	t.Log("one revoked, other three retain their original views")
}

// Each installation has a fresh browser and verifier. Keep the MCP transports
// open across withdrawal to catch authentication cached at initialize.
func TestSharedAssistantConsent(t *testing.T) {
	t.Parallel()
	p := newPagesRig(t, rigSpec{})
	narrow(t, p.srv.URL, grantsTable)
	ann, tk := p.user(t, "ann@example.com")
	bob, _ := p.user(t, "bob@example.com")
	const back = "http://127.0.0.1:8765/callback"
	makeClient := func(name string) string {
		id, _, err := identity.AddClient(t.Context(), p.pool, identity.ClientSpec{Name: name, RedirectURIs: []string{back}, Scopes: []string{"notes:read", "notes:list", "offline_access"}, Ceiling: "agent"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	client, other := makeClient("Shared"), makeClient("Separate")
	type installation struct {
		b                  *tab
		token, refresh, id string
		cs                 *mcp.ClientSession
		tr                 *observedBearer
	}
	issue := func(user, id, scope, aud string, again, deny bool) installation {
		t.Helper()
		b := p.tab()
		verifier := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("v", 32) + user + scope))
		sum := sha256.Sum256([]byte(verifier))
		q := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {back}, "scope": {scope + " offline_access"}, "resource": {aud}, "state": {"xyz"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
		a := b.signs(t, b.open(t, "/authorize?"+q.Encode()), user+"@example.com")
		request := mustQuery(t, a.to, "request")
		page := b.open(t, a.to)
		if strings.Contains(page.body, "Already granted") != again || again && (!strings.Contains(page.body, "Adding") || !strings.Contains(page.body, "all sessions")) {
			t.Error("wrong consent comparison for", user, scope)
		}
		if deny {
			no := b.form(t, "/consent", url.Values{"request": {request}, "decision": {"deny"}, "mark": {one(t, consentMark, page.body)}})
			if !strings.Contains(no.to, "access_denied") {
				t.Fatalf("decline %d", no.code)
			}
			return installation{}
		}
		code := codeAt(b.saysYes(t, page, request), back)
		form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {back}, "client_id": {id}, "resource": {aud}, "code_verifier": {verifier}}
		ans := b.send(t, "POST", "/token", "application/x-www-form-urlencoded", form.Encode())
		var tok map[string]any
		if ans.code != 200 || json.Unmarshal([]byte(ans.body), &tok) != nil {
			t.Fatalf("exchange %d", ans.code)
		}
		d := installation{b: b, id: id, token: s(tok, "access_token"), refresh: s(tok, "refresh_token")}
		who, err := p.m.Verify(t.Context(), d.token)
		if err != nil || who.Actor != map[string]string{"ann": ann, "bob": bob}[user] || who.Via != id || who.Kind != "agent" || strings.Join(who.Scopes, " ") != scope+" offline_access" || strings.Join(who.Audience, " ") != aud {
			t.Fatal("wrong principal or scope")
		}
		if aud == resource {
			if st, _, _ := p.do(t, "GET", "/mcp", d.token, ""); st != 401 {
				t.Fatal("API token on MCP", st)
			}
			return d
		}
		d.tr = &observedBearer{bearer: bearer{d.token}}
		d.cs, err = mcp.NewClient(&mcp.Implementation{Name: user, Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: p.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: d.tr}}, nil)
		if err != nil {
			t.Fatal("connect", err)
		}
		t.Cleanup(func() { _ = d.cs.Close() })
		return d
	}
	const aud = resource + "/mcp"
	one := issue("ann", client, "notes:read", aud, false, false)
	issue("ann", client, "notes:list", aud, true, true)
	if p.count(t, "SELECT count(*) FROM oauth_grants WHERE scopes='notes:read offline_access'") != 1 {
		t.Fatal("decline changed the grant")
	}
	all := []installation{one, issue("ann", client, "notes:list", aud, true, false), issue("bob", client, "notes:read", aud, false, false), issue("ann", other, "notes:read", aud, false, false)}
	api := issue("ann", client, "notes:read", resource, false, false)
	var grant, scopes string
	var n int
	if err := p.pool.QueryRow(t.Context(), "SELECT min(id::text),min(scopes),count(*) FROM oauth_grants WHERE actor_id=$1 AND client_id=$2 AND audience=$3 AND deleted_at IS NULL", ann, client, aud).Scan(&grant, &scopes, &n); err != nil || n != 1 || scopes != "notes:list notes:read offline_access" {
		t.Fatal(n, scopes, err)
	}
	k := p.mint(t, s(tk, "access_token"), `{"name":"Only Ann","kind":"agent","scopes":"notes:list","audience":"`+resource+" "+aud+`"}`, 201)
	body := one.b.open(t, "/account").body
	if !strings.Contains(body, "API at <code>"+resource+"</code>") || !strings.Contains(body, "MCP at <code>"+aud+"</code>") {
		t.Error("the two addresses of the key are not identified separately")
	}
	if strings.Count(body, grant) != 1 || !strings.Contains(body, "all sessions") || !strings.Contains(body, "Only Ann") || strings.Contains(body, s(k, "key")) || strings.Contains(all[2].b.open(t, "/account").body, "Only Ann") {
		t.Error("account sharing, key or isolation")
	}
	if a := one.b.form(t, "/account/revoke", url.Values{"id": {grant}}); a.code != 303 {
		t.Fatal(a.code)
	}
	for i, d := range all {
		d.tr.status.Store(0)
		_, err := d.cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "open", Arguments: map[string]any{}})
		if (err != nil) != (i < 2) || (d.tr.status.Load() == 401) != (i < 2) {
			t.Error("open", i, d.tr.status.Load())
		}
		ans := d.b.send(t, "POST", "/token", "application/x-www-form-urlencoded", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {d.refresh}, "client_id": {d.id}}.Encode())
		if (i < 2 && ans.code != 400) || (i >= 2 && ans.code != 200) {
			t.Error("refresh", i, ans.code)
		}
	}
	if _, err := p.m.Verify(t.Context(), api.token); err != nil {
		t.Fatal("different audience lost")
	}
	renewed := issue("ann", client, "notes:read", aud, false, false)
	if st, _, _ := p.do(t, "GET", "/mcp", "", ""); st != 401 {
		t.Fatalf("no consent: %d", st)
	}
	foreign := buildRig(t, rigSpec{edit: func(c *identity.Config) { c.Issuer = "https://elsewhere.example" }})
	if st, _, _ := foreign.do(t, "GET", "/mcp", renewed.token, ""); st != 401 {
		t.Fatalf("wrong issuer: %d", st)
	}
	if a := renewed.b.form(t, "/logout", url.Values{"decision": {"yes"}}); a.code != 200 {
		t.Fatal(a.code)
	}
	if _, err := renewed.cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "open", Arguments: map[string]any{}}); err != nil {
		t.Error("browser logout ended consent", err)
	}
	if _, err := p.m.Verify(t.Context(), one.token); err == nil {
		t.Fatal("old token revived")
	}
}

func TestAssistantKeyAcrossDisableAndDeparture(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	k := o.r.mint(t, o.annTok, `{"name":"Desk","kind":"agent","scopes":"notes:list","audience":"`+resource+`/mcp"}`, 201)
	tr := &observedBearer{bearer: bearer{s(k, "key")}}
	connect := func() *mcp.ClientSession {
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "Desk", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: o.r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: tr}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	cs := connect()
	check := func(live bool) {
		t.Helper()
		tr.status.Store(0)
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/notes"}})
		if live && (err != nil || res.IsError) || !live && (err == nil || tr.status.Load() != 401) {
			t.Errorf("live %t: %v %d", live, err, tr.status.Load())
		}
	}
	check(true)
	for _, op := range []string{"disable", "enable"} {
		if c := o.act(t, o.bobTok, o.ann, op); c != 200 {
			t.Fatal(op, c)
		}
		if op == "enable" {
			cs = connect()
		} // the SDK closes its transport after a 401
		check(op == "enable")
	}
	o.leaving.rows(t, `"delete"`, "")
	if c := o.del(t, o.bobTok, "/api_keys/"+s(k, "id")); c != 204 {
		t.Fatal(c)
	}
	check(false)
}

func TestAccountUsesConfiguredPrefixAndVisibleClients(t *testing.T) {
	t.Parallel()
	const site = "https://shop.example/branch"
	p := newPagesRig(t, rigSpec{edit: func(c *identity.Config) { c.Resource = site }})
	p.user(t, "ann@example.com")
	b := p.signedIn(t, "ann@example.com")
	id, _, err := identity.AddClient(t.Context(), p.pool, identity.ClientSpec{Name: "Private desk", RedirectURIs: []string{"http://127.0.0.1/callback", "http://localhost/callback"}, Scopes: []string{"notes:list"}, Ceiling: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	page := func() string {
		return b.send(t, "GET", "/account", "", "", "Forwarded", "host=other.example", "X-Forwarded-Host", "other.example", "X-Forwarded-Prefix", "/wrong").body
	}
	body := page()
	if !strings.Contains(body, site+"/mcp") || strings.Contains(body, "other.example") || strings.Contains(body, "/wrong") {
		t.Fatal("address does not follow configuration")
	}
	p.sql(t, `INSERT INTO oauth_clients (id,version,created_at,updated_at,client_id,name,redirect_uris,allowed_scopes,kind_ceiling,token_endpoint_auth_method,pkce_required,trusted,source)
 SELECT lpad(n::text,32,'0')::uuid,1,now(),now(),'hidden-'||n,'Hidden','["http://localhost/callback"]','notes:list','agent','none',true,false,'static' FROM generate_series(1,101) n`)
	setTable(t, p.srv.URL, "oauth_client", rowsTable("", moduleDeletesClients, moduleCreatesClients, identityReadsClients, `{"key":"setup","when":{"all":[{"field":"$request.action","in":["list","get"]},{"field":"name","eq":"Private desk"}]},"then":{"effect":"allow"}}`))
	if page := page(); !strings.Contains(page, id) || !strings.Contains(page, "claude mcp add") || !strings.Contains(page, "claude mcp login z0-https-shop-example-branch") || !strings.Contains(page, "codex mcp add z0-https-shop-example-branch --url") || strings.Contains(page, "--oauth-resource") {
		t.Error("missing public commands")
	}
	p.sql(t, "UPDATE oauth_clients SET redirect_uris=redirect_uris || '[\"https://example.com/private\"]'::jsonb WHERE name='Private desk'")
	if strings.Contains(page(), id) {
		t.Error("a mixed set of callbacks offered an assistant command")
	}
	p.sql(t, "UPDATE oauth_clients SET redirect_uris=redirect_uris - 2 WHERE name='Private desk'")
	setTable(t, p.srv.URL, "oauth_client", rowsTable("", moduleDeletesClients, moduleCreatesClients, identityReadsClients, `{"key":"names","when":{"field":"$request.action","in":["list","get"]},"then":{"effect":"allow","fields":["name"]}}`))
	if page := page(); strings.Contains(page, id) || strings.Contains(page, "Private desk") {
		t.Error("the client id was masked")
	}
	setTable(t, p.srv.URL, "oauth_client", rowsTable("", moduleDeletesClients, moduleCreatesClients, identityReadsClients, `{"key":"list","when":{"field":"$request.action","eq":"list"},"then":{"effect":"allow"}}`))
	body = page()
	if strings.Contains(body, id) || strings.Contains(body, "Private desk") || !strings.Contains(body, "No setup instructions are available for this account. Ask an owner.") || strings.Contains(body, "You may not see") {
		t.Error("hidden client or missing guidance")
	}
}

// A new consent can still match a previous exact request. The client, actor
// and kind are the same. Use an independent direct login for the vote.
//
//testhygiene:serial t.Setenv names the owner of the test application
func TestNewConsentCanCiteAnEarlierApproval(t *testing.T) {
	t.Setenv("Z0_OWNER", annMail) //testhygiene:ok the owner is declared by address
	r, mails := freshApp(t, true, nil)
	ch, code := r.ask(t, mails, annMail, "reset")
	if st, _ := r.prove(t, ch, annMail, "reset", code, pw); st != 200 {
		t.Fatal(st)
	}
	token := s(r.call(t, "POST", "/auth/login", "", `{"email":"`+annMail+`","password":"`+pw+`"}`, 200, ""), "access_token")
	const back = "http://127.0.0.1/callback"
	client := s(r.call(t, "POST", "/oauth_clients", token, `{"name":"Desk","redirect_uris":["`+back+`"],"signup_mode":"closed","allowed_scopes":"decisions:list decisions:read decisions:activate approval_requests:list approval_requests:read approval_requests:create decision_versions:read offline_access"}`, 201, ""), "client_id")
	d := s(r.call(t, "POST", "/decisions", token, `{"resource":"note","name":"Notes"}`, 201, ""), "id")
	v := s(r.call(t, "POST", "/decision_versions", token, `{"decision_id":"`+d+`","table":{"template":{"name":"owners"}}}`, 201, ""), "id")
	p := &pagesRig{tokRig: r}
	login := func() (*tab, *mcp.ClientSession, string) {
		t.Helper()
		b := p.tab()
		sum := sha256.Sum256([]byte(phoneVerifier))
		a := b.open(t, "/authorize?"+url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {back}, "resource": {resource + "/mcp"}, "state": {"s"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}.Encode())
		_, after := b.consents(t, b.signs(t, a, annMail))
		tok := s(p.redeems(t, client, back, codeAt(after, back)), "access_token")
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "Desk", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		var grant string
		if err := r.pool.QueryRow(t.Context(), `SELECT id FROM oauth_grants WHERE client_id=$1 AND deleted_at IS NULL`, client).Scan(&grant); err != nil {
			t.Fatal(err)
		}
		return b, cs, grant
	}
	call := func(cs *mcp.ClientSession, args map[string]any, want int) string {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "run", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Status   int
			Document struct{ ID string }
		}
		body := res.Content[0].(*mcp.TextContent).Text
		if json.Unmarshal([]byte(body), &out) != nil || out.Status != want {
			t.Fatalf("run %d, want %d: %.300s", out.Status, want, body)
		}
		return out.Document.ID
	}
	b, cs, grant := login()
	input := map[string]any{"active_version_id": v}
	request := call(cs, map[string]any{"href": "/approval_requests", "control": "create", "input": map[string]any{"operation": "activate_decision", "record_id": d, "input": input, "expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339)}}, 201)
	r.call(t, "POST", "/approvals", token, `{"approval_request_id":"`+request+`","verdict":"approve"}`, 201, "")
	b.open(t, "/account")
	if a := b.form(t, "/account/revoke", url.Values{"id": {grant}}); a.code != 303 {
		t.Fatal(a.code)
	}
	_, again, newGrant := login()
	if grant == newGrant {
		t.Fatal("expected a new grant")
	}
	if got := r.call(t, "GET", "/approval_requests/"+request, token, "", 200, ""); got["status"] != "open" || got["created_via"] != client || got["created_kind"] != "agent" {
		t.Fatalf("status or attribution: %v %v", got["status"], got["created_kind"])
	}
	call(again, map[string]any{"href": "/decisions/" + d, "control": "activate", "input": input, "version": 1, "approval_request": request}, 200)
}

func TestAccountShowsPublicGuidesOnlyWhenRegistrationIsAdvertised(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"identity.client_metadata.enabled", "identity.registration.enabled"} {
		t.Run(key, func(t *testing.T) {
			p := newPagesRig(t, rigSpec{stored: map[string]string{key: "true"}})
			p.user(t, "ann@example.com")
			page := p.signedIn(t, "ann@example.com").open(t, "/account")
			for _, want := range []string{"Connect by URL", "codex mcp add", "opencode mcp auth", "Claude on the web"} {
				if page.code != 200 || !strings.Contains(page.body, want) {
					t.Errorf("missing %q on account page %d", want, page.code)
				}
			}
			if strings.Contains(page.body, "--oauth-client-id") || strings.Contains(page.body, "claude mcp add") != (key == "identity.registration.enabled") {
				t.Error("command does not match provider advertisement")
			}
		})
	}
}
