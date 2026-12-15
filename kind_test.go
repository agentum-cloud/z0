// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// Deal is a resource whose rule allows everything and records who asked: the kind, the agent behind and the actor of each write.
type Deal struct{ Schema }

func (Deal) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

type dealAsk struct {
	Op                string
	Kind              Kind
	Via, Actor, Title string
}

var dealAsked struct {
	sync.Mutex
	asks []dealAsk
}

// dealSpy records who asks each write of Deal (spyOf); the allow-all row answers.
func dealSpy(_ context.Context, req Request) {
	if req.Op != OpGet && req.Op != OpList {
		dealAsked.Lock()
		t, _ := req.New["title"].(string)
		dealAsked.asks = append(dealAsked.asks, dealAsk{string(req.Op), req.Kind, req.Via, req.Actor, t})
		dealAsked.Unlock()
	}
}

func takeAsks() []dealAsk {
	dealAsked.Lock()
	defer dealAsked.Unlock()
	defer func() { dealAsked.asks = nil }()
	return append([]dealAsk(nil), dealAsked.asks...)
}

func kindVerifier(_ context.Context, tok string) (Principal, error) {
	p := Principal{Actor: "u-" + tok, Scopes: []string{"deals:view", "deals:write"}, Audience: bothAud} // outside the catalogue: the token is not checked
	switch tok {
	case "person":
		p.Kind = KindPerson
	case "agent":
		p.Kind, p.Via = KindAgent, "key-1"
	case "service":
		p.Kind = KindService
	case "unknown": // a verifier that says nothing
	default:
		k, odd := oddKinds[tok]
		if !odd {
			return Principal{}, ErrInvalidToken
		}
		p.Kind = k
	}
	return p, nil
}

// oddKinds are words a verifier may return that are not person, agent or service: z0 reads each as unknown, never passes it on; "system"
// is one, since no request is z0 itself.
var oddKinds = map[string]Kind{"Person": "Person", "PERSON": "PERSON", "admin": "admin", "padded": "person ", "system": "system"}

func (f *authFixture) post(t *testing.T, path, body, tok string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatalf("%s: %d %s", tok, w.Code, w.Body)
	}
}

// A Rule reads the kind of the principal, and the agent behind the write, as Request.Kind and Request.Via; a verifier that says nothing
// is unknown, never a person.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestARuleReadsTheKindAndTheAgentOfTheRequest(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	for tok, want := range map[string]dealAsk{
		"person":  {"create", KindPerson, "", "u-person", ""},
		"agent":   {"create", KindAgent, "key-1", "u-agent", ""},
		"service": {"create", KindService, "", "u-service", ""},
		"unknown": {"create", KindUnknown, "", "u-unknown", ""},
	} {
		takeAsks()
		f.post(t, "/deals", `{}`, tok)
		if got := takeAsks(); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %+v, want %+v", tok, got, want)
		}
	}
}

