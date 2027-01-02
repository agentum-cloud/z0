// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/engine"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- authority ----

// The cases of the law one_authority_two_transports that no other test holds, and the one rule of a caller's marked question.

// apiAs sends a POST of body to /plural through the api of the handler app_mod of a, as auth when auth is set, and answers the status.
func apiAs(a *App, ctx context.Context, auth *Authority, plural, body string) int {
	if auth != nil {
		ctx = WithAuthority(ctx, *auth)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/"+plural, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handlerAPI(a.h, "app_mod").ServeHTTP(w, req)
	return w.Code
}

// stamp is what a write leaves: the record's created_by, created_kind and created_via, and its outbox row's actor and internal_by.
type stamp struct{ by, kind, via, actor, internalBy string }

func stampOf(t *testing.T, pool *pgxpool.Pool, table, body string) stamp {
	t.Helper()
	var s stamp
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(r.created_by, ''), coalesce(r.created_kind, ''), coalesce(r.created_via, ''),
		coalesce(o.actor, ''), coalesce(o.internal_by, '') FROM `+table+` r JOIN z0_outbox o ON o.record_id = r.id AND o.handler = 'app_mod'
		WHERE r.body = $1`, body).Scan(&s.by, &s.kind, &s.via, &s.actor, &s.internalBy); err != nil {
		t.Fatalf("the stamp of %s %q: %v", table, body, err)
	}
	return s
}

// askedOf is the request the rule of mod_rowed was asked for the record whose body is body.
func askedOf(body string) (Request, bool) {
	modSeen.mu.Lock()
	defer modSeen.mu.Unlock()
	for _, r := range modSeen.asked {
		if r.New["body"] == body {
			return r, true
		}
	}
	return Request{}, false
}

// one_authority_two_transports: As, AsHandler and AsHandlerFor, each on the Do and on the api write-back, allowed (mod_rowed) and
// refused (mod_bare): the same verdict, the same stamp and outbox row, and the same request asked of the rule.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestOneAuthorityIsOneRequestOnBothTransports(t *testing.T) {
	h, opt := plugHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
	a, pool := modApp(t, opt)
	ctx := a.Context(t.Context())
	pat := Principal{Actor: "pat", Kind: KindPerson, Via: "bot"}
	for _, c := range []struct {
		name string
		auth Authority
		want stamp
	}{
		{"as", As(pat), stamp{"pat", "person", "bot", "pat", "application"}},
		{"handler", AsHandler(h), stamp{"", "", "", "", "app_mod"}},
		{"for", AsHandlerFor(h, pat), stamp{"pat", "person", "bot", "pat", "app_mod"}},
	} {
		for _, res := range []struct {
			name, plural string
			ok           bool
		}{{"mod_rowed", "mod_roweds", true}, {"mod_bare", "mod_bares", false}} {
			doBody, apiBody := "do-"+c.name, "api-"+c.name
			doErr := Do(ctx, c.auth, create(res.name, map[string]any{"body": doBody}))
			code := apiAs(a, ctx, &c.auth, res.plural, `{"body":"`+apiBody+`"}`)
			if res.ok && (doErr != nil || code != http.StatusCreated) || !res.ok && (!errors.Is(doErr, ErrForbidden) || code != http.StatusForbidden) {
				t.Errorf("%s on %s: the Do %v, the api %d; want both allowed: %v", c.name, res.name, doErr, code, res.ok)
				continue
			}
			if !res.ok {
				continue
			}
			if d, p := stampOf(t, pool, res.plural, doBody), stampOf(t, pool, res.plural, apiBody); d != c.want || p != c.want {
				t.Errorf("%s: the Do stamped %+v, the api %+v, want %+v on both", c.name, d, p, c.want)
			}
			d, okD := askedOf(doBody)
			p, okP := askedOf(apiBody)
			if !okD || !okP || d.Actor != p.Actor || d.Kind != p.Kind || d.Via != p.Via || d.Handler != p.Handler || c.name == "as" && d.Handler != "" {
				t.Errorf("%s: the rule was asked %+v by the Do and %+v by the api", c.name, d, p)
			}
		}
	}
}

// AuthOpen admits a person by the kind alone; AuthConfirm wants a person who acts for themselves (the confirm row of docs/policy-reference.md).
type (
	AuthOpen    struct{ Schema }
	AuthConfirm struct{ Schema }
)

func (AuthOpen) Fields() []Field    { return []Field{String("body").MaxLen(20).Default("")} }
func (AuthConfirm) Fields() []Field { return []Field{String("body").MaxLen(20).Default("")} }

// A handler acting for a person (Do of AsHandlerFor, its api write-back) and a module's Do of As carry the person's kind with
// no narrowing, so a row on the kind alone admits all three; the confirm row (the direct row) refuses all three, with a login token kind in the
// claims of the Principal too (As and AsHandlerFor drop it). The request's own Principal passes it: TestOnlyAVerifierSaysALogin.
func TestAPersonRowAdmitsAHandlerForAPersonAndTheConfirmRowWantsALogin(t *testing.T) {
	t.Parallel()
	h, opt := plugHandler(Handler{Name: "app_mod"})
	schemas := []Interface{AuthOpen{}, AuthConfirm{}}
	a, err := pgNew(t, schemas, append(seedTables(
		table{AuthOpen{}, `[{"key":"p","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]`},
		table{AuthConfirm{}, `[{"key":"p","when":{"all":[{"field":"$request.kind","eq":"person"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}}]`}),
		opt)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	ctx := a.Context(t.Context())
	bare := Principal{Actor: "pat", Kind: KindPerson}
	own := Principal{Actor: "pat", Kind: KindPerson, Claims: map[string]any{"token_kind": "session"}}
	for _, c := range []struct {
		p                Principal
		plural, resource string
		ok               bool
	}{{bare, "auth_opens", "auth_open", true}, {own, "auth_opens", "auth_open", true}, {bare, "auth_confirms", "auth_confirm", false}, {own, "auth_confirms", "auth_confirm", false}} {
		forP := AsHandlerFor(h, c.p)
		doAs := Do(ctx, As(c.p), create(c.resource, map[string]any{}))
		doFor := Do(ctx, forP, create(c.resource, map[string]any{}))
		api := apiAs(a, ctx, &forP, c.plural, `{}`)
		if c.ok && (doAs != nil || doFor != nil || api != http.StatusCreated) ||
			!c.ok && (!errors.Is(doAs, ErrForbidden) || !errors.Is(doFor, ErrForbidden) || api != http.StatusForbidden) {
			t.Errorf("%s by %v: Do(As) %v, Do(AsHandlerFor) %v, api %d; want allowed: %v", c.resource, c.p.Claims, doAs, doFor, api, c.ok)
		}
	}
}

// A delivery's Do and its api write-back are of the request that made the event (Event.RequestID); a Do on a bare context mints an id of
// its own, a new one each time.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestADeliveryWritesUnderItsEventsRequestID(t *testing.T) {
	got := make(chan string, 1)
	var h Handler
	h, opt := plugHandler(Handler{Name: "app_mod", Resources: []string{"mod_note"}, Func: func(ctx context.Context, api http.Handler, e Event) error {
		if e.Op != OpCreate {
			return nil
		}
		if err := Do(ctx, AsHandler(h), create("mod_line", map[string]any{"memo": "do"})); err != nil {
			return err
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mod_lines", strings.NewReader(`{"memo":"api"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			return errors.New(w.Body.String())
		}
		got <- e.RequestID
		return nil
	}})
	a, pool := modApp(t, opt, withHandler(Handler{Name: "rec", Func: (&sink{}).handle}))
	ctx := a.Context(t.Context())
	if err := Do(ctx, As(ann), create("mod_note", map[string]any{"body": "go"})); err != nil {
		t.Fatal(err)
	}
	var id string
	select {
	case id = <-got:
	case <-time.After(pgtest.Patience):
		t.Fatal("the handler did not write")
	}
	for _, f := range []string{"bare-1", "bare-2"} {
		if err := Do(ctx, As(ann), create("mod_line", map[string]any{"memo": f})); err != nil {
			t.Fatal(err)
		}
	}
	idOf := func(memo string) string {
		var s string
		if err := pool.QueryRow(t.Context(), `SELECT coalesce(o.request_id, '') FROM z0_outbox o JOIN mod_lines l ON l.id = o.record_id AND o.handler = 'rec'
			WHERE l.memo = $1`, memo).Scan(&s); err != nil {
			t.Fatalf("the outbox row of %q: %v", memo, err)
		}
		return s
	}
	if id == "" || idOf("do") != id || idOf("api") != id {
		t.Errorf("the event's request id %q; the Do wrote under %q, the api under %q", id, idOf("do"), idOf("api"))
	}
	if b1, b2 := idOf("bare-1"), idOf("bare-2"); b1 == "" || b2 == "" || b1 == b2 || b1 == id {
		t.Errorf("two Dos on a bare context wrote under %q and %q, want two new ids", b1, b2)
	}
}

// A Principal with no actor and a token (a kind, a login claim) is refused everywhere: the Do of As and of AsHandlerFor, the api
// under either, and Allowed.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAnActorlessPrincipalWithATokenCannotAct(t *testing.T) {
	h, opt := plugHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	p := Principal{Kind: KindPerson, Claims: map[string]any{"token_kind": "session"}} // mod_rowed's person row would admit it
	for name, auth := range map[string]Authority{"As": As(p), "AsHandlerFor": AsHandlerFor(h, p)} {
		if err := Do(ctx, auth, create("mod_rowed", map[string]any{})); err == nil || !strings.Contains(err.Error(), "cannot act here") {
			t.Errorf("the Do of %s: %v, want a refusal", name, err)
		}
		if code := apiAs(a, ctx, &auth, "mod_roweds", `{}`); code != http.StatusForbidden {
			t.Errorf("the api under %s: %d, want 403", name, code)
		}
	}
	if err := Allowed(ctx, Request{Resource: "mod_rowed", Op: OpCreate, New: map[string]any{"body": "x"}}, p); !errors.Is(err, ErrForbidden) {
		t.Errorf("Allowed: %v, want ErrForbidden", err)
	}
}

// One rule: a caller's question is never marked. Allowed drops the Internal and the Handler a caller puts in req, so a row on
// $request.handler does not answer it (mod_gated) and the question is still asked, not refused (mod_rowed's person row). z0's own
// question, allowedAs, the one MayCreate's create question takes, keeps the mark: the row on $request.handler answers yes.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAllowedDropsACallersMarkAndZ0sOwnQuestionKeepsIt(t *testing.T) {
	_, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	gated := Request{Resource: "mod_gated", Op: OpCreate, New: map[string]any{"memo": "x"}, Handler: "app_mod"}
	if err := Allowed(ctx, gated, Principal{Actor: "pat"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("a caller's marked question on the handler's row: %v, want ErrForbidden", err)
	}
	rowed := Request{Resource: "mod_rowed", Op: OpCreate, New: map[string]any{"body": "x"}, Handler: "app_mod"}
	if err := Allowed(ctx, rowed, Principal{Actor: "pat", Kind: KindPerson}); err != nil {
		t.Errorf("a caller's marked question a person's row admits: %v, want yes (the mark dropped, not refused)", err)
	}
	if err := allowedAs(ctx, gated, Principal{Actor: "pat"}); err != nil {
		t.Errorf("z0's own marked question of an actor on the handler's row: %v, want yes", err)
	}
}

// A question asked inside a Do of AsHandler is never the handler's own, though the ctx of the Do carries the mark: a person and a
// visitor are refused on the row of $request.handler, and the handler's own create is admitted (the control).
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAQuestionInAHandlersDoIsNotTheHandlers(t *testing.T) {
	h, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	err := Do(ctx, AsHandler(h), func(tx Tx) error {
		gated := Request{Resource: "mod_gated", Op: OpCreate, New: map[string]any{"memo": "x"}}
		for name, p := range map[string]Principal{"a person": {Actor: "pat", Kind: KindPerson}, "a visitor": {}} {
			if err := Allowed(tx.Context(), gated, p); !errors.Is(err, ErrForbidden) {
				t.Errorf("%s asked inside the handler's Do: %v, want ErrForbidden", name, err)
			}
		}
		_, err := tx.Create("mod_gated", gated.New)
		return err
	})
	if err != nil {
		t.Errorf("the handler's own create: %v, want yes", err)
	}
}

// The masked read of a Hook of a write made by AsHandlerFor(h, p) is p's read, not the handler's: a record whose only get row is
// $request.handler = h is not found.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAMaskedReadInAHandlersWriteIsNotTheHandlers(t *testing.T) {
	h, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	var id string
	if err := Do(ctx, AsHandler(h), func(tx Tx) error {
		rec, err := tx.Create("mod_gated", map[string]any{"memo": "x"})
		id, _ = rec["id"].(string)
		return err
	}); err != nil || id == "" {
		t.Fatalf("the gated record: %q, %v", id, err)
	}
	modSeen.mu.Lock()
	modSeen.readID, modSeen.readFound = id, true // true unless the Hook ran and found nothing
	modSeen.mu.Unlock()
	if err := Do(ctx, AsHandlerFor(h, ann), create("mod_hooked", map[string]any{"body": "readgated"})); err != nil {
		t.Fatal(err)
	}
	modSeen.mu.Lock()
	found := modSeen.readFound
	modSeen.mu.Unlock()
	if found {
		t.Error("the masked read in the Hook of a handler's write found the record the handler's row admits, want not found")
	}
}

// A row admits the owner and the handler. An outside request from the owner may create a version.
// Code cannot, even with that row, the owner's identity and the handler's mark together.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestMayCreateAndTheWriteAgreeUnderEachAuthority(t *testing.T) {
	m, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt, owned)
	ctx := a.Context(t.Context())
	owner := Principal{Actor: tableOwner, Kind: KindPerson}
	var did string
	if err := Do(ctx, As(owner), func(tx Tx) error {
		ds, err := tx.List("decision", 1, Eq("resource", "mod_line"))
		if err == nil && len(ds) == 1 {
			did, _ = ds[0]["id"].(string)
		}
		return err
	}); err != nil || did == "" {
		t.Fatalf("the decision of mod_line: %q, %v", did, err)
	}
	activate(t, a, "", decision{}, `[{"key":"owners","when":{"field":"$actor.id","in":["`+tableOwner+`"]},"then":{"effect":"allow"}},`+
		`{"key":"mod","when":{"all":[{"field":"$request.handler","eq":"app_mod"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}]`) // the edge of a version reads its decision
	activate(t, a, "", decisionVersion{}, `[{"key":"owners","when":{"all":[{"field":"$request.action","in":["get","list","create","delete"]},`+
		`{"field":"$actor.id","in":["`+tableOwner+`"]}]},"then":{"effect":"allow"}},`+
		`{"key":"mod","when":{"field":"$request.handler","eq":"app_mod"},"then":{"effect":"allow"}}]`)
	body := map[string]any{"decision_id": did, "table": tableOf("[]")}
	for name, auth := range map[string]Authority{
		"AsHandler":    AsHandler(m),
		"AsHandlerFor": AsHandlerFor(m, owner),
		"an owner":     As(owner),
		"a person":     As(ann),
		"a visitor":    As(Principal{}),
	} {
		err := Do(ctx, auth, create("decision_version", body))
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: the write of a version answered %v, want forbidden", name, err)
		}
	}
	for _, who := range []Principal{owner, ann, {}} {
		ask := via(model.WithActor(t.Context(), model.Actor{ID: who.Actor, Kind: who.Kind}), a)
		code, answer := ask("POST", "/decision_versions", body)
		if who.Actor == owner.Actor && code != 201 || who.Actor != owner.Actor && code != 403 {
			t.Errorf("outside request of %q: %d %s", who.Actor, code, answer)
		}
	}
}

// AuthFresh admits a request whose login is known: one that has an amr or an age of its login.
type AuthFresh struct{ Schema }

func (AuthFresh) Fields() []Field { return []Field{String("body").MaxLen(20).Default("")} }

// loginClaims are the claims a verifier gives a person's login.
func loginClaims() map[string]any {
	return map[string]any{"token_kind": "session", "amr": []string{"pwd", "otp"}, "auth_time": time.Now().Unix()}
}

// loginApp is an app with the rows of AuthConfirm (a login, the direct row) and AuthFresh (a known amr or login age), and with edge set behind
// a verifier whose token "login" is pat's login (the api of a handler is then no door for a test: the edge asks for the token). saved answers
// the Principal the edge gave the last request.
func loginApp(t *testing.T, edge bool) (a *App, h Handler, saved func() Principal) {
	t.Helper()
	h, opt := plugHandler(Handler{Name: "app_mod"})
	var mu sync.Mutex
	var last Principal
	verify := func(_ context.Context, tok string) (Principal, error) {
		if tok != "login" {
			return Principal{}, ErrInvalidToken
		}
		return Principal{Actor: "pat", Kind: KindPerson, Audience: restAud, Claims: loginClaims()}, nil
	}
	capture := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, ok := PrincipalFrom(r.Context()); ok {
				mu.Lock()
				last = p
				mu.Unlock()
			}
			next.ServeHTTP(w, r)
		})
	})
	opts := append(seedTables(
		table{AuthConfirm{}, `[{"key":"p","when":{"all":[{"field":"$request.kind","eq":"person"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}}]`},
		table{AuthFresh{}, `[{"key":"amr","when":{"field":"$request.amr","ne":null},"then":{"effect":"allow"}},` +
			`{"key":"age","when":{"field":"$request.auth_age","ne":null},"then":{"effect":"allow"}}]`}), opt)
	if edge {
		opts = append(opts, WithAuth(authRes, verify, "https://idp.example.com"), capture)
	}
	a, err := pgNew(t, []Interface{AuthConfirm{}, AuthFresh{}}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return a, h, func() Principal { mu.Lock(); defer mu.Unlock(); return last }
}

// post sends a POST of {} to path with the bearer token of the verifier, through the whole edge, and answers the status.
func post(a *App, path, bearer string) int {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	return w.Code
}

// Only a verifier of a request says a login happened. The Principal the request's own edge built passes the confirm row and
// the rows on the amr and the login age; the same Principal given to As or AsHandlerFor (a replay: a handler saved it, a later delivery acts
// as it) is no login, and neither is a Principal code made with the claims by hand. Do and the api under the Authority agree.
func TestOnlyAVerifierSaysALogin(t *testing.T) {
	t.Parallel()
	a, _, saved := loginApp(t, true)
	if code := post(a, "/auth_confirms", "login"); code != http.StatusCreated {
		t.Fatalf("the confirm row refused the request's own login: %d", code)
	}
	if code := post(a, "/auth_freshes", "login"); code != http.StatusCreated {
		t.Fatalf("the rows on the amr and the age refused the request's own login: %d", code)
	}
	replay := saved()
	if replay.Claims["token_kind"] != "session" {
		t.Fatalf("the edge's Principal carries no login: %v", replay.Claims)
	}
	plain, h, _ := loginApp(t, false) // the api of a handler under an Authority: an app with no edge to ask for a token
	ctx := plain.Context(t.Context())
	byHand := Principal{Actor: "pat", Kind: KindPerson, Claims: loginClaims()}
	for pname, p := range map[string]Principal{"a replay": replay, "by hand": byHand} {
		for aname, auth := range map[string]Authority{"As": As(p), "AsHandlerFor": AsHandlerFor(h, p)} {
			for _, c := range []struct{ resource, plural string }{{"auth_confirm", "auth_confirms"}, {"auth_fresh", "auth_freshes"}} {
				if err := Do(ctx, auth, create(c.resource, map[string]any{})); !errors.Is(err, ErrForbidden) {
					t.Errorf("%s, Do(%s) of %s: %v, want ErrForbidden", pname, aname, c.resource, err)
				}
				if code := apiAs(plain, ctx, &auth, c.plural, `{}`); code != http.StatusForbidden {
					t.Errorf("%s, the api under %s of %s: %d, want 403", pname, aname, c.resource, code)
				}
			}
		}
	}
}

// Allowed asks and executes nothing, so it keeps the claims of the Principal it is given: the request's own Principal is answered yes by the
// rows of a login, as the request itself would be (the module that asks may skip the question anyway).
func TestAllowedKeepsTheLoginClaims(t *testing.T) {
	t.Parallel()
	a, _, _ := loginApp(t, false)
	ctx := a.Context(t.Context())
	p := Principal{Actor: "pat", Kind: KindPerson, Claims: loginClaims()}
	for _, r := range []string{"auth_confirm", "auth_fresh"} {
		if err := Allowed(ctx, Request{Resource: r, Op: OpCreate, New: map[string]any{}}, p); err != nil {
			t.Errorf("Allowed of %s with a login: %v, want yes", r, err)
		}
	}
}

// ---- flow_authority ----

// A run that has waited acts as it did before it waited, on its pinned version: the flow's account on behalf of its starter, judged by the
// rows of today. Whoever's write woke it lends it nothing, and what an agent may do stays bounded through the wait (scenario 18).

// A Chargeback is approved by a move whose Hook writes who approved: approved_kind is the kind of the approver as the request carried it, never a
// value of the body (z0's Generated() is a value the database gives; a field only a Hook keeps is what a Hook is for).
type Chargeback struct{ Schema }

// chargebackNoPay is true for the app that starts again without the operation pay (TestRemovedOperationIncident).
var chargebackNoPay bool

func (Chargeback) Fields() []Field {
	return []Field{
		Int("amount").Min(0),
		Enum("status").Values("new", "approved", "paid").Default("new").Strict().Filter(),
		String("approved_kind").MaxLen(20).Optional(),
	}
}

func (Chargeback) Actions() []Action {
	ms := []Action{Act("approve").Sets("status", "approved").From("new")}
	if !chargebackNoPay {
		ms = append(ms, Act("pay").Sets("status", "paid").From("approved"))
	}
	return ms
}

func (Chargeback) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		switch {
		case req.Op == OpDelete || req.Op == OpRestore:
		case req.Action == "approve":
			rec["approved_kind"] = string(req.Kind)
		case req.Old == nil && rec["approved_kind"] != nil, req.Old != nil && rec["approved_kind"] != req.Old["approved_kind"]:
			return errors.New("approved_kind is written by the approval alone")
		}
		return nil
	}
}

// A Remittance is the payment of a chargeback.
type Remittance struct{ Schema }

func (Remittance) Fields() []Field { return []Field{Int("amount").Min(0)} }
func (Remittance) Edges() []Edge   { return []Edge{To("chargeback", Chargeback{})} }

func init() {
	rowsOf[reflect.TypeOf(Chargeback{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Remittance{})] = "[" + allowRow + "]"
}

// asTestActor makes the request of the actor of the header X-Test-Actor, id:kind or id:kind:via (an agent that acts for the person id); none is
// ann, a person, unless the request already has an actor.
var asTestActor = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("X-Test-Actor"); h != "" {
			id, rest, _ := strings.Cut(h, ":")
			kind, via, _ := strings.Cut(rest, ":")
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: id, Kind: Kind(kind), Via: via}))
		} else if model.ActorFrom(r.Context()).ID == "" {
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindPerson}))
		}
		next.ServeHTTP(w, r)
	})
})

// chargebackRows: people do everything; an agent makes, reads, patches and approves, but never what it made itself; the flow reads, and pays
// only a chargeback a person approved; extra rows are added (a deny among them wins).
func chargebackRows(fid string, extra ...string) string {
	rows := append(chargebackBase(fid), `{"key":"flow-pays","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"pay"},{"field":"approved_kind","eq":"person"}]},"then":{"effect":"allow"}}`)
	return "[" + strings.Join(append(rows, extra...), ",") + "]"
}

// chargebackBase are the rows that name no move of the pay: a table that names an operation the app no longer has is refused at its start.
func chargebackBase(fid string) []string {
	return []string{
		`{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`,
		`{"key":"agents","when":{"all":[{"field":"$request.kind","eq":"agent"},{"field":"$request.action","in":["create","get","list","patch","approve"]}]},"then":{"effect":"allow"}}`,
		`{"key":"no-self-approve","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"deny"}}`,
		`{"key":"flow-reads","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`,
	}
}

