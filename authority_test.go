// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The Go-musts of L6 (story 18.4a) that no older test holds: A1, A4, A6, A7, A8 and the one rule of a caller's marked question.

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

// A1 (L6 one_authority_two_transports): As, AsHandler and AsHandlerFor, each on the Do and on the api write-back, allowed (mod_rowed) and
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
		{"as", As(pat), stamp{"pat", "person", "bot", "pat", ""}},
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
			if !okD || !okP || d.Actor != p.Actor || d.Kind != p.Kind || d.Via != p.Via || d.Handler != p.Handler {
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

// A4 (RT82 probe): a handler acting for a person (Do of AsHandlerFor, its api write-back) and a module's Do of As carry the person's kind with
// no narrowing, so a row on the kind alone admits all three; the confirm row (the direct row) refuses all three, with a login token kind in the
// claims of the Principal too (F2: As and AsHandlerFor drop it). The request's own Principal passes it: TestOnlyAVerifierSaysALogin.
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
	t.Cleanup(a.Close)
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

// A6: a delivery's Do and its api write-back are of the request that made the event (Event.RequestID); a Do on a bare context mints an id of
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

// A7 (D108): a Principal with no actor and a token (a kind, a login claim) is refused everywhere: the Do of As and of AsHandlerFor, the api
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

// One rule (design Q4): a caller's question is never marked. Allowed drops the Internal and the Handler a caller puts in req, so a row on
// $request.handler does not answer it (mod_gated) and the question is still asked, not refused (mod_rowed's person row). A8 (D209): z0's own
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

// RT94: a question asked inside a Do of AsHandler is never the handler's own, though the ctx of the Do carries the mark: a person and a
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

// RT94: the masked read of a Hook of a write made by AsHandlerFor(h, p) is p's read, not the handler's: a record whose only get row is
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

// A8 end to end (D209, the lead's ruling of 2b): the create question of a version, asked through the real path (the judge's own Asker, as a
// Hook asks it), carries the Authority of the write it predicts, so the question and the write agree under each authority. The table of
// decision_version has a row for $request.handler = app_mod; an AsHandler write has no actor id, and its question must not become a visitor's.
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
	for name, c := range map[string]struct {
		auth Authority
		yes  bool
	}{
		"AsHandler":    {AsHandler(m), true},
		"AsHandlerFor": {AsHandlerFor(m, owner), true},
		"an owner":     {As(owner), true},
		"a person":     {As(ann), false},
		"a visitor":    {As(Principal{}), false},
	} {
		err := Do(ctx, c.auth, create("decision_version", map[string]any{"decision_id": did, "table": tableOf("[]")}))
		if c.yes && err != nil || !c.yes && !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: the write of a version answered %v, want yes %v (the question and the write must agree)", name, err, c.yes)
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

// F2 (option C): only a verifier of a request says a login happened. The Principal the request's own edge built passes the confirm row and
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
