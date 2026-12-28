// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// dynamicClient registers a client as POST /register does after the policy said yes (the policy is the app's: these tests have none).
func dynamicClient(t *testing.T, m *Identity, name string, redirects ...string) cfx {
	t.Helper()
	list := make([]any, len(redirects))
	for i, r := range redirects {
		list[i] = r
	}
	rm, merr := m.checkMeta(map[string]any{"redirect_uris": list, "client_name": name}, false)
	if merr != nil {
		t.Fatal(merr)
	}
	id := randomID(24)
	if _, err := m.insertDynamic(appCtx(m), z0.Principal{}, "test", registrationRecord(id, rm), rm); err != nil {
		t.Fatal(err)
	}
	return cfx{id: id}
}

func consentPage(t *testing.T, m *Identity, c cfx, extra ...string) string {
	t.Helper()
	a := newAgent(t, m)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, extra...), nil))
	if w := a.login(id, "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("login %d", w.Code)
	}
	w := a.do("GET", "/consent?request="+url.QueryEscape(id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("consent page %d", w.Code)
	}
	return w.Body.String()
}

// v2.1-7.9-2, MCP-auth-sec-16: the consent page of a client that registered itself says so, names the host it is known by (a document's address; a
// registered client has none) and where the user is sent, and shows the name it gave only after, as text. A client of the operator is shown as before.
func TestTheConsentPageSaysAClientRegisteredItself_Spec_v21_7_9_2(t *testing.T) {
	t.Parallel()
	const hostile = `<script>alert(1)</script>"x`
	r, _ := newDocRig(t, true)
	r.set(metaDoc(r.id, map[string]any{"client_name": hostile}), 200, "")
	signed(t, r.m, "ann@example.com", goodPassword, true)
	body := consentPage(t, r.m, r.client())
	host := strings.TrimPrefix(strings.SplitN(r.id, "/", 4)[2], "")
	i, j := strings.Index(body, host), strings.Index(body, "&lt;script&gt;")
	if i < 0 || j < 0 || i > j || strings.Contains(body, "<script>") || !strings.Contains(body, `id="self_registered"`) || !strings.Contains(body, "app.example.com") || !strings.Contains(body, `id="lifetime"`) {
		t.Errorf("a document client: %s", body)
	}

	m, pool, _ := pm(t)
	registrationOpen(m)
	signed(t, m, "ann@example.com", goodPassword, true)
	body = consentPage(t, m, dynamicClient(t, m, hostile, cb))
	if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") || !strings.Contains(body, `id="self_registered"`) || !strings.Contains(body, "An application asks") || !strings.Contains(body, "app.example.com") {
		t.Errorf("a registered client: %s", body)
	}
	body = consentPage(t, m, dynamicClient(t, m, "Notes", "com.example.app:/cb"), "redirect_uri", "com.example.app:/cb")
	if !strings.Contains(body, "com.example.app:") {
		t.Errorf("a private-use redirect: %s", body)
	}
	static := newClient(t, pool, func(o *cOpts) { o.name = "Operator app" })
	if body = consentPage(t, m, static); strings.Contains(body, "registered itself") || !strings.Contains(body, "Operator app") {
		t.Errorf("an operator's client: %s", body)
	}
}

// RFC6749-10.1-1, RFC9700-2.6-2, v2.1-2.4-3: a registered client runs the code flow with PKCE and gets a token of at most the agent kind; its consent
// is its own (the grant of a client that names the same redirect address does not cover it); a loopback one is asked every time.
func TestARegisteredClientRunsTheFlowAsAnAgentWithItsOwnConsent_Spec_D6(t *testing.T) {
	t.Parallel()
	m, pool, asked := pm(t)
	registrationOpen(m)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := dynamicClient(t, m, "Notes", cb)
	out := issued(t, m, c, "ann@example.com")
	p, err := m.Verify(context.Background(), out["access_token"].(string))
	if err != nil || p.Kind != z0.KindAgent || p.Via != c.id {
		t.Fatalf("%+v %v", p, err)
	}
	_, chal := pkce()
	if st, _, _ := newAgent(t, m).token(exchange("x", chal, c)); st == 200 { // no PKCE verifier of its own: not a code
		t.Error("a bogus code")
	}
	// another registration naming the same redirect address: asked, not covered by the grant of the first
	other := dynamicClient(t, m, "Notes", cb)
	before := asked.n.Load()
	a := newAgent(t, m)
	if code, _ := a.code(other, "ann@example.com", chal); code == "" || asked.n.Load() == before {
		t.Errorf("the second client was not asked (code %q)", code)
	}
	// without PKCE the request is refused
	if w := get(m, authz(c, "")); w.Code != http.StatusBadRequest && !strings.Contains(w.Header().Get("Location"), "error=") {
		t.Errorf("no code_challenge: %d %s", w.Code, w.Header().Get("Location"))
	}
	if countWhere(t, pool, "oauth_clients", "source = 'dynamic' AND trusted") != 0 {
		t.Error("a registered client is trusted")
	}
	loop := dynamicClient(t, m, "Notes", "http://127.0.0.1/cb")
	for range 2 {
		before = asked.n.Load()
		if code, _ := newAgent(t, m).code(loop, "ann@example.com", chal, "redirect_uri", "http://127.0.0.1:5555/cb"); code == "" || asked.n.Load() == before {
			t.Errorf("a loopback client was not asked (code %q)", code)
		}
	}
}

