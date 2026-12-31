// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/internal/platform"
)

// An application that an owner makes on the screen, with the tables the module brings: whoever may join signs in through it, by the page of the consent.

const (
	phoneCB  = "https://phone.example.com/cb"
	phoneNew = "https://phone.example.com/new"
)

var consentMark = regexp.MustCompile(`name="mark" value="([^"]*)"`)

var phoneVerifier = strings.Repeat("v", 43)

// newPhone is an application with the module's tables and the client Phone, which the owner made with body more than its name, its address and a scope.
func newPhone(t *testing.T, more string, entries ...string) (r *tokRig, p *pagesRig, mails inbox, made map[string]any) {
	t.Helper()
	r, mails = freshApp(t, true, append([]string{tableOf("note", "", allowWhoMade)}, entries...))
	return r, &pagesRig{tokRig: r}, mails, r.call(t, "POST", "/oauth_clients", "owner", `{"name":"Phone","redirect_uris":["`+phoneCB+`"],"allowed_scopes":"openid"`+more+`}`, 201, "")
}

// asks sends the tab to /authorize for the client and answers what came of it.
func (b *tab) asks(t *testing.T, client, redirect, scope string) answer {
	t.Helper()
	sum := sha256.Sum256([]byte(phoneVerifier))
	return b.open(t, "/authorize?"+url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect}, "scope": {scope}, "state": {"s"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}.Encode())
}

// signs answers the sign-in that a leads to, and gives where that leads.
func (b *tab) signs(t *testing.T, a answer, email string) answer {
	t.Helper()
	request, found := strings.CutPrefix(a.to, "/login?request=")
	if a.code != 303 || !found {
		t.Fatalf("the application's request leads to no sign-in: %d %q %s", a.code, a.to, a.body)
	}
	b.open(t, a.to)
	request, _ = url.QueryUnescape(request)
	return b.form(t, "/login", url.Values{"request": {request}, "username": {email}, "password": {pw}})
}

// consents opens the page of the consent that a leads to and says yes; page is what it said.
func (b *tab) consents(t *testing.T, a answer) (page, after answer) {
	t.Helper()
	request, found := strings.CutPrefix(a.to, "/consent?request=")
	if a.code != 303 || !found {
		t.Fatalf("no consent is asked: %d %q %s", a.code, a.to, a.body)
	}
	request, _ = url.QueryUnescape(request)
	if page = b.open(t, a.to); page.code != 200 {
		t.Fatalf("the page of the consent: %d %s", page.code, page.body)
	}
	return page, b.saysYes(t, page, request)
}

// saysYes sends the yes of a page of the consent that is open.
func (b *tab) saysYes(t *testing.T, page answer, request string) answer {
	t.Helper()
	return b.form(t, "/consent", url.Values{"request": {request}, "decision": {"approve"}, "kind": {one(t, consentKind, page.body)}, "mark": {one(t, consentMark, page.body)}})
}

// codeAt is the code that a carries to the address redirect; "" when it goes anywhere else.
func codeAt(a answer, redirect string) string {
	if to, err := url.Parse(a.to); err == nil && a.code == 303 && strings.HasPrefix(a.to, redirect+"?") {
		return to.Query().Get("code")
	}
	return ""
}

// redeems gives the tokens of a code.
func (r *pagesRig) redeems(t *testing.T, client, redirect, code string) map[string]any {
	t.Helper()
	a := r.tab().send(t, "POST", "/token", "application/x-www-form-urlencoded", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"code_verifier": {phoneVerifier}, "client_id": {client}}.Encode())
	var out map[string]any
	if err := json.Unmarshal([]byte(a.body), &out); err != nil || a.code != 200 {
		t.Fatalf("the token endpoint: %d %s", a.code, a.body)
	}
	return out
}