// A request with no Principal (no WithAuth) is unknown.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestARequestWithNoPrincipalIsUnknown(t *testing.T) {
	_, ts := postgresApp(t, []Interface{Deal{}})
	takeAsks()
	if c, b := send(t, "POST", ts.URL+"/deals", `{}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	if got := takeAsks(); len(got) != 1 || got[0].Kind != KindUnknown {
		t.Errorf("%+v", got)
	}
}

// MCP over HTTP carries the kind of the token.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestMCPCarriesTheKindOfTheToken(t *testing.T) {
	var created bool // the probe that draws the controls asks the rule as well: every ask carries the kind
	for _, k := range mcpCreateAsks(t, "agent") {
		if k.Kind != KindAgent || k.Via != "key-1" {
			t.Errorf("%+v", k)
		}
		created = created || k.Op == "create" && k.Title == "x"
	}
	if !created {
		t.Error("the create was not asked")
	}
}

// MCP over HTTP acts at most as an agent: a person's token is judged as an agent, as over stdio; an agent and a service keep theirs.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestMCPKindAtMostAgent(t *testing.T) {
	for tok, want := range map[string]Kind{"person": KindAgent, "agent": KindAgent, "service": KindService, "unknown": KindUnknown} {
		asks := mcpCreateAsks(t, tok)
		if len(asks) == 0 {
			t.Errorf("%s: the rule was not asked", tok)
		}
		for _, k := range asks {
			if k.Kind != want || k.Actor != "u-"+tok {
				t.Errorf("%s: %+v, want the kind %q", tok, k, want)
			}
		}
	}
}

// Allowed with the zero Principal asks as a visitor: a row marked "anonymous": true admits it, a row on an actor named "anonymous" does not.
func TestAllowedAsksAsAVisitor(t *testing.T) {
	t.Parallel()
	visitor := `{"key":"visitor","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	named := `{"key":"named","when":{"all":[{"field":"$actor.id","eq":"anonymous"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	ask := Request{Resource: "mailing", Op: OpCreate, New: map[string]any{"title": "x"}}
	for row, want := range map[string]bool{visitor: true, named: false} {
		a, err := pgNew(t, []Interface{Mailing{}, Deal{}}, WithSeed(mailingSeed(row)))
		if err != nil {
			t.Fatal(err)
		}
		err = Allowed(a.carry(t.Context()), ask, Principal{})
		if (err == nil) != want {
			t.Errorf("%s: %v, want allowed %v", row, err, want)
		}
		a.Close()
	}
}

// A visitor's write is admitted only by an allow row marked "anonymous": true (S15 lead ruling 2, 18.49): a row that does not
// mark it (none, or on the action) admits a signed-in person and refuses a visitor; a marked row admits the visitor.
func TestAVisitorWriteNeedsARowOnVisitors(t *testing.T) {
	t.Parallel()
	everyone := `{"key":"everyone","then":{"effect":"allow"}}`
	visitor := `{"key":"visitor","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true}]},"then":{"effect":"allow"}}`
	ask := Request{Resource: "mailing", Op: OpCreate, New: map[string]any{"title": "x"}}
	for _, c := range []struct {
		row            string
		person, anyone bool
	}{{everyone, true, false}, {anyoneCreates, true, false}, {visitor, false, true}} {
		a, err := pgNew(t, []Interface{Mailing{}, Deal{}}, WithSeed(mailingSeed(c.row)))
		if err != nil {
			t.Fatal(err)
		}
		if err := Allowed(a.carry(t.Context()), ask, Principal{Actor: "ann", Kind: KindPerson}); (err == nil) != c.person {
			t.Errorf("%s: a person's create: %v, want allowed %v", c.row, err, c.person)
		}
		if err := Allowed(a.carry(t.Context()), ask, Principal{}); (err == nil) != c.anyone {
			t.Errorf("%s: a visitor's create: %v, want allowed %v", c.row, err, c.anyone)
		}
		a.Close()
	}
}

// mcpCreateAsks creates a deal over MCP with the token and returns what the rule was asked.
func mcpCreateAsks(t *testing.T, tok string) []dealAsk {
	t.Helper()
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, tok)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	takeAsks()
	href := hrefOf(t, cs, "/deals")
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "x"}}); isErr {
		t.Fatal(text)
	}
	return takeAsks()
}

// Filer's hook writes a deal through the Writer: the inner write carries the kind of the outer one, unchanged.
type Filer struct{ Schema }

func (Filer) Fields() []Field { return []Field{String("title").MaxLen(20)} }
func (Filer) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		_, err := WriterFrom(ctx).Create("deal", map[string]any{"title": rec["title"]})
		return err
	}
}