// ASVS V4.2.5: the registered clients nobody holds a consent for are pruned after the time of the setting; one with a live grant, and a recent one,
// stay.
func TestPruneRemovesRegisteredClientsNobodyUses_Spec_ASVS_V4_2_5(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	registrationOpen(m)
	signed(t, m, "ann@example.com", goodPassword, true)
	used := dynamicClient(t, m, "Used", cb)
	issued(t, m, used, "ann@example.com")
	idle := dynamicClient(t, m, "Idle", cb)
	fresh := dynamicClient(t, m, "Fresh", cb)
	exec(t, pool, `UPDATE oauth_clients SET created_at = now() - interval '30 days' WHERE client_id = ANY($1)`, []string{used.id, idle.id})
	stat := newClient(t, pool, nil)
	exec(t, pool, `UPDATE oauth_clients SET created_at = now() - interval '30 days' WHERE client_id = $1`, stat.id)
	versionOf := func(id string) (v int) {
		t.Helper()
		if err := pool.QueryRow(context.Background(), `SELECT version FROM oauth_clients WHERE client_id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	idleVersion := versionOf(idle.id)
	if _, err := m.Prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	for c, want := range map[cfx]int{used: 1, idle: 0, fresh: 1, stat: 1} {
		if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", c.id); n != want {
			t.Errorf("%s: %d live rows, want %d", c.id, n, want)
		}
	}
	// a client that is pruned is deleted the way a z0 delete does it (a soft delete with a new version), never removed: its row is the record
	// of who it was, and the trigger of the delete revokes what it had
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1", idle.id); n != 1 {
		t.Errorf("the pruned client has %d rows, want its soft-deleted one", n)
	}
	if v := versionOf(idle.id); v != idleVersion+1 {
		t.Errorf("the pruned client is at version %d, want %d", v, idleVersion+1)
	}
}

func isASCII(s string) bool { return strings.IndexFunc(s, func(r rune) bool { return r > 0x7f }) < 0 }

// CIMD 10.6, MCP-auth-sec-20: a host with letters beyond ASCII is never shown as it is (a Cyrillic і passes for the Latin one): a client address that has
// one is refused, a redirect address that has one is shown in its xn-- form, for a registered client and a document alike.
func TestAHostThatIsNotAsciiIsNotShownAsItIs_Spec_CIMD10_6(t *testing.T) {
	t.Parallel()
	const lookalike = "https://g\u0456thub.example.com/cb" // the third letter is Cyrillic
	r, _ := newDocRig(t, true)
	u := "https://g\u0456thub.example.com:" + r.m.fetch.port + "/client.json"
	_, chal := pkce()
	if w := get(r.m, authz(cfx{id: u}, chal)); w.Code != http.StatusBadRequest || r.hits.Load() != 0 || r.cached(t) != 0 {
		t.Errorf("a client address with a look-alike host: %d, %d fetches, %d rows", w.Code, r.hits.Load(), r.cached(t))
	}
	check := func(what, body string) {
		t.Helper()
		if !isASCII(body) || !strings.Contains(body, `id="redirect_host"`) || !strings.Contains(body, "xn--") || strings.Contains(body, "github.example.com") {
			t.Errorf("%s: the redirect host is not shown in its xn-- form: %s", what, body)
		}
	}
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{lookalike}}), 200, "")
	signed(t, r.m, "ann@example.com", goodPassword, true)
	check("a document", consentPage(t, r.m, r.client(), "redirect_uri", lookalike))
	m, _, _ := pm(t)
	registrationOpen(m)
	signed(t, m, "ann@example.com", goodPassword, true)
	check("a registered client", consentPage(t, m, dynamicClient(t, m, "Notes", lookalike), "redirect_uri", lookalike))
}

func TestRedirectHost(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"https://app.example.com/cb": "app.example.com", "https://app.example.com:8443/cb": "app.example.com:8443", "https://[2001:db8::1]:8443/cb": "[2001:db8::1]:8443",
		"http://127.0.0.1:5000/cb": "127.0.0.1:5000", "com.example.app:/cb": "com.example.app:",
	} {
		if got := redirectHost(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"https://g\u0456thub.example.com/cb", "https://\u0430pple.com:8443/x", "https://b\u00fccher.example/cb"} {
		got := redirectHost(in)
		if !isASCII(got) || !strings.Contains(got, "xn--") || strings.HasSuffix(in, ":8443/x") != strings.HasSuffix(got, ":8443") {
			t.Errorf("%s: %q", in, got)
		}
	}
}

// the name of a client is text, never a reordering of the text around it (UAX #9) or an invisible one: the Cf and Cc characters and the line separators
// are refused, in a registration and in a document. A redirect address with one in it is refused or shown in its ASCII form (the host is what the page shows).
func TestAClientNameHasNoHiddenCharacter(t *testing.T) {
	t.Parallel()
	m, _, _ := pm(t)
	for _, c := range []rune{0x202A, 0x202E, 0x2066, 0x2069, 0x200E, 0x200F, 0x061C, 0x200B, 0x200D, 0x2060, 0xFEFF, 0xAD, 0xE0041, 0x2028, 0x2029, 0x85, 0x07} { // the bidirectional controls, and the other Cf, Cc, Zl, Zp
		doc := map[string]any{"redirect_uris": []any{cb}, "client_name": fmt.Sprintf("Notes%c", c)}
		if _, err := m.checkMeta(doc, false); err == nil {
			t.Errorf("U+%04X accepted in a registration", c)
		}
		if _, err := m.checkMeta(doc, true); err == nil {
			t.Errorf("U+%04X accepted in a document", c)
		}
	}
	for _, u := range []string{"https://app\u202e.example.com/cb", "https://ap\u200bp.example.com/cb", "https://app.example.com/cb\u202e"} {
		for _, cimd := range []bool{false, true} {
			rm, err := m.checkMeta(map[string]any{"redirect_uris": []any{u}, "client_name": "Notes"}, cimd)
			if err == nil && (!isASCII(redirectHost(rm.redirects[0])) || strings.ContainsFunc(redirectHost(rm.redirects[0]), isHidden)) {
				t.Errorf("%q: shown as %q", u, redirectHost(rm.redirects[0]))
			}
		}
	}
	if _, err := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "client_name": "Caf\u00e9 \u65e5\u672c"}, false); err != nil {
		t.Errorf("a plain name with other letters: %v", err)
	}
}

// MCP-auth-sec-19 (SHOULD): when every redirect address of a client is on the device (a loopback address, a private-use scheme),
// the consent page says another program on the device could pose as it, and of an operator's client too. One address on the web ends the warning.
func TestTheConsentPageWarnsWhenEveryRedirectAddressIsOnTheDevice_Spec_MCPauthsec19(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	registrationOpen(m)
	signed(t, m, "ann@example.com", goodPassword, true)
	warned := func(body string) bool {
		return strings.Contains(body, `id="local_only"`) && strings.Contains(body, "Another program on this device could pose as this one.") && strings.Contains(body, "Never send anybody the address you come to after Allow.")
	}
	for what, c := range map[string]struct {
		redirects []string
		use       string
		want      bool
	}{
		"loopback":       {[]string{"http://127.0.0.1/cb", "http://localhost:1234/cb"}, "http://127.0.0.1:5000/cb", true},
		"private-use":    {[]string{"com.example.app:/cb"}, "com.example.app:/cb", true},
		"one on the web": {[]string{"http://127.0.0.1/cb", cb}, "http://127.0.0.1:5000/cb", false},
		"web":            {[]string{cb}, cb, false},
	} {
		if got := warned(consentPage(t, m, dynamicClient(t, m, "Notes", c.redirects...), "redirect_uri", c.use)); got != c.want {
			t.Errorf("%s: warned %v, want %v", what, got, c.want)
		}
	}
	for redirect, want := range map[string]bool{cb: false, "http://127.0.0.1/cb": true} {
		static := newClient(t, pool, func(o *cOpts) { o.name, o.redirects = "Operator app", []string{redirect} })
		if warned(consentPage(t, m, static, "redirect_uri", redirect)) != want {
			t.Errorf("an operator's client at %s: warned %t, want %t", redirect, !want, want)
		}
	}
	r, _ := newDocRig(t, true)
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{"http://127.0.0.1/cb"}}), 200, "")
	signed(t, r.m, "ann@example.com", goodPassword, true)
	if !warned(consentPage(t, r.m, r.client(), "redirect_uri", "http://127.0.0.1:4000/cb")) {
		t.Error("a document whose redirect addresses are all on the device")
	}
}

// A client with a consent is never deleted to make room: when every client of the table (or of the address) has one, the registration is refused.
// An unused one is: the oldest first. Spec ASVS V4.2.5.
func TestARegistrationDeletesTheOldestUnusedClientAndNeverOneWithAConsent(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	registrationOpen(m)
	signed(t, m, "ann@example.com", goodPassword, true)
	m.reg.dcrMax.Default = 3
	add := func(requester string) (string, error) {
		rm, _ := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "client_name": "Notes"}, false)
		id := randomID(24)
		_, err := m.insertDynamic(appCtx(m), z0.Principal{}, requester, registrationRecord(id, rm), rm)
		return id, err
	}
	used := dynamicClient(t, m, "Used", cb)
	issued(t, m, used, "ann@example.com")
	idleA, _ := add("a")
	idleB, _ := add("b")
	exec(t, pool, `UPDATE oauth_clients SET created_at = now() - interval '2 days' WHERE client_id = $1`, idleA)
	newest, err := add("c") // at the limit: the oldest unused goes (idleA), the one with a consent stays
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{used.id: 1, idleA: 0, idleB: 1, newest: 1} {
		if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", id); n != want {
			t.Errorf("%s: %d live rows, want %d", id, n, want)
		}
	}
	if n := countWhere(t, pool, "registration", "client_id = $1", idleA); n != 1 {
		t.Errorf("the record of who made the deleted client is left for the prune: %d", n)
	}
	if _, err := m.Prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "registration", "client_id = $1", idleA); n != 0 {
		t.Errorf("the prune left the record of a deleted client: %d", n)
	}
	for _, id := range []string{idleB, newest} {
		issued(t, m, cfx{id: id}, "ann@example.com")
	}
	if _, err := add("d"); !errors.Is(err, errRegistrationFull) {
		t.Errorf("every client has a consent: %v", err)
	}
	m.reg.dcrMax.Default, m.reg.dcrPerIP.Default = 100, 1
	if _, err := add("c"); !errors.Is(err, errRegistrationAddress) {
		t.Errorf("every client of the address has a consent: %v", err)
	}
	if _, err := add("e"); err != nil {
		t.Errorf("another address: %v", err)
	}
}

// MCP-auth-sec-20 (MUST): the consent page of a client that made itself shows the host the user is sent to, for a registered client and for a document
// client alike, and it is the host of the redirect address this request names, not of another one the client has.
func TestTheConsentPageShowsTheRedirectHost_Spec_MCPauthsec20(t *testing.T) {
	t.Parallel()
	shown := func(body, want string) {
		t.Helper()
		i := strings.Index(body, `id="redirect_host"`)
		if i < 0 || !strings.Contains(body[i:], "<code>"+want+"</code>") {
			t.Errorf("the redirect host %q is not shown: %s", want, body)
		}
	}
	m, _, _ := pm(t)
	registrationOpen(m)
	signed(t, m, "ann@example.com", goodPassword, true)
	reg := dynamicClient(t, m, "Notes", "https://app.example.com:8443/cb", "https://other.example.org/cb")
	shown(consentPage(t, m, reg, "redirect_uri", "https://app.example.com:8443/cb"), "app.example.com:8443")
	shown(consentPage(t, m, reg, "redirect_uri", "https://other.example.org/cb"), "other.example.org")
	r, _ := newDocRig(t, true)
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{"https://app.example.com/cb", "https://other.example.org/cb"}}), 200, "")
	signed(t, r.m, "ann@example.com", goodPassword, true)
	shown(consentPage(t, r.m, r.client(), "redirect_uri", "https://app.example.com/cb"), "app.example.com")
	shown(consentPage(t, r.m, r.client(), "redirect_uri", "https://other.example.org/cb"), "other.example.org")
}