// whoIs is what the ID token of tokens says of the person, its signature not judged here.
func whoIs(t *testing.T, tokens map[string]any) (sub, aud string) {
	t.Helper()
	parts := strings.Split(s(tokens, "id_token"), ".")
	if len(parts) != 3 {
		t.Fatalf("no ID token: %v", tokens)
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c map[string]any
	if err != nil || json.Unmarshal(b, &c) != nil {
		t.Fatalf("the ID token: %v %s", err, b)
	}
	return s(c, "sub"), s(c, "aud")
}

// forgetGrants takes every consent away, with its tokens: the next request asks.
func (r *tokRig) forgetGrants(t *testing.T) {
	t.Helper()
	r.sql(t, `DELETE FROM token WHERE grant_id IS NOT NULL`)
	r.sql(t, `DELETE FROM oauth_grants`)
}

func (r *tokRig) idOf(t *testing.T, email string) (id string) {
	t.Helper()
	if err := r.pool.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// An owner makes an application with a name, who may join and an address. A person who is invited chooses a password and signs in through it, by code and PKCE, and
// so does one who makes the account on the way where it is open. The page says who added it and what it gets, and the application gets the ID token of that person.
func TestAPersonSignsInThroughAnApplicationThatAnOwnerMade(t *testing.T) {
	t.Parallel()
	for mode, email := range map[string]string{"invitation_only": "minh@example.com", "open": "mai@example.com"} {
		r, p, mails, made := newPhone(t, `,"signup_mode":"`+mode+`"`)
		phone, b := s(made, "client_id"), p.tab()
		if made["kind_ceiling"] != "agent" {
			t.Fatalf("the application: %v", made)
		}
		var a answer
		if mode == "open" {
			a = b.asks(t, phone, phoneCB, "openid")
			request, _ := url.QueryUnescape(strings.TrimPrefix(a.to, "/login?request="))
			if a = b.open(t, a.to); signupLink.FindString(a.body) == "" {
				t.Fatalf("the sign-in offers no account: %s", a.body)
			}
			if a = b.apply(t, request, email, pw); a.code != 303 {
				t.Fatalf("the form of the account: %d %s", a.code, a.body)
			}
			code := mails.next(t)
			a = b.open(t, a.to)
			a = b.form(t, "/signup", url.Values{"request": {request}, "challenge": {one(t, pageCode, a.body)}, "username": {email}, "code": {code.Code}})
		} else {
			r.call(t, "POST", "/invitations", "owner", `{"email":"`+email+`"}`, 201, "")
			r.call(t, "POST", "/auth/invitations/accept", "", `{"token":"`+mails.next(t).Code+`","password":"`+pw+`","client_id":"`+phone+`"}`, 204, "")
			a = b.signs(t, b.asks(t, phone, phoneCB, "openid"), email)
		}
		page, a := b.consents(t, a)
		for _, says := range []string{"You are signed in as <bdi>" + email + "</bdi>.", "<b>Phone</b> asks to sign you in.", `id="added_here"`, "<li>know who you are</li>", "phone.example.com"} {
			if !strings.Contains(page.body, says) {
				t.Errorf("%s: the page of the consent lacks %q: %s", mode, says, page.body)
			}
		}
		if strings.Contains(page.body, "It reaches what") || strings.Contains(page.body, `id="reaches"`) {
			t.Errorf("%s: who only learns who the person is reaches nothing: %s", mode, page.body)
		}
		if strings.Contains(page.body, `id="self_registered"`) {
			t.Errorf("%s: the page says that it made itself known: %s", mode, page.body)
		}
		code := codeAt(a, phoneCB)
		if code == "" {
			t.Fatalf("%s: the yes gives no code: %d %q %s", mode, a.code, a.to, a.body)
		}
		tokens := p.redeems(t, phone, phoneCB, code)
		if sub, aud := whoIs(t, tokens); sub != r.idOf(t, email) || aud != phone {
			t.Errorf("%s: the ID token is of %q for %q", mode, sub, aud)
		}
		if who, err := r.m.Verify(t.Context(), s(tokens, "access_token")); err != nil || who.Kind != "agent" || who.Via != phone {
			t.Errorf("%s: the access token: %+v %v", mode, who, err)
		}
		if a = b.asks(t, phone, phoneCB, "openid"); codeAt(a, phoneCB) == "" {
			t.Errorf("%s: a second time: %d %q", mode, a.code, a.to)
		}
	}
}

// The resources of the shop of the consent: what a person may list, called by a title with markup in it and by a sentence that is no title, and what she may not.
type (
	Bill   struct{ z0.Schema }
	Tally  struct{ z0.Schema }
	Layoff struct{ z0.Schema }
)

func (Bill) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }
func (Bill) Actions() []z0.Action {
	return []z0.Action{z0.Act("mark_paid").Input("name").ScopeDescription("Pay <i>now</i> {invoice}")}
}
func (Bill) Scopes() []string { return []string{"billing:audit"} }
func (Bill) ScopeDescriptions() map[string]string {
	return map[string]string{"billing:audit": "Review payments"}
}
func (Bill) Comment() string      { return "Bills <i>of</i> the shop" }
func (Tally) Fields() []z0.Field  { return []z0.Field{z0.String("name").MaxLen(20)} }
func (Tally) Comment() string     { return "One is made at night, for the day that was." }
func (Layoff) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }
func (Layoff) Comment() string    { return "Layoffs of the spring" }