// remittanceTable: people do everything; the flow makes a remittance of a chargeback a person approved (an input counts those).
func remittanceTable(fid string) map[string]any {
	t := tableOf(`[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
		`{"key":"flow-pays","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","eq":"create"},{"field":"$input.approved","gte":1}]},"then":{"effect":"allow"}}]`)
	t["inputs"] = json.RawMessage(`[{"name":"approved","value":{"count":{"resource":"chargeback","where":{"all":[` +
		`{"field":"id","eq":{"ref":"$record.chargeback_id"}},{"field":"approved_kind","eq":"person"}]}}}}]`)
	return t
}

const (
	cbWait   = `{"stepId":"approval","wait":{"record":{"resource":"chargeback","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"1h"}}`
	cbPay    = `{"stepId":"pay","operationId":"pay_chargeback","parameters":{"id":"$input.id"}}`
	cbLook   = `{"stepId":"look","operationId":"get_chargeback","parameters":{"id":"$input.id"},"outputs":{"amt":"$response.body#/amount"}}`
	cbRemit  = `{"stepId":"remit","operationId":"create_remittance","requestBody":{"chargeback_id":"$input.id","amount":"$steps.look.amt"}}`
	cbRemit1 = `{"stepId":"remit","operationId":"create_remittance","requestBody":{"chargeback_id":"$input.id","amount":1}}`
)

func cbDef(steps ...string) string {
	return `{"trigger":{"type":"chargeback.create"},"steps":[` + strings.Join(steps, ",") + `]}`
}

// seenReq is one request the rules were asked, with who the context said was acting.
type seenReq struct {
	req Request
	p   Principal
}

func newAuthWorld(t *testing.T, mk appMaker, extra ...Option) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Chargeback{}, Remittance{}}, append([]Option{owned, withOpenFlowRules(), asTestActor}, extra...)...)
}

// setUp makes the flow of the definition with the rows that let it work, and puts its version in force: a write of a chargeback now starts a run.
func (w *flowWorld) setUp(def string, extraRows ...string) (fid, vid string) {
	w.t.Helper()
	fid, vid = w.flow("refunds", def)
	activate(w.t, w.app, "", Chargeback{}, chargebackRows(fid, extraRows...))
	activateTable(w.t, w.app, "", Remittance{}, remittanceTable(fid))
	w.activateVersion(vid)
	return fid, vid
}

// as is a request of who (id:kind); a body is JSON.
func (w *flowWorld) as(who, method, path, body string, h ...string) (int, http.Header, string) {
	w.t.Helper()
	return hdo(w.t, method, w.base+path, body, append([]string{"X-Test-Actor", who}, h...)...)
}

func (w *flowWorld) chargeback(who string, amount int) string {
	w.t.Helper()
	code, _, b := w.as(who, "POST", "/chargebacks", `{"amount":`+itoa(amount)+`}`)
	var r struct{ ID string }
	if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
		w.t.Fatalf("%s makes a chargeback: %d %s", who, code, b)
	}
	return r.ID
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// approve is the move approve by who, with the version of the record now; it answers the status, the headers and the body.
func (w *flowWorld) approve(who, id, body string) (int, http.Header, string) {
	w.t.Helper()
	return w.as(who, "POST", "/chargebacks/"+id+"/approve", body, "If-Match", w.etag("/chargebacks/"+id))
}

func (w *flowWorld) record(path string) map[string]any {
	w.t.Helper()
	_, m := w.call("GET", path, "")
	return m
}

func (w *flowWorld) remittances() []map[string]any {
	_, page := w.call("GET", "/remittances", "")
	var out []map[string]any
	items, _ := page["items"].([]any)
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// theRun is the only run of the flow, once the trigger has made it.
func (w *flowWorld) theRun(fid string) string {
	w.t.Helper()
	return w.waitRuns(fid, 1)[0]["id"].(string)
}

// parked waits for the run to be waiting for its chargeback.
func (w *flowWorld) parked(run string) {
	w.t.Helper()
	eventually(w.t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
}

// payCalls counts the sends of the move pay and keeps the headers of the last.
type payCalls struct {
	mu   sync.Mutex
	n    int
	hdr  http.Header
	path string
}

func tapPays(t *testing.T) *payCalls {
	t.Helper()
	c := &payCalls{}
	tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pay") {
			c.mu.Lock()
			c.n, c.hdr, c.path = c.n+1, r.Header.Clone(), r.URL.Path
			c.mu.Unlock()
		}
		next.ServeHTTP(wr, r)
	})
	return c
}

func (c *payCalls) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.n }

// TestWakerNotPrincipal: the run acts as its flow on behalf of its starter before and after the wait, and the person whose approval woke it is in
// no request the run makes: pay's $actor is the flow, $actor.via the starter, and the approver is nowhere in its chain. The laws: FlowAuthority
// waker_not_in_run_request and person_approves_run_pays.
func TestWakerNotPrincipal(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var mu sync.Mutex
		var seen []seenReq
		spy := func(ctx context.Context, req Request) {
			p, _ := PrincipalFrom(ctx)
			mu.Lock()
			seen = append(seen, seenReq{req, p})
			mu.Unlock()
		}
		w := newAuthWorld(t, mk, withSpy("chargeback", spy), withSpy("remittance", spy))
		fid, _ := w.setUp(cbDef(cbWait, cbRemit1))
		rec := w.chargeback("bob:person", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunCompleted || len(w.remittances()) != 1 {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.remittances())
		}
		mu.Lock()
		got := append([]seenReq(nil), seen...) // the spy takes mu again for every request below
		mu.Unlock()
		var asFlow, paid int
		var byCarol []Request
		for _, s := range got {
			switch s.req.Actor {
			case fid:
				asFlow++
				if s.p.Actor != fid || s.p.Via != "bob" || s.p.Kind != KindService || s.req.Via != "bob" {
					t.Errorf("a request of the run: actor %q via %q kind %q (the request says via %q)", s.p.Actor, s.p.Via, s.p.Kind, s.req.Via)
				}
				if s.req.Resource == "remittance" && s.req.Op == OpCreate {
					paid++
				}
			case "carol":
				byCarol = append(byCarol, s.req)
			}
			if s.p.Via == "carol" || s.req.Via == "carol" {
				t.Errorf("the approver is in the chain of a request: %+v", s.req)
			}
		}
		for _, r := range byCarol { // what carol did is her approval and nothing the run made
			if r.Resource != "chargeback" || r.Old["status"] != "new" || r.New["status"] != "approved" { // the write of the approval
				t.Errorf("a request of the approver that is not her approval: %+v", r)
			}
		}
		if len(byCarol) == 0 || paid == 0 || asFlow < 3 { // her approve; the pay (asked before the send and at it); the wait's reads
			t.Errorf("requests of carol %d, pays %d, requests of the flow %d", len(byCarol), paid, asFlow)
		}
		if r := w.remittances()[0]; r["created_by"] != fid || r["created_kind"] != string(KindService) || r["created_via"] != "bob" {
			t.Errorf("the payment was made by %v (%v, via %v)", r["created_by"], r["created_kind"], r["created_via"])
		}
	})
}

// TestAgentCreatedPersonApprovedPaysOnce (scenario 18 as one run): an agent makes the chargeback, the run waits, a person approves, the pay row
// reads approved_kind eq person, and pay is sent once, with the If-Match of the version read when the step's row was made.
func TestAgentCreatedPersonApprovedPaysOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bot:agent", 150)
		run := w.theRun(fid)
		w.parked(run)
		if r := w.record("/chargebacks/" + rec); r["created_kind"] != string(KindAgent) || r["status"] != "new" {
			t.Fatalf("the agent's chargeback: %v", r)
		}
		code, h, b := w.approve("carol:person", rec, "")
		if code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.record("/chargebacks/" + rec); r["status"] != "paid" || r["approved_kind"] != string(KindPerson) {
			t.Errorf("the chargeback: %v", r)
		}
		pays.mu.Lock()
		defer pays.mu.Unlock()
		row := w.steps(run)["pay"]
		if pays.n != 1 || pays.hdr.Get("Idempotency-Key") != run+":pay:1" || pays.hdr.Get("If-Match") != h.Get("ETag") || row["if_match"] != h.Get("ETag") {
			t.Errorf("%d sends, key %q, If-Match %q, the version after the approval %q, the row's %v", pays.n, pays.hdr.Get("Idempotency-Key"), pays.hdr.Get("If-Match"), h.Get("ETag"), row["if_match"])
		}
	})
}

// TestAgentSelfApprove403: the agent that made the chargeback may not approve it (a row), nor write the mark itself (the Hook): the answers are
// refusals, the record is as it was, and the run still waits; a person's approval then pays.
func TestAgentSelfApprove403(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bot:agent", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.approve("bot:agent", rec, `{"approved_kind":"person"}`); code != 400 {
			t.Errorf("the agent approves its own and names the mark: %d %s", code, b)
		}
		if code, _, b := w.approve("bot:agent", rec, ""); code != 403 {
			t.Errorf("the agent approves its own: %d %s", code, b)
		}
		if code, _, b := w.as("bot:agent", "PATCH", "/chargebacks/"+rec, `{"approved_kind":"person"}`, "If-Match", w.etag("/chargebacks/"+rec), "Content-Type", "application/merge-patch+json"); code == 200 {
			t.Errorf("the agent writes the mark: %d %s", code, b)
		}
		time.Sleep(500 * time.Millisecond)
		if r := w.record("/chargebacks/" + rec); r["status"] != "new" || r["approved_kind"] != nil {
			t.Fatalf("the chargeback changed: %v", r)
		}
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning || w.waitStatus(run) != fl.WaitWaiting || pays.count() != 0 {
			t.Fatalf("the run %v, the wait %v, %d sends", w.run(run)["status"], w.waits(run), pays.count())
		}
		if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunCompleted || pays.count() != 1 {
			t.Fatalf("%s: %v, %d sends", got, w.steps(run), pays.count())
		}
	})
}

// TestApprovedKindGenerated: the mark is the approver's kind as the request carried it. Another agent may approve (a row lets it), and whatever its
// body says the mark is agent: a create or a patch that names the mark is refused, and the pay stays refused by the row: the run is an incident
// and nothing was sent.
func TestApprovedKindGenerated(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		if code, _, b := w.as("bot:agent", "POST", "/chargebacks", `{"amount":150,"approved_kind":"person"}`); code == 201 {
			t.Fatalf("a create that names the mark: %d %s", code, b)
		}
		rec := w.chargeback("bot:agent", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.approve("bot2:agent", rec, `{"approved_kind":"person"}`); code != 400 {
			t.Fatalf("the second agent approves and names the mark: %d %s", code, b)
		}
		if code, _, b := w.approve("bot2:agent", rec, ""); code != 200 {
			t.Fatalf("the second agent approves: %d %s", code, b)
		}
		if r := w.record("/chargebacks/" + rec); r["approved_kind"] != string(KindAgent) || r["status"] != "approved" {
			t.Fatalf("the chargeback: %v", r)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if st := w.steps(run); st["approval"]["status"] != fl.StepCompleted || st["pay"]["status"] != fl.StepFailed || codeOf(st["pay"]) != fl.IncidentNotAllowed || pays.count() != 0 { // the refused pay has a failed row
			t.Errorf("steps %v, %d sends", st, pays.count())
		}
		if r := w.run(run); r["node"] != "pay" || r["incident_code"] != fl.IncidentNotAllowed {
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
		if r := w.record("/chargebacks/" + rec); r["status"] != "approved" {
			t.Errorf("the agent's approval was paid: %v", r)
		}
	})
}

// TestHiddenRecordIncident: a row that changes while the run waits hides the chargeback from the run's account: the next settle finds it as a
// record that is not there (FlowWait: a record that cannot be read is not found), the wait ends gone, the run is an incident and nothing is sent.
// The code is wait_read_refused: the record is there, the account may not read it (a deleted one is wait_record_gone, the next test).
func TestHiddenRecordIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bob:person", 150)
		run := w.theRun(fid)
		w.parked(run)
		activate(t, w.app, "", Chargeback{}, chargebackRows(fid, `{"key":"hide","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"deny"}}`))
		if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if st := w.steps(run); w.waitStatus(run) != fl.WaitGone || codeOf(st["approval"]) != fl.IncidentWaitReadRefused || st["pay"] != nil || pays.count() != 0 {
			t.Errorf("the wait %v, the steps %v, %d sends", w.waits(run), st, pays.count())
		}
		if r := w.run(run); r["node"] != "approval" || r["incident_code"] != fl.IncidentWaitReadRefused {
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
	})
}

// TestDeletedRecordIncident: the chargeback is deleted while the run waits for it: the wait ends gone, the run is an incident, nothing is sent.
func TestDeletedRecordIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bob:person", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.as("ann:person", "DELETE", "/chargebacks/"+rec, "", "If-Match", w.etag("/chargebacks/"+rec)); code != 200 && code != 204 {
			t.Fatalf("delete: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if st := w.steps(run); w.waitStatus(run) != fl.WaitGone || codeOf(st["approval"]) != fl.IncidentWaitRecordGone || st["pay"] != nil || pays.count() != 0 {
			t.Errorf("the wait %v, the steps %v, %d sends", w.waits(run), st, pays.count())
		}
		if r := w.run(run); r["node"] != "approval" || r["incident_code"] != fl.IncidentWaitRecordGone {
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
	})
}

// noBotPays is a row that refuses the pay to whoever acts through the agent bot.
const noBotPays = `{"key":"no-bot-pays","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$actor.via","has":"bot"}]},"then":{"effect":"deny"}}`

// TestAgentForPersonStaysInTheRunChain: an agent that acts for a person (actor ann, via bot) makes the chargeback, and the run that starts acts
// through BOTH, the agent and the person: a row that stops whoever acts through bot stops the flow's pay too. The same chargeback made by the person
// is paid (the control, so the row is the only difference).
func TestAgentForPersonStaysInTheRunChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ maker, ends string }{{"ann:agent:bot", fl.RunIncident}, {"ann:person", fl.RunCompleted}} {
			w := newAuthWorld(t, mk)
			pays := tapPays(t)
			fid, _ := w.setUp(cbDef(cbWait, cbPay), noBotPays)
			rec := w.chargeback(c.maker, 150)
			run := w.theRun(fid)
			w.parked(run)
			if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
				t.Fatalf("approve: %d %s", code, b)
			}
			r := w.run(run)
			if got := w.ends(run); got != c.ends || (c.ends == fl.RunIncident) != (pays.count() == 0) {
				t.Errorf("%s: the run is %s (want %s), %d pays: %v", c.maker, got, c.ends, pays.count(), w.steps(run))
			}
			if c.maker == "ann:agent:bot" && (r["started_by"] != "ann" || toJSON(r["started_via"]) != `["bot"]`) {
				t.Errorf("the run keeps who started it and through whom: %v", r)
			}
		}
	})
}

// TestFlowStartedByFlowCarriesTheChain: flow A's write starts flow B. B's calls carry the whole chain: the agent that started A, the person it acted
// for, and A: a row that stops the agent stops B's call (the row names B only so that the refusal is B's), and B's run keeps A as its starter.
func TestFlowStartedByFlowCarriesTheChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ maker, ends string }{{"ann:agent:bot", fl.RunIncident}, {"ann:person", fl.RunCompleted}} {
			w := newAuthWorld(t, mk)
			a, av := w.flow("a", `{"trigger":{"type":"chargeback.create"},"steps":[`+cbRemit1+`]}`)
			b, bv := w.flow("b", `{"trigger":{"type":"remittance.create"},"steps":[{"stepId":"look","operationId":"get_chargeback","parameters":{"id":"$input.chargeback_id"}}]}`)
			who := func(id string) string { return `{"field":"$actor.id","eq":"` + id + `"}` }
			bGets := `{"key":"b-gets","when":{"all":[` + who(b) + `,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`
			noBotGets := `{"key":"no-bot-gets","when":{"all":[` + who(b) + `,{"field":"$actor.via","has":"bot"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"deny"}}`
			activate(t, w.app, "", Chargeback{}, chargebackRows(a, bGets, noBotGets))
			activate(t, w.app, "", Remittance{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
				`{"key":"a-creates","when":{"all":[`+who(a)+`,{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},`+
				`{"key":"b-reads","when":{"all":[`+who(b)+`,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}]`)
			w.activateVersion(av)
			w.activateVersion(bv)
			w.chargeback(c.maker, 150)
			run := w.waitRuns(b, 1)[0]["id"].(string)
			if got := w.ends(run); got != c.ends {
				t.Errorf("%s: the run of B is %s (want %s): %v", c.maker, got, c.ends, w.steps(run))
			}
			if r := w.run(run); r["started_by"] != a || (c.maker == "ann:agent:bot") != (toJSON(r["started_via"]) == `["bot","ann"]`) {
				t.Errorf("%s: the run of B: started by %v via %v", c.maker, r["started_by"], r["started_via"])
			}
		}
	})
}

// TestFlowsThatStartEachOtherStopAtTheChainBound: flow A's write starts B and B's write starts A, with no end the definitions can see. Each run
// adds its starter to the chain, and the run that would hold more than MaxChain ids is an incident when it is driven: nothing after it is made.
func TestFlowsThatStartEachOtherStopAtTheChainBound(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newAuthWorld(t, mk)
		a, av := w.flow("a", `{"trigger":{"type":"chargeback.create"},"steps":[`+cbRemit1+`]}`)
		b, bv := w.flow("b", `{"trigger":{"type":"remittance.create"},"steps":[{"stepId":"mk","operationId":"create_chargeback","requestBody":{"amount":1}}]}`)
		who := func(id string) string { return `{"field":"$actor.id","eq":"` + id + `"}` }
		bMakes := `{"key":"b-makes","when":{"all":[` + who(b) + `,{"field":"$request.action","in":["create","get"]}]},"then":{"effect":"allow"}}`
		activate(t, w.app, "", Chargeback{}, chargebackRows(a, bMakes))
		activate(t, w.app, "", Remittance{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"a-creates","when":{"all":[`+who(a)+`,{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},`+
			`{"key":"b-reads","when":{"all":[`+who(b)+`,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}]`)
		w.activateVersion(av)
		w.activateVersion(bv)
		w.chargeback("ann:person", 150)
		var all []map[string]any
		eventually(t, "a run is an incident", func() bool {
			all = append(w.runsOf(a, 0), w.runsOf(b, 0)...)
			for _, r := range all {
				if r["status"] == fl.RunIncident {
					return true
				}
			}
			return false
		})
		w.quiet()
		all = append(w.runsOf(a, 0), w.runsOf(b, 0)...)
		var incidents, done int
		for _, r := range all {
			switch r["status"] {
			case fl.RunIncident:
				incidents++
				if r["incident_code"] != fl.IncidentChain || r["node"] != nil { // the bound, no step
					t.Errorf("the run at the bound says %v at %v", r["incident_code"], r["node"])
				}
			case fl.RunCompleted:
				done++
			}
		}
		if len(all) != fl.MaxChain+1 || incidents != 1 || done != fl.MaxChain {
			t.Errorf("%d runs, %d done, %d incidents: want %d runs, one an incident", len(all), done, incidents, fl.MaxChain+1)
		}
	})
}

// TestManualStartKeepsTheStartersChain: an agent that starts a run by hand for a person (actor ann, via bot) leaves both in the run's chain.
func TestManualStartKeepsTheStartersChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("hand", `{"trigger":{"type":"chargeback.create"},"steps":[{"stepId":"hold","delay":"1h"}]}`)
		activate(t, w.app, "", Chargeback{}, chargebackRows(fid))
		activate(t, w.app, "", flowRun{}, `[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]`)
		rec := w.chargeback("ann:person", 5)
		w.activateVersion(vid)
		code, _, b := w.as("ann:agent:bot", "POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+rec+`"}`)
		var m map[string]any
		_ = json.Unmarshal([]byte(b), &m)
		if code != 201 || m["started_by"] != "ann" || toJSON(m["started_via"]) != `["bot"]` {
			t.Errorf("a start by an agent for a person: %d %s", code, b)
		}
	})
}

// TestARunWithNoStarterIsNeverDirect: a run with no starter (a schedule's, or a trigger of a write with no actor) has an empty chain. A row that
// demands a direct login (the documented direct row: the admin rows) must not admit it, whatever the empty chain looks like; the control row without the
// condition admits it, so the condition is the only difference.
func TestARunWithNoStarterIsNeverDirect(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ name, cond, ends string }{{"direct", `,{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`, fl.RunIncident}, {"any", ``, fl.RunCompleted}} {
			w := newAuthWorld(t, mk)
			fid, vid := w.flow("a", cbDef(cbRemit1)) // the version is never put in force: the run is started by hand below
			activate(w.t, w.app, "", Chargeback{}, chargebackRows(fid))
			activate(w.t, w.app, "", Remittance{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},{"key":"a-creates","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"create"}`+c.cond+`]},"then":{"effect":"allow"}}]`)
			rec := w.chargeback("ann:person", 5)
			run := w.startIn(map[string]any{"id": rec}, fid, vid, "", rec, "k-"+c.name)
			if got := w.ends(run); got != c.ends || (c.ends == fl.RunIncident) != (len(w.remittances()) == 0) {
				t.Errorf("%s: the run is %s (want %s), %d remittances: %v", c.name, got, c.ends, len(w.remittances()), w.steps(run))
			}
		}
	})
}

// pgBoot makes one database for the app and answers a function that starts the app on it, each call a new process of the same app: what the
// first one left (the runs, the waits, the outbox rows, the tables) is what the next one finds. PostgreSQL only.
func pgBoot(t *testing.T, schemas []Interface, opts ...Option) func() (*flowWorld, *httptest.Server) {
	t.Helper()
	pollOf(t)
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowAllSeed(schemas), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String())
	return func() (*flowWorld, *httptest.Server) {
		t.Helper()
		pool, err := pgxpool.New(context.Background(), u)
		if err != nil {
			t.Fatal(err)
		}
		after(t, pool.Close)
		a, err := newEnv(processEnv(opts), schemas, append([]Option{withTuning(tuneOf(t))}, append(allowAllSeed(schemas), append([]Option{WithPool(pool)}, opts...)...)...)...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		t.Cleanup(func() { ts.Close(); a.Close() })
		return &flowWorld{t: t, app: a, base: ts.URL, pool: pool}, ts
	}
}

// restarted stops the app of w and starts it again on its database.
func restarted(t *testing.T, w *flowWorld, ts *httptest.Server, boot func() (*flowWorld, *httptest.Server)) *flowWorld {
	t.Helper()
	ts.Close()
	w.app.Close()
	w2, _ := boot()
	return w2
}

// TestRemovedOperationIncident: the catalogue is built when the app starts: the app is started again without the operation pay while a run waits
// for its approval, and when the wait has ended the run is an incident at the send. The record is as the approval left it.
//
//testhygiene:serial writes chargebackNoPay, package state other tests share
func TestRemovedOperationIncident(t *testing.T) {
	quickPoll(t)
	chargebackNoPay = false
	t.Cleanup(func() { chargebackNoPay = false })
	boot := pgBoot(t, []Interface{Chargeback{}, Remittance{}}, owned, withOpenFlowRules(), asTestActor)
	w, ts := boot()
	fid, _ := w.setUp(cbDef(cbWait, cbPay))
	// the flow may do anything to a chargeback a person approved: no row names pay, which the second start no longer has
	activate(t, w.app, "", Chargeback{}, "["+strings.Join(append(chargebackBase(fid), `{"key":"flow-all","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"approved_kind","eq":"person"}]},"then":{"effect":"allow"}}`), ",")+"]")
	rec := w.chargeback("bob:person", 150)
	run := w.theRun(fid)
	w.parked(run)
	chargebackNoPay = true
	w2 := restarted(t, w, ts, boot)
	if c, _, b := hdo(t, "GET", w2.base+"/chargebacks/"+rec, ""); c != 200 {
		t.Fatalf("get after restart: %d %s", c, b)
	}
	if code, _, b := w2.approve("carol:person", rec, ""); code != 200 {
		t.Fatalf("approve: %d %s", code, b)
	}
	if got := w2.ends(run); got != fl.RunIncident {
		t.Fatalf("%s: %v", got, w2.steps(run))
	}
	if r := w2.record("/chargebacks/" + rec); r["status"] != "approved" || codeOf(w2.steps(run)["pay"]) != fl.IncidentOperationGone || w2.waitStatus(run) != fl.WaitMatched { // a failed row, not none
		t.Errorf("the chargeback %v, the steps %v, the wait %v", r, w2.steps(run), w2.waits(run))
	}
	if r := w2.run(run); r["node"] != "pay" || r["incident_code"] != fl.IncidentOperationGone {
		t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
	}
}

// TestRestartAndNewVersion: the run enters the wait, the app restarts, a new version of the flow is put in force, the chargeback is approved: it is
// the same run, on its first version, with the outputs it made before the wait (the amount it read), and the next step is sent once, with them.
func TestRestartAndNewVersion(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	boot := pgBoot(t, []Interface{Chargeback{}, Remittance{}}, owned, withOpenFlowRules(), asTestActor)
	w, ts := boot()
	fid, v1 := w.setUp(cbDef(cbLook, cbWait, cbRemit))
	rec := w.chargeback("bob:person", 150)
	run := w.theRun(fid)
	w.parked(run)
	before := w.steps(run)["look"]
	if before["status"] != fl.StepCompleted {
		t.Fatalf("the step before the wait: %v", before)
	}
	w2 := restarted(t, w, ts, boot)
	v2 := w2.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+cbDef(cbLook, cbWait, cbRemit1)+`}`)
	w2.activateVersion(v2)
	if code, _, b := w2.approve("carol:person", rec, ""); code != 200 {
		t.Fatalf("approve: %d %s", code, b)
	}
	if got := w2.ends(run); got != fl.RunCompleted {
		t.Fatalf("%s: %v", got, w2.steps(run))
	}
	r := w2.run(run)
	rs := w2.remittances()
	after := w2.steps(run)["look"]
	if r["id"] != run || r["flow_version_id"] != v1 || len(w2.runsOfVersion(v1)) != 1 || len(w2.runsOfVersion(v2)) != 0 {
		t.Errorf("the run %v is not the run %s of version %s", r, run, v1)
	}
	if b, a2 := mustJSON(before["outcome"]), mustJSON(after["outcome"]); b != a2 || before["id"] != after["id"] || !strings.Contains(a2, "150") {
		t.Errorf("the outputs changed: %s then %s", b, a2)
	}
	if len(rs) != 1 || rs[0]["amount"] != float64(150) || rs[0]["chargeback_id"] != rec { // the first version's step with the output: not the second's 1
		t.Errorf("the payments: %v", rs)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// A policy names a flow by its name when it is saved and holds its id from then on: the judge never sees a name.

// namedChargebackRows is chargebackRows with the flow "refunds" named in place of the pasted id.
var namedChargebackRows = strings.ReplaceAll(chargebackRows("@F"), `"@F"`, `{"flow":"refunds"}`)

const tableOwnerActor = tableOwner + ":person"

// saveChargebackRows saves rows as a draft version of the table of chargeback, as the tables' owner does, and answers the status and body.
func (w *flowWorld) saveChargebackRows(rows string) (int, string) {
	w.t.Helper()
	return w.saveRows("chargeback", rows)
}

// saveRows is saveChargebackRows of the table of any resource that has one.
func (w *flowWorld) saveRows(resource, rows string) (int, string) {
	w.t.Helper()
	return w.saveTable(resource, tableOf(rows))
}

// saveTable saves table as a new version of the decision of resource, as the owner of the tables.
func (w *flowWorld) saveTable(resource string, doc map[string]any) (int, string) {
	w.t.Helper()
	_, _, b := w.as(tableOwnerActor, "GET", "/decisions?resource="+resource, "")
	var ds struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(b), &ds); err != nil || len(ds.Items) != 1 {
		w.t.Fatalf("the decision of %s: %s", resource, b)
	}
	table, _ := json.Marshal(doc)
	code, _, b := w.as(tableOwnerActor, "POST", "/decision_versions", `{"decision_id":"`+ds.Items[0].ID+`","table":`+string(table)+`}`)
	return code, b
}

// activateDraft activates the draft version of a table (the first activation, so "1") as the tables' owner.
func (w *flowWorld) activateDraft(version string) (int, string) {
	w.t.Helper()
	_, _, b := w.as(tableOwnerActor, "GET", "/decisions?resource=chargeback", "")
	var ds struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(b), &ds); err != nil || len(ds.Items) != 1 {
		w.t.Fatalf("the decision of chargeback: %s", b)
	}
	_, h, _ := w.as(tableOwnerActor, "GET", "/decisions/"+ds.Items[0].ID, "")
	code, _, b := w.as(tableOwnerActor, "POST", "/decisions/"+ds.Items[0].ID+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", h.Get("ETag"))
	return code, b
}

func idOfBody(t *testing.T, body string) string {
	t.Helper()
	var v struct{ ID string }
	if err := json.Unmarshal([]byte(body), &v); err != nil || v.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return v.ID
}

// setUpNamed is setUp with the table of chargeback written with the name of the flow; it answers the flow, its version, and the version of the table.
func (w *flowWorld) setUpNamed(def string) (fid, vid, table string) {
	w.t.Helper()
	fid, vid = w.flow("refunds", def)
	code, body := w.saveChargebackRows(namedChargebackRows)
	if code != 201 {
		w.t.Fatalf("a table that names the flow: %d %s", code, body)
	}
	table = idOfBody(w.t, body)
	if code, body := w.activateDraft(table); code != 200 {
		w.t.Fatalf("activate the table: %d %s", code, body)
	}
	activateTable(w.t, w.app, "", Remittance{}, remittanceTable(fid))
	w.activateVersion(vid)
	return fid, vid, table
}

// paidBy makes a chargeback, has carol approve it and says whether the flow's pay was made (the run is done, the chargeback paid) or refused
// (the run is an incident, the chargeback as the approval left it).
func (w *flowWorld) paidBy(fid string, pays *payCalls) bool {
	w.t.Helper()
	rec := w.chargeback("bob:person", 150)
	run := w.waitRuns(fid, 1)[0]["id"].(string)
	w.parked(run)
	if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
		w.t.Fatalf("approve: %d %s", code, b)
	}
	got := w.ends(run)
	paid := w.record("/chargebacks/" + rec)["status"] == "paid"
	if (got == fl.RunCompleted) != paid || paid != (pays.count() == 1) {
		w.t.Fatalf("the run is %s, paid %v, %d sends: %v", got, paid, pays.count(), w.steps(run))
	}
	return paid
}

// TestTableNamesFlowStoredAsID: a table saved with {"flow": "refunds"} reads, once saved, the id of the flow and no name; the flow it names pays.
func TestTableNamesFlowStoredAsID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _, table := w.setUpNamed(cbDef(cbWait, cbPay))
		_, _, b := w.as(tableOwnerActor, "GET", "/decision_versions/"+table, "")
		if !strings.Contains(b, `"`+fid+`"`) || strings.Contains(b, `"flow":`) || strings.Contains(b, `"refunds"`) {
			t.Errorf("the saved version does not hold the id alone: %s", b)
		}
		if !w.paidBy(fid, pays) {
			t.Errorf("the flow named by the table was not paid")
		}
	})
}