//testhygiene:serial writes dealAsked, package state other tests share
func TestAWritersInnerWriteCarriesTheKind(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}, Filer{}})
	for _, tok := range []string{"person", "agent", "service", "unknown"} {
		takeAsks()
		f.post(t, "/filers", `{"title":"w"}`, tok)
		got := takeAsks()
		if len(got) != 1 || got[0].Op != "create" || got[0].Title != "w" || got[0].Actor != "u-"+tok || got[0].Kind != kindOf(tok) {
			t.Errorf("%s: %+v", tok, got)
		}
	}
}

func kindOf(tok string) Kind { p, _ := kindVerifier(context.Background(), tok); return p.Kind }

// apiCall is one request a handler sends through its api, as p when p is set.
type apiCall struct {
	p                  *Principal
	method, path, body string
}

// inAHandler sends the calls through the api of a handler, once, and returns their status codes in order.
func inAHandler(t *testing.T, calls []apiCall) []int {
	t.Helper()
	done := make(chan []int, 1)
	var first atomic.Bool
	h := Handler{Name: "h", Resources: []string{"deal"}, Func: func(ctx context.Context, api http.Handler, e Event) error {
		if !first.CompareAndSwap(false, true) { // the handler's own writes are events too
			return nil
		}
		var codes []int
		for _, c := range calls {
			cx := ctx
			if c.p != nil {
				cx = WithAuthority(ctx, As(*c.p))
			}
			req := httptest.NewRequestWithContext(cx, c.method, c.path, strings.NewReader(c.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			codes = append(codes, w.Code)
		}
		done <- codes
		return nil
	}}
	a, err := pgNew(t, []Interface{Deal{}}, append(allowAllSeed([]Interface{Deal{}}), withHandler(h))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	takeAsks()
	if c, b := send(t, "POST", ts.URL+"/deals", `{"title":"seed"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	select {
	case codes := <-done:
		return codes
	case <-time.After(pgtest.Patience):
		t.Fatal("the handler did not finish")
	}
	return nil
}

func dealPost(p *Principal, title string) apiCall {
	return apiCall{p, "POST", "/deals", `{"title":"` + title + `"}`}
}

// A handler's api: a request with WithAuthority(As(p)) runs as p, its kind kept, never narrowed (18.4a: presence is the direct row), and
// never raised (unknown stays unknown, and so does a word that is not a kind, "system" included); one without is the handler's own write,
// with no actor and the kind unknown (D234).
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAHandlerAPIRunsAsItsAuthorityWithNoNarrowing(t *testing.T) {
	calls := []apiCall{
		dealPost(&Principal{Actor: "pat", Kind: KindPerson, Via: "bot"}, "p"),
		dealPost(&Principal{Actor: "pat", Kind: KindUnknown}, "u"),
		dealPost(nil, "none"),
	}
	want := map[string]dealAsk{
		"p":    {"create", KindPerson, "bot", "pat", "p"},
		"u":    {"create", KindUnknown, "", "pat", "u"},
		"none": {"create", KindUnknown, "", "", "none"},
	}
	for w := range oddKinds {
		title := "odd-" + w
		calls = append(calls, dealPost(&Principal{Actor: "pat", Kind: oddKinds[w]}, title))
		want[title] = dealAsk{"create", KindUnknown, "", "pat", title}
	}
	for i, c := range inAHandler(t, calls) {
		if c != 201 {
			t.Fatalf("call %d: %d", i, c)
		}
	}
	asks := map[string]dealAsk{}
	for _, k := range takeAsks() {
		asks[k.Title] = k
	}
	for title, w := range want {
		if asks[title] != w {
			t.Errorf("%s: %+v, want %+v", title, asks[title], w)
		}
	}
}

// The Scopes and CheckScopes of WithPrincipal reach the handler's api: a read-only principal reads and cannot write, one with the create
// scope creates, and none of them gets more than it holds.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAHandlerAPIChecksTheScopesOfWithPrincipal(t *testing.T) {
	read := &Principal{Actor: "pat", Scopes: []string{"deals:list", "deals:read"}, CheckScopes: true}
	write := &Principal{Actor: "pat", Scopes: []string{"deals:create"}, CheckScopes: true}
	none := &Principal{Actor: "pat", CheckScopes: true}
	unchecked := &Principal{Actor: "pat"}
	get := func(p *Principal) apiCall { return apiCall{p, "GET", "/deals", ""} }
	calls := []apiCall{get(read), dealPost(read, "r"), dealPost(write, "w"), get(none), dealPost(none, "n"), dealPost(unchecked, "c")}
	want := []int{200, 403, 201, 403, 403, 201}
	for i, c := range inAHandler(t, calls) {
		if c != want[i] {
			t.Errorf("call %d: %d, want %d", i, c, want[i])
		}
	}
}

// A word that is not one of the four kinds is unknown on every route a principal takes: REST, /batch, MCP over HTTP and stdio.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAWordThatIsNotAKindIsUnknown(t *testing.T) {
	f := newAuth(t, kindVerifier, []Interface{Deal{}})
	a := authConfig{resource: authRes, verify: kindVerifier}
	for tok := range oddKinds {
		takeAsks()
		f.post(t, "/deals", `{}`, tok)
		if w := f.send(t, "/batch", `{"operations":[{"resource":"deals","op":"create","body":{}}]}`, bearerOf(tok)...); w.Code != 200 {
			t.Fatalf("%s: /batch %d %s", tok, w.Code, w.Body)
		}
		asks := takeAsks()
		if len(asks) != 2 {
			t.Errorf("%s: %+v", tok, asks)
		}
		for _, k := range append(asks, mcpCreateAsks(t, tok)...) {
			if k.Kind != KindUnknown {
				t.Errorf("%s: %+v", tok, k)
			}
		}
		if p, err := a.stdio(context.Background(), tok); err != nil || p.Kind != KindUnknown {
			t.Errorf("%s over stdio: %q %v", tok, p.Kind, err)
		}
	}
}

// A10: the public ServeHTTP reads no WithAuthority: the request runs with no actor and no kind.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestWithAuthorityIsIgnoredByServeHTTP(t *testing.T) {
	a, err := pgNew(t, []Interface{Deal{}}, allowAllSeed([]Interface{Deal{}})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ctx := WithAuthority(context.Background(), As(Principal{Actor: "pat", Kind: KindPerson}))
	req := httptest.NewRequestWithContext(ctx, "POST", "/deals", strings.NewReader(`{}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	takeAsks()
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	var o struct {
		CreatedBy string `json:"created_by"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	if got := takeAsks(); w.Code != 201 || o.CreatedBy != "" || len(got) != 1 || got[0].Kind != KindUnknown || got[0].Actor != "" {
		t.Errorf("%d %s %+v", w.Code, w.Body, got)
	}
}

// z0 mcp over stdio: the principal of Z0_TOKEN is an agent at most.
func TestStdioNarrowsAPersonToAnAgent(t *testing.T) {
	t.Parallel()
	a := authConfig{resource: authRes, verify: kindVerifier}
	for tok, want := range map[string]Kind{"person": KindAgent, "agent": KindAgent, "service": KindService, "unknown": KindUnknown, "system": KindUnknown} {
		p, err := a.stdio(context.Background(), tok)
		if err != nil || p.Kind != want {
			t.Errorf("%s: %v %v", tok, p.Kind, err)
		}
	}
}

// A kind never rises: narrowing is a minimum, with unknown the lowest, and the zero Principal is unknown.
func TestAKindNeverRises(t *testing.T) {
	t.Parallel()
	ks := []Kind{KindPerson, KindAgent, KindService, KindUnknown}
	for _, c := range ks { // a stray word ranks with unknown: lowered to unknown by anything, never kept
		if got := model.NarrowKind("system", c); got != KindUnknown {
			t.Errorf("system narrowed to %q: %q", c, got)
		}
	}
	for _, k := range ks { // a ceiling that is a stray word raises nothing: the answer is unknown, never the word
		if got := model.NarrowKind(k, "system"); got != KindUnknown {
			t.Errorf("%q narrowed to the system: %q", k, got)
		}
	}
	for i, k := range ks {
		for j, c := range ks {
			if got, want := model.NarrowKind(k, c), ks[max(i, j)]; got != want {
				t.Errorf("%q narrowed to %q: %q", k, c, got)
			}
		}
	}
	if (Principal{}).Kind != KindUnknown {
		t.Error("the zero Principal is not unknown")
	}
	// the words are wire values: the key column, the claim of oidc and the body of a mint
	if KindPerson != "person" || KindAgent != "agent" || KindService != "service" || KindUnknown != "" {
		t.Errorf("the kind words changed: %q %q %q %q", KindPerson, KindAgent, KindService, KindUnknown)
	}
}

// ParseKind is the one vocabulary: three words give their kinds, every other word, the system's and a wrong case included, is unknown.
func TestParseKindIsTheOneVocabulary(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]Kind{"person": KindPerson, "agent": KindAgent, "service": KindService, "system": KindUnknown, "": KindUnknown,
		"Person": KindUnknown, "admin": KindUnknown, "person ": KindUnknown} {
		if got := ParseKind(in); got != want {
			t.Errorf("ParseKind(%q) = %q, want %q", in, got, want)
		}
	}
}

// A verifier that returns "system" gets unknown on every path: TestAWordThatIsNotAKindIsUnknown runs it over REST, /batch, MCP
// and stdio ("system" is one of its words); here the principal a rule reads carries unknown as well.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAVerifiersSystemKindIsUnknown(t *testing.T) {
	f := newAuth(t, func(context.Context, string) (Principal, error) {
		return Principal{Actor: "u", Kind: "system", Scopes: []string{"deals:view", "deals:write"}, Audience: bothAud}, nil
	}, []Interface{Deal{}})
	takeAsks()
	f.post(t, "/deals", `{}`, "x")
	asks := takeAsks()
	if len(asks) == 0 {
		t.Fatal("the rule was not asked")
	}
	for _, k := range asks {
		if k.Kind != KindUnknown || k.Actor != "u" {
			t.Errorf("%+v", k)
		}
	}
}

// A handler's write-back without WithAuthority reaches the rule as the handler's own write: no actor, the kind unknown (D234; it was a
// service before 18.4a, round table 55 B).
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestAHandlersWriteBackIsUnknownWithNoActor(t *testing.T) {
	if codes := inAHandler(t, []apiCall{dealPost(nil, "wb")}); len(codes) != 1 || codes[0] != 201 {
		t.Fatalf("%v", codes)
	}
	var found bool
	for _, k := range takeAsks() {
		if k.Title == "wb" {
			found = true
			if k.Kind != KindUnknown || k.Actor != "" || k.Via != "" {
				t.Errorf("%+v", k)
			}
		}
	}
	if !found {
		t.Error("the write-back was not asked")
	}
}

// Mailing has no Go rule: the permission table of WithSeed judges it.
type Mailing struct{ Schema }

func (Mailing) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// mailingSeed is a permission table of mailing: anyone creates, and the invoice-mailer row of round table 55 B.
func mailingSeed(rows ...string) []byte {
	return []byte(`[{"name":"mailings","resource":"mailing","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

const (
	anyoneCreates = `{"key":"anyone-creates","when":{"all":[{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	invoiceMailer = `{"key":"invoice-mailer","when":{"all":[{"field":"$request.handler","eq":"send_invoice"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}`
)

// No request is z0 itself (round table 55 B): "system" is no kind a row may test, so a table that names it stops the start.
func TestNoSystemKind(t *testing.T) {
	t.Parallel()
	if slices.Contains(dec.Kinds, "system") {
		t.Errorf("the kinds a row may test hold the system: %v", dec.Kinds)
	}
	system := `{"key":"z0","when":{"all":[{"field":"$request.kind","eq":"system"}]},"then":{"effect":"allow"}}`
	if a, err := pgNew(t, []Interface{Mailing{}}, WithSeed(mailingSeed(anyoneCreates, system))); err == nil {
		a.Close()
		t.Error("a row on $request.kind \"system\" started")
	}
}

// A handler's write-back without WithPrincipal is told by $request.handler: the invoice-mailer row admits the patch of the handler
// send_invoice (a handler's name is [a-z][a-z0-9_]*), and neither another handler's nor a client's.
func TestTheInvoiceMailerRowAdmitsOnlyItsHandler(t *testing.T) {
	t.Parallel()
	codes := make(chan [2]any, 2)
	patcher := func(name, title string) Handler {
		return Handler{Name: name, Resources: []string{"mailing"}, Func: func(ctx context.Context, api http.Handler, e Event) error {
			if e.Op != OpCreate {
				return nil
			}
			req := httptest.NewRequestWithContext(ctx, "PATCH", "/mailings/"+e.RecordID, strings.NewReader(`{"title":"`+title+`"}`))
			req.Header.Set("Content-Type", "application/merge-patch+json")
			req.Header.Set("If-Match", `"1"`)
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			codes <- [2]any{name, w.Code}
			return nil
		}}
	}
	a, err := pgNew(t, []Interface{Mailing{}}, WithSeed(mailingSeed(anyoneCreates, invoiceMailer)),
		withHandler(patcher("send_invoice", "sent")), withHandler(patcher("other", "other")))

	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	c, b := send(t, "POST", ts.URL+"/mailings", `{"title":"a"}`, "")
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	got := map[any]any{}
	for range 2 {
		select {
		case c := <-codes:
			got[c[0]] = c[1]
		case <-time.After(pgtest.Patience):
			t.Fatalf("the handlers did not finish: %v", got)
		}
	}
	if got["send_invoice"] != 200 || got["other"] == 200 {
		t.Errorf("codes %v, want send_invoice 200 and other refused", got)
	}
	var o struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(b), &o)
	if c, _, body := hdo(t, "PATCH", ts.URL+"/mailings/"+o.ID, `{"title":"x"}`, "If-Match", `"2"`, "Content-Type", "application/merge-patch+json"); c < 400 {
		t.Errorf("a client's patch: %d %s", c, body)
	}
}

// The mcp command over stdio with neither Z0_ACTOR nor WithAuth has no actor and is unknown; with Z0_ACTOR it is that actor, unknown as well.
//
//testhygiene:serial writes dealAsked, package state other tests share
func TestStdioWithoutAnActorIsUnknown(t *testing.T) {
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/deals","control":"create","input":{"title":"stdio"}}}}` + "\n"
	for _, c := range []struct {
		env   []string
		actor string
		kind  Kind
	}{{nil, "", KindUnknown}, {[]string{"Z0_ACTOR", "ann"}, "ann", KindUnknown}} {
		takeAsks()
		out, errs, code := mcpCommandRunOf(t, []Interface{Deal{}}, in, 2, pgEnv(t, []Interface{Deal{}}, c.env...))
		if code != 0 {
			t.Fatalf("exit %d %s: %s", code, errs, out)
		}
		warning := "z0: warning: Z0_ACTOR is not set: requests run with no user and an unknown kind, and records you create have no owner; set Z0_ACTOR\n"
		if got := strings.Contains(quiet(errs), warning); got != (c.actor == "") {
			t.Errorf("%v: the warning is %v in %q", c.env, got, errs)
		}
		var found bool
		for _, k := range takeAsks() {
			if k.Title == "stdio" {
				found = true
				if k.Actor != c.actor || k.Kind != c.kind {
					t.Errorf("%v: %+v", c.env, k)
				}
			}
		}
		if !found {
			t.Errorf("%v: the create was not asked", c.env)
		}
	}
}
