// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
func TestOneAuthorityIsOneRequestOnBothTransports(t *testing.T) {
	h, opt := WithHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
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
			if !okD || !okP || d.Actor != p.Actor || d.Kind != p.Kind || d.Via != p.Via || d.Internal != p.Internal || d.Handler != p.Handler {
				t.Errorf("%s: the rule was asked %+v by the Do and %+v by the api", c.name, d, p)
			}
		}
	}
}

// AuthOpen admits a person by the kind alone; AuthConfirm wants a person who acts for themselves (the confirm row of docs/policy.md).
type (
	AuthOpen    struct{ Schema }
	AuthConfirm struct{ Schema }
)

func (AuthOpen) Fields() []Field    { return []Field{String("body").MaxLen(20).Default("")} }
func (AuthConfirm) Fields() []Field { return []Field{String("body").MaxLen(20).Default("")} }

// A4 (RT82 probe): a handler acting for a person (Do of AsHandlerFor, its api write-back) and a module's Do of As carry the person's kind with
// no narrowing, so a row on the kind alone admits all three; the confirm row ($actor.direct) refuses a Principal with no login token kind and
// admits the request's own Principal (a verifier's, with token_kind session) on all three.
func TestAPersonRowAdmitsAHandlerForAPersonAndTheConfirmRowWantsALogin(t *testing.T) {
	h, opt := WithHandler(Handler{Name: "app_mod"})
	schemas := []Interface{AuthOpen{}, AuthConfirm{}}
	a, err := pgNew(t, schemas, append(seedTables(
		table{AuthOpen{}, `[{"key":"p","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]`},
		table{AuthConfirm{}, `[{"key":"p","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$actor.direct","eq":true}]},"then":{"effect":"allow"}}]`}),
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
	}{{bare, "auth_opens", "auth_open", true}, {own, "auth_opens", "auth_open", true}, {bare, "auth_confirms", "auth_confirm", false}, {own, "auth_confirms", "auth_confirm", true}} {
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
func TestADeliveryWritesUnderItsEventsRequestID(t *testing.T) {
	got := make(chan string, 1)
	var h Handler
	h, opt := WithHandler(Handler{Name: "app_mod", Resources: []string{"mod_note"}, Func: func(ctx context.Context, api http.Handler, e Event) error {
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
	case <-time.After(10 * time.Second):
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
func TestAnActorlessPrincipalWithATokenCannotAct(t *testing.T) {
	h, opt := WithHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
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
func TestAllowedDropsACallersMarkAndZ0sOwnQuestionKeepsIt(t *testing.T) {
	_, opt := WithHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	gated := Request{Resource: "mod_gated", Op: OpCreate, New: map[string]any{"memo": "x"}, Internal: true, Handler: "app_mod"}
	if err := Allowed(ctx, gated, Principal{Actor: "pat"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("a caller's marked question on the handler's row: %v, want ErrForbidden", err)
	}
	rowed := Request{Resource: "mod_rowed", Op: OpCreate, New: map[string]any{"body": "x"}, Internal: true, Handler: "app_mod"}
	if err := Allowed(ctx, rowed, Principal{Actor: "pat", Kind: KindPerson}); err != nil {
		t.Errorf("a caller's marked question a person's row admits: %v, want yes (the mark dropped, not refused)", err)
	}
	if err := allowedAs(ctx, gated, Principal{Actor: "pat"}); err != nil {
		t.Errorf("z0's own marked question of an actor on the handler's row: %v, want yes", err)
	}
}

// A8 end to end (D209, the lead's ruling of 2b): the create question of a version, asked through the real path (the judge's own Asker, as a
// Hook asks it), carries the Authority of the write it predicts, so the question and the write agree under each authority. The table of
// decision_version has a row for $request.handler = app_mod; an AsHandler write has no actor id, and its question must not become a visitor's.
func TestMayCreateAndTheWriteAgreeUnderEachAuthority(t *testing.T) {
	m, opt := WithHandler(Handler{Name: "app_mod"})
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
	activate(t, a, "", decisionVersion{}, `[{"key":"owners","when":{"all":[{"field":"$request.action","in":["get","list","create","update","patch","delete","restore","discard","activate"]},`+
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