// TestRenamedFlowIsStillJudgedByID: the flow is renamed after the table was saved; the table holds its id, so the flow still pays.
func TestRenamedFlowIsStillJudgedByID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _, _ := w.setUpNamed(cbDef(cbWait, cbPay))
		if code, _, b := w.as("ann:person", "PATCH", "/flows/"+fid, `{"name":"renamed"}`, "If-Match", w.etag("/flows/"+fid), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("rename: %d %s", code, b)
		}
		if !w.paidBy(fid, pays) {
			t.Errorf("the renamed flow was not paid")
		}
	})
}

// TestRecreatedFlowInheritsNothing: the flow is deleted and another is made with its name; the table holds the id of the first, so the new one is
// paid nothing: its account may not read the chargeback, so its trigger makes no run and nothing is sent.
func TestRecreatedFlowInheritsNothing(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid := w.make("/flows", `{"name":"refunds"}`)
		code, body := w.saveChargebackRows(namedChargebackRows)
		if code != 201 {
			t.Fatalf("a table that names the flow: %d %s", code, body)
		}
		if code, b := w.activateDraft(idOfBody(t, body)); code != 200 {
			t.Fatalf("activate the table: %d %s", code, b)
		}
		if code, _, b := w.as("ann:person", "DELETE", "/flows/"+fid, "", "If-Match", w.etag("/flows/"+fid)); code != 200 && code != 204 {
			t.Fatalf("delete the flow: %d %s", code, b)
		}
		again, vid := w.flow("refunds", cbDef(cbPay))
		w.activateVersion(vid)
		if again == fid {
			t.Fatal("the flow was made again with the same id")
		}
		w.chargeback("bob:person", 150)
		w.quiet() // the trigger of the new flow made no run: its account may not even read the chargeback (a 403 the engine logs)
		if runs := w.runsOf(again, 0); len(runs) != 0 || pays.count() != 0 {
			t.Errorf("the new flow of the name of the old one made %d runs and %d sends", len(runs), pays.count())
		}
	})
}

// TestUnreadableFlowIsUnknownFlow: a save by someone the rules of flow refuse a get is told "unknown_flow" of a flow that is there exactly as of
// one that is not: the same code, the same pointer, the same words, and no id.
func TestUnreadableFlowIsUnknownFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		noOwnerGets := func(c *config) {
			ts := []map[string]any{{"name": "allow-flow", "resource": "flow", "table": tableOf(`[` + allowRow + `,{"key":"no-owner-gets","when":{"all":[{"field":"$actor.id","eq":"` + tableOwner + `"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"deny"}}]`)}}
			b, _ := json.Marshal(ts)
			FixtureTables(b)(c)
		}
		w := worldOf(t, mk, []Interface{Chargeback{}, Remittance{}}, owned, withOpenFlowRules("flow_version", "flow_run", "flow_step", "flow_wait"), noOwnerGets, asTestActor)
		fid := w.make("/flows", `{"name":"refunds"}`)
		answer := func(name string) (int, string) {
			code, body := w.saveChargebackRows(strings.ReplaceAll(namedChargebackRows, `"refunds"`, `"`+name+`"`))
			return code, strings.ReplaceAll(body, name, "NAME")
		}
		codeThere, there := answer("refunds")
		codeNone, none := answer("nowhere")
		if codeThere != 422 || !strings.Contains(there, `unknown_flow at \"/rows/3/when/all/0/eq\"`) {
			t.Errorf("a flow that is there: %d %s, want the 422 unknown_flow at the first name", codeThere, there)
		}
		if codeThere != codeNone || there != none || strings.Contains(there, fid) {
			t.Errorf("a flow that is there: %d %s; one that is not: %d %s", codeThere, there, codeNone, none)
		}
	})
}

// TestSeedNamesNoFlow: a seed table may name a flow of the same seed (TestASeedTableNamesASeedFlowByName); the name of a flow the seed
// does not make stops the start (unknown_flow) and is never left unresolved.
func TestSeedNamesNoFlow(t *testing.T) {
	t.Parallel()
	b, _ := json.Marshal([]map[string]any{{"name": "chargebacks", "resource": "chargeback", "table": tableOf(`[{"key":"flow","when":{"field":"$actor.id","eq":{"flow":"refunds"}},"then":{"effect":"allow"}}]`)}})
	_, err := pgNew(t, []Interface{Chargeback{}}, FixtureTables(b))
	if err == nil || !strings.Contains(err.Error(), "the seed table of chargeback") || !strings.Contains(err.Error(), "unknown_flow") {
		t.Errorf("a seed that names a flow: %v", err)
	}
}

// TestActivationOfRefDraftAfterDelete: a draft saved with the name holds the id; the flow is deleted; the activation re-resolves nothing and
// succeeds, and the id it holds is the id of a flow that is gone, so it grants nothing live.
func TestActivationOfRefDraftAfterDelete(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid := w.make("/flows", `{"name":"refunds"}`) // a flow with no version: a version in force is not deleted, and a flow it names is not either
		code, body := w.saveChargebackRows(namedChargebackRows)
		if code != 201 || !strings.Contains(body, `"`+fid+`"`) {
			t.Fatalf("the draft: %d %s", code, body)
		}
		if code, _, b := w.as("ann:person", "DELETE", "/flows/"+fid, "", "If-Match", w.etag("/flows/"+fid)); code != 200 && code != 204 {
			t.Fatalf("delete the flow: %d %s", code, b)
		}
		if code, b := w.activateDraft(idOfBody(t, body)); code != 200 {
			t.Errorf("activate the draft of a flow that is gone: %d %s", code, b)
		}
	})
}

// ---- flow_driver ----

// Refund is the resource the runs of these tests act on: it is made, and it is paid by a move.
type Refund struct{ Schema }

func (Refund) Fields() []Field {
	return []Field{Int("amount").Min(0).Optional(), String("note").MaxLen(20).Optional(), Enum("status").Values("open", "paid").Default("open")}
}
func (Refund) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("open")} }

func init() { rowsOf[reflect.TypeOf(Refund{})] = "[" + allowRow + "]" }

// refundRows are the rows of the refunds: a person may do everything, and the flow of id grant only what those rows say.
func refundRows(grant string) string {
	rows := `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`
	if grant != "" {
		rows += `,{"key":"flow","when":{"field":"$actor.id","eq":"` + grant + `"},"then":{"effect":"allow"}}`
	}
	return "[" + rows + "]"
}

// asAnnUnlessOwner makes the requests of the test clients ann's, and leaves the actor a request already has (the owner of the tables, who activate acts as).
var asAnnUnlessOwner = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if model.ActorFrom(r.Context()).ID == "" {
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindPerson}))
		}
		next.ServeHTTP(w, r)
	})
})

// flowWorld is an App with the refunds, the five flow resources open to everyone and the refund table the test changes; every request is ann's.
type flowWorld struct {
	t    *testing.T
	app  *App
	base string
	pool *pgxpool.Pool // the app's own, read for the outbox (quiet)
}

func newFlowWorld(t *testing.T, mk appMaker, extra ...Option) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}}, append([]Option{owned, withOpenFlowRules(), asAnnUnlessOwner}, extra...)...)
}

// pollOf gives the world of t the 50 ms flowPoll that quiet is sound for, unless the test set its own: a world retries at once, and quiet counts that
// retry as busy. Every world is built through it (worldOf, pgBoot).
func pollOf(t *testing.T) {
	t.Helper()
	if tuneOf(t).FlowPoll.Get(0) == 0 {
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
	}
}

// worldOf serves the app mk makes of the schemas and options as a flowWorld, which holds the app's pool.
func worldOf(t *testing.T, mk appMaker, schemas []Interface, opts ...Option) *flowWorld {
	t.Helper()
	pollOf(t)
	w := &flowWorld{t: t}
	take := func(c *config) { w.pool = c.pool }                                                // last, so after the WithPool of the maker
	a, ts := mk(t, schemas, append(append([]Option{withTuning(tuneOf(t))}, opts...), take)...) // the test's seams first: an option such as quick sets them
	w.app, w.base = a, ts.URL
	return w
}

// quiet waits until the outbox holds no row that is due, due within two polls, or claimed: every delivery that was started has ended and made what it
// makes, and a delivery that met a transient (its retry is due in one poll) is not at rest, so a test that says "nothing was made" says it of a
// world at rest, not of one that has not got to it yet. A test that waits for a retry due later than two polls waits on its condition or drives the clock.
//
// The look a waiting wait's own row takes every P is rest: it is due at its created_at plus whole periods, where a retry is due one poll after it failed.
// (To count it as due within two polls made quiet pass only while the runner's rounds and the looks were out of step, seconds later or never.)
func (w *flowWorld) quiet() {
	w.t.Helper()
	window, look := (2 * w.app.tune.poll()).Seconds(), w.app.tune.waitPoll().Microseconds()
	eventually(w.t, "the outbox has no row due or claimed", func() bool {
		var n int
		err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM z0_outbox WHERE status = 'claimed' OR (status = 'pending' AND due_at <= now() + make_interval(secs => $1)
			AND NOT coalesce('poll' = ANY(tags) AND attempts = 0 AND due_at > now() AND (extract(epoch FROM due_at - created_at) * 1000000)::bigint % nullif($2::bigint, 0) = 0, false))`, window, look).Scan(&n)
		return err == nil && n == 0
	})
}

// call makes a request as ann and answers the status and the decoded body.
func (w *flowWorld) call(method, path, body string, h ...string) (int, map[string]any) {
	w.t.Helper()
	code, _, b := hdo(w.t, method, w.base+path, body, h...)
	var m map[string]any
	_ = json.Unmarshal([]byte(b), &m)
	return code, m
}

func (w *flowWorld) make(path, body string) string {
	w.t.Helper()
	code, m := w.call("POST", path, body)
	if code != 201 {
		w.t.Fatalf("POST %s %s: %d %v", path, body, code, m)
	}
	return m["id"].(string)
}

// flow makes a flow and a version of the definition.
func (w *flowWorld) flow(name, def string) (flowID, version string) {
	w.t.Helper()
	flowID = w.make("/flows", `{"name":"`+name+`"}`)
	return flowID, w.make("/flow_versions", `{"flow_id":"`+flowID+`","definition":`+def+`}`)
}

func (w *flowWorld) rows(grant string) { activate(w.t, w.app, "", Refund{}, refundRows(grant)) }

// start makes a run of the version, as a trigger does: through the api of the engine's handler. It answers the run, or "" when the run is skipped
// (a live run of the flow already holds the record).
func (w *flowWorld) start(flowID, version, starter, record, key string) string {
	w.t.Helper()
	return w.startIn(nil, flowID, version, starter, record, key)
}

// startIn is start with the input of the run: the record that started it, as its steps read it ($input.x).
func (w *flowWorld) startIn(input map[string]any, flowID, version, starter, record, key string) string {
	w.t.Helper()
	ctx := w.app.carry(w.t.Context())
	code, _, b := apiReq(ctx, w.app.engineAPI, "GET", "/flows/"+flowID, "")
	var f struct {
		One bool `json:"one_run_per_record"`
	}
	if err := json.Unmarshal([]byte(b), &f); code != 200 || err != nil {
		w.t.Fatalf("flow %s: %d %s", flowID, code, b)
	}
	in := map[string]any{"flow_id": flowID, "flow_version_id": version, "started_by": starter, "record_id": record, "trigger_key": key, "one_run_per_record": f.One}
	if input != nil {
		in["input"] = input
	}
	body, _ := json.Marshal(in)
	code, _, b = apiReq(ctx, w.app.engineAPI, "POST", "/flow_runs", string(body))
	switch code {
	case 201:
		var r struct{ ID string }
		_ = json.Unmarshal([]byte(b), &r)
		return r.ID
	case 409:
		return ""
	}
	w.t.Fatalf("start: %d %s", code, b)
	return ""
}

func (w *flowWorld) run(id string) map[string]any {
	_, m := w.call("GET", "/flow_runs/"+id, "")
	return m
}

// steps are the rows of the run by node.
func (w *flowWorld) steps(run string) map[string]map[string]any {
	_, page := w.call("GET", "/flow_steps?flow_run_id="+run, "")
	out := map[string]map[string]any{}
	items, _ := page["items"].([]any)
	for _, x := range items {
		m, _ := x.(map[string]any)
		out[m["node"].(string)] = m
	}
	return out
}

// ends waits for the run to leave running, and answers its status.
func (w *flowWorld) ends(run string) string {
	w.t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning {
			return s
		}
	}
	w.t.Fatalf("the run did not end: %v %v", w.run(run), w.steps(run))
	return ""
}

func (w *flowWorld) refunds() []map[string]any {
	_, page := w.call("GET", "/refunds", "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

const (
	mkStep  = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":40}}`
	delayed = `{"stepId":"wait","delay":"1s"}`
)

func payStep(id string) string {
	return `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"` + id + `"}}`
}
func defOf(steps ...string) string { return `{"steps":[` + strings.Join(steps, ",") + `]}` }

// TA1 (old TestARunActsAsItsFlowForItsStarter): the account of a run is its flow's id, a service with the token kind run and no scopes; the
// starter is its Via. old -> new: p.Via != run -> p.Via != "bob"; p.OnBehalfOf != "bob" is gone (no such field); len(p.Claims) != 2 -> the claims are
// token_kind and run_id, and for a call the kind of its key and its step.
func TestARunActsAsItsFlowForItsStarter(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var seen []Request
		var principals []Principal
		w := newFlowWorld(t, mk, withSpy("refund", func(ctx context.Context, req Request) {
			p, _ := PrincipalFrom(ctx)
			mu.Lock()
			defer mu.Unlock()
			seen, principals = append(seen, req), append(principals, p)
		}))
		pay := w.make("/refunds", `{"amount":40}`)
		fid, vid := w.flow("refund", defOf(mkStep, payStep(pay)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.run(run), w.steps(run))
		}
		mu.Lock()
		seen, principals = slices.Clone(seen), slices.Clone(principals) // the spy takes mu again for the read below
		mu.Unlock()
		var asked int
		for i, req := range seen {
			p := principals[i]
			if p.Actor != fid { // the people's requests of this test are ann's
				continue
			}
			asked++
			if p.Via != "bob" || p.Kind != KindService || len(p.Scopes) != 0 || p.CheckScopes || len(p.Claims) != 4 || p.Claims["token_kind"] != "run" || p.Claims["run_id"] != run || p.Claims["key"] != fl.KeyKindForward || p.Claims["node"] == "" ||
				req.Handler != "" || req.At.IsZero() {
				t.Fatalf("%+v handler %q", p, req.Handler)
			}
		}
		if asked < 2 {
			t.Fatalf("the rules were asked %d times for the flow: %v", asked, seen)
		}
		if _, m := w.call("GET", "/refunds/"+pay, ""); m["status"] != "paid" {
			t.Fatalf("the refund is %v", m["status"])
		}
	})
}

// TA2 (old TestAFlowHoldsOnlyWhatARowNamesItFor) and TestNoRowIs403ThenIncident: a flow holds nothing until a row names its id; the call the rules
// refuse has one failed row, the run is an incident and nothing was made.
func TestAFlowHoldsOnlyWhatARowNamesItFor(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		if st := w.steps(run); len(st) != 1 || st["mk"]["status"] != fl.StepFailed || codeOf(st["mk"]) != fl.IncidentNotAllowed {
			t.Errorf("a step the rules refuse has one failed row: %v", st)
		}
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds were made", n)
		}
	})
}

// TA3 (old TestThePublisherPlaysNoPart): what the run may do is what the rows name its flow for, whoever published its version.
func TestThePublisherPlaysNoPart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		activate(w.t, w.app, "", Refund{}, `[{"key":"flow","when":{"field":"$actor.id","eq":"`+fid+`"},"then":{"effect":"allow"}},`+
			`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]`) // not even ann may make a refund
		if code, _ := w.call("POST", "/refunds", `{"amount":1}`); code != 403 {
			t.Fatalf("ann (the publisher): %d", code)
		}
		run := w.start(fid, vid, "ann", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 1 {
			t.Fatalf("%s %v", got, w.refunds())
		}
	})
}