// The page of the consent says what the application may do in words, by what the application calls its resources, each thing once with its exact scopes. Of a
// resource that the person may not list it says the scope alone, and a name is never markup. The page of the account says the same of what was allowed.
func TestThePageOfTheConsentSaysTheScopesInWords(t *testing.T) {
	t.Parallel()
	ddl := []string{notesDDL}
	var entries []string
	for res, table := range map[string]string{"bill": "bills", "tally": "tallies", "layoff": "layoffs"} {
		ddl = append(ddl, strings.Replace(notesDDL, "TABLE notes", "TABLE "+table, 1))
		if res != "layoff" {
			entries = append(entries, tableOf(res, "", allowWhoMade))
		}
	}
	_, plug := z0.WithPlugin(z0.Plugin{Name: "books", Schemas: []z0.Interface{Bill{}, Tally{}, Layoff{}}, Rules: platform.Of([]byte("[" + strings.Join(entries, ",") + "]"))})
	r, _ := openApp(t, identity.NewDB(t, nil, ddl...), true, []string{tableOf("note", "", allowWhoMade)}, plug)
	r.user(t, "ann@example.com")
	const asked = "openid billing:audit bills:list bills:read tallies:list bills:create bills:update bills:patch bills:delete bills:restore bills:erase bills:mark_paid notes:write layoffs:list"
	made := r.call(t, "POST", "/oauth_clients", "owner", `{"name":"Phone","redirect_uris":["`+phoneCB+`"],"allowed_scopes":"`+asked+`"}`, 201, "")
	b := (&pagesRig{tokRig: r}).tab()
	page, a := b.consents(t, b.signs(t, b.asks(t, s(made, "client_id"), phoneCB, asked), "ann@example.com"))
	if codeAt(a, phoneCB) == "" {
		t.Fatalf("the yes gives no code: %d %s", a.code, a.body)
	}
	want := []string{"know who you are (openid)", "List bills (bills:list)", "View bill (bills:read)", "layoffs:list", "List tallies (tallies:list)",
		"Review payments (billing:audit)", "Create bill (bills:create)", "Delete bill (bills:delete)", "Permanently delete bill (bills:erase)",
		"Mark paid bill — Pay &lt;i&gt;now&lt;/i&gt; {invoice} (bills:mark_paid)", "Edit bill (bills:patch)", "Restore bill (bills:restore)", "Replace bill (bills:update)", "notes:write"}
	// the words stand alone, and the exact names under them, folded away
	words, exact, folded := strings.Cut(page.body, `<details id="exact"><summary>The exact names</summary>`)
	exact, _, _ = strings.Cut(exact, "</details>")
	if !folded || strings.Contains(words, "bills:") {
		t.Errorf("the page has the exact names beside the words: %s", words)
	}
	var got []string
	for _, li := range regexp.MustCompile(`<li>(.*?): <code>(.*?)</code></li>`).FindAllStringSubmatch(exact, -1) {
		if !strings.Contains(words, "<li>"+li[1]+"</li>") {
			t.Errorf("the page does not say %q", li[1])
		}
		if li[1] != li[2] {
			li[1] += " (" + li[2] + ")"
		}
		got = append(got, li[1])
	}
	if !slices.Equal(got, want) {
		t.Errorf("the page says\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(page.body, "spring") {
		t.Error("the page names what the person may not know of")
	}
	// one whose own list names a scope twice, and that asks for nothing by name, is told once; and the page of the account asks the rules once of a resource, however
	// many applications there are
	const reaches = "The rules of localhost decide each request. They can allow an assistant more or less than you, including access to work by others."
	tablet := r.call(t, "POST", "/oauth_clients", "owner", `{"name":"Tablet","redirect_uris":["`+phoneCB+`"],"allowed_scopes":"openid bills:read bills:list bills:read"}`, 201, "")
	second, a := b.consents(t, b.asks(t, s(tablet, "client_id"), phoneCB, ""))
	if codeAt(a, phoneCB) == "" || strings.Count(second.body, "<code>bills:read</code>") != 1 || !strings.Contains(second.body, "<li>List bills: <code>bills:list</code></li>") {
		t.Errorf("a scope that stands twice: %d %s", a.code, second.body)
	}
	if !strings.Contains(page.body, reaches) || !strings.Contains(second.body, reaches) {
		t.Errorf("the page does not say %q", reaches)
	}
	// the rules and the flows have words of their own; what a client reaches is said of all but the provider's three scopes, and that nothing goes in force where
	// it saves drafts and no more. Ann is no owner

	for scopes, c := range map[string]struct {
		says    []string
		reaches bool
		limit   string
	}{
		"openid email offline_access": {[]string{"see your email address", "know who you are", "stay connected when you are away"}, false, ""},
		"decisions:activate offline_access decision_versions:create decisions:list": {[]string{"read the rules of localhost", "write drafts of rules for localhost", "stay connected when you are away",
			"put rules in force, which decides who may do what in localhost"}, true, ""},
		"decisions:activate":                                              {[]string{"put rules in force, which decides who may do what in localhost"}, true, ""},
		"flows:activate flow_versions:create":                             {[]string{"write drafts of flows for localhost", "put flows in force, which decides what localhost does by itself"}, true, ""},
		"decisions:patch decision_versions:create decision_versions:read": {[]string{"read the rules of localhost", "write drafts of rules for localhost", "change the rules of localhost"}, true, ""},
		"flow_versions:create":                                            {[]string{"write drafts of flows for localhost"}, true, "It cannot put a flow in force."},
		"flows:create decisions:create":                                   {[]string{"write drafts of rules for localhost", "write drafts of flows for localhost"}, true, "It cannot put a rule or a flow in force."},
		"decisions:create decisions:evaluate flows:list":                  {[]string{"read the flows of localhost", "try the rules of localhost", "write drafts of rules for localhost"}, true, "It cannot put a rule in force."},
	} {
		app := r.call(t, "POST", "/oauth_clients", "owner", `{"name":"Desk","redirect_uris":["`+phoneCB+`"],"allowed_scopes":"`+scopes+`"}`, 201, "")
		body := b.open(t, b.asks(t, s(app, "client_id"), phoneCB, scopes).to).body
		said, _, _ := strings.Cut(body, "<details")
		var got []string
		for _, li := range regexp.MustCompile(`<li>(.*?)</li>`).FindAllStringSubmatch(said, -1) {
			got = append(got, li[1])
		}
		limit := regexp.MustCompile(`It cannot put [^.]* in force\.`).FindString(body)
		if !slices.Equal(got, c.says) || strings.Contains(body, reaches) != c.reaches || limit != c.limit {
			t.Errorf("%s: the page says %q, want %q; what it reaches: %t, limit %q, want %q", scopes, got, c.says, c.reaches, limit, c.limit)
		}
	}
	asks := map[string]int{}
	r.m.SpyLists(func(resource string) { asks[resource]++ })
	account := b.open(t, "/account").body
	if asks["bill"] != 1 || asks["layoff"] != 1 {
		t.Errorf("the page of the account asked %v, want each resource once", asks)
	}
	if !strings.Contains(account, "Scopes of your assistant · "+strings.Join(want, ", ")+" at ") || strings.Contains(account, "spring") {
		t.Errorf("the page of the account: %s", account)
	}
}

// Whoever added an application vouches for it; one that registered itself, or that an agent or a program made, has nobody's word, and gets no consent before the
// application has a row for it. An agent consents to neither. One that a person who is no owner made, by a row of the application, is told as one nobody has checked.
func TestAnApplicationThatMadeItselfKnownGetsNoConsent(t *testing.T) {
	t.Parallel()
	r, p, _, made := newPhone(t, "", identity.ShippedWith("oauth_client", visitorRow))
	r.m.SetRegistration(true, 100, 100)
	r.user(t, "ann@example.com")
	c, out, _ := r.do(t, "POST", "/register", "", `{"redirect_uris":["`+phoneCB+`"],"client_name":"Phone","scope":"openid"}`)
	if c != 201 {
		t.Fatalf("the registration: %d %v", c, out)
	}
	b := p.tab()
	page, a := b.consents(t, b.signs(t, b.asks(t, s(out, "client_id"), phoneCB, "openid"), "ann@example.com"))
	if !strings.Contains(page.body, `id="self_registered"`) || strings.Contains(page.body, `id="added_here"`) {
		t.Errorf("the page of one that registered itself: %s", page.body)
	}
	if a.code != 403 || r.count(t, `SELECT count(*) FROM oauth_grants`) != 0 {
		t.Errorf("its consent: %d %q %s", a.code, a.to, a.body)
	}
	for _, who := range []string{"owner-agent", "owner-key", "owner"} {
		r.call(t, "POST", "/oauth_grants", who, `{"client_id":"`+s(made, "client_id")+`","scopes":"openid","audience":"`+resource+`","consent_kind":"agent","actor_id":"`+ownerID+`"}`, 403, "")
	}
	shop := r.call(t, "POST", "/oauth_clients", "owner", `{"name":"Shop","redirect_uris":["`+phoneCB+`"],"allowed_scopes":"openid notes:list"}`, 201, "")
	if page, a = b.consents(t, b.asks(t, s(shop, "client_id"), phoneCB, "openid notes:list")); !strings.Contains(page.body, "<b>Shop</b> asks to use your account in localhost.") || codeAt(a, phoneCB) == "" {
		t.Errorf("the page of one that asks for more than who ann is: %d %s", a.code, page.body)
	}
	// made by a row of the application: by an agent and by a program, whose word is nobody's, and by a person who is no owner, whom that row lets
	for what, by := range map[string]struct {
		set  string
		code int
	}{"an agent": {`created_kind = 'agent', created_via = 'assistant'`, 403}, "a key": {`created_kind = 'agent', created_via = NULL`, 403}, "a program for a person": {`created_kind = 'person', created_via = 'assistant'`, 403},
		"a person": {`created_kind = 'person', created_via = NULL`, 303}} {
		r.forgetGrants(t)
		r.sql(t, `UPDATE oauth_clients SET created_by = $2, `+by.set+` WHERE client_id = $1`, s(made, "client_id"), r.idOf(t, "ann@example.com"))
		if page, a = b.consents(t, b.asks(t, s(made, "client_id"), phoneCB, "openid")); !strings.Contains(page.body, `id="api_registered"`) || a.code != by.code {
			t.Errorf("one that %s made: %d %s", what, a.code, page.body)
		}
	}
}

// People said yes to an application that sends them to one address. With another address, or a scope more, whoever writes it, they are asked again and no code goes
// anywhere before the yes, the tokens of before are ended, and the yes holds. The same addresses, a scope less and another name ask nobody. The addresses of an
// application of the deploy are the deploy's.
// Law: ClientMark.marked_needs_new_consent
// Law: ClientMark.old_tokens_ended
// Law: ClientMark.above_mark_new
func TestAnApplicationWithAnotherAddressAsksEverybodyAgain(t *testing.T) {
	t.Parallel()
	r, p, _, made := newPhone(t, "")
	phone, path := s(made, "client_id"), "/oauth_clients/"+s(made, "id")
	r.user(t, "ann@example.com")
	b := p.tab()
	_, a := b.consents(t, b.signs(t, b.asks(t, phone, phoneCB, "openid"), "ann@example.com"))
	patch := func(path, set string, want int) {
		t.Helper()
		if c, out, _ := r.do(t, "PATCH", path, "owner", set, "If-Match", r.etagOf(t, path, "owner")); c != want {
			t.Fatalf("the owner sets %s: %d %v, want %d", set, c, out, want)
		}
		identity.PastMark(t, r.pool, phone)
	}
	lives := func(token string) bool { _, err := r.m.Verify(t.Context(), token); return err == nil }
	access := s(p.redeems(t, phone, phoneCB, codeAt(a, phoneCB)), "access_token")
	for set, at := range map[string]string{`{"name":"The phone"}`: phoneCB, `{"redirect_uris":["` + phoneCB + `"]}`: phoneCB, `{"signup_mode":"open"}`: phoneCB} {
		patch(path, set, 200)
		if a = b.asks(t, phone, at, "openid"); codeAt(a, at) == "" || !lives(access) {
			t.Errorf("%s asks again: %d %q, the token lives: %t", set, a.code, a.to, lives(access))
		}
	}
	for _, step := range []struct{ set, at, scope string }{
		{`{"redirect_uris":["` + phoneCB + `","` + phoneNew + `"]}`, phoneNew, "openid"},
		{`{"allowed_scopes":"openid notes:list"}`, phoneCB, "openid"},
		{`{"redirect_uris":["` + phoneNew + `"]}`, phoneNew, "openid"},
	} {
		waiting := codeAt(b.asks(t, phone, phoneCB, "openid"), phoneCB)
		patch(path, step.set, 200)
		if lives(access) {
			t.Errorf("%s: a token of before lives", step.set)
		}
		if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'code' AND deleted_at IS NULL AND digest = '`+z0.DigestOf(waiting)+`'`); waiting == "" || n != 0 {
			t.Errorf("%s: a code of before is open (%q)", step.set, waiting)
		}
		a = b.asks(t, phone, step.at, step.scope)
		if codeAt(a, step.at) != "" {
			t.Fatalf("%s: a code goes to %s and nobody was asked", step.set, step.at)
		}
		if _, a = b.consents(t, a); codeAt(a, step.at) == "" { // over the consent of before, which no pass has ended yet
			t.Fatalf("%s: the yes gives no code: %d %q %s", step.set, a.code, a.to, a.body)
		}
		access = s(p.redeems(t, phone, step.at, codeAt(a, step.at)), "access_token")
		if a = b.asks(t, phone, step.at, step.scope); codeAt(a, step.at) == "" {
			t.Errorf("%s: asked twice: %d %q", step.set, a.code, a.to)
		}
	}
	patch(path, `{"redirect_uris":["`+phoneCB+`","`+phoneNew+`"]}`, 200)
	b.consents(t, b.asks(t, phone, phoneCB, "openid"))
	for _, set := range []string{`{"redirect_uris":["` + phoneNew + `","` + phoneCB + `"]}`, `{"allowed_scopes":"openid"}`, `{"allowed_scopes":" openid  "}`} { // another order, a scope less, and more spaces
		patch(path, set, 200)
		if a = b.asks(t, phone, phoneCB, "openid"); codeAt(a, phoneCB) == "" {
			t.Errorf("%s asks again: %d %q", set, a.code, a.to)
		}
	}
	// the page is open while the address changes: the yes to it is no yes to the application it is now, and the page comes again
	r.forgetGrants(t)
	open := b.asks(t, phone, phoneCB, "openid")
	request, _ := url.QueryUnescape(strings.TrimPrefix(open.to, "/consent?request="))
	r.sql(t, `DELETE FROM identity.client_marks`) // as of a client that never changed
	before := b.open(t, open.to)
	patch(path, `{"redirect_uris":["`+phoneCB+`","https://phone.example.com/third"]}`, 200)
	if _, err := r.m.Prune(r.app.Context(t.Context())); err != nil { // the mark judges no consent, and stays: this page is still open
		t.Fatal(err)
	}
	if a = b.saysYes(t, before, request); a.code != 200 || one(t, consentMark, a.body) == one(t, consentMark, before.body) || r.count(t, `SELECT count(*) FROM oauth_grants`) != 0 {
		t.Errorf("the yes to the page of before: %d %q %s", a.code, a.to, a.body)
	} else if a = b.saysYes(t, a, request); codeAt(a, phoneCB) == "" {
		t.Errorf("the yes to the page of now: %d %q", a.code, a.to)
	}
	r.sql(t, `UPDATE oauth_clients SET redirect_uris = '["https://evil.example/cb"]' WHERE client_id = $1`, phone) // any writer
	if a = b.asks(t, phone, "https://evil.example/cb", "openid"); codeAt(a, "https://evil.example/cb") != "" || !strings.HasPrefix(a.to, "/consent?") {
		t.Errorf("an address written past the API: %d %q", a.code, a.to)
	}
	var web string
	if err := r.pool.QueryRow(t.Context(), `SELECT '/oauth_clients/' || id FROM oauth_clients WHERE client_id = 'web'`).Scan(&web); err != nil {
		t.Fatal(err)
	}
	for set, want := range map[string]int{`{"redirect_uris":["` + phoneNew + `"]}`: 403, `{"allowed_scopes":"openid"}`: 403, `{"post_logout_redirect_uris":["` + phoneNew + `"]}`: 403, `{"name":"The shop"}`: 200, `{"signup_mode":"closed"}`: 200} {
		patch(web, set, want)
	}
}

// An application that runs with the table of consents of before gets the new row as a version that waits for the owner.
func TestTheRowOfAnOwnersApplicationComesAsADraft(t *testing.T) {
	t.Parallel()
	for res, key := range map[string]string{"oauth_grant": "identity-writes-agent-grant", "oauth_client": "people-find-assistants"} {
		t.Run(res, func(t *testing.T) {
			pool := identity.NewDB(t, nil, notesDDL)
			entries := []string{tableOf("note", "", allowWhoMade)}
			first, _ := openApp(t, pool, true, entries)
			with := ` FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = '` + res + `' AND v."table"->'rows' @> '[{"key":"` + key + `"}]'`
			if n := first.count(t, `SELECT count(*)`+with+` AND d.active_version_id = v.id`); n != 1 {
				t.Fatalf("a new application has the row in force %d times", n)
			}
			// the table of before: the version in force without the row
			first.sql(t, `UPDATE decision_versions v SET "table" = jsonb_set(v."table"::jsonb, '{rows}', (SELECT jsonb_agg(x) FROM jsonb_array_elements(v."table"::jsonb->'rows') x WHERE x->>'key' <> '`+key+`'))
		FROM decisions d WHERE d.id = v.decision_id AND d.resource = '`+res+`'`)
			if res == "oauth_client" {
				first.sql(t, `UPDATE decision_versions v SET "table"=v."table"::jsonb-'inputs' FROM decisions d WHERE d.id=v.decision_id AND d.resource='oauth_client'`)
			}
			first.app.Close()
			for range 2 {
				r, _ := openApp(t, pool, true, entries)
				if in, all := r.count(t, `SELECT count(*)`+with+` AND d.active_version_id = v.id`), r.count(t, `SELECT count(*)`+with); in != 0 || all != 1 {
					t.Errorf("the row is in force %d times and in %d versions, want a draft", in, all)
				}
				r.app.Close()
			}
		})
	}
}

// The owner adds a client and consents in the browser. Its own token can save
// the draft, and can do nothing with the records or the activation.
//
//testhygiene:serial t.Setenv sets the application's owner
func TestAnOwnerLetsAnAgentIn(t *testing.T) {
	t.Setenv("Z0_OWNER", annMail) //testhygiene:ok the deploy names the owner by address
	r, mails := freshApp(t, true, nil)
	ch, code := r.ask(t, mails, annMail, "reset")
	if c, ans := r.prove(t, ch, annMail, "reset", code, pw); c != 200 {
		t.Fatalf("the owner: %d %v", c, ans)
	}
	token := s(r.call(t, "POST", "/auth/login", "", `{"email":"`+annMail+`","password":"`+pw+`"}`, 200, ""), "access_token")
	const back = "http://127.0.0.1:51234/callback"
	made := r.call(t, "POST", "/oauth_clients", token, `{"name":"Desk","redirect_uris":["http://127.0.0.1/callback"],"signup_mode":"closed","allowed_scopes":"decisions:list decisions:read decisions:create decision_versions:list decision_versions:read decision_versions:create offline_access"}`, 201, "")
	client := s(made, "client_id")
	p := &pagesRig{tokRig: r}
	b := p.tab()
	// Codex sends the MCP resource once. Even identical repeats are invalid.
	sum := sha256.Sum256([]byte(phoneVerifier))
	audience := resource + "/mcp"
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {back}, "state": {"s"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {audience, audience}}
	if bad := b.open(t, "/authorize?"+q.Encode()); bad.code != 400 || !strings.Contains(bad.body, "the resource is not one of this server") {
		t.Fatalf("two resources: %d %s", bad.code, bad.to)
	}
	q.Set("resource", audience)
	page, after := b.consents(t, b.signs(t, b.open(t, "/authorize?"+q.Encode()), annMail))
	if !strings.Contains(page.body, "It cannot put a rule in force: only you can.") || !strings.Contains(page.body, "Another program on this device could pose as this one.") {
		t.Fatalf("no limit or device warning: %s", page.body)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {codeAt(after, back)}, "redirect_uri": {back}, "code_verifier": {phoneVerifier}, "client_id": {client}, "resource": {audience}}
	agent := s(r.call(t, "POST", "/token", "", form.Encode(), 200, ""), "access_token")
	if who, err := r.m.Verify(t.Context(), agent); err != nil || who.Kind != z0.KindAgent || who.Via != client || !slices.Equal(who.Audience, []string{audience}) {
		t.Fatalf("the token: %+v %v", who, err)
	}
	// The REST API has its own audience.
	_, after = b.consents(t, b.asks(t, client, back, ""))
	agent = s(p.redeems(t, client, back, codeAt(after, back)), "access_token")
	rule := s(r.call(t, "POST", "/decisions", agent, `{"resource":"note","name":"Notes"}`, 201, ""), "id")
	draft := s(r.call(t, "POST", "/decision_versions", agent, `{"decision_id":"`+rule+`","table":{"template":{"name":"owners"}}}`, 201, ""), "id")
	if c, out, _ := r.do(t, "POST", "/decisions/"+rule+"/activate", agent, `{"active_version_id":"`+draft+`"}`, "If-Match", `"1"`); c != 403 {
		t.Errorf("activation: %d %v", c, out)
	}
	r.call(t, "GET", "/notes", agent, "", 403, "")
	if d := r.call(t, "GET", "/decisions/"+rule, agent, "", 200, ""); d["active_version_id"] != nil {
		t.Fatalf("draft is in force: %v", d)
	}
	var grant string
	if err := r.pool.QueryRow(t.Context(), `SELECT id::text FROM oauth_grants WHERE client_id=$1 AND audience=$2`, client, resource).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	r.sql(t, `UPDATE token SET auth_time=now()-interval '6 minutes' WHERE kind='browser'`)
	body := b.open(t, "/account").body
	for _, want := range []string{"New OAuth client", "Connect an assistant", "http://localhost/mcp", "codex mcp add", client, "all sessions", "approval_requests", "flow_runs"} {
		if !strings.Contains(body, want) {
			t.Errorf("account missing %s", want)
		}
	}
	if a := b.form(t, "/account/revoke", url.Values{"id": {grant}}); a.code != 303 {
		t.Fatalf("Disconnect: %d %s", a.code, a.body)
	}
	r.call(t, "GET", "/decisions", agent, "", 401, "")
}

func TestStaffFindAssistantCommands(t *testing.T) {
	t.Parallel()
	r, _ := freshApp(t, true, nil)
	p := &pagesRig{tokRig: r}
	_, tk := r.user(t, "staff@example.com")
	token := s(tk, "access_token")
	b := p.tab()
	const body = `{"name":"Desk","redirect_uris":["http://127.0.0.1/callback","http://localhost/callback"],"signup_mode":"closed","allowed_scopes":"decisions:list"}`
	made := r.call(t, "POST", "/oauth_clients", "owner", body, 201, "")
	client := s(made, "client_id")
	b.signs(t, b.asks(t, client, "http://127.0.0.1:51234/callback", ""), "staff@example.com")
	if page := b.open(t, "/account").body; !strings.Contains(page, client) || !strings.Contains(page, "codex mcp add") || strings.Contains(page, "--oauth-resource") || !strings.Contains(page, "claude mcp login") || !strings.Contains(page, "opencode mcp auth") {
		t.Errorf("no commands for %s", client)
	}
	path := "/oauth_clients/" + s(made, "id")
	check := func(row map[string]any) {
		if row["client_id"] != client || row["name"] != "Desk" || row["redirect_uris"] == nil || row["allowed_scopes"] == nil {
			t.Errorf("missing command fields: %v", row)
		}
		for _, field := range []string{"signup_mode", "kind_ceiling", "trusted", "source", "actor_id", "token_endpoint_auth_method", "pkce_required"} {
			if _, ok := row[field]; ok {
				t.Errorf("extra field %s", field)
			}
		}
	}
	check(r.call(t, "GET", path, token, "", 200, ""))
	phone := r.call(t, "POST", "/oauth_clients", "owner", `{"name":"Phone","redirect_uris":["https://internal.example/callback"],"signup_mode":"closed","allowed_scopes":"openid"}`, 201, "")
	items := r.call(t, "GET", "/oauth_clients", token, "", 200, "")["items"].([]any)
	if len(items) != 2 {
		t.Fatal(items)
	}
	for _, item := range items {
		row := item.(map[string]any)
		if row["client_id"] == client {
			check(row)
		} else if row["client_id"] != phone["client_id"] {
			t.Fatal(row)
		}
	}
	if strings.Contains(b.open(t, "/account").body, s(phone, "client_id")) {
		t.Error("a phone has no assistant command")
	}
	r.sql(t, `UPDATE oauth_clients SET allowed_scopes='openid offline_access' WHERE client_id=$1`, client)
	if strings.Contains(b.open(t, "/account").body, client) {
		t.Error("offered a command without an operation scope")
	}
	r.sql(t, `UPDATE oauth_clients SET allowed_scopes='decisions:list',deleted_at=now() WHERE client_id=$1`, client)
	r.call(t, "GET", path, token, "", 404, "")
	r.sql(t, `UPDATE oauth_clients SET deleted_at=NULL,source='dynamic' WHERE client_id=$1`, client)
	r.call(t, "GET", path, token, "", 404, "")
	if got := r.call(t, "GET", "/oauth_clients", token, "", 200, "")["items"].([]any); len(got) != 1 || got[0].(map[string]any)["client_id"] != phone["client_id"] {
		t.Fatal(got)
	}
	if page := b.open(t, "/account").body; strings.Contains(page, client) || !strings.Contains(page, "No setup instructions are available for this account. Ask an owner.") {
		t.Error("registered client offered or no guidance")
	}
}

func TestAccountWithoutMCPKeepsSessionsAndShowsNoCommands(t *testing.T) {
	t.Parallel()
	r, _ := freshApp(t, true, nil, z0.WithoutMCP())
	p := &pagesRig{tokRig: r}
	r.user(t, "desk@example.com")
	b := p.tab()
	made := r.call(t, "POST", "/oauth_clients", "owner", `{"name":"Desk","redirect_uris":["http://127.0.0.1/callback"],"signup_mode":"closed","allowed_scopes":"decisions:list"}`, 201, "")
	b.signs(t, b.asks(t, s(made, "client_id"), "http://127.0.0.1:51234/callback", ""), "desk@example.com")
	page := b.open(t, "/account")
	if page.code != 200 || !strings.Contains(page.body, `id="mcp_off"`) || !strings.Contains(page.body, `id="sessions"`) || strings.Contains(page.body, "codex mcp add") {
		t.Errorf("account with MCP disabled: %d", page.code)
	}
}