// TA4 (old TestTheGrantFollowsTheIdNotTheName): a renamed flow keeps its rows; a flow made again under the name has none.
func TestTheGrantFollowsTheIdNotTheName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		_, h, _ := hdo(t, "GET", w.base+"/flows/"+fid, "")
		if code, _, b := hdo(t, "PATCH", w.base+"/flows/"+fid, `{"name":"renamed"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("rename: %d %s", code, b)
		}
		if run := w.start(fid, vid, "ann", "", "k1"); w.ends(run) != fl.RunCompleted {
			t.Fatalf("renamed: %v", w.steps(run))
		}
		again, v2 := w.flow("refund", defOf(mkStep))
		if run := w.start(again, v2, "ann", "", "k2"); w.ends(run) != fl.RunIncident {
			t.Fatalf("a flow made again under the name holds the rows of the old one")
		}
	})
}

// TestRefusalIsIncidentStepsKept: a call the api refuses (the refund is paid already) is kept on its step as status, code and field codes, never
// the sentence; the run is an incident and the steps before it stay.
func TestRefusalIsIncidentStepsKept(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		paid := w.make("/refunds", `{"amount":40}`)
		_, h, _ := hdo(t, "GET", w.base+"/refunds/"+paid, "")
		if code, _, b := hdo(t, "POST", w.base+"/refunds/"+paid+"/pay", "", "If-Match", h.Get("ETag")); code != 200 {
			t.Fatalf("pay: %d %s", code, b)
		}
		fid, vid := w.flow("refund", defOf(mkStep, `{"stepId":"again","operationId":"pay_refund","parameters":{"id":"`+paid+`"}}`))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if st["mk"]["status"] != fl.StepCompleted || st["again"]["status"] != fl.StepFailed {
			t.Fatalf("%v", st)
		}
		b, _ := json.Marshal(st["again"]["outcome"])
		if !strings.Contains(string(b), `"code":"action_refused"`) || strings.Contains(string(b), "detail") {
			t.Errorf("the outcome keeps %s", b)
		}
	})
}

// tap wraps the api of the engine's handler for the next delivery: f sees each request and may answer in place of the api.
func tap(t *testing.T, f func(next http.Handler, w http.ResponseWriter, r *http.Request)) {
	t.Helper()
	was := tuneOf(t).FlowTap.Load()
	wrap := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f(h, w, r) })
	}
	tuneOf(t).FlowTap.Store(&wrap)
	t.Cleanup(func() { tuneOf(t).FlowTap.Store(was) })
}

// TestUnknownOutcomeResendsSameKey: a send whose answer is lost (the effect landed, the caller was told 503) is sent again under the same
// Idempotency-Key: one refund, and the run goes on.
func TestUnknownOutcomeResendsSameKey(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var keys []string
		var lost bool
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			first := !lost
			lost = true
			mu.Unlock()
			if first {
				next.ServeHTTP(httptest.NewRecorder(), r) // it lands
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		if len(keys) < 2 || len(slices.Compact(slices.Clone(keys))) != 1 || keys[0] != run+":mk:1" {
			t.Errorf("keys %v", keys)
		}
		if n := len(w.refunds()); n != 1 {
			t.Errorf("%d refunds", n)
		}
	})
}

// TestDelaySurvivesRestart: the row of a delay step is its timer, made once by whichever runner first reaches it: a second runner (another
// delivery of the run, as after a restart) finds it and waits for the same instant; the run ends once, after the delay.
func TestDelaySurvivesRestart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		const delay = 5 * time.Second // the second runner below must come before it ends, on a loaded machine too
		fid, vid := w.flow("refund", defOf(`{"stepId":"wait","delay":"5s"}`, mkStep))
		w.rows(fid)
		t0 := time.Now()
		run := w.start(fid, vid, "bob", "", "k1")
		eventually(t, "the row of the delay", func() bool { return w.steps(run)["wait"] != nil })
		second := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		if err := second.Drive(); err == nil {
			t.Error("the second runner did not wait")
		}
		if n := len(w.steps(run)); n != 1 || len(w.refunds()) != 0 {
			t.Fatalf("the second runner made rows or refunds: %v %v", w.steps(run), w.refunds())
		}
		if got := w.ends(run); got != fl.RunCompleted || time.Since(t0) < delay || len(w.refunds()) != 1 {
			t.Fatalf("%s after %v: %v", got, time.Since(t0), w.refunds())
		}
	})
}

// TestOneRunPerRecordIsCopiedAndASecondTriggerIsSkipped: a run copies the option of its flow when it is made; while a run of the
// flow is live for a record a second trigger makes none, and a newer version that is activated meanwhile changes nothing; a flow that turned the
// option off has a run for each trigger.
func TestOneRunPerRecordIsCopiedAndASecondTriggerIsSkipped(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		const rec = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
		fid, v1 := w.flow("one", defOf(`{"stepId":"hold","delay":"1h"}`))
		activate := w.activateVersion
		activate(v1)
		first := w.start(fid, v1, "bob", rec, "k1")
		if first == "" || w.run(first)["one_run_per_record"] != true {
			t.Fatalf("the first run %q: %v", first, w.run(first))
		}
		if second := w.start(fid, v1, "bob", rec, "k2"); second != "" {
			t.Errorf("a second trigger made the run %s", second)
		}
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(`{"stepId":"hold","delay":"2h"}`)+`}`)
		activate(v2)
		if third := w.start(fid, v2, "bob", rec, "k3"); third != "" {
			t.Errorf("after the new version was activated a trigger made the run %s", third)
		}
		many := w.make("/flows", `{"name":"many","one_run_per_record":false}`)
		mv := w.make("/flow_versions", `{"flow_id":"`+many+`","definition":`+defOf(`{"stepId":"hold","delay":"1h"}`)+`}`)
		a, b := w.start(many, mv, "bob", rec, "m1"), w.start(many, mv, "bob", rec, "m2")
		if a == "" || b == "" || w.run(a)["one_run_per_record"] != false {
			t.Errorf("a flow that allows many: %q %q %v", a, b, w.run(a))
		}
	})
}

// A Bill is paid by a move whose Hook writes a Stub: the write of the Hook is made as whoever made the move.
type Bill struct{ Schema }

func (Bill) Fields() []Field {
	return []Field{Enum("status").Values("open", "paid").Default("open")}
}
func (Bill) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("open")} }
func (Bill) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "pay" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("stub", map[string]any{"note": "paid"})
		return err
	}
}

type Stub struct{ Schema }

func (Stub) Fields() []Field { return []Field{String("note").MaxLen(20).Default("")} }

func init() {
	rowsOf[reflect.TypeOf(Bill{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Stub{})] = "[" + allowRow + "]"
}

// stubReads let anyone read the stubs and nothing else.
const stubReads = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`

// TA5 (old TestAHooksWriteInAStepIsJudgedAsTheFlow): the write a Hook makes while a step's call runs is judged as the flow, not as a person and not
// as the core: its rows ask the flow's id and its Outer is the request of the move that hook belongs to. Where the rows of the stub name the flow the
// run pays; where they do not, the hook's write is refused, the move is rolled back and the step keeps the refusal.
func TestAHooksWriteInAStepIsJudgedAsTheFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var seen []Request
		w := worldOf(t, mk, []Interface{Bill{}, Stub{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, withSpy("stub", func(_ context.Context, req Request) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, req)
		}))
		a := w.app
		fid, vid := w.flow("bills", defOf(`{"stepId":"pay","operationId":"pay_bill","parameters":{"id":"`+w.make("/bills", `{}`)+`"}}`))
		activate(t, a, "", Bill{}, refundRows(fid))
		activate(t, a, "", Stub{}, `[{"key":"flow","when":{"field":"$actor.id","eq":"`+fid+`"},"then":{"effect":"allow"}},`+stubReads+`]`)
		if code, _ := w.call("POST", "/stubs", `{}`); code != 403 {
			t.Fatalf("ann may make a stub herself: %d", code)
		}
		mu.Lock()
		seen = nil
		mu.Unlock()
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		if len(seen) != 1 {
			t.Fatalf("the rows of the stub were asked %d times: %v", len(seen), seen)
		}
		got := seen[0]
		mu.Unlock()
		if got.Actor != fid || got.Via != "bob" || got.Kind != KindService || got.Op != OpCreate || got.Outer == nil || got.Outer.Resource != "bill" ||
			got.Outer.Action != "pay" || got.Outer.Actor != fid || got.Outer.Outer != nil {
			t.Fatalf("the hook's write was judged as %+v (outer %+v)", got, got.Outer)
		}
		if _, page := w.call("GET", "/stubs", ""); len(page["items"].([]any)) != 1 {
			t.Fatalf("stubs: %v", page)
		}

		// the rows of the stub no longer name the flow: the hook's write is refused, so the move is too
		activate(t, a, "", Stub{}, `[`+stubReads+`]`)
		bill2 := w.make("/bills", `{}`)
		fid2, v2 := w.flow("bills2", defOf(`{"stepId":"pay","operationId":"pay_bill","parameters":{"id":"`+bill2+`"}}`))
		activate(t, a, "", Bill{}, refundRows(fid2))
		run2 := w.start(fid2, v2, "bob", "", "k2")
		if got := w.ends(run2); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run2))
		}
		if st := w.steps(run2)["pay"]; st["status"] != fl.StepFailed {
			t.Fatalf("the step: %v", st)
		}
		if _, m := w.call("GET", "/bills/"+bill2, ""); m["status"] != "open" {
			t.Fatalf("the bill is %v: the refused hook write did not roll the move back", m["status"])
		}
		if _, page := w.call("GET", "/stubs", ""); len(page["items"].([]any)) != 1 {
			t.Fatalf("stubs: %v", page)
		}
	})
}

// TestTheSendClockDefaults: with no seam set, W is 23 hours and one send's deadline 30 seconds (docs/flow.md, "Retry and terminate"), so L, from which an
// unknown outcome may be settled, is a minute; each seam set changes its own, and Set(0) gives the default back.
func TestTheSendClockDefaults(t *testing.T) {
	t.Parallel()
	var none *tuning
	if got := none.sending(); got != (fl.Sending{Window: 23 * time.Hour, Deadline: 30 * time.Second}) || got.Landing() != time.Minute {
		t.Errorf("the defaults %+v, L %v", got, got.Landing())
	}
	tu := new(tuning)
	tu.FlowKeyWindow.Set(time.Hour)
	tu.FlowSendDeadline.Set(time.Second)
	if got := tu.sending(); got != (fl.Sending{Window: time.Hour, Deadline: time.Second}) {
		t.Errorf("the seams set: %+v", got)
	}
	tu.FlowSendDeadline.Set(0)
	if got := tu.sending(); got.Deadline != 30*time.Second {
		t.Errorf("Set(0): %+v", got)
	}
}

// TestTheKeyWindowEndsInOutcomeUnknown: a send whose answer never comes is sent again under the same key only while now + L < its first send + the
// window the receiving app remembers the key (flowKeyWindow, shortened here; L twice the deadline of a send), by the database's clock; past it the step
// is failed `outcome_unknown` and the run is an incident: a person decides. Every send is stamped on the row.
func TestTheKeyWindowEndsInOutcomeUnknown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var keys []string
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(2500 * time.Millisecond)
		tuneOf(t).FlowSendDeadline.Set(100 * time.Millisecond) // L = 200 ms
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0); tuneOf(t).FlowSendDeadline.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		t0 := time.Now()
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if time.Since(t0) < 2300*time.Millisecond { // W - L
			t.Errorf("the run ended inside the key window: %v", time.Since(t0))
		}
		st := w.steps(run)["mk"]
		b, _ := json.Marshal(st["outcome"])
		if st["status"] != fl.StepFailed || !strings.Contains(string(b), `"code":"outcome_unknown"`) {
			t.Fatalf("the step: %v", st)
		}
		first, err1 := time.Parse(time.RFC3339Nano, driver.Str(st, fl.FieldSentAt))
		last, err2 := time.Parse(time.RFC3339Nano, driver.Str(st, fl.FieldLastSentAt))
		mu.Lock()
		defer mu.Unlock()
		if len(keys) < 2 || st[fl.FieldSends] != float64(len(keys)) || err1 != nil || err2 != nil || !last.After(first) || last.Add(200*time.Millisecond).After(first.Add(2500*time.Millisecond)) {
			t.Errorf("the send was not repeated inside the window: %v; the row %v", keys, st)
		}
		for _, k := range keys {
			if k != run+":mk:1" {
				t.Errorf("key %q", k)
			}
		}
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds", n)
		}
	})
}

// TestRetiredVersionFinishes: a run keeps the version it started with, though a newer one is active (and it retired its own) meanwhile.
func TestRetiredVersionFinishes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1 := w.flow("refund", defOf(delayed, mkStep))
		w.rows(fid)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(`{"stepId":"other","delay":"1h"}`)+`}`)
		move := w.activateVersion
		move(v1)
		run := w.start(fid, v1, "bob", "", "k1")
		move(v2) // v1 is retired while its run waits
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 1 {
			t.Fatalf("%s %v", got, w.steps(run))
		}
	})
}

// rwf-4: SetStatus writes the incident_code as driver.IncidentCodeText cuts it: a run moved to incident with a code that a 40-byte cut would split in
// a rune keeps it whole or drops it, never as invalid text (a cut at the write, not in IncidentCodeText, would make U+FFFD of it).
func TestSetStatusWritesTheIncidentCodeCutAtARune(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("incident_code", defOf(`{"stepId":"hold","delay":"1h"}`))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		_, tag, ok := r.Get("/flow_runs/" + run)
		if !ok {
			t.Fatal("the run is not there")
		}
		if err := r.SetStatus(tag, fl.RunIncident, "", strings.Repeat("a", 39)+"đ"); err != nil {
			t.Fatalf("SetStatus: %v", err)
		}
		if got := w.run(run)["incident_code"]; got != strings.Repeat("a", 39) {
			t.Errorf("the incident_code is %q, want the 39 letters", got)
		}
	})
}

// The incident_code of a run is cut at 40 bytes, at a rune: a two-byte rune that the cut would split is dropped whole.
func TestIncidentCodeIsCutAtARune(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want string }{
		{"short", "short"},
		{strings.Repeat("a", 40), strings.Repeat("a", 40)},
		{strings.Repeat("a", 39) + "đ", strings.Repeat("a", 39)},
		{strings.Repeat("a", 38) + "đb", strings.Repeat("a", 38) + "đ"},
	} {
		if got := driver.IncidentCodeText(c.in); got != c.want || !utf8.ValidString(got) {
			t.Errorf("IncidentCodeText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// ---- flow_seed ----

// TestFlowSeedOpens: the first tables of an app that has owners open the seven flow resources as the draft says: the owner reads and authors flows and
// versions, activates one, starts a run by hand and reads runs, steps, waits and scans, and writes the last three never; anyone else is refused on every
// road; an app with no decision tables (no owner, no seed) has all six closed, the owner of the other app included.
func TestFlowSeedOpens(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Chargeback{}}, owned, asTestActor) // no withOpenFlowRules: the flow tables are the core seed's alone
		as := func(who, method, path, body string, h ...string) (int, string) {
			code, _, b := hdo(t, method, ts.URL+path, body, append([]string{"X-Test-Actor", who}, h...)...)
			return code, b
		}
		owner := tableOwner + ":person"
		made := func(path, body string) string {
			t.Helper()
			code, b := as(owner, "POST", path, body)
			var r struct{ ID string }
			if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
				t.Fatalf("the owner makes %s: %d %s", path, code, b)
			}
			return r.ID
		}
		fid := made("/flows", `{"name":"seeded"}`)
		vid := made("/flow_versions", `{"flow_id":"`+fid+`","definition":{"steps":[{"stepId":"hold","delay":"1h"}]}}`)
		code, b := as(owner, "GET", "/flow_versions/"+vid, "")
		if code != 200 {
			t.Fatalf("the owner reads a version: %d %s", code, b)
		}
		for actor, want := range map[string]int{owner: 200, "eve:person": 404} {
			if code, b := as(actor, "POST", "/flow_versions/"+vid+"/skips", `{"record_id":"`+fid+`"}`); code != want {
				t.Errorf("%s asks why no run started: %d %s, want %d", actor, code, b, want)
			}
		}
		_, h, _ := hdo(t, "GET", ts.URL+"/flows/"+fid, "", "X-Test-Actor", owner)
		if code, b := as(owner, "POST", "/flows/"+fid+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", h.Get("ETag")); code != 200 {
			t.Fatalf("the owner activates: %d %s", code, b)
		}
		run := made("/flow_runs", `{"flow_id":"`+fid+`"}`)
		for _, p := range []string{"/flows", "/flow_versions", "/flow_runs/" + run, "/flow_steps", "/flow_waits", "/flow_scans"} {
			if code, b := as(owner, "GET", p, ""); code != 200 {
				t.Errorf("the owner reads %s: %d %s", p, code, b)
			}
		}
		// runs, steps, waits and scans are the engine's: the owner reads them and writes none (a run moves only by a row an app adds)
		for _, c := range []struct{ path, body string }{
			{"/flow_steps", `{"flow_run_id":"` + run + `","node":"hold","try":1,` + decidedNow + `}`},
			{"/flow_waits", `{"flow_run_id":"` + run + `","node":"w","try":1,"resource":"chargeback","record_id":"` + run + `","until":{},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration",` + decidedNow + `}`},
			{"/flow_scans", `{"flow_version_id":"` + vid + `"}`},
		} {
			if code, b := as(owner, "POST", c.path, c.body); code != 403 {
				t.Errorf("the owner makes %s: %d %s", c.path, code, b)
			}
		}
		for _, mv := range []string{"retry", "pause", "resume", "compensate", "terminate"} { // a move is a row an app adds: the table speaks before the state, so none names the run's state
			if code, b := as(owner, "POST", "/flow_runs/"+run+"/"+mv, "", "If-Match", `"1"`); code != 403 {
				t.Errorf("the owner asks %s: %d %s, want 403", mv, code, b)
			}
		}
		if _, b := as(owner, "GET", "/flow_runs/"+run, ""); !strings.Contains(b, `"status":"running"`) {
			t.Errorf("a move changed the run: %s", b)
		}
		for _, p := range []string{"/flows", "/flow_versions", "/flow_runs", "/flow_steps", "/flow_waits", "/flow_scans", "/flows/" + fid, "/flow_runs/" + run} {
			if code, _ := as("eve:person", "GET", p, ""); code != 403 {
				t.Errorf("another person reads %s: %d", p, code)
			}
		}
		if code, _ := as("eve:person", "POST", "/flows", `{"name":"other"}`); code != 403 {
			t.Errorf("another person makes a flow: %d", code)
		}

		_, ts2 := mk(t, []Interface{Chargeback{}}, asTestActor) // no owner declared: nothing is seeded
		for _, p := range []string{"/flows", "/flow_versions", "/flow_runs", "/flow_steps", "/flow_waits", "/flow_scans"} {
			if code, _, b := hdo(t, "GET", ts2.URL+p, "", "X-Test-Actor", owner); code != 403 || strings.Contains(b, `"id"`) {
				t.Errorf("an app with no owner opens %s to the owner: %d %s", p, code, b)
			}
		}
	})
}

// ---- seed_flow ----

// A seed document carries flows beside tables. A flow is made once at the first install, its definition is saved as a
// version after the tables, and it is put in force only when every resource it calls has a table of that start; else it is a draft.

var seedFlowSchemas = []Interface{Alpha{}, Lobby{}}

// alphaTableEntry is the seed entry of alpha's table, with the extra rows given (a JSON object each).
func alphaTableEntry(rows ...string) string {
	b, _ := json.Marshal(tableOf("[" + strings.Join(append([]string{allowRow}, rows...), ",") + "]"))
	return `{"name":"alphas","resource":"alpha","table":` + string(b) + `}`
}

// flowEntry is the seed entry of the flow name whose one step calls get_<resource>.
func flowEntry(name, resource string) string {
	return fmt.Sprintf(`{"name":%q,"definition":{"trigger":{"type":"%[2]s.create"},"steps":[{"stepId":"a","operationId":"get_%[2]s","parameters":{"id":"$input.id"}}]}}`, name, resource)
}

func seedOf(entries ...string) Option {
	return FixtureTables([]byte("[" + strings.Join(entries, ",") + "]"))
}

// startSeeded starts the app of seedFlowSchemas over the database u with the owners given and the options; the error says what the start wrote.
func startSeeded(t *testing.T, u, owners string, opts ...Option) error {
	t.Helper()
	return startSeededOf(t, seedFlowSchemas, u, owners, opts...)
}

// startSeededOf is startSeeded for the schemas given.
func startSeededOf(t *testing.T, schemas []Interface, u, owners string, opts ...Option) error {
	t.Helper()
	rs, err := resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, newConfig(opts))
	if a != nil {
		after(t, a.Close)
	}
	if err != nil {
		return fmt.Errorf("%w %s", err, e.String())
	}
	return nil
}

// serveSeeded starts the app of seedFlowSchemas over the database u as startSeeded does and serves it, every request made by the person owner.
func serveSeeded(t *testing.T, u, owner string, opts ...Option) *httptest.Server {
	t.Helper()
	rs, err := resources(seedFlowSchemas)
	if err != nil {
		t.Fatal(err)
	}
	as := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: owner, Kind: KindPerson})))
		})
	})
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owner), &e, newConfig(append(opts, as)))
	if err != nil {
		t.Fatalf("%v %s", err, e.String())
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return ts
}

func seedFlowDB(t *testing.T) string {
	t.Helper()
	u := scratch(t)
	exec(t, u, seededDDL(t, seedFlowSchemas))
	return u
}

// flowVersions counts the versions of the flow name that are in force ("active": the pointer of the flow) or are not ("draft"), and says
// whether the flow points at one of them.
func flowVersions(t *testing.T, u, name, status string) (n, pointed int) {
	t.Helper()
	q := `SELECT count(*) FROM flow_versions v JOIN flows f ON f.id = v.flow_id WHERE f.name = $1 AND (f.active_version_id IS NOT DISTINCT FROM v.id) = ($2 = 'active')`
	return countOf(t, u, q, name, status), countOf(t, u, q+` AND f.active_version_id = v.id`, name, status)
}

// A flow whose calls all have a table of the start goes in force with its tables: the flow points at its version.
func TestASeedFlowGoesInForceWithItsTables(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flowEntry("reads_alpha", "alpha"))); err != nil {
		t.Fatal(err)
	}
	if n, pointed := flowVersions(t, u, "reads_alpha", "active"); n != 1 || pointed != 1 {
		t.Errorf("active versions %d, pointed at %d, want 1 and 1", n, pointed)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_alpha'`); n != 1 {
		t.Errorf("flows of the name: %d, want 1", n)
	}
}

// The title of a seed entry is written with the flow, at the first install and by a later start that makes it, and never over what the owners call it.
func TestASeedFlowHasItsTitle(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	titled := func(title string) string {
		return strings.Replace(flowEntry("reads_alpha", "alpha"), `"definition"`, `"title":"`+title+`","definition"`, 1)
	}
	count := func(where string) int { return countOf(t, u, `SELECT count(*) FROM flows WHERE `+where) }
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), titled("Look at the first"), flowEntry("reads_too", "alpha"))); err != nil {
		t.Fatal(err)
	}
	if count(`name = 'reads_alpha' AND title = 'Look at the first'`) != 1 || count(`name = 'reads_too' AND title IS NULL`) != 1 {
		t.Error("the flows of the first install do not have the titles of their entries")
	}
	exec(t, u, `UPDATE flows SET title = 'Ours' WHERE name = 'reads_alpha'`)
	exec(t, u, `UPDATE flows SET name = 'mine' WHERE name = 'reads_too'`)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), titled("Another"), strings.Replace(flowEntry("reads_too", "alpha"), `"definition"`, `"title":"New","definition"`, 1))); err != nil {
		t.Fatal(err)
	}
	if count(`name = 'reads_alpha' AND title = 'Ours'`) != 1 || count(`name = 'mine' AND title IS NULL`) != 1 || count(`name = 'reads_too' AND title = 'New'`) != 1 {
		t.Error("a later start wrote a title over a flow that is there, or none on the one it made")
	}
}

// A flow that calls a resource no table of the start rules is saved as a draft: the owner activates it once the table is there.
func TestASeedFlowCallingAnUnseededResourceIsADraft(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flowEntry("reads_lobby", "lobby"))); err != nil {
		t.Fatal(err)
	}
	if n, _ := flowVersions(t, u, "reads_lobby", "draft"); n != 1 {
		t.Errorf("draft versions %d, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_lobby", "active"); n != 0 {
		t.Errorf("active versions %d, want 0: the start put in force a flow whose table is not seeded", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_lobby' AND active_version_id IS NOT NULL`); n != 0 {
		t.Errorf("the flow points at a version: %d", n)
	}
}

// A table of the same start names the flow by its name and stores the id the flow was minted with.
func TestASeedTableNamesASeedFlowByName(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	named := `{"key":"flow","when":{"field":"$actor.id","eq":{"flow":"reads_alpha"}},"then":{"effect":"allow"}}`
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(named), flowEntry("reads_alpha", "alpha"))); err != nil {
		t.Fatal(err)
	}
	id := oneText(t, u, `SELECT id FROM flows WHERE name = 'reads_alpha'`)
	if n := holding(t, u, id); n != 1 {
		t.Errorf("active tables that hold the id of the flow: %d, want 1", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE "table"::text LIKE '%reads_alpha%'`); n != 0 {
		t.Errorf("a version keeps the name of a flow: %d", n)
	}
}

// A seed flow whose step computes a decision table by its name: the seed's own read of the table is core's step, which no rule judges, so the
// flow goes in force with the table the same start made.
func TestASeedFlowWithADecisionStepGoesInForce(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	check := `{"name":"checks","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"alphas"},"requestBody":{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e","action":"get"}}]}}`
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), check)); err != nil {
		t.Fatal(err)
	}
	if n, pointed := flowVersions(t, u, "checks", "active"); n != 1 || pointed != 1 {
		t.Errorf("active versions %d, pointed at %d, want 1 and 1", n, pointed)
	}
}

// versionsOfAlpha counts the versions of alpha's permission table that are in force ("active") or are not ("draft"), "" for every one.
func versionsOfAlpha(t *testing.T, u, status string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id::text = v.decision_id::text WHERE d.resource = 'alpha' AND ($1 = '' OR (d.active_version_id IS NOT DISTINCT FROM v.id) = ($1 = 'active'))`, status)
}

// A later seed, with the flow changed, never makes a second flow of the name: the owners' next start keeps the id and the version in force and
// saves the new definition as a draft of the same flow, once.
func TestALaterSeedIsADraftOfTheSameFlow(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flowEntry("reads_alpha", "alpha"))); err != nil {
		t.Fatal(err)
	}
	id := oneText(t, u, `SELECT id FROM flows WHERE name = 'reads_alpha'`)
	active := oneText(t, u, `SELECT active_version_id::text FROM flows WHERE name = 'reads_alpha'`)
	later := strings.Replace(flowEntry("reads_alpha", "alpha"), `"stepId":"a"`, `"stepId":"b"`, 1)
	if err := startSeeded(t, u, "bob", seedOf(alphaTableEntry(), later)); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_alpha' AND id::text = $1 AND active_version_id::text = $2`, id, active); n != 1 {
		t.Errorf("the flow's id or the version in force changed")
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows`); n != 1 {
		t.Errorf("flows: %d, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "active"); n != 1 {
		t.Errorf("active versions %d, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("draft versions %d, want 1: the later definition", n)
	}
	// A second start of the same seed adds nothing; nor does a hand-over to carol, which re-offers nothing: a hand-over leaves the flow's draft
	// as it is, and a decision draft it discards counts as the owners' discard (not offered again until the seed changes).
	for _, owners := range []string{"bob", "carol"} {
		if err := startSeeded(t, u, owners, seedOf(alphaTableEntry(), later)); err != nil {
			t.Fatal(err)
		}
		if n := countOf(t, u, `SELECT count(*) FROM flow_versions`); n != 2 {
			t.Errorf("after the start of %s: %d flow versions, want 2", owners, n)
		}
	}
	// The draft is a version like any other. An owner activates it on the flow (the flow's pointer, one write) and a record its trigger
	// watches starts a run of it, which ends completed.
	ts := serveSeeded(t, u, "carol")
	draft := oneText(t, u, `SELECT v.id::text FROM flow_versions v JOIN flows f ON f.id = v.flow_id WHERE f.active_version_id::text IS DISTINCT FROM v.id::text`)
	_, h, _ := hdo(t, "GET", ts.URL+"/flows/"+id, "")
	if code, _, b := hdo(t, "POST", ts.URL+"/flows/"+id+"/activate", `{"active_version_id":"`+draft+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		t.Fatalf("activate the draft: %d %s", code, b)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows WHERE id::text = $1 AND active_version_id::text = $2`, id, draft); n != 1 {
		t.Fatalf("the flow does not point at the draft")
	}
	if code, _, b := hdo(t, "POST", ts.URL+"/alphas", `{"n":"x"}`); code != 201 {
		t.Fatalf("create an alpha: %d %s", code, b)
	}
	eventually(t, "a run of the activated draft is completed", func() bool {
		return countOf(t, u, `SELECT count(*) FROM flow_runs WHERE flow_version_id::text = $1 AND status = 'completed'`, draft) == 1
	})
}

// A start with no owner, after the first one, offers a changed seed as a draft of the table in force (the no-owner branch of Declare calls
// patchSeed; the mutant that skips it leaves no draft), once: the same seed again adds none.
func TestALaterStartWithNoOwnerOffersTheChangedSeed(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	extra := `{"key":"one","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}`
	if err := startSeeded(t, u, "", seedOf(alphaTableEntry())); err != nil {
		t.Fatal(err)
	}
	active := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`)
	for range 2 {
		if err := startSeeded(t, u, "", seedOf(alphaTableEntry(extra))); err != nil {
			t.Fatal(err)
		}
		if n, all := versionsOfAlpha(t, u, "draft"), versionsOfAlpha(t, u, ""); n != 1 || all != 2 {
			t.Fatalf("a later start with no owner: %d drafts, %d versions, want 1 and 2", n, all)
		}
	}
	if now := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`); now != active {
		t.Errorf("the version in force changed: %s, was %s", now, active)
	}
}

// A later seed table is a draft of the table in force; one already saved is not offered again until the seed changes again.
func TestALaterSeedTableIsADraft(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	start := func(owners string, rows ...string) {
		t.Helper()
		if err := startSeeded(t, u, owners, seedOf(alphaTableEntry(rows...))); err != nil {
			t.Fatal(err)
		}
	}
	extra := func(key string) string {
		return `{"key":"` + key + `","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}`
	}
	start("ann")
	active := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`)
	start("ann")
	if n := versionsOfAlpha(t, u, ""); n != 1 {
		t.Fatalf("a restart of the same seed: %d versions, want 1", n)
	}
	start("ann", extra("one"))
	start("ann", extra("one"))
	if n := versionsOfAlpha(t, u, "draft"); n != 1 {
		t.Fatalf("the changed seed: %d drafts, want 1 (and not two after a second start)", n)
	}
	if now := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`); now != active {
		t.Errorf("the version in force changed: %s, was %s", now, active)
	}
	start("bob", extra("one")) // a version is never discarded; the draft of this stored form is a version still, and is not offered again
	if n, all := versionsOfAlpha(t, u, "draft"), versionsOfAlpha(t, u, ""); n != 1 || all != 2 {
		t.Errorf("a patch offered again: %d drafts, %d versions, want 1 and 2", n, all)
	}
	start("bob", extra("two"))
	if n := versionsOfAlpha(t, u, "draft"); n != 2 {
		t.Errorf("a seed changed again: %d drafts, want 2 (the first and the new)", n)
	}
}

// A flow the owner renamed is not the seed's any more: the name is the key, so the next start makes a flow of the seed's name again, as a draft,
// and leaves the renamed one as it was.
func TestASeedFlowRenamedByItsOwnerIsMintedAgain(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	seed := seedOf(alphaTableEntry(), flowEntry("reads_alpha", "alpha"))
	if err := startSeeded(t, u, "ann", seed); err != nil {
		t.Fatal(err)
	}
	exec(t, u, `UPDATE flows SET name = 'mine' WHERE name = 'reads_alpha'`)
	if err := startSeeded(t, u, "ann", seed); err != nil {
		t.Fatal(err)
	}
	if n, pointed := flowVersions(t, u, "mine", "active"); n != 1 || pointed != 1 {
		t.Errorf("the renamed flow: active %d, pointed %d, want 1 and 1", n, pointed)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("the new flow of the seed's name: %d drafts, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "active"); n != 0 {
		t.Errorf("the new flow is in force: %d", n)
	}
	if err := startSeeded(t, u, "ann", seed); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM flows`); n != 2 {
		t.Errorf("flows after a third start: %d, want 2", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("drafts of the new flow after a third start: %d, want 1", n)
	}
}

// A hand-over completes over a seed flow the owners renamed. A seed table names the flow, and the owner lookup's resolve writes the resource that
// table rules (as identity's makes a user), judged by the seed's own tables: the flow of the seed's name is made again before the resolve, so the
// table holds and the resolve is not refused. The renamed flow stays as it is.
// Law: Kinds.handover_ignores_edits
func TestAHandOverOverARenamedSeedFlowCompletes(t *testing.T) {
	t.Parallel()
	u := seedFlowDB(t)
	named := `{"key":"flow","when":{"field":"$actor.id","eq":{"flow":"reads_alpha"}},"then":{"effect":"allow"}}`
	opts := func() []Option { // each start registers the lookup's handler anew
		return append(lookupOf(func(tx Tx, key string) (string, error) {
			_, err := tx.Create("alpha", map[string]any{"n": key})
			return "id-" + key, err
		}), seedOf(alphaTableEntry(named), flowEntry("reads_alpha", "alpha")))
	}
	if err := startSeeded(t, u, "ann", opts()...); err != nil {
		t.Fatal(err)
	}
	exec(t, u, `UPDATE flows SET name = 'mine' WHERE name = 'reads_alpha'`)
	if err := startSeeded(t, u, "bob", opts()...); err != nil {
		t.Fatalf("the hand-over to bob: %v", err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM alphas WHERE n = 'bob'`); n != 1 {
		t.Errorf("the resolve of bob wrote %d alphas, want 1", n)
	}
	if n, _ := flowVersions(t, u, "reads_alpha", "draft"); n != 1 {
		t.Errorf("the flow of the seed's name: %d drafts, want 1", n)
	}
	if n, pointed := flowVersions(t, u, "mine", "active"); n != 1 || pointed != 1 {
		t.Errorf("the renamed flow: active %d, pointed %d, want 1 and 1", n, pointed)
	}
}

// A flow name given twice, in two documents, stops the start (exit 2) naming both entries; a table of the same name is no clash.
func TestASeedFlowNameGivenTwice(t *testing.T) {
	t.Parallel()
	a, b := seedOf(flowEntry("same", "alpha")), seedOf(flowEntry("same", "lobby"))
	_, err := pgNew(t, seedFlowSchemas, a, b)
	if err == nil || !strings.Contains(err.Error(), `"same"`) || !strings.Contains(err.Error(), "Rules 1") || !strings.Contains(err.Error(), "Rules 2") {
		t.Fatalf("the start: %v", err)
	}
	var o, e syncBuffer
	if code := run(t.Context(), []string{"serve"}, pgEnv(t, seedFlowSchemas), nil, &o, &e, seedFlowSchemas, a, b); code != 2 || !strings.Contains(e.String(), "Rules") {
		t.Errorf("exit %d, %q", code, e.String())
	}
	if _, err := pgNew(t, seedFlowSchemas, seedOf(flowEntry("alphas", "alpha")), seedOf(alphaTableEntry())); err != nil {
		t.Errorf("a flow and a table of one name: %v", err)
	}
}

// A flow of the seed that calls, in its undo or in an each, a resource no table of the start rules is a draft as well as one whose step does.
func TestASeedFlowCallingAnUnseededResourceInUndoOrEachIsADraft(t *testing.T) {
	t.Parallel()
	for name, step := range map[string]string{
		"compensate": `{"stepId":"a","operationId":"get_alpha","parameters":{"id":"$input.id"},"compensate":{"operationId":"get_lobby","parameters":{"id":"00000000-0000-4000-8000-000000000001"}}}`, // an alpha's id is no lobby's (wrong_target)
		"each":       `{"stepId":"e","each":{"operationId":"list_lobbies"},"steps":[{"stepId":"p","operationId":"get_lobby","parameters":{"id":"$item.id"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := seedFlowDB(t)
			flow := `{"name":"f","definition":{"trigger":{"type":"alpha.create"},"steps":[` + step + `]}}`
			if err := startSeeded(t, u, "ann", seedOf(alphaTableEntry(), flow)); err != nil {
				t.Fatal(err)
			}
			if n, _ := flowVersions(t, u, "f", "draft"); n != 1 {
				t.Errorf("draft versions %d, want 1", n)
			}
			if n, _ := flowVersions(t, u, "f", "active"); n != 0 {
				t.Errorf("active versions %d, want 0: the start put in force a flow that calls an unseeded resource", n)
			}
		})
	}
}

// What the owners do with their data never stops a later start: a seed flow names a decision table, the owners rename it or delete it, and the
// next start of the same seed still comes up, with no new draft and the flow's version in force unchanged.
func TestAnOwnerEditNeverStopsALaterStart(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]string{
		"rename": `UPDATE decisions SET name = 'renamed' WHERE name = 'alphas'`,
		"delete": `UPDATE decisions SET deleted_at = now() WHERE name = 'alphas'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := seedFlowDB(t)
			check := `{"name":"checks","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"alphas"},"requestBody":{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e","action":"get"}}]}}`
			seed := seedOf(alphaTableEntry(), check)
			if err := startSeeded(t, u, "ann", seed); err != nil {
				t.Fatal(err)
			}
			active := oneText(t, u, `SELECT active_version_id::text FROM flows WHERE name = 'checks'`)
			exec(t, u, edit)
			if err := startSeeded(t, u, "ann", seed); err != nil {
				t.Fatalf("the start after the edit: %v", err)
			}
			if n := countOf(t, u, `SELECT count(*) FROM flow_versions`); n != 1 {
				t.Errorf("flow versions %d, want 1: no new draft", n)
			}
			if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'checks' AND active_version_id::text = $1`, active); n != 1 {
				t.Errorf("the version in force of the flow changed")
			}
		})
	}
}

// ---- owners_mend ----

// TestTheOwnerOfAFreshAppMendsAStoppedRun: core's first tables let an owner in person act on a run that has stopped, with no table written for flow_run: a
// flow that no rule lets write is stopped, the owner changes that rule, tries again and it is done; one whose outcome is unknown is settled, one is undone or
// ended. An agent or a key of the owner's, a sign-in that says nothing of itself, a run and anybody else are refused, and the owner has no act on a run that
// is not stopped, nor an edit of one that is.
func TestTheOwnerOfAFreshAppMendsAStoppedRun(t *testing.T) {
	t.Parallel()
	verify := func(ctx context.Context, tok string) (Principal, error) { // <actor>.<token kind>[.<via>]
		p := strings.SplitN(tok, ".", 3)
		out, err := apVerify(ctx, strings.Join(slices.Replace(slices.Clone(p), 1, 2, "person"), "."))
		if p[1] != "none" {
			out.Claims = map[string]any{"token_kind": p[1]}
		}
		return out, err
	}
	u := pgDB(t, []Interface{RaceNote{}})
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := newEnv(envOf("Z0_OWNER", "n-ann"), []Interface{RaceNote{}}, append(seedTables(table{RaceNote{}, "[" + ownersRow + "]"}), WithPool(pool), WithAuth(authRes, verify, "https://idp.example.com"))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f := &apFix{t, a}
	const ann = "n-ann.session"
	flow := f.make(ann, "/flows", `{"name":"notes"}`)
	def := func(more string) string {
		return `{"flow_id":"` + flow + `","definition":{"steps":[{"stepId":"note","operationId":"create_race_note","requestBody":{"body":"kept"}` + more + `}]}}`
	}
	inForce := func(kind, path, member, parent, version string) {
		t.Helper()
		tag := fmt.Sprintf(`"%v"`, f.get(ann, path+parent)["version"])
		if code, b := f.do(ann, "POST", path+parent+"/activate", `{"`+member+`":"`+version+`"}`, "If-Match", tag); code != 200 {
			t.Fatalf("put the %s in force: %d %s", kind, code, b)
		}
	}
	inForce("flow", "/flows/", "active_version_id", flow, f.make(ann, "/flow_versions", def("")))
	stopped := func(status string) (run string) {
		t.Helper()
		run = f.make(ann, "/flow_runs", `{"flow_id":"`+flow+`"}`)
		eventually(t, "the run is "+status, func() bool { return f.get(ann, "/flow_runs/"+run)["status"] == status })
		return run
	}
	act := func(tok, run, action, body string) (int, string) {
		t.Helper()
		return f.do(tok, "POST", "/flow_runs/"+run+"/"+action, body, "If-Match", fmt.Sprintf(`"%v"`, f.get(ann, "/flow_runs/"+run)["version"]))
	}
	const landed = `{"settlement":{"node":"note","landed":false}}`
	acts := map[string]string{"retry": "", "compensate": "", "terminate": "", "settle": landed}

	run := stopped(fl.RunIncident)
	if r := f.get(ann, "/flow_runs/"+run); r["incident_code"] != fl.IncidentNotAllowed || r["node"] != "note" {
		t.Fatalf("the run stopped at %v because %v", r["node"], r["incident_code"])
	}
	for _, tok := range []string{"n-ann.session.n-bot", "n-ann.key", "n-ann.run", "n-ann.delegation", "n-ann.none", "n-bob.session"} {
		for action, body := range acts {
			if code, b := act(tok, run, action, body); code != 403 && code != 404 {
				t.Errorf("%s by %s: %d %s, want a refusal", action, tok, code, b)
			}
		}
	}
	if code, b := f.do(ann, "PATCH", "/flow_runs/"+run, `{"node":null}`, "If-Match", fmt.Sprintf(`"%v"`, f.get(ann, "/flow_runs/"+run)["version"])); code < 400 || f.get(ann, "/flow_runs/"+run)["node"] != "note" {
		t.Errorf("an edit of the run: %d %s", code, b)
	}

	// the rule is mended, and the run tried again
	var rule string
	if err := pool.QueryRow(t.Context(), `SELECT id::text FROM decisions WHERE resource = 'race_note'`).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	table, _ := json.Marshal(tableOf(`[` + ownersRow + `,{"key":"the-flow","when":{"field":"$request.token","eq":"run"},"then":{"effect":"allow"}}]`))
	version := f.make(ann, "/decision_versions", `{"decision_id":"`+rule+`","table":`+string(table)+`}`)
	inForce("table", "/decisions/", "active_version_id", rule, version)
	if code, b := act(ann, run, "retry", ""); code != 200 {
		t.Fatalf("try again: %d %s", code, b)
	}
	eventually(t, "the run is done", func() bool { return f.get(ann, "/flow_runs/"+run)["status"] == fl.RunCompleted })
	if n := countOf(t, u, `SELECT count(*) FROM race_notes`); n != 1 {
		t.Errorf("%d notes, want one", n)
	}

	// a step whose answer was lost, as a run has it past the window of its key
	lost := func() string {
		t.Helper()
		r := stopped(fl.RunCompleted)
		exec(t, u, `UPDATE flow_steps SET status = 'failed', outcome = '{"no":{"code":"outcome_unknown"}}', sends = 1, sent_at = now() - interval '1 day', last_sent_at = now() - interval '1 day' WHERE flow_run_id = '`+r+`'`,
			`UPDATE flow_runs SET status = 'incident', node = 'note', incident_code = 'outcome_unknown', version = version + 1 WHERE id = '`+r+`'`)
		return r
	}
	unknown, over := lost(), lost()
	if code, b := act(ann, unknown, "settle", landed); code != 200 {
		t.Errorf("settle: %d %s", code, b)
	}
	if code, b := act(ann, unknown, "retry", ""); code != 200 {
		t.Errorf("try again after it: %d %s", code, b)
	}
	eventually(t, "the settled run is done", func() bool { return f.get(ann, "/flow_runs/"+unknown)["status"] == fl.RunCompleted })
	if code, b := act(ann, over, "terminate", ""); code != 200 || f.get(ann, "/flow_runs/"+over)["status"] != fl.RunTerminated {
		t.Errorf("end the run: %d %s", code, b)
	}

	// one that can be undone, and one that is not stopped
	inForce("flow", "/flows/", "active_version_id", flow, f.make(ann, "/flow_versions", def(`,"outputs":{"id":"$response.body#/id"},"compensate":{"operationId":"delete_race_note","parameters":{"id":"$steps.note.id"}}},{"stepId":"hold","delay":"1h"`)))
	undone := stopped(fl.RunRunning)
	eventually(t, "it holds", func() bool {
		return countOf(t, u, `SELECT count(*) FROM flow_steps WHERE flow_run_id = $1 AND node = 'hold'`, undone) == 1
	})
	for action, body := range map[string]string{"compensate": "", "terminate": "", "pause": ""} {
		if code, b := act(ann, undone, action, body); code != 403 {
			t.Errorf("%s of a run that is not stopped: %d %s, want 403", action, code, b)
		}
	}
	exec(t, u, `UPDATE flow_runs SET status = 'incident', node = 'hold', incident_code = 'driver', version = version + 1 WHERE id = '`+undone+`'`)
	if code, b := act(ann, undone, "compensate", ""); code != 200 {
		t.Errorf("undo: %d %s", code, b)
	}
	eventually(t, "the run is undone", func() bool { return f.get(ann, "/flow_runs/"+undone)["status"] == fl.RunCompensated })
}

// ---- review of saved versions ----

func TestFlowRequirementsIncludePreRunReads(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, Receipt{}}, owned, withOpenFlowRules(), asTestActor)
		fid, vid := w.atSetup("billing", atTrigger("due_date", ""))
		path := "/flow_versions/" + vid
		cs := mcpSession(t, w.base+"/mcp")
		if doc, bad := tool(t, cs, "open", map[string]any{"href": path}); bad || !strings.Contains(doc, path+"/requirements") {
			t.Fatalf("open %s", doc)
		}
		if answer, bad := tool(t, cs, "run", map[string]any{"href": path, "control": "requirements", "input": map[string]any{}}); bad || !strings.Contains(answer, `"requirements":[`) {
			t.Errorf("run %s", answer)
		}
		c, _, body := w.as(tableOwnerActor, "POST", path+"/requirements", "{}")
		if c != 200 {
			t.Fatalf("%d %s", c, body)
		}
		var report struct {
			Requirements []struct {
				Resource, Phase, Operation, Verdict, Reason string
				Fields                                      []string
			}
		}
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, r := range report.Requirements {
			if r.Resource == "receipt" && r.Phase == "before" && r.Verdict == "allowed" && r.Reason == "every_record" && strings.Contains(strings.Join(r.Fields, ","), "due_date") {
				seen[r.Operation] = true
			}
		}
		if !seen["list"] || !seen["get"] {
			t.Error(body)
		}
		if w.record("/flows/" + fid)["active_version_id"] != nil {
			t.Fatal("review activated the draft")
		}
		c, _, body = w.as(tableOwnerActor, "GET", "/catalogue.json?resource=flow_version", "")
		if c != 200 || !strings.Contains(body, "flow_versions:requirements") {
			t.Errorf("missing catalogue scope: %d", c)
		}
	})
}

func TestReplacementNamesAffectedFlowsAndHandlers(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, plugin := WithPlugin(Plugin{Name: "billing", Handler: Handler{Needs: []Need{{Resource: "receipt", Op: OpGet}}}})
		w := worldOf(t, mk, []Interface{Refund{}, Receipt{}}, owned, withOpenFlowRules(), asTestActor, plugin)
		fid, vid := w.flow("remind", trigDef(atTrigger("due_date", ""), "1h"))
		w.atActivate(fid, vid)
		code, body := w.saveRows("receipt", "[]")
		if code != 201 {
			t.Fatal(code, body)
		}
		var v struct{ ID string }
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		c, _, body := w.as(tableOwnerActor, "GET", "/decision_versions/"+v.ID, "")
		for _, want := range []string{"_replacement", `"scope":"visible"`, "billing", fid, "remind", "touched"} {
			if c != 200 || !strings.Contains(body, want) {
				t.Errorf("missing %s: %d %s", want, c, body)
			}
		}
		activate(t, w.app, "", Receipt{}, `[{"key":"limited","when":{"field":"amount","gt":0},"then":{"effect":"allow"}}]`)
		c, _, body = w.as(tableOwnerActor, "GET", "/decision_versions/"+v.ID, "")
		if c != 200 || !strings.Contains(body, `"touched":null`) || !strings.Contains(body, `"verdict":"unknown"`) || strings.Contains(body, "billing") || strings.Contains(body, fid) {
			t.Errorf("only the two tables are visible: %d %s", c, body)
		}
	})
}

// Who a change touches is told, by name and field, to whoever a get shows every
// field that a get can show, and to nobody else.
func TestTheReviewTellsWhomAChangeTouches(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, Receipt{}}, owned, withOpenFlowRules(), asTestActor)
		const small = `,{"key":"small","when":{"all":[{"field":"$actor.id","eq":"bob"},{"field":"$request.action","eq":"get"},{"field":"amount","lte":100}]},"then":{"effect":"allow"}}]`
		table := func(rows string) map[string]any {
			doc := tableOf(rows)
			doc["outputs"] = append(doc["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
			return doc
		}
		touched := func(rows string) any {
			t.Helper()
			activateTable(t, w.app, "", Receipt{}, table(rows+"]"))
			c, b := w.saveTable("receipt", table(rows+small))
			if c != 201 {
				t.Fatal(c, b)
			}
			c, _, b = w.as(tableOwnerActor, "GET", "/decision_versions/"+idOfBody(t, b), "")
			var version struct {
				Replacement map[string]any `json:"_replacement"`
			}
			if err := json.Unmarshal([]byte(b), &version); c != 200 || err != nil || version.Replacement["handlers"] == nil {
				t.Fatal(c, b, err)
			}
			return version.Replacement["touched"]
		}
		const reader = `[{"key":"reader","when":{"field":"$actor.id","eq":"` + tableOwner + `"},"then":{"effect":"allow"`
		if got := touched(reader + `,"fields":["amount","due_at","due_date","plain_at"]}}`); got != nil { // (not the note)
			t.Errorf("one who is not shown the note is told %v", got)
		}
		var want []any
		for _, owner := range []bool{false, true} {
			for _, kind := range []string{"person", "agent", "service", "unknown"} {
				want = append(want, map[string]any{"who": "named", "actor": "bob", "owner": owner, "kind": kind, "actions": []any{"get"}, "before": "denied", "after": "unknown", "fields": []any{}})
			}
		}
		if got := touched(reader + `}}`); !reflect.DeepEqual(got, any(want)) { // (the pin is Secret, and no reason to say nothing)
			t.Errorf("told %v, want %v", got, want)
		}
	})
}

func TestRequirementsDoNotPromiseConditionalOrHiddenAccess(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, Receipt{}}, owned, withOpenFlowRules(), asTestActor)
		fid, vid := w.atSetup("due", atTrigger("due_date", ""))
		path := "/flow_versions/" + vid + "/requirements"
		apply := func(rows string) {
			doc := tableOf(rows)
			doc["outputs"] = append(doc["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
			activateTable(t, w.app, "", Receipt{}, doc)
		}
		const people = `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`
		const only = `{"key":"one","when":{"field":"$request.action","eq":"@"},"then":{"effect":"allow"}}`
		const partial = `{"key":"hidden","when":{"field":"$request.kind","eq":"service"},"then":{"effect":"allow","fields":["amount"]}}`
		const conditional = `{"key":"some","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"amount","gt":0}]},"then":{"effect":"deny"}}`
		for _, tc := range []struct{ row, list, get string }{
			{strings.ReplaceAll(only, "@", "list"), "unknown", "denied"},
			{strings.ReplaceAll(only, "@", "get"), "denied", "allowed"},
			{partial, "unknown", "unknown"},
			{allowRow + "," + conditional, "unknown", "unknown"},
		} {
			apply("[" + people + "," + tc.row + "]")
			c, _, body := w.as(tableOwnerActor, "POST", path, "{}")
			var answer struct {
				Requirements []struct{ Phase, Operation, Verdict, Resource string }
			}
			if c != 200 || json.Unmarshal([]byte(body), &answer) != nil {
				t.Fatal(c, body)
			}
			got := map[string]string{}
			for _, row := range answer.Requirements {
				if row.Resource == "receipt" {
					got[row.Phase+row.Operation] = row.Verdict
				}
			}
			if got["beforelist"] != tc.list || got["beforeget"] != tc.get || got["manualget"] != tc.get {
				t.Errorf("%s: %v", tc.row, got)
			}
		}
		apply(strings.Replace(invoiceRows(fid), `"effect":"allow"`, `"effect":"allow","fields":["amount"]`, 1))
		for _, caller := range []string{tableOwnerActor, "ann:person"} {
			c, _, body := w.as(caller, "POST", path, "{}")
			if c != 200 || strings.Contains(body, "due_date") || strings.Contains(body, "receipt") || !strings.Contains(body, "unknown") {
				t.Error(c, body)
			}
			if caller != tableOwnerActor && (strings.Contains(body, "rule_version_id") || strings.Count(body, `"verdict":"unknown"`) != 1) {
				t.Errorf("hidden rules can be counted: %s", body)
			}
		}
	})
}

func TestSavingADraftNeedsNoReportScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		limited := WithMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Limited") != "" {
					a := model.Actor{ID: "editor", Kind: KindAgent, Token: &model.Token{Check: true, Scopes: []string{"flow_versions:read", "flow_versions:create", "flows:read"}}}
					if r.Header.Get("X-Limited") == "missing-read" {
						a.Token.Scopes = []string{"flow_versions:list", "flow_versions:requirements"}
					}
					r = r.WithContext(model.WithActor(r.Context(), a))
				}
				next.ServeHTTP(w, r)
			})
		})
		w := worldOf(t, mk, []Interface{Refund{}, Receipt{}}, owned, withOpenFlowRules(), limited, asTestActor)
		fid, _ := w.atSetup("cycle", atTrigger("due_date", ""))
		limitedCall := func(method, path, body string, want int) string {
			t.Helper()
			c, _, b := hdo(t, method, w.base+path, body, "X-Limited", "yes")
			if c != want {
				t.Fatalf("%s %d want %d: %s", path, c, want, b)
			}
			return b
		}
		v := limitedCall("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(atTrigger("due_date", ""), "2h")+`}`, 201)
		var saved struct{ ID string }
		if json.Unmarshal([]byte(v), &saved) != nil || saved.ID == "" {
			t.Fatal(v)
		}
		path := "/flow_versions/" + saved.ID
		for _, b := range []string{v, limitedCall("GET", path, "", 200)} {
			if strings.Contains(b, path+"/requirements") {
				t.Error("report offered without scope")
			}
		}
		limitedCall("POST", path+"/requirements", "{}", 403)
		c, _, list := hdo(t, "GET", w.base+"/flow_versions", "", "X-Limited", "missing-read")
		if c != 200 || !strings.Contains(list, saved.ID) || strings.Contains(list, path+"/requirements") {
			t.Errorf("list without a get offered a report or failed: %d %s", c, list)
		}
		if c, _, _ := hdo(t, "POST", w.base+path+"/requirements", "{}", "X-Limited", "missing-read"); c != 404 {
			t.Errorf("report without a get: %d", c)
		}
	})
}

func TestRequirementsWalkEachAndItsCompensation(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, EachRow{}}, owned, withOpenFlowRules(), asTestActor)
		_, vid := w.flow("each", eachDef("b", itemMkU))
		c, _, b := w.as(tableOwnerActor, "POST", "/flow_versions/"+vid+"/requirements", "{}")
		for _, part := range []string{`"phase":"each"`, `"operation":"list"`, "batch", "amount", "note", `"operation":"create"`, `"phase":"compensate"`, `"operation":"delete"`, `"operation":"get"`} {
			if c != 200 || !strings.Contains(b, part) {
				t.Fatalf("%s missing: %d %s", part, c, b)
			}
		}
	})
}

func TestReplacementKeepsRenamedFlowAndOlderWaitInView(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}}, owned, withOpenFlowRules(), asTestActor)
		fid, first := w.flow("old", waitDef(paidUntil, "1h"))
		w.rows(fid)
		rec := w.refund(`{"amount":100}`)
		w.activateVersion(first)
		run := w.startIn(map[string]any{"id": rec}, fid, first, "bob", rec, "k1")
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == "waiting" })
		next := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"type":"refund.pay"},"steps":[{"stepId":"d","delay":"1h"}]}}`)
		w.activateVersion(next)
		if c, _, b := w.as("ann:person", "PATCH", "/flows/"+fid, `{"name":"renamed"}`, "If-Match", w.etag("/flows/"+fid), "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatal(c, b)
		}
		c, b := w.saveTable("refund", map[string]any{"template": map[string]any{"name": "owners"}})
		var draft struct{ ID string }
		if c != 201 || json.Unmarshal([]byte(b), &draft) != nil {
			t.Fatal(c, b)
		}
		c, _, b = w.as(tableOwnerActor, "GET", "/decision_versions/"+draft.ID, "")
		for _, part := range []string{fid, first, next, `"older":true`, `"phase":"wait"`, "renamed", `"touched":[{`} {
			if c != 200 || !strings.Contains(b, part) {
				t.Fatalf("no %s in %d %s", part, c, b)
			}
		}
		if _, err := w.pool.Exec(t.Context(), `INSERT INTO flow_runs SELECT (jsonb_populate_record(r,jsonb_build_object('id',gen_random_uuid(),'trigger_key',gen_random_uuid(),'status','completed'))).* FROM flow_runs r,generate_series(1,500) WHERE r.trigger_key='k1'`); err != nil {
			t.Fatal(err)
		}
		res := w.app.peers[model.ResDecisionVersion]
		review := res.Review
		var count countedReview
		res.Review = func(ctx context.Context, rd model.Reader, q model.Request, ask model.Asks, v model.Record) model.Record {
			count.Reader = rd
			return review(ctx, &count, q, ask, v)
		}
		ctx := model.WithActor(t.Context(), model.Actor{ID: tableOwner, Kind: KindPerson})
		if _, ok, err := engine.Get(ctx, w.app.store, res, draft.ID, false); err != nil || !ok || count.runs != 1 {
			t.Errorf("read %d runs for one live run: %v", count.runs, err)
		}
		if w.waitStatus(run) != "waiting" {
			t.Fatal("review changed the wait")
		}
	})
}

type StampedBill struct{ Schema }

func (StampedBill) Fields() []Field {
	return []Field{Int("amount").Min(0).Optional(), String("note").MaxLen(20).Optional(), Enum("status").Values("open", "paid").Default("open")}
}
func (StampedBill) Actions() []Action {
	return []Action{Act("pay").Sets("status", "paid").From("open")}
}
func (StampedBill) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["status"] == "paid" {
			rec["note"] = "stamped"
		}
		return nil
	}
}

type RefundLine struct{ Schema }

func (RefundLine) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }
func (RefundLine) Edges() []Edge   { return []Edge{To("refund", Refund{}).Cascade()} }

func init() {
	rowsOf[reflect.TypeOf(StampedBill{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(RefundLine{})] = "[" + allowRow + "]"
}

type flowNeed struct {
	Resource, Phase, Operation, Verdict, Reason, Field string
	Fields, From                                       []string
}

// flowNeeds is the report of a version. Each line says why by a code of its verdict, and names the field that a step moves, and where that starts,
// only where the code speaks of them.
func flowNeeds(t *testing.T, w *flowWorld, vid string) []flowNeed {
	t.Helper()
	c, _, b := w.as(tableOwnerActor, "POST", "/flow_versions/"+vid+"/requirements", "{}")
	var a struct{ Requirements []flowNeed }
	if c != 200 || json.Unmarshal([]byte(b), &a) != nil {
		t.Fatal(c, b)
	}
	codes := map[string][]string{"allowed": {"every_record", "field_changes", "field_from"}, "denied": {"refused"}, "unknown": {"each_record", "unseen"}}
	for _, n := range a.Requirements {
		if !slices.Contains(codes[n.Verdict], n.Reason) || (n.Field != "") != strings.HasPrefix(n.Reason, "field_") || (len(n.From) > 0) != (n.Reason == "field_from") || (n.Reason == "unseen") != (n.Resource == "") {
			t.Fatalf("a line whose reason does not go with it: %+v", n)
		}
	}
	return a.Requirements
}

const peopleRow = `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`

func TestRequirementsOfHooksReferencesAndCascades(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, StampedBill{}, RefundLine{}}, owned, withOpenFlowRules(), asTestActor)
		def := `{"steps":[{"stepId":"a","operationId":"pay_stamped_bill","parameters":{"id":"00000000-0000-4000-8000-000000000000"}},
		 {"stepId":"b","operationId":"create_refund_line","requestBody":{"refund_id":"00000000-0000-4000-8000-000000000000"}},
		 {"stepId":"c","operationId":"delete_refund","parameters":{"id":"00000000-0000-4000-8000-000000000000"}},
		 {"stepId":"d","operationId":"pay_refund","parameters":{"id":"00000000-0000-4000-8000-000000000000"}}]}`
		fid, vid := w.flow("stamp", def)
		flowRow := func(acts string) string {
			return `[` + peopleRow + `,{"key":"f","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","in":[` + acts + `]}]},"then":{"effect":"allow"}}]`
		}
		activate(t, w.app, "", StampedBill{}, flowRow(`"get","pay"`))
		activate(t, w.app, "", RefundLine{}, flowRow(`"get","create"`))
		activate(t, w.app, "", Refund{}, flowRow(`"pay","delete","get"`))
		check := func(resource, op, want, from string) {
			t.Helper()
			report := flowNeeds(t, w, vid)
			if !slices.ContainsFunc(report, func(n flowNeed) bool {
				return n.Resource == resource && n.Operation == op && n.Verdict == want && (from == "" || n.Reason == "field_from" && n.Field == "status" && slices.Equal(n.From, []string{from}))
			}) {
				t.Errorf("missing %s %s %s %s in %+v", resource, op, want, from, report)
			}
		}
		check("stamped_bill", "pay", "unknown", "")
		check("refund_line", "delete", "denied", "")
		check("refund", "pay", "allowed", "open")
		as := func(want int, m, p, b string, h ...string) {
			t.Helper()
			c, _, s := w.as(fid+":service", m, p, b, h...)
			if c != want {
				t.Errorf("%s %s: %d want %d: %s", m, p, c, want, s)
			}
		}
		p := "/stamped_bills/" + w.make("/stamped_bills", `{"amount":1}`)
		as(403, "POST", p+"/pay", "{}", "If-Match", w.etag(p))
		rid := w.refund(`{"amount":1}`)
		w.make("/refund_lines", `{"refund_id":"`+rid+`"}`)
		p = "/refunds/" + rid
		as(409, "DELETE", p, "", "If-Match", w.etag(p))
		as(200, "POST", p+"/pay", "{}", "If-Match", w.etag(p))
		as(403, "POST", p+"/pay", "{}", "If-Match", w.etag(p))
		activate(t, w.app, "", Refund{}, flowRow(`"pay","delete"`))
		_, vid = w.flow("reference", `{"steps":[{"stepId":"line","operationId":"create_refund_line","requestBody":{"refund_id":"00000000-0000-4000-8000-000000000000"}}]}`)
		check("refund", "get", "denied", "")
		as(400, "POST", "/refund_lines", `{"refund_id":"`+rid+`"}`)
		bob := func(p string) string { _, _, b := w.as("bob:service", "POST", p, "{}"); return b }
		a := bob("/flow_versions/" + vid + "/requirements")
		activate(t, w.app, "", Refund{}, "["+peopleRow+"]")
		b := bob("/flow_versions/" + vid + "/requirements")
		if a != b {
			t.Errorf("a hidden change showed: %s vs %s", a, b)
		}
	})
}

func requirementAtom(r *rand.Rand, fid string) string {
	acts := []string{"get", "list", "create", "patch", "update", "delete", "pay"}
	a := func() string { return `"` + acts[r.Intn(len(acts))] + `"` }
	switch r.Intn(17) {
	case 0, 1, 2:
		return `{"field":"$request.action","eq":` + a() + `}`
	case 3:
		return `{"field":"$request.action","in":[` + a() + `,` + a() + `,` + a() + `,` + a() + `]}`
	case 4:
		return `{"field":"$request.action","not_in":[` + a() + `,` + a() + `]}`
	case 5:
		return `{"field":"$request.kind","ne":"person"}`
	case 6:
		return `{"field":"$actor.id","eq":"` + fid + `"}`
	case 7:
		return `{"field":"$request.token","eq":"run"}`
	case 8:
		return `{"field":"$request.handler","eq":"z0_flow"}`
	case 9:
		return `{"field":"amount","gt":5}`
	case 10:
		return `{"field":"$old.status","eq":"open"}`
	case 11:
		return `{"field":"$new.status","eq":"paid"}`
	case 12:
		return `{"field":"$input.n","gte":` + itoa(1+r.Intn(2)) + `}`
	case 13:
		return `{"field":"$actor.via","has":"bob"}`
	case 14:
		return `{"field":"$request.token","eq":null}`
	case 15:
		return `{"field":"$actor.owner","eq":false}`
	}
	return `{"field":"$request.action","ne":` + a() + `}`
}

func requirementCondition(r *rand.Rand, fid string, d int) string {
	if d == 0 || r.Intn(3) == 0 {
		return requirementAtom(r, fid)
	}
	switch r.Intn(5) {
	case 0:
		return `{"not":` + requirementCondition(r, fid, d-1) + `}`
	case 1, 2:
		return `{"any":[` + requirementCondition(r, fid, d-1) + `,` + requirementCondition(r, fid, d-1) + `]}`
	}
	return `{"all":[` + requirementCondition(r, fid, d-1) + `,` + requirementCondition(r, fid, d-1) + `]}`
}

func TestRequirementsAgreeWithTheJudge(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, StampedBill{}, RefundLine{}}, owned, withOpenFlowRules(), asTestActor)
		fid := w.make("/flows", `{"name":"x"}`)
		id0 := `"parameters":{"id":"00000000-0000-4000-8000-000000000000"}`
		vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"type":"refund.update"},"steps":[
		 {"stepId":"stamp","operationId":"pay_stamped_bill",`+id0+`},
		 {"stepId":"kid","operationId":"create_refund_line","requestBody":{"refund_id":"00000000-0000-4000-8000-000000000000"}},
		 {"stepId":"l","operationId":"list_refunds"},
		 {"stepId":"g","operationId":"get_refund",`+id0+`,"outputs":{"x":"$response.body#/note"}},
		 {"stepId":"c","operationId":"create_refund","requestBody":{"amount":3}},
		 {"stepId":"p","operationId":"patch_refund",`+id0+`,"requestBody":{"note":"zz"}},
		 {"stepId":"d","operationId":"delete_refund",`+id0+`},
		 {"stepId":"w","wait":{"record":{"resource":"refund","id":"$input.id"},"until":{"field":"status","eq":"paid"}}},
		 {"stepId":"y","operationId":"pay_refund",`+id0+`}]}}`)
		var recs []map[string]any
		open1 := w.make("/refunds", `{"amount":1,"note":"a"}`)
		open9 := w.make("/refunds", `{"amount":9}`)
		none := w.make("/refunds", `{}`)
		for _, id := range []string{open1, open9, none} {
			recs = append(recs, map[string]any{"id": id})
		}
		r := rand.New(rand.NewSource(7))
		ctx := w.app.carry(t.Context())
		saved, counts := 0, map[string]int{}
		activate(t, w.app, "", StampedBill{}, refundRows(fid))
		for i := 0; i < 4000 && saved < 200; i++ {
			rows := []string{peopleRow}
			for k := range 1 + r.Intn(3) {
				eff := `{"effect":"allow"}`
				switch r.Intn(6) {
				case 0:
					eff = `{"effect":"deny"}`
				case 1:
					eff = `{"effect":"allow","fields":["note"]}`
				case 2:
					eff = `{"effect":"allow","fields":["amount","status","note"]}`
				}
				c := requirementCondition(r, fid, 2)
				if strings.Contains(eff, "deny") { // keep the owner reading, or the report hides
					c = `{"all":[{"field":"$request.kind","ne":"person"},` + c + `]}`
				}
				rows = append(rows, fmt.Sprintf(`{"key":"r%d","when":%s,"then":%s}`, k, c, eff))
			}
			doc := tableOf("[" + strings.Join(rows, ",") + "]")
			doc["outputs"] = append(doc["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
			doc["inputs"] = json.RawMessage(`[{"name":"n","value":{"count":{"resource":"refund","where":{"field":"id","eq":{"ref":"$record.id"}}}}}]`)
			c, why := w.saveTable("refund", doc)
			if c != 201 {
				if i < 12 {
					t.Logf("refused: %.300s", why)
				}
				continue
			}
			// Activate the version whose save was accepted, once.
			var draft struct {
				ID       string
				Decision string `json:"decision_id"`
			}
			if err := json.Unmarshal([]byte(why), &draft); err != nil {
				t.Fatal(err)
			}
			path := "/decisions/" + draft.Decision
			_, head, _ := w.as(tableOwnerActor, "GET", path, "")
			if status, _, body := w.as(tableOwnerActor, "POST", path+"/activate", `{"active_version_id":"`+draft.ID+`"}`, "If-Match", head.Get("ETag")); status != 200 {
				t.Fatal(status, body)
			}
			saved++
			needs := flowNeeds(t, w, vid)
			// The reference get precedes the create. Compare it with the same
			// judge as an explicit get, even when every write is refused.
			for i, n := range needs {
				if n.Resource == "refund_line" && n.Operation == "create" && i > 0 && needs[i-1].Resource == "refund" && needs[i-1].Operation == "get" {
					counts["reference"]++
				}
				if n.Resource == "stamped_bill" && n.Operation == "pay" {
					counts["hook"]++
				}
				if n.Resource == "stamped_bill" && n.Operation == "pay" && n.Verdict != "unknown" {
					t.Fatalf("hook: %+v", n)
				}
				if n.Resource != "refund" {
					continue
				}
				counts[n.Operation+" "+n.Verdict]++
				if n.Verdict == "unknown" || n.Resource == "" {
					continue
				}
				p := runPrincipal(fid, "00000000-0000-4000-8000-000000000001", "bob")
				if n.Phase == "before" {
					p = Principal{Actor: fid, Via: "bob", Kind: KindService, Claims: map[string]any{"trigger_key": "k"}}
				}
				var asks []Request
				switch n.Operation {
				case "list":
					asks = []Request{{Resource: "refund", Op: OpList}}
				case "create":
					asks = []Request{{Resource: "refund", Op: OpCreate, New: map[string]any{"amount": 3, "status": "open"}}, {Resource: "refund", Op: OpCreate, New: map[string]any{"amount": 9, "status": "open"}}}
				}
				for _, rec := range recs {
					switch n.Operation {
					case "get":
						asks = append(asks, Request{Resource: "refund", Op: OpGet, Old: rec})
					case "delete":
						asks = append(asks, Request{Resource: "refund", Op: OpDelete, Old: rec})
					case "patch":
						asks = append(asks, Request{Resource: "refund", Op: OpPatch, Old: rec, New: map[string]any{"note": "zz"}})
					case "pay":
						asks = append(asks, Request{Resource: "refund", Op: OpPatch, Action: "pay", Old: rec, New: map[string]any{"status": "paid"}})
					}
				}
				for _, q := range asks {
					err := Allowed(ctx, q, p)
					if n.Verdict == "allowed" && err != nil || n.Verdict == "denied" && err == nil {
						counts["MISMATCH "+n.Verdict+" "+n.Operation]++
						if counts["MISMATCH "+n.Verdict+" "+n.Operation] < 3 {
							t.Errorf("%s %s %s but %v on %v: %s", n.Verdict, n.Phase, n.Operation, err, q.Old, strings.Join(rows, ","))
						}
					}
				}
			}
		}
		if saved != 200 || counts["hook"] != saved || counts["reference"] != saved || counts["get allowed"] == 0 || counts["get denied"] == 0 {
			t.Fatalf("%d tables: %v", saved, counts)
		}
	})
}

func TestRequirementsOfClaimedActionsAndFilteredLists(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, plugin := WithPlugin(Plugin{Name: "till", Handler: Handler{Only: []Need{{"refund", "pay"}}}})
		w := worldOf(t, mk, []Interface{Refund{}, EachRow{}}, owned, withOpenFlowRules(), asTestActor, plugin)
		fid, vid := w.flow("pick", `{"steps":[
 {"stepId":"a","operationId":"pay_refund","parameters":{"id":"00000000-0000-4000-8000-000000000000"}},
 {"stepId":"pick","operationId":"list_refunds","parameters":{"sort":"-created_at"}},
 {"stepId":"e","each":{"operationId":"list_each_rows","parameters":{"batch":"a","amount_gte":5}},"steps":[{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$item.amount"}}]}]}`)
		w.rows(fid)
		rows := flowNeeds(t, w, vid)
		if !slices.ContainsFunc(rows, func(n flowNeed) bool { return n.Resource == "refund" && n.Operation == "pay" && n.Verdict == "unknown" }) {
			t.Errorf("claimed: %+v", rows)
		}
		for res, field := range map[string]string{"refund": "created_at", "each_row": "amount"} {
			if !slices.ContainsFunc(rows, func(n flowNeed) bool {
				return n.Resource == res && n.Operation == "list" && slices.Contains(n.Fields, field)
			}) {
				t.Errorf("missing %s in %+v", field, rows)
			}
		}
		rid := w.refund(`{"amount":1}`)
		if c, _, s := w.as(fid+":service", "POST", "/refunds/"+rid+"/pay", "{}", "If-Match", `"1"`); c != 403 {
			t.Errorf("claimed: %d %s", c, s)
		}
		w.activateVersion(vid)
		c, b := w.saveTable("each_row", map[string]any{"template": map[string]any{"name": "owners"}})
		var d struct{ ID string }
		if c != 201 || json.Unmarshal([]byte(b), &d) != nil {
			t.Fatal(c, b)
		}
		if c, _, doc := w.as(tableOwnerActor, "GET", "/decision_versions/"+d.ID, ""); c != 200 || !strings.Contains(doc, vid) {
			t.Errorf("lost range list: %d %s", c, doc)
		}
	})
}

type countedReview struct {
	model.Reader
	runs int
}

func (r *countedReview) List(res string, limit int, conds ...model.Cond) ([]map[string]any, error) {
	rows, err := r.Reader.List(res, limit, conds...)
	if res == model.ResFlowRun {
		r.runs += len(rows)
	}
	return rows, err
}

func TestDeletedRequirementsDraftIsOfferedAgain(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	const versions = ` FROM decision_versions v JOIN decisions d ON d.id=v.decision_id WHERE d.resource='flow_version'`
	start := func(live, all int) {
		t.Helper()
		mustStart(t, u, "ann").Close()
		if got := countOf(t, u, "SELECT count(*)"+versions+" AND v.deleted_at IS NULL"); got != live {
			t.Errorf("live: %d, want %d", got, live)
		}
		if got := countOf(t, u, "SELECT count(*)"+versions); got != all {
			t.Errorf("all: %d, want %d", got, all)
		}
	}
	start(1, 1)
	start(1, 1)
	exec(t, u, `UPDATE decision_versions v SET "table"=replace(v."table"::text,'"requirements"','"get"')::jsonb FROM decisions d WHERE d.id=v.decision_id AND d.resource='flow_version'`)
	start(2, 2)
	start(2, 2)
	for i := range 3 {
		exec(t, u, `UPDATE decision_versions v SET deleted_at=now() FROM decisions d WHERE d.id=v.decision_id AND d.resource='flow_version' AND v.id<>d.active_version_id`)
		start(2, 3+i)
	}
}

// ---- flow_preview ----

// The platform tables are the ones installed on a fresh database.
func previewWorld(t *testing.T) *flowWorld {
	t.Helper()
	return worldOf(t, postgresApp, []Interface{Refund{}}, owned, previewCaller())
}

func previewCaller() Option {
	return WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a := model.Actor{ID: tableOwner, Kind: KindPerson}
			if s := r.Header.Get("X-Scopes"); s != "" {
				a.Token = &model.Token{Check: true, Scopes: strings.Fields(s)}
			}
			if r.Header.Get("X-Visitor") != "" {
				a.ID = "visitor"
			}
			if model.ActorFrom(r.Context()).ID == "" {
				r = r.WithContext(model.WithActor(r.Context(), a))
			}
			next.ServeHTTP(w, r)
		})
	})
}

func previewPath(id string) string { return "/flow_versions/" + id + "/preview" }

func previewAnswer(t *testing.T, w *flowWorld, vid, input string, want int, headers ...string) string {
	t.Helper()
	code, h, b := hdo(t, "POST", w.base+previewPath(vid), input, headers...)
	if code != want {
		t.Fatalf("preview %d want %d: %s", code, want, b)
	}
	if code == 200 && (!strings.Contains(h.Get("Cache-Control"), "no-store") || !strings.Contains(b, `"effects_sent":0`) || !strings.Contains(b, vid)) {
		t.Fatalf("unsafe reply %v %s", h, b)
	}
	return b
}

const previewPatch = `{"trigger":{"type":"refund.patch"},"steps":[`
const previewSend = `{"stepId":"send","operationId":"create_refund","requestBody":{"amount":"$input.amount"}}`
const previewCalc = `{"stepId":"fee","compute":{"total":{"+":[{"ref":"$input.amount"},7]}}}`

func previewHiddenAmount(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	id := w.make("/refunds", `{"amount":5}`)
	var versions []string
	for i, step := range []string{
		previewSend, previewCalc,
		`{"stepId":"skip","when":{"not":{"field":"$input.amount","eq":null}},"delay":"1h"}`,
		`{"stepId":"end","compute":{"ok":1},"end":{"field":"$input.amount","gt":5}}`,
		`{"stepId":"bad","compute":{"x":{"/":[1,{"ref":"$input.amount"}]}}}`,
	} {
		_, vid := w.flow(fmt.Sprintf("twin%d", i), previewPatch+step+`]}`)
		versions = append(versions, vid)
	}
	// Only the source is restricted. In particular, reading as the flow would show more.
	d := tableOf(`[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow","fields":["note","status"]}},{"key":"service","when":{"field":"$request.kind","eq":"service"},"then":{"effect":"allow"}}]`)
	d["outputs"] = append(d["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
	activateTable(t, w.app, "", Refund{}, d)
	db := testdb.Fixture(t, w.pool)
	first := map[string]string{}
	for i := range 24 {
		var value any = (i * i * i * 97) % 10000
		if i == 1 {
			value = nil
		}
		if _, err := db.Exec(t.Context(), `UPDATE refunds SET amount=$1 WHERE id=$2`, value, id); err != nil {
			t.Fatal(err)
		}
		if c, r := w.call("GET", "/refunds/"+id, ""); c != 200 || r["amount"] != nil {
			t.Fatal(c, r)
		}
		for _, v := range versions {
			b := previewAnswer(t, w, v, `{"record_id":"`+id+`"}`, 200)
			var r struct{ At string }
			if json.Unmarshal([]byte(b), &r) != nil || r.At == "" || !strings.Contains(b, `"code":"not_shown"`) || !strings.Contains(b, `"status":"blocked"`) || !strings.Contains(b, `"field":"/definition/steps/0/`) {
				t.Fatal(b)
			}
			b = strings.Replace(b, r.At, "", 1)
			if i == 0 {
				first[v] = b
			} else if b != first[v] {
				t.Fatalf("hidden value changed reply: %s vs %s", first[v], b)
			}
		}
	}
}

func TestPreviewAbsentHidden(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	live := w.make("/refunds", `{"amount":80}`)
	gone := w.make("/refunds", `{"amount":10}`)
	if c, b := w.call("DELETE", "/refunds/"+gone, "", "If-Match", `"1"`); c != 204 {
		t.Fatal(c, b)
	}
	for typ, id := range map[string]string{"patch": live, "delete": gone} {
		_, v := w.flow("on"+typ, strings.Replace(previewPatch, "refund.patch", "refund."+typ, 1)+previewSend+`]}`)
		in := func(id string) string { return `{"record_id":"` + id + `"}` }
		if b := previewAnswer(t, w, v, in(id), 200); !strings.Contains(b, "would_call") {
			t.Fatal(b)
		}
		if typ == "patch" {
			previewAnswer(t, w, v, in(gone), 404)
			// The caller can read the source but cannot make the call.
			if b := previewAnswer(t, w, v, in(id), 200, "X-Scopes", "flow_versions:read flow_versions:preview refunds:read"); !strings.Contains(b, "would_call") {
				t.Fatal(b)
			}
		}
		const limited = "flow_versions:read flow_versions:preview"
		a := previewAnswer(t, w, v, in(id), 404, "X-Scopes", limited)
		b := previewAnswer(t, w, v, in(model.NewID()), 404, "X-Scopes", limited)
		if a != b || !strings.Contains(a, "not_found") {
			t.Fatal(a, b)
		}
		previewAnswer(t, w, v, in(id), 403, "X-Scopes", "flow_versions:read refunds:read")
		previewAnswer(t, w, v, in(id), 404, "X-Visitor", "yes")
		previewAnswer(t, w, model.NewID(), in(id), 404)
	}
}

func TestPreviewNoEffects(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	tap(t, func(h http.Handler, rw http.ResponseWriter, r *http.Request) { calls.Add(1); h.ServeHTTP(rw, r) })
	w := previewWorld(t)
	_, v := w.flow("nothing", previewPatch+previewSend+`]}`)
	id := w.make("/refunds", `{"amount":2}`)
	input := `{"record_id":"` + id + `"}`
	w.quiet()
	db := testdb.Fixture(t, w.pool)
	contents := func() map[string]string {
		rows, err := db.Query(t.Context(), `SELECT tablename FROM pg_tables WHERE schemaname='public'`)
		if err != nil {
			t.Fatal(err)
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, name := range tables {
			// The outbox heartbeat changes even when nothing is sent.
			expr := "count(*)::text"
			if name != "z0_outbox_instances" {
				expr += " || ':' || coalesce(md5(string_agg(x::text, ',' ORDER BY x::text)), '')"
			}
			var digest string
			if err := db.QueryRow(t.Context(), "SELECT "+expr+" FROM "+pgx.Identifier{name}.Sanitize()+" x").Scan(&digest); err != nil {
				t.Fatal(err)
			}
			out[name] = digest
		}
		if _, ok := out["z0_outbox"]; !ok {
			t.Fatal(out)
		}
		return out
	}
	before, n := contents(), calls.Load()
	previewAnswer(t, w, v, input, 200, "Idempotency-Key", "no-save")
	op := `{"resource":"flow_versions","op":"preview","id":"` + v + `","body":` + input + `}`
	for _, tc := range []struct {
		extra, key string
		want       int
	}{{"", "", 200}, {"", "no-save", 400}, {`,{"resource":"refunds","op":"create","body":{}}`, "", 400}} {
		c, b := w.call("POST", "/batch", `{"operations":[`+op+tc.extra+`]}`, "Idempotency-Key", tc.key)
		if c != tc.want {
			t.Fatal(c, b)
		}
	}
	check := func() {
		t.Helper()
		if after := contents(); !maps.Equal(before, after) || calls.Load() != n {
			t.Fatal(before, after, calls.Load()-n)
		}
	}
	check()
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err = tx.Exec(t.Context(), "LOCK refunds IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", previewPath(v), strings.NewReader(input))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	w.app.ServeHTTP(httptest.NewRecorder(), req)
	if ctx.Err() != context.DeadlineExceeded {
		t.Fatal("request did not time out")
	}
	if err = tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestPreviewWait72h(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	_, v := w.flow("pending", waitExpectDef(paidUntil, "72h"))
	b := previewAnswer(t, w, v, `{"record":{"id":"`+model.NewID()+`"}}`, 200)
	for _, s := range []string{`"status":"waiting"`, `"code":"future_unknown"`, `"complete":false`, "wait_timeout", "paid", "72h"} {
		if !strings.Contains(b, s) {
			t.Fatal(b)
		}
	}
	if strings.Count(b, "not_evaluated") != 2 || strings.Contains(b, "would_call") {
		t.Fatal(b)
	}
}

func TestPreviewManualAndClock(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	for name, def := range map[string]string{"manual": defOf(mkStep), "hourly": hourly} {
		_, v := w.flow(name, def)
		if b := previewAnswer(t, w, v, "{}", 200); !strings.Contains(b, `"trigger":"assumed"`) {
			t.Fatal(b)
		}
		for _, bad := range []string{`{"record":{}}`, `{"record_id":"` + model.NewID() + `"}`, `{"old":{}}`, `{"account":"x"}`, `{"steps":[]}`, `{"definition":{}}`, `{"token":null}`} {
			if b := previewAnswer(t, w, v, bad, 400); !strings.Contains(b, "invalid_body") {
				t.Fatal(b)
			}
		}
	}
}

func TestPreviewOldNew(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	_, v := w.flow("cross", `{"trigger":{"type":"refund.patch","fields":["amount"],"criteria":{"all":[{"field":"$old.amount","gt":100},{"field":"$new.amount","lte":100}]}},"steps":[`+previewSend+`]}`)
	id := w.make("/refunds", `{"amount":5000}`)
	for _, tc := range []struct{ in, trigger, send string }{
		{`{"old":{"amount":101},"record":{"amount":80}}`, "matched", `"amount":80`},
		{`{"old":{"amount":80},"record":{"amount":80}}`, "not_matched", "not_evaluated"},
		{`{"record_id":"` + id + `"}`, "assumed", `"amount":5000`},
		{`{"record":{}}`, "assumed", "missing_input"},
		{`{"old":{},"record":{"amount":80}}`, "unknown", "missing_input"},
	} {
		b := previewAnswer(t, w, v, tc.in, 200)
		if !strings.Contains(b, `"trigger":"`+tc.trigger+`"`) || !strings.Contains(b, tc.send) {
			t.Fatal(b)
		}
	}
	for _, bad := range []string{"{}", `{"record_id":"` + id + `","old":{"amount":120}}`, `{"record":{"amount":"80"}}`, `{"record":{},"old":null}`, `{"record":{"unknown":1}}`, `{"record":{},"record_id":"` + id + `"}`} {
		previewAnswer(t, w, v, bad, 400)
	}
}

func TestPreviewRemovedModule(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	_, v := w.flow("gone", defOf(mkStep))
	db := testdb.Fixture(t, w.pool)
	// The operation of an already saved version is no longer in this catalogue.
	if _, err := db.Exec(t.Context(), `UPDATE flow_versions SET definition=jsonb_set(definition,'{steps,0,operationId}','"create_removed"') WHERE id=$1`, v); err != nil {
		t.Fatal(err)
	}
	if b := previewAnswer(t, w, v, "{}", 200); !strings.Contains(b, `"code":"operation_gone"`) {
		t.Fatal(b)
	}
}

func TestPreviewMatchesSend(t *testing.T) {
	t.Parallel()
	sent := make(chan string, 1)
	tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/refunds" {
			data, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(data))
			select {
			case sent <- string(data):
			default:
			}
		}
		next.ServeHTTP(rw, r)
	})
	w := previewWorld(t)
	fid, v := w.flow("send", previewPatch+`{"stepId":"fee","compute":{"total":"$input.amount"}},{"stepId":"send","operationId":"create_refund","requestBody":{"amount":"$steps.fee.total","note":"$input.note"}}]}`)
	id := w.make("/refunds", `{"amount":80,"note":"test"}`)
	b := previewAnswer(t, w, v, `{"record_id":"`+id+`"}`, 200)
	var ans struct {
		Steps []struct{ RequestBody json.RawMessage }
	}
	if json.Unmarshal([]byte(b), &ans) != nil || len(ans.Steps) != 2 || !strings.Contains(b, `"reads":["$steps.fee.total"]`) {
		t.Fatal(b)
	}
	input := w.record("/refunds/" + id)
	run := w.startIn(input, fid, v, tableOwner, id, "one")
	if w.ends(run) != fl.RunCompleted {
		t.Fatal(w.run(run))
	}
	select {
	case got := <-sent:
		if got != string(ans.Steps[1].RequestBody) {
			t.Fatal(got, b)
		}
	default:
		t.Fatal("no call")
	}
}

func TestPreviewLateReply(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	_, v := w.flow("later", previewPatch+previewSend+`]}`)
	path := "/flow_versions/" + v
	for _, via := range []string{"rest", "mcp"} {
		t.Run(via, func(t *testing.T) {
			ready, release := make(chan struct{}), make(chan struct{})
			var hold atomic.Bool
			ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if !hold.CompareAndSwap(true, false) {
					w.app.ServeHTTP(rw, r)
					return
				}
				rec := httptest.NewRecorder()
				w.app.ServeHTTP(rec, r)
				close(ready)
				<-release
				maps.Copy(rw.Header(), rec.Header())
				rw.WriteHeader(rec.Code)
				_, _ = rw.Write(rec.Body.Bytes())
			}))
			t.Cleanup(ts.Close)
			cs := mcpSession(t, ts.URL+"/mcp")
			if doc, bad := tool(t, cs, "open", map[string]any{"href": path}); bad || !strings.Contains(doc, path+"/preview") {
				t.Fatal(doc)
			}
			ask := func(amount int) string {
				input := map[string]any{"record": map[string]any{"amount": amount}}
				if via == "rest" {
					resp, err := http.Post(ts.URL+previewPath(v), "application/json", strings.NewReader(mustJSON(input)))
					if err != nil {
						return err.Error()
					}
					defer func() { _ = resp.Body.Close() }()
					data, _ := io.ReadAll(resp.Body)
					return string(data)
				}
				r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "run", Arguments: map[string]any{"href": path, "control": "preview", "input": input}})
				if err != nil {
					return err.Error()
				}
				return r.Content[0].(*mcp.TextContent).Text
			}
			first := make(chan string, 1)
			hold.Store(true)
			go func() { first <- ask(11) }()
			select {
			case <-ready:
			case b := <-first:
				close(release)
				t.Fatal(b)
			}
			latest := ask(22)
			close(release)
			old := <-first
			if !strings.Contains(latest, `"amount":22`) || strings.Contains(latest, `"amount":11`) || !strings.Contains(old, `"amount":11`) {
				t.Fatal(old, latest)
			}
		})
	}
}

func rvFields() []Field {
	return []Field{Int("n").Optional().Filter(), Decimal("d", 12, 3).Optional(), String("s").MaxLen(200).Optional(), Text("x").Optional(), Bool("b").Optional(), Time("t").Optional().Filter(), Date("day").Optional(),
		JSON("j").Optional(), Enum("e").Values("one", "two").Optional(),
		Int("hn").Optional(), Decimal("hd", 12, 3).Optional(), String("hs").MaxLen(4000).Optional(), Bool("hb").Optional(), Time("ht").Optional().Filter(), JSON("hj").Optional(), Int("gate").Optional(), String("c").MaxLen(200).Optional()}
}

type Rv struct{ Schema }

func (Rv) Fields() []Field { return append(rvFields(), String("sec").MaxLen(100).Optional().Secret()) }

type Sink struct{ Schema }

func (Sink) Fields() []Field { return rvFields() }

func init() {
	rowsOf[reflect.TypeOf(Rv{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Sink{})] = "[" + allowRow + "]"
}

func rvWorld(t *testing.T, opts ...Option) *flowWorld {
	return worldOf(t, postgresApp, []Interface{Rv{}, Sink{}}, append([]Option{owned, previewCaller()}, opts...)...)
}

const previewShownFields = `"n","d","s","x","b","t","day","j","e"`

func previewMask(t *testing.T, w *flowWorld, service string) {
	d := tableOf(`[{"key":"pc","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"gate","gt":100}]},"then":{"effect":"allow","fields":[` + previewShownFields + `,"c"]}},
	{"key":"p","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow","fields":[` + previewShownFields + `]}},
	{"key":"svc","when":{"field":"$request.kind","eq":"service"},"then":{"effect":"` + service + `"}}]`)
	d["outputs"] = append(d["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
	activateTable(t, w.app, "", Rv{}, d)
}

type previewGenerator struct{ *rand.Rand }

func (g previewGenerator) of(xs ...string) string { return xs[g.Intn(len(xs))] }
func (g previewGenerator) num() string {
	return g.of(`{"ref":"$input.n"}`, `{"ref":"$input.hn"}`, `{"ref":"$input.gate"}`, `{"ref":"$input.d"}`, `{"ref":"$input.hd"}`, `0`, `7`, `{"length":[{"ref":"$input.hs"}]}`, `{"length":[{"ref":"$input.s"}]}`)
}
func (g previewGenerator) val() string {
	switch g.Intn(5) {
	case 0:
		return g.num()
	case 1:
		return `{"` + g.of("+", "-", "*", "/") + `":[` + g.num() + `,` + g.num() + `]}`
	case 2:
		return `{"concat":[` + g.of(`"a"`, `{"ref":"$input.s"}`) + `,` + g.of(`{"ref":"$input.hs"}`, `{"ref":"$input.c"}`, `"z"`) + `]}`
	case 3:
		return `"$input.` + g.of("n", "hn", "s", "hs", "c", "t", "ht", "b", "hb", "sec", "id") + `"`
	}
	return g.of("1", `"lit"`, "null", `{"literal":"$input.hn"}`)
}
func (g previewGenerator) cond(depth int) string {
	if depth > 0 && g.Intn(2) == 0 {
		switch g.Intn(3) {
		case 0:
			return `{"not":` + g.cond(depth-1) + `}`
		case 1:
			return `{"all":[` + g.cond(depth-1) + `,` + g.cond(depth-1) + `]}`
		}
		return `{"any":[` + g.cond(depth-1) + `,` + g.cond(depth-1) + `]}`
	}
	return g.of(`{"field":"$input.hn","eq":null}`, `{"field":"$input.hn","ne":null}`, `{"field":"$input.hn","gt":5}`, `{"field":"$input.n","gt":5}`, `{"field":"$input.n","eq":8}`, `{"field":"$input.n","lte":100}`,
		`{"field":"$input.hb","eq":true}`, `{"field":"$input.b","eq":true}`, `{"field":"$input.c","eq":null}`, `{"field":"$input.hs","eq":"q"}`, `{"field":"$input.s","ne":null}`, `{"field":"$input.ht","lt":{"now":"0s"}}`,
		`{"field":"$input.n","gt":{"ref":"$input.hn"}}`, `{"field":"$input.hd","gt":{"/":[1,{"ref":"$input.n"}]}}`)
}
func (g previewGenerator) step(i int) string {
	s := fmt.Sprintf(`{"stepId":"s%d"`, i)
	if g.Intn(3) == 0 {
		s += `,"when":` + g.cond(2)
	}
	switch g.Intn(9) {
	case 0, 1, 2, 3:
		s += `,"compute":{"a":` + g.val() + `,"b":` + g.val() + `}`
		if g.Intn(3) == 0 {
			s += `,"end":` + strings.ReplaceAll(g.cond(1), "$input.n\"", fmt.Sprintf(`$steps.s%d.a"`, i))
		}
	case 4, 5:
		s += `,"operationId":"create_sink","requestBody":{"n":"$input.` + g.of("n", "hn") + `","s":"$input.` + g.of("s", "hs", "c") + `"}`
	case 6:
		s += `,"wait":{"record":{"resource":"rv","id":"$input.id"},"until":{"field":"n","gt":3}` + g.of(``, `,"timeout":"3h"`, `,"deadline":"$input.t"`, `,"deadline":"$input.ht"`) + `}`
	case 7:
		s += `,"operationId":"list_sinks","parameters":{"n":"$input.` + g.of("n", "hn") + `"}`
	case 8:
		s += `,"operationId":"get_rv","parameters":{"id":"$input.id"}`
	}
	return s + "}"
}
func (g previewGenerator) def() string {
	d := g.raw()
	if g.Intn(3) > 0 { // mostly what is shown, one thing hidden at the end or none
		for _, x := range [][2]string{{"hn", "n"}, {"hd", "d"}, {"hs", "s"}, {"hb", "b"}, {"ht", "t"}, {"gate", "n"}, {"c", "s"}} {
			if g.Intn(4) > 0 {
				d = strings.ReplaceAll(d, "put."+x[0]+"\"", "put."+x[1]+"\"")
			}
		}
	}
	return d
}
func (g previewGenerator) raw() string {
	tr := g.of(`{"type":"rv.patch"}`, `{"type":"rv.patch"}`, `{"type":"rv.create"}`, `{"type":"rv.patch","fields":["`+g.of("hn", "n")+`"]}`, `{"type":"rv.patch","criteria":`+strings.ReplaceAll(g.cond(2), "$input.", g.of("$input.", "$new.", "$old."))+`}`,
		`{"at":{"resource":"rv","field":"`+g.of("t", "ht")+`"}}`, `{"at":{"resource":"rv","field":"t"},"criteria":`+g.cond(1)+`}`)
	var ss []string
	for i := range 1 + g.Intn(4) {
		ss = append(ss, g.step(i))
	}
	return `{"trigger":` + tr + `,"steps":[` + strings.Join(ss, ",") + `]}`
}

var previewClock = regexp.MustCompile(`"at":"([^"]+)"`)

// Compare the status, headers, length and bytes apart from the request
// identity, clock and deadlines relative to that clock.
func previewResponse(t *testing.T, w *flowWorld, method, path, body string, h ...string) string {
	c, hd, b := hdo(t, method, w.base+path, body, h...)
	if c >= 500 {
		t.Fatalf("%s: %d %s", path, c, b)
	}
	hd.Del("Date")
	hd.Del("X-Request-Id")
	if length := hd.Get("Content-Length"); length != "" && length != strconv.Itoa(len(b)) {
		t.Fatal(length, len(b))
	}
	if match := previewClock.FindStringSubmatch(b); match != nil {
		at, err := time.Parse(time.RFC3339Nano, match[1])
		if err != nil {
			t.Fatal(err)
		}
		b = strings.ReplaceAll(b, match[1], "<at>")
		b = strings.ReplaceAll(b, model.TimeText(at.Add(3*time.Hour)), "<at+3h>")
		b = strings.ReplaceAll(b, model.TimeText(at.Add(fl.MaxWait)), "<at+max>")
		if hd.Get("Content-Length") != "" {
			hd.Set("Content-Length", strconv.Itoa(len(b)))
		}
	}
	return fmt.Sprintln(c, hd, len(b), b)
}

func TestPreviewTwinWorlds(t *testing.T) {
	t.Parallel()
	t.Run("hidden amount", previewHiddenAmount)
	w := rvWorld(t)
	db := testdb.Fixture(t, w.pool)
	id := w.make("/rvs", `{"n":8,"d":"1.5","s":"hello","b":true,"t":"2031-01-01T00:00:00Z","hn":1,"hs":"q","gate":3,"c":"secret-c","sec":"topsecret"}`)
	g := previewGenerator{rand.New(rand.NewSource(304))}
	var vids, defs []string
	refusedN := 0
	fid := w.make("/flows", `{"name":"rnd"}`)
	for len(vids) < 160 && refusedN < 2000 {
		def := g.def()
		c, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+def+`}`)
		if c != 201 {
			refusedN++
			if c != 422 {
				t.Fatal(c, m, def)
			}
			continue
		}
		vids, defs = append(vids, m["id"].(string)), append(defs, def)
	}
	if len(vids) != 160 {
		t.Fatalf("accepted %d, refused %d", len(vids), refusedN)
	}
	previewMask(t, w, "allow")
	long := strings.Repeat("x", 3900)
	type hidden struct{ hn, hd, hs, hb, ht, hj, gate, c any }
	worlds := []hidden{{1, "2.5", "q", true, "2020-01-01", `{"a":1}`, 3, "cc"}, {nil, nil, nil, nil, nil, nil, nil, nil}, {0, "0", "", false, "2040-01-01", `[]`, -5, ""},
		{9007199254740991, "999999999.999", long, true, "2026-12-31", `"t"`, 99, long[:190]}, {6, "-1", "$input.n", false, nil, `null`, 0, "dd"}, {6, "-1", "$input.n", false, nil, `null`, 200, nil}}
	seen, stat := map[string]string{}, map[string]int{}
	var firstGet string
	for i, h := range worlds {
		if i == 3 {
			previewMask(t, w, "deny") // the flow's account loses its rights
		}
		if _, err := db.Exec(t.Context(), `UPDATE rvs SET hn=$2, hd=$3::text::numeric, hs=$4, hb=$5, ht=$6::text::timestamptz, hj=$7::text::jsonb, gate=$8, c=$9, sec=CASE WHEN $10::boolean THEN NULL ELSE sec END WHERE id=$1`, id, h.hn, h.hd, h.hs, h.hb, h.ht, h.hj, h.gate, h.c, i == 1); err != nil {
			t.Fatal(err)
		}
		get := previewResponse(t, w, "GET", "/rvs/"+id, "") + previewResponse(t, w, "GET", "/rvs/"+id, "", "Accept", "application/vnd.z0+json")
		if i == 0 {
			firstGet = get
			if !strings.HasPrefix(get, "200 ") {
				t.Fatal(get)
			}
		} else if get != firstGet {
			t.Errorf("the worlds differ for the caller %d\n%s\n%s", i, get, firstGet)
		}
		for k, v := range vids {
			for _, in := range []string{`{"record_id":"` + id + `"}`, `{"record":{"n":8,"t":null,"b":false}}`, `{"record":{"id":"` + id + `","n":4}}`, `{"record":{"n":9,"hn":2,"hs":"q"},"old":{"n":1}}`} {
				key := v + in
				got := previewResponse(t, w, "POST", previewPath(v), in)
				bat := previewResponse(t, w, "POST", "/batch", `{"operations":[{"resource":"flow_versions","op":"preview","id":"`+v+`","body":`+in+`}]}`)
				got += bat
				if strings.Contains(got, "topsecret") || strings.Contains(got, long[:50]) {
					t.Fatalf("hidden value in preview %s %s", defs[k], got)
				}
				if i == 0 {
					seen[key] = got
					for _, s := range []string{"not_shown", "missing_input", "missing_output", `"would_call"`, `"computed"`, `"skipped"`, `"ended"`, `"waiting"`, `"when"`, `"value"`, `"end"`, `"assumed"`, `"matched"`, `"not_matched"`, `"unknown"`, "invalid_body"} {
						if strings.Contains(got, s) {
							stat[s]++
						}
					}
				} else if seen[key] != got {
					t.Fatalf("preview differs in world %d\n%s\n%s\n%s\n%s", i, defs[k], in, seen[key], got)
				}
			}
		}
	}
	if stat["not_shown"] == 0 || stat[`"would_call"`] == 0 || stat[`"computed"`] == 0 || stat[`"waiting"`] == 0 {
		t.Fatal("missing paths", stat)
	}
}

func TestPreviewRows(t *testing.T) {
	t.Parallel()
	w := rvWorld(t)
	_, v := w.flow("f", `{"trigger":{"type":"rv.delete"},"steps":[{"stepId":"a","compute":{"x":"$input.n"}}]}`)
	_, v2 := w.flow("f2", `{"trigger":{"type":"rv.patch"},"steps":[{"stepId":"a","compute":{"x":"$input.n"}}]}`)
	live, gone, hid, hgone := w.make("/rvs", `{"n":1}`), w.make("/rvs", `{"n":1}`), w.make("/rvs", `{"n":666}`), w.make("/rvs", `{"n":666}`)
	for _, x := range []string{gone, hgone} {
		if c, b := w.call("DELETE", "/rvs/"+x, "", "If-Match", `"1"`); c != 204 {
			t.Fatal(c, b)
		}
	}
	activateTable(t, w.app, "", Rv{}, tableOf(`[{"key":"a","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"n","lt":600}]},"then":{"effect":"allow"}}]`))
	show := func(name string) {
		for _, vv := range []string{v, v2} {
			ref := previewResponse(t, w, "POST", previewPath(vv), `{"record_id":"`+model.NewID()+`"}`)
			for n, x := range map[string]string{"hidden": hid, "hidden deleted": hgone} {
				if got := previewResponse(t, w, "POST", previewPath(vv), `{"record_id":"`+x+`"}`); got != ref {
					t.Errorf("%s %s: %s != %s", name, n, got, ref)
				}
			}
			if !strings.HasPrefix(ref, "404 ") {
				t.Fatal(ref)
			}
			for _, id := range []string{live, gone} {
				got := previewResponse(t, w, "POST", previewPath(vv), `{"record_id":"`+id+`"}`)
				if name == "no get at all" || id == gone && vv == v2 {
					if got != ref {
						t.Error(name, got, ref)
					}
				} else if !strings.HasPrefix(got, "200 ") {
					t.Error(name, got)
				}
			}
		}
	}
	show("rows")
	activateTable(t, w.app, "", Rv{}, tableOf(`[{"key":"a","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}]`))
	show("no get at all")
	// a version hidden and a version that is not there
	a := previewResponse(t, w, "POST", previewPath(v), `{"record_id":"`+live+`"}`, "X-Visitor", "1")
	b := previewResponse(t, w, "POST", previewPath(model.NewID()), `{"record_id":"`+live+`"}`, "X-Visitor", "1")
	if a != b || !strings.HasPrefix(a, "404 ") {
		t.Error("version", a, b)
	}
}

// Every type of a field, directly and through a cell: what the trial says and what the run sends.
func TestPreviewTypes(t *testing.T) {
	t.Parallel()
	sent := make(chan string, 20)
	tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/sinks" {
			data, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(data))
			sent <- string(data)
		}
		next.ServeHTTP(rw, r)
	})
	w := rvWorld(t)
	rec := `{"n":9007199254740991,"d":"1.50","s":"h\u00e9 <b>","x":"long","b":false,"t":"2031-01-01T07:00:00.120+07:00","day":"2027-02-03","j":{"k":[1,2.50,null]},"e":"two"}`
	type cs struct{ name, def string }
	var cases []cs
	var direct, cells, refs []string
	for _, f := range []string{"n", "d", "s", "x", "b", "t", "day", "e"} {
		direct = append(direct, `"`+f+`":"$input.`+f+`"`)
		cells = append(cells, `"`+f+`":"$steps.c.`+f+`"`)
		refs = append(refs, `"`+f+`":{"ref":"$input.`+f+`"}`)
	}
	send := func(body []string) string {
		return `{"stepId":"send","operationId":"create_sink","requestBody":{` + strings.Join(body, ",") + `}}`
	}
	cases = append(cases, cs{"direct", send(direct)}, cs{"cells", `{"stepId":"c","compute":{` + strings.Join(direct, ",") + `}},` + send(cells)}, cs{"terms", send(refs)})
	cases = append(cases, cs{"created", `{"stepId":"c","compute":{"v":"$input.created_at","u":"$input.updated_at","w":"$input.version","i":"$input.created_by"}},{"stepId":"send","operationId":"create_sink","requestBody":{"t":"$steps.c.v","s":"$steps.c.i","n":"$steps.c.w"}}`},
		cs{"created direct", `{"stepId":"send","operationId":"create_sink","requestBody":{"t":"$input.created_at","s":"$input.created_by"}}`},
		cs{"now", `{"stepId":"c","compute":{"stamp":{"now":"0s"}}},{"stepId":"send","operationId":"create_sink","requestBody":{"t":"$steps.c.stamp"}}`},
		cs{"when time", `{"stepId":"c","compute":{"v":1},"when":{"field":"$input.t","gt":"2031-01-01T00:00:00Z"}},{"stepId":"send","operationId":"create_sink","requestBody":{"n":"$input.n"}}`},
		cs{"math", `{"stepId":"c","compute":{"v":{"round":[{"/":[{"ref":"$input.d"},7]},3]}}},{"stepId":"send","operationId":"create_sink","requestBody":{"d":"$steps.c.v"}}`},
		cs{"math2", `{"stepId":"send","operationId":"create_sink","requestBody":{"d":{"/":[{"ref":"$input.d"},7]}}}`},
		cs{"null", `{"stepId":"c","when":{"field":"$input.hn","eq":null},"compute":{"v":"$input.hn"}},{"stepId":"send","operationId":"create_sink","requestBody":{"n":"$steps.c.v","s":"$input.hs","b":false}}`})
	id := w.make("/rvs", rec)
	_, _, raw := hdo(t, "GET", w.base+"/rvs/"+id, "")

	for i, c := range cases {
		fid, v := w.flow(fmt.Sprintf("t%d", i), `{"trigger":{"type":"rv.create"},"steps":[`+c.def+`]}`)
		cur := previewAnswer(t, w, v, `{"record_id":"`+id+`"}`, 200)
		// A typed sample must supply an explicit null for an empty field.
		sample := func(body string) string {
			return previewAnswer(t, w, v, `{"record":{"hn":null,"hs":null,`+body[1:]+`}`, 200)
		}
		smp := sample(raw)
		typed := sample(rec)
		var input map[string]any
		_ = model.Unmarshal([]byte(raw), &input)
		run := w.startIn(input, fid, v, tableOwner, id, fmt.Sprint("k", i))
		end := w.ends(run)
		// The unrounded quotient is sent but the target refuses its scale.
		if c.name == "math2" {
			if end != fl.RunIncident || w.run(run)["incident_code"] != "invalid_record" {
				t.Fatal(c.name, end)
			}
		} else if end != fl.RunCompleted {
			t.Fatal(c.name, end)
		}
		var got string
		select {
		case got = <-sent:
		default:
			t.Fatal(c.name, "nothing sent")
		}
		body := func(b string) string {
			var a struct {
				Steps []struct {
					Status, Code string
					RequestBody  json.RawMessage
				}
			}
			_ = json.Unmarshal([]byte(b), &a)
			for _, s := range a.Steps {
				if s.Status == "would_call" {
					return string(s.RequestBody)
				}
				if s.Status == "blocked" {
					return "blocked " + s.Code
				}
			}
			return b
		}
		for how, p := range map[string]string{"current": cur, "sample of the get": smp, "sample typed": typed} {
			if how == "sample typed" && strings.HasPrefix(c.name, "created") {
				if body(p) != "blocked missing_input" {
					t.Error(c.name, p)
				}
				continue
			}
			if c.name == "now" {
				var trial struct{ At string }
				if json.Unmarshal([]byte(p), &trial) != nil || trial.At == "" || body(p) != mustJSON(map[string]any{"t": trial.At}) || got != mustJSON(map[string]any{"t": w.steps(run)["c"]["decided_at"]}) {
					t.Error(how, p, got)
				}
				continue
			}
			if body(p) != got {
				t.Errorf("DIFF %s, %s: trial %s, run %s (%s)", c.name, how, body(p), got, end)
			}
		}
	}
}

func TestPreviewHiddenTrigger(t *testing.T) {
	t.Parallel()
	w := rvWorld(t)
	id := w.make("/rvs", `{"n":8,"hn":42}`)
	const steps = `,"steps":[{"stepId":"c","compute":{"x":"$input.n"}}]}`
	_, old := w.flow("old", `{"trigger":{"type":"rv.patch","criteria":{"field":"$old.hn","gt":5}}`+steps)
	_, empty := w.flow("empty", `{"trigger":{"type":"rv.patch","criteria":{"field":"$input.c","eq":null}}`+steps)
	_, shown := w.flow("shown", `{"trigger":{"type":"rv.patch","criteria":{"field":"$old.n","gt":5}}`+steps)
	previewMask(t, w, "deny")
	in := `{"record_id":"` + id + `"}`
	for _, v := range []string{old, empty} {
		b := previewAnswer(t, w, v, in, 200)
		if !strings.Contains(b, `"trigger":"unknown"`) || !strings.Contains(b, `"code":"not_shown"`) || !strings.Contains(b, "not_evaluated") {
			t.Fatal(b)
		}
	}
	for _, sample := range []string{in, `{"record":{"id":"` + id + `","n":3}}`} {
		b := previewAnswer(t, w, shown, sample, 200)
		if !strings.Contains(b, `"trigger":"assumed"`) || strings.Contains(b, `"old":`) || (sample != in && !strings.Contains(b, `"x":3`)) {
			t.Fatal(b)
		}
	}
}

func TestPreviewEmptySystemFields(t *testing.T) {
	t.Parallel()
	w := rvWorld(t)
	id := w.make("/rvs", `{"n":1}`)
	_, v := w.flow("empty", `{"trigger":{"type":"rv.patch"},"steps":[{"stepId":"a","compute":{"creator":"$input.created_by","editor":"$input.updated_by","empty":"$input.e"}}]}`)
	if _, err := testdb.Fixture(t, w.pool).Exec(t.Context(), `UPDATE rvs SET created_by=NULL,updated_by=NULL WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	b := previewAnswer(t, w, v, `{"record_id":"`+id+`"}`, 200)
	if !strings.Contains(b, `"outputs":{"creator":null,"editor":null,"empty":null}`) {
		t.Fatal(b)
	}
}

func TestPreviewSamples(t *testing.T) {
	t.Parallel()
	w := rvWorld(t, withSource(map[string]string{"z0.flow.wait_timeout": `10800000`}))
	const calc = `,"steps":[{"stepId":"c","compute":{"x":"$input.n"}}]}`
	_, v := w.flow("at", `{"trigger":{"at":{"resource":"rv","field":"t"},"criteria":{"field":"$input.n","gt":5}}`+calc)
	for rec, want := range map[string]string{`{"t":null,"n":10}`: "not_matched", `{"t":"2031-01-01T00:00:00Z","n":1}`: "not_matched", `{"t":"2031-01-01T00:00:00Z","n":10}`: "matched", `{"n":10}`: "unknown"} {
		b := previewAnswer(t, w, v, `{"record":`+rec+`}`, 200)
		if !strings.Contains(b, `"trigger":"`+want+`"`) || strings.Contains(b, "computed") != (want == "matched") {
			t.Error(b)
		}
	}
	_, v = w.flow("wait", `{"trigger":{"type":"rv.patch"},"steps":[{"stepId":"c","wait":{"record":{"resource":"rv","id":"$input.id"},"until":{"field":"n","gt":1}}}]}`)
	b := previewAnswer(t, w, v, `{"record":{"id":"`+model.NewID()+`"}}`, 200)
	if !strings.Contains(b, `"default_timeout":true`) || strings.Contains(b, `"timeout":`) || strings.Contains(b, `"deadline":`) {
		t.Error(b)
	}
	for input, field := range map[string]string{`{"record":{"n":"bad","d":"bad"}}`: "/record/d", `{"record":{},"old":{"n":false}}`: "/old/n", `{"record":{"a/b":1}}`: "/record/a~1b"} {
		if b := previewAnswer(t, w, v, input, 400); !strings.Contains(b, field) {
			t.Error(b)
		}
	}
}

func TestPreviewGoneTrigger(t *testing.T) {
	t.Parallel()
	w := rvWorld(t)
	db := testdb.Fixture(t, w.pool)
	_, v := w.flow("removed", `{"trigger":{"type":"rv.patch"},"steps":[{"stepId":"a","compute":{"v":1}}]}`)
	for _, tr := range []string{`{"type":"gone.patch"}`, `{"type":"rv.gone"}`, `{"at":{"resource":"gone","field":"t"}}`} {
		if _, err := db.Exec(t.Context(), `UPDATE flow_versions SET definition=jsonb_set(definition,'{trigger}',$2::text::jsonb) WHERE id=$1`, v, tr); err != nil {
			t.Fatal(err)
		}
		for _, in := range []string{`{"record_id":"` + model.NewID() + `"}`, `{"record":{"n":5}}`, `{}`} {
			c, b := w.call("POST", previewPath(v), in)
			if c != 200 || b["trigger"] != "unknown" || b["code"] != "operation_gone" || b["field"] != "/definition/trigger" || b["complete"] != false {
				t.Error(tr, in, c, b)
			}
		}
	}
}

// Hold the source read until after the version has been read. The transaction
// that changes both the value and its visibility commits between those reads.
func TestPreviewSnapshot(t *testing.T) {
	t.Parallel()
	w := rvWorld(t)
	id := w.make("/rvs", `{"gate":0,"c":"before"}`)
	_, v := w.flow("snapshot", `{"trigger":{"type":"rv.patch"},"steps":[{"stepId":"a","compute":{"value":"$input.c"}}]}`)
	previewMask(t, w, "allow")
	w.quiet()
	tx, err := testdb.Fixture(t, w.pool).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err = tx.Exec(t.Context(), "LOCK rvs IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	in := `{"record_id":"` + id + `"}`
	done := make(chan string, 1)
	go func() {
		_, _, b := hdo(t, "POST", w.base+previewPath(v), in)
		done <- b
	}()
	eventually(t, "preview waits for the source", func() bool {
		var waiting bool
		if err := tx.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE relation='rvs'::regclass AND NOT granted AND database=(SELECT oid FROM pg_database WHERE datname=current_database()))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		return waiting
	})
	if _, err = tx.Exec(t.Context(), `UPDATE rvs SET gate=200,c='after' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b := <-done; !strings.Contains(b, `"code":"not_shown"`) {
		t.Fatal(b)
	}
	if b := previewAnswer(t, w, v, in, 200); !strings.Contains(b, `"value":"after"`) {
		t.Fatal(b)
	}
}

func TestPreviewEmptyDate(t *testing.T) {
	t.Parallel()
	w := rvWorld(t)
	id := w.make("/rvs", `{"n":1}`)
	_, v := w.flow("due", `{"trigger":{"at":{"resource":"rv","field":"t"}},"steps":[{"stepId":"a","compute":{"value":"$input.n"}}]}`)
	b := previewAnswer(t, w, v, `{"record_id":"`+id+`"}`, 200)
	if !strings.Contains(b, `"trigger":"not_matched"`) || !strings.Contains(b, `"complete":true`) || !strings.Contains(b, `"status":"not_evaluated"`) {
		t.Fatal(b)
	}
}

func TestPreviewRemovedField(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	id := w.refund(`{"amount":80}`)
	_, v := w.flow("fee", previewPatch+previewCalc+`]}`)
	if _, err := testdb.Fixture(t, w.pool).Exec(t.Context(), `UPDATE flow_versions SET definition=jsonb_set(definition,'{steps,0,compute,total}','"$input.removed"') WHERE id=$1`, v); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"record_id":"` + id + `"}`, `{"record":{}}`} {
		b := previewAnswer(t, w, v, body, 200)
		if !strings.Contains(b, `"code":"operation_gone"`) || !strings.Contains(b, `"field":"/definition/steps/0/compute/total"`) || !strings.Contains(b, `"status":"blocked"`) {
			t.Error(b)
		}
	}
}

func TestPreviewFeeRun(t *testing.T) {
	t.Parallel()
	w := previewWorld(t)
	id := w.refund(`{"amount":80}`)
	fid, v := w.flow("fee", previewPatch+previewCalc+`,{"stepId":"charge","operationId":"create_refund","requestBody":{"amount":"$steps.fee.total"},"outputs":{"charged":"$response.body#/amount"}},{"stepId":"hold","delay":"1h"}]}`)
	body := `{"record_id":"` + id + `"}`
	b := previewAnswer(t, w, v, body, 200)
	var trial struct {
		Steps []struct {
			Status               string
			Outputs, RequestBody map[string]any
		}
	}
	if json.Unmarshal([]byte(b), &trial) != nil || len(trial.Steps) != 3 || trial.Steps[0].Status != "computed" || trial.Steps[1].Status != "would_call" || trial.Steps[2].Status != "not_evaluated" ||
		trial.Steps[0].Outputs["total"] != float64(87) || trial.Steps[1].RequestBody["amount"] != float64(87) || len(w.refunds()) != 1 {
		t.Fatal(b)
	}
	w.activateVersion(v)
	w.patch(id, `{"note":"first"}`)
	run := driver.Str(w.waitRuns(fid, 1)[0], "id")
	w.quiet()
	steps := w.steps(run)
	if w.run(run)["status"] != fl.RunRunning || !reflect.DeepEqual(steps["fee"]["outcome"], map[string]any{"ok": trial.Steps[0].Outputs}) ||
		!reflect.DeepEqual(steps["charge"]["outcome"], map[string]any{"ok": map[string]any{"charged": trial.Steps[1].RequestBody["amount"]}}) {
		t.Fatal(w.run(run), steps)
	}
	w.patch(id, `{"note":"second"}`)
	w.quiet()
	code, history := w.call("POST", "/flow_versions/"+v+"/skips", body)
	items, _ := history["items"].([]any)
	if code != 200 || len(items) != 1 || items[0].(map[string]any)["reason"] != "live_run" || len(w.runsOf(fid, 0)) != 1 || len(w.refunds()) != 2 {
		t.Fatal(code, history)
	}
}
