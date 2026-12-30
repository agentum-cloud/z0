// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	osexec "os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/generate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- module ----

// z0.WithHandler, AsHandler, App.Context, WithStart and the Writer of a delete's Hook.

// ModNote and ModLine: a note whose body is "line" has its Hook write a line. ModBox: its delete's Hook deletes the line its body names ("refuse":
// writes one and refuses). The Hooks tell what they see of the context, and the line what it was asked.
type ModNote struct{ Schema }

func (ModNote) Fields() []Field { return []Field{String("body").MaxLen(40).Default("")} }
func (ModNote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		modSeen.key("mod_note:"+string(req.Op), ctx)
		if rec["body"] == "line" && req.Op == OpCreate {
			_, err := WriterFrom(ctx).Create("mod_line", map[string]any{"memo": "from the hook"})
			return err
		}
		return nil
	}
}

type ModLine struct{ Schema }

func (ModLine) Fields() []Field { return []Field{String("memo").MaxLen(20).Default("")} }
func (ModLine) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		modSeen.key("mod_line:"+string(req.Op), ctx)
		modSeen.mu.Lock()
		modSeen.lines = append(modSeen.lines, req)
		modSeen.mu.Unlock()
		return nil
	}
}

type ModBox struct{ Schema }

func (ModBox) Fields() []Field { return []Field{String("body").MaxLen(40).Default("")} }
func (ModBox) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpDelete {
			return nil
		}
		w := WriterFrom(ctx)
		if rec["body"] == "refuse" {
			_, _ = w.Create("mod_line", map[string]any{"memo": "lost"})
			return errors.New("the box may not go")
		}
		id, _ := rec["body"].(string)
		return w.Delete("mod_line", id)
	}
}

// The four resources of the rows: ModRowed lets the module in by its handler and a person by their kind; ModBare has a row on the kind service
// alone; ModDeny denies the module and allows the rest; ModInternal has a row on $request.handler alone.
type ModRowed struct{ Schema }
type ModBare struct{ Schema }
type ModDeny struct{ Schema }
type ModInternal struct{ Schema }

func (ModRowed) Fields() []Field    { return []Field{String("body").MaxLen(20).Default("")} }
func (ModBare) Fields() []Field     { return []Field{String("body").MaxLen(20).Default("")} }
func (ModDeny) Fields() []Field     { return []Field{String("body").MaxLen(20).Default("")} }
func (ModInternal) Fields() []Field { return []Field{String("body").MaxLen(20).Default("")} }

const (
	modRowedRows = `[{"key":"mod","when":{"field":"$request.handler","eq":"app_mod"},"then":{"effect":"allow"}},` +
		`{"key":"person","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]`
	modBareRows     = `[{"key":"svc","when":{"field":"$request.kind","eq":"service"},"then":{"effect":"allow"}}]`
	modDenyRows     = `[{"key":"no-mod","when":{"field":"$request.handler","eq":"app_mod"},"then":{"effect":"deny"}},` + allowRow + `]`
	modInternalRows = `[{"key":"int","when":{"field":"$request.handler","eq":"app_mod"},"then":{"effect":"allow"}}]`
)

// ModHooked: a note-like resource whose create Hook writes a ModGated ("gated") or a ModClosed ("closed") or refuses ("refuse"). ModGated has a
// row for the module's handler alone, whatever the operation; ModClosed has a row for a person alone (the module has none), a third party's resource.
type (
	ModHooked struct{ Schema }
	ModGated  struct{ Schema }
	ModClosed struct{ Schema }
)

func (ModHooked) Fields() []Field { return []Field{String("body").MaxLen(20).Default("")} }
func (ModGated) Fields() []Field  { return []Field{String("memo").MaxLen(20).Default("")} }
func (ModClosed) Fields() []Field { return []Field{String("memo").MaxLen(20).Default("")} }
func (ModHooked) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		switch rec["body"] {
		case "gated":
			_, err := WriterFrom(ctx).Create("mod_gated", map[string]any{"memo": "from the hook"})
			return err
		case "closed":
			_, err := WriterFrom(ctx).Create("mod_closed", map[string]any{"memo": "from the hook"})
			return err
		case "refuse":
			return errors.New("this hook refuses")
		case "readgated": // the masked read of a Hook, as the actor of this write, of the gated record modSeen.readID names
			modSeen.mu.Lock()
			id := modSeen.readID
			modSeen.mu.Unlock()
			_, found, err := readAsRun(ctx, "mod_gated", id, nil)
			modSeen.mu.Lock()
			modSeen.readFound = found
			modSeen.mu.Unlock()
			return err
		}
		return nil
	}
}
func (ModGated) Hook() Hook {
	return func(_ context.Context, req Request, _ map[string]any) error {
		modSeen.mu.Lock()
		modSeen.gated = append(modSeen.gated, req)
		modSeen.mu.Unlock()
		return nil
	}
}

const (
	modGatedRows  = `[{"key":"mod","when":{"field":"$request.handler","eq":"app_mod"},"then":{"effect":"allow"}}]`
	modClosedRows = `[{"key":"person","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]`
)

type modKey struct{}

type modSeenT struct {
	gated  []Request // what the Hook of a ModGated was given
	mu     sync.Mutex
	keys   map[string][]bool // by "resource:op": whether the context of each call of the Hook carried the module's private key
	lines  []Request         // what the Hook of a line was given
	asked  []Request         // what the rule of ModRowed was asked
	askers []bool            // and whether a Principal was in its context

	readID    string // the gated record the "readgated" Hook of a ModHooked reads as the actor of its write
	readFound bool   // whether that masked read found it
}

var modSeen modSeenT

func (s *modSeenT) key(name string, ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = map[string][]bool{}
	}
	s.keys[name] = append(s.keys[name], ctx.Value(modKey{}) != nil)
}

func modSeed() []Option {
	return append(seedTables(table{ModNote{}, "[" + allowRow + "]"}, table{ModLine{}, "[" + allowRow + "]"}, table{ModBox{}, "[" + allowRow + "]"},
		table{ModRowed{}, modRowedRows}, table{ModBare{}, modBareRows}, table{ModDeny{}, modDenyRows}, table{ModInternal{}, modInternalRows},
		table{ModHooked{}, "[" + allowRow + "]"}, table{ModGated{}, modGatedRows}, table{ModClosed{}, modClosedRows}),
		withSpy("mod_rowed", func(ctx context.Context, req Request) {
			_, ok := PrincipalFrom(ctx)
			modSeen.mu.Lock()
			modSeen.asked, modSeen.askers = append(modSeen.asked, req), append(modSeen.askers, ok)
			modSeen.mu.Unlock()
		}))
}

// modNew is an App of the Mod resources on a scratch PostgreSQL database, and the error New answered.
func modNew(t *testing.T, opts ...Option) (*App, *pgxpool.Pool, error) {
	t.Helper()
	var c config // the seed rows name the handler app_mod, and a row naming no registered handler is refused: register it unless the test did
	for _, o := range opts {
		o(&c)
	}
	if !slices.ContainsFunc(c.marks, func(m *handlerMark) bool { return m.Name == "app_mod" }) {
		_, o := plugHandler(Handler{Name: "app_mod"})
		opts = append(opts, o)
	}
	modSeen.mu.Lock()
	modSeen.keys, modSeen.lines, modSeen.asked, modSeen.askers, modSeen.gated = nil, nil, nil, nil, nil
	modSeen.readID, modSeen.readFound = "", false
	modSeen.mu.Unlock()
	schemas := []Interface{ModNote{}, ModLine{}, ModBox{}, ModRowed{}, ModBare{}, ModDeny{}, ModInternal{}, ModHooked{}, ModGated{}, ModClosed{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(modSeed(), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := newEnv(processEnv(opts), schemas, append(modSeed(), append([]Option{WithPool(pool), quick}, opts...)...)...)
	if a != nil {
		after(t, a.Close)
	}
	return a, pool, err
}

func modApp(t *testing.T, opts ...Option) (*App, *pgxpool.Pool) {
	t.Helper()
	a, pool, err := modNew(t, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return a, pool
}

func create(resource string, body map[string]any) func(Tx) error {
	return func(tx Tx) error { _, err := tx.Create(resource, body); return err }
}

// Only core's own registration (newConfig, the flow engine's z0_flow) takes a z0_ name: every WithHandler of one is refused, the prefix being
// z0_ at the start of a name.
func TestOnlyCoreMayTakeTheZ0Prefix(t *testing.T) {
	t.Parallel()
	if !reservedName.MatchString("z0_flow") || reservedName.MatchString("app_z0_x") {
		t.Error("the reserved prefix is z0_ at the start of a name")
	}
	h, _ := plugHandler(Handler{Name: "z0_probe"})
	if err := (config{marks: []*handlerMark{h.mark}}).handlerFault(nil); err == nil || !strings.Contains(err.Error(), "begins with z0_") {
		t.Errorf("WithHandler of a z0_ name: handlerFault answered %v", err)
	}
	c := newConfig(nil) // newConfig registers z0_flow
	if i := slices.IndexFunc(c.marks, func(m *handlerMark) bool { return m.Name == "z0_flow" }); i < 0 {
		t.Fatal("newConfig registered no z0_flow")
	}
	if err := c.handlerFault(nil); err != nil && strings.Contains(err.Error(), "begins with z0_") {
		t.Errorf("core's own z0_flow is refused: %v", err)
	}
}

// A second WithHandler of one name, a name that is no name and a Need that names no resource or no write are refused at assembly (the
// reserved prefix z0_: TestTheZ0PrefixIsCores).
func TestAModuleNameIsRefusedWhenItWouldBeAmbiguous(t *testing.T) {
	t.Parallel()
	_, o1 := plugHandler(Handler{Name: "app_mod"})
	_, o2 := plugHandler(Handler{Name: "app_mod"})
	_, bad := plugHandler(Handler{Name: "Bad Name"})
	_, noRes := plugHandler(Handler{Name: "app_other", Needs: []Need{{"nothing", OpCreate}}})
	_, noOp := plugHandler(Handler{Name: "app_third", Needs: []Need{{"mod_note", OpList}}}) // a get is a Need's (the read check A makes); a list is none
	_, h := plugHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
	for name, c := range map[string]struct {
		opts []Option
		want string
	}{
		"twice":   {[]Option{o1, o2}, "given to two plugins"},
		"handler": {[]Option{o1, h}, "given to two plugins"},
		"bad":     {[]Option{bad}, "must match"},
		"no res":  {[]Option{noRes}, "no resource of the app"},
		"no op":   {[]Option{noOp}, "neither a write operation nor an action"},
	} {
		_, err := pgNew(t, []Interface{ModNote{}}, c.opts...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: New answered %v, want %q", name, err, c.want)
		}
	}
}

// A Handler with no Func is a module: its mark is registered (its Needs are checked at start, AsHandler of it acts) and it has no outbox
// row and no runner.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAHandlerWithNoFuncHasNoOutbox(t *testing.T) {
	m, opt := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_rowed", OpCreate}}})
	// core's own handler (z0_flow) is always registered: the Func-less one adds a mark and no handler to it
	base, c := newConfig(nil), newConfig([]Option{opt})
	if len(c.handlers) != len(base.handlers) || len(c.marks) != len(base.marks)+1 {
		t.Errorf("config has %d handlers and %d marks, want %d and %d", len(c.handlers), len(c.marks), len(base.handlers), len(base.marks)+1)
	}
	a, pool := modApp(t, opt)
	if err := Do(a.Context(t.Context()), AsHandler(m), create("mod_rowed", map[string]any{})); err != nil {
		t.Errorf("the handle of a Func-less handler: %v", err)
	}
	var n int // the app's own handlers (core's) keep the table; the Func-less one has no row in it
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = 'app_mod'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("z0_outbox holds %d rows for the Func-less handler (%v), want 0", n, err)
	}
	_, bare := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_bare", OpCreate}}})
	if _, _, err := modNew(t, bare); err == nil || !strings.Contains(err.Error(), `"app_mod" has no row`) {
		t.Errorf("a Need with no row: New answered %v, want a refusal at start", err)
	}
}

// One name is one handler: a Func handler and a Func-less one of one name are refused, in either order.
func TestOneNameForAFuncAndAFunclessHandlerIsRefused(t *testing.T) {
	t.Parallel()
	_, withFunc := plugHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
	_, noFunc := plugHandler(Handler{Name: "app_mod"})
	for name, opts := range map[string][]Option{"func first": {withFunc, noFunc}, "func last": {noFunc, withFunc}} {
		_, err := pgNew(t, []Interface{ModNote{}}, opts...)
		if err == nil || !strings.Contains(err.Error(), "given to two plugins") {
			t.Errorf("%s: New answered %v, want a refusal", name, err)
		}
	}
}

// A Func-less Handler that declares Resources, Match, Runners, Lease or Attempts has no outbox to use them in: refused at start, as one case.
func TestAFunclessHandlerWithAnOutboxMemberIsRefused(t *testing.T) {
	t.Parallel()
	for name, h := range map[string]Handler{
		"resources": {Resources: []string{"mod_note"}},
		"match":     {Match: func(context.Context, Request) []string { return nil }},
		"runners":   {Runners: 2},
		"lease":     {Lease: time.Minute},
		"attempts":  {Attempts: 3},
	} {
		h.Name = "app_mod"
		_, opt := plugHandler(h)
		if _, err := pgNew(t, []Interface{ModNote{}}, opt); err == nil || !strings.Contains(err.Error(), "has no Func") {
			t.Errorf("%s: New answered %v, want a refusal naming the missing Func", name, err)
		}
	}
}

// AsHandler of a Handler the app did not register (a literal, the zero value) cannot act, whatever its name.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAsHandlerOfALiteralHandlerIsRefused(t *testing.T) {
	_, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	for name, h := range map[string]Handler{"literal": {Name: "app_mod"}, "zero": {}} {
		if err := Do(a.Context(t.Context()), AsHandler(h), create("mod_rowed", map[string]any{})); err == nil || !strings.Contains(err.Error(), "cannot act here") {
			t.Errorf("%s handler: %v, want a refusal", name, err)
		}
	}
}

// one_authority_two_transports, hook_writes_inherit: one name with a Func and a handle sends ONE request on both transports: the
// api write-back and the Do of AsHandler are kind unknown with the mark and no actor, and a Hook's writes keep the mark on both (the
// write-back's Hook writes were unmarked before).
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAHandlersApiAndItsDoAreOneRequest(t *testing.T) {
	h, opt := plugHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
	a, pool := modApp(t, opt)
	ctx := a.Context(t.Context())
	post := func(resource, body string) int {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/"+resource, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handlerAPI(a.h, "app_mod").ServeHTTP(w, req)
		return w.Code
	}
	if err := Do(ctx, AsHandler(h), create("mod_rowed", map[string]any{"body": "do"})); err != nil {
		t.Fatalf("the Do: %v", err)
	}
	if code := post("mod_roweds", `{"body":"api"}`); code != http.StatusCreated {
		t.Fatalf("the api write-back answered %d", code)
	}
	modSeen.mu.Lock()
	asked, askers := modSeen.asked, modSeen.askers
	modSeen.mu.Unlock()
	if len(asked) != 2 || askers[0] || askers[1] {
		t.Fatalf("the rule was asked %d times (principals %v), want 2 and none", len(asked), askers)
	}
	for i := range 2 {
		if r := asked[i]; r.Handler != "app_mod" || r.Actor != "" || r.Kind != model.KindUnknown {
			t.Errorf("request %d (0 the Do, 1 the api) was %+v, want internal, handler app_mod, no actor, kind unknown", i, r)
		}
	}
	if err := Do(ctx, AsHandler(h), create("mod_hooked", map[string]any{"body": "gated"})); err != nil {
		t.Errorf("the Do whose Hook writes a gated line: %v", err)
	}
	if code := post("mod_hookeds", `{"body":"gated"}`); code != http.StatusCreated || rowsIn(t, pool, "mod_gateds") != 2 {
		t.Errorf("the api write whose Hook writes a gated line answered %d with %d lines, want 201 and two lines", code, rowsIn(t, pool, "mod_gateds"))
	}
}

// one_name_one_request: for ONE name with a Func and a handle, a row on the kind service refuses
// both the write-back and the Do of AsHandler (kind unknown on both); a row on $request.handler = the name admits both.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestOneNameOneRequestAKindRowAdmitsNeither(t *testing.T) {
	h, opt := plugHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	post := func(resource string) int {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/"+resource, strings.NewReader(`{"body":"x"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handlerAPI(a.h, "app_mod").ServeHTTP(w, req)
		return w.Code
	}
	if code := post("mod_bares"); code != http.StatusForbidden {
		t.Errorf("a kind-service row and the write-back: %d, want 403", code)
	}
	if err := Do(ctx, AsHandler(h), create("mod_bare", map[string]any{"body": "x"})); !errors.Is(err, ErrForbidden) {
		t.Errorf("a kind-service row and the Do: %v, want ErrForbidden", err)
	}
	if code := post("mod_roweds"); code != http.StatusCreated {
		t.Errorf("a $request.handler row and the write-back: %d, want 201", code)
	}
	if err := Do(ctx, AsHandler(h), create("mod_rowed", map[string]any{"body": "x"})); err != nil {
		t.Errorf("a $request.handler row and the Do: %v", err)
	}
}

// AsHandler's request has Internal, Handler = the name, no actor, the kind unknown and no created_by, the outbox row
// carries the handler; a row on the kind service refuses it, a row on the handler admits it, a service key does not match that row; no row
// at all refuses it as undetermined, a deny row as a plain refusal, both logged with the module; a handle the app did not issue cannot act.
//
//testhygiene:serial slog.SetDefault: it reads the process log; writes modSeen, package state other tests share
func TestAsHandlerIsTheHandlersOwnRequest(t *testing.T) {
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	m, opt := plugHandler(Handler{Name: "app_mod"})
	a, pool := modApp(t, opt, withHandler(Handler{Name: "rec", Func: (&sink{}).handle}))
	ctx := a.Context(t.Context())
	svc := Principal{Actor: "key", Kind: KindService}

	var made map[string]any
	if err := Do(ctx, AsHandler(m), func(tx Tx) (err error) { made, err = tx.Create("mod_rowed", map[string]any{"body": "m"}); return err }); err != nil {
		t.Fatalf("the module's create: %v", err)
	}
	if _, ok := made["created_by"]; ok {
		t.Errorf("the module's record has created_by %v", made["created_by"])
	}
	modSeen.mu.Lock()
	asked, askers := modSeen.asked, modSeen.askers
	modSeen.mu.Unlock()
	if len(asked) != 1 || asked[0].Handler != "app_mod" || asked[0].Actor != "" || asked[0].Kind != model.KindUnknown || askers[0] || asked[0].Outer != nil {
		t.Errorf("the rule was asked %+v (principal %v)", asked, askers)
	}
	var by string
	if err := pool.QueryRow(t.Context(), `SELECT internal_by FROM z0_outbox WHERE resource = 'mod_rowed' AND handler = 'rec'`).Scan(&by); err != nil || by != "app_mod" {
		t.Errorf("the outbox row names %q (%v), want app_mod", by, err)
	}

	if err := Do(ctx, As(svc), create("mod_rowed", map[string]any{})); !errors.Is(err, ErrForbidden) {
		t.Errorf("a service key on the module's row: %v, want ErrForbidden", err)
	}
	if err := Do(ctx, As(svc), create("mod_bare", map[string]any{})); err != nil {
		t.Errorf("a service key on the row for its kind: %v", err)
	}
	err := Do(ctx, AsHandler(m), create("mod_bare", map[string]any{}))
	if !errors.Is(err, ErrForbidden) || !errors.Is(err, ErrUndetermined) {
		t.Errorf("a row on kind service for the module: %v, want ErrForbidden and ErrUndetermined", err)
	}
	err = Do(ctx, AsHandler(m), create("mod_deny", map[string]any{}))
	if !errors.Is(err, ErrForbidden) || errors.Is(err, ErrUndetermined) {
		t.Errorf("a deny row for the module: %v, want ErrForbidden only", err)
	}
	for _, want := range []string{"module=app_mod resource=mod_bare op=create", "module=app_mod resource=mod_deny op=create"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("no log line with %q in %s", want, logs.String())
		}
	}
	if strings.Contains(logs.String(), "resource=mod_rowed") {
		t.Errorf("a write the rows admit was logged as refused: %s", logs.String())
	}

	other, _ := plugHandler(Handler{Name: "app_mod"}) // a handle whose option the app never got
	for name, auth := range map[string]Authority{"zero": AsHandler(Handler{}), "not issued": AsHandler(other)} {
		if err := Do(ctx, auth, create("mod_rowed", map[string]any{})); err == nil || !strings.Contains(err.Error(), "cannot act here") {
			t.Errorf("%s handle: %v, want a refusal", name, err)
		}
	}
}

// A module whose rows do not let it read a record is told what a person is told, the record is not there (ErrNotFound), and unlike a person
// it is logged with the module, the resource and the operation, so its author learns the row is missing. A person's own not found is not logged.
//
//testhygiene:serial slog.SetDefault: it reads the process log; writes modSeen, package state other tests share
func TestAModuleThatMayNotReadARecordGetsNotFoundAndALogLine(t *testing.T) {
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	m, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	var id string
	if err := Do(ctx, As(Principal{Actor: "key", Kind: KindService}), func(tx Tx) error { // the one kind the rows of mod_bare admit
		rec, err := tx.Create("mod_bare", map[string]any{})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	update := func(tx Tx) error { _, err := tx.Update("mod_bare", id, map[string]any{"body": "x"}); return err }
	if err := Do(ctx, As(ann), update); !errors.Is(err, ErrNotFound) {
		t.Errorf("a person with no row: %v, want ErrNotFound", err)
	}
	if strings.Contains(logs.String(), "module=") {
		t.Errorf("a person's not found was logged as a module's: %s", logs.String())
	}
	if err := Do(ctx, AsHandler(m), update); !errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		t.Errorf("the module with no row: %v, want ErrNotFound only", err)
	}
	if want := "module=app_mod resource=mod_bare op=update"; !strings.Contains(logs.String(), want) {
		t.Errorf("no log line with %q in %s", want, logs.String())
	}
}

// A row on $request.handler alone admits a handler's write-back and the module, not a person.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestARowOnInternalAdmitsTheHandlerAndTheModule(t *testing.T) {
	m, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	if err := Do(ctx, AsHandler(m), create("mod_internal", map[string]any{})); err != nil {
		t.Errorf("the module: %v", err)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mod_internals", strings.NewReader(`{"body":"h"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if w := httptest.NewRecorder(); func() int { handlerAPI(a.h, "app_mod").ServeHTTP(w, req); return w.Code }() != http.StatusCreated {
		t.Errorf("the handler's write-back was refused")
	}
	if err := Do(ctx, As(ann), create("mod_internal", map[string]any{})); !errors.Is(err, ErrForbidden) {
		t.Errorf("a person: %v, want ErrForbidden", err)
	}
}

// A key the module puts in the context it gives Do is seen by the Hook of the write and by the Hook of the write that Hook asked for; a
// request of the network, with whatever header, sees it in neither.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestTheModulesContextKeyReachesItsHooksAndNoPublicRequest(t *testing.T) {
	a, _ := modApp(t)
	ctx := a.Context(t.Context())
	if err := Do(context.WithValue(ctx, modKey{}, true), As(ann), create("mod_note", map[string]any{"body": "line"})); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mod_notes", strings.NewReader(`{"body":"line"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Module-Key", "1")
	if w := httptest.NewRecorder(); func() int { a.ServeHTTP(w, req); return w.Code }() != http.StatusCreated {
		t.Fatal("the public create did not go through")
	}
	modSeen.mu.Lock()
	defer modSeen.mu.Unlock()
	got, want := modSeen.keys["mod_note:create"], []bool{true, false}
	got2 := modSeen.keys["mod_line:create"]
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] || len(got2) != 2 || got2[0] != true || got2[1] != false {
		t.Errorf("the key was seen by the notes' Hook as %v and by the lines' as %v, want [true false] for both", got, got2)
	}
}

// The Writer of a delete's Hook: the line it deletes is deleted with the box, judged as the Do's authority with the delete as Outer; a Hook
// that queues a write and then refuses leaves everything as it was.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestTheHookOfADeleteWritesThroughItsWriter(t *testing.T) {
	a, pool := modApp(t)
	ctx := a.Context(t.Context())
	var line, box, doomed map[string]any
	if err := Do(ctx, As(ann), func(tx Tx) (err error) {
		if line, err = tx.Create("mod_line", map[string]any{"memo": "l"}); err != nil {
			return err
		}
		if box, err = tx.Create("mod_box", map[string]any{"body": line["id"]}); err != nil {
			return err
		}
		doomed, err = tx.Create("mod_box", map[string]any{"body": "refuse"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	modSeen.mu.Lock()
	modSeen.lines = nil
	modSeen.mu.Unlock()
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("mod_box", box["id"].(string)); return err }); err != nil {
		t.Fatalf("the delete: %v", err)
	}
	if n := rowsIn(t, pool, "mod_lines WHERE deleted_at IS NOT NULL"); n != 1 {
		t.Errorf("%d lines deleted, want the one the Hook asked for", n)
	}
	modSeen.mu.Lock()
	lines := modSeen.lines
	modSeen.mu.Unlock()
	if len(lines) != 1 || lines[0].Op != OpDelete || lines[0].Actor != "ann" || lines[0].Outer == nil || lines[0].Outer.Resource != "mod_box" ||
		lines[0].Outer.Op != OpDelete || lines[0].Outer.New != nil || lines[0].Handler != "" {
		t.Errorf("the line's delete was judged as %+v", lines)
	}
	err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("mod_box", doomed["id"].(string)); return err })
	if err == nil || rowsIn(t, pool, "mod_boxes WHERE deleted_at IS NULL") != 1 || rowsIn(t, pool, "mod_lines") != 1 {
		t.Errorf("a refused delete answered %v with %d live boxes and %d lines, want an error, 1 and 1", err, rowsIn(t, pool, "mod_boxes WHERE deleted_at IS NULL"), rowsIn(t, pool, "mod_lines"))
	}
}

// The start: it refuses a module whose row the app has not written (no row, a deny row), naming the first Need it finds unmet (the seed's
// activation of a table refuses at the first, as the API's activation of a version does), not one that is there; WithStart runs after it with
// the app's context, so it may Do as the module, and its error stops New.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestTheStartChecksTheRowsOfAModuleThenRunsWithStart(t *testing.T) {
	_, opt := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_bare", OpCreate}, {"mod_deny", OpCreate}, {"mod_rowed", OpCreate}}})
	started := false
	_, _, err := modNew(t, opt, plugStart(func(context.Context) error { started = true; return nil }))
	if err == nil || started {
		t.Fatalf("New answered %v, WithStart ran %v: want a refusal and no start", err, started)
	}
	for _, want := range []string{`"app_mod" has no row`, "mod_bare"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "mod_rowed") {
		t.Errorf("the refusal names the resource whose row is there: %v", err)
	}

	m, opt := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_rowed", OpCreate}, {"mod_rowed", OpPatch}, {"mod_rowed", OpDelete}}})
	a, pool, err := modNew(t, opt, plugStart(func(ctx context.Context) error {
		return Do(ctx, AsHandler(m), create("mod_rowed", map[string]any{"body": "start"}))
	}))
	if err != nil || a == nil {
		t.Fatalf("New with the rows: %v", err)
	}
	if n := rowsIn(t, pool, "mod_roweds"); n != 1 {
		t.Errorf("%d records after the start, want the one WithStart made", n)
	}
	if err := Do(a.Context(t.Context()), AsHandler(m), create("mod_rowed", map[string]any{})); err != nil {
		t.Errorf("a Do on App.Context: %v", err)
	}

	boom := errors.New("boom")
	if _, _, err := modNew(t, plugStart(func(context.Context) error { return boom })); !errors.Is(err, boom) {
		t.Errorf("a failing WithStart: New answered %v", err)
	}
}

// A version that a request activates decides the later writes of the same transaction: the write after it in the /batch is refused, and nothing of the
// batch is written (the same batch without the activation is). The Do of a program activates none, whoever it acts as, and the write before it goes with it.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAVersionTheDoActivatedDecidesItsLaterWrites(t *testing.T) {
	a, pool := modApp(t, owned)
	send := func(method, path, body string) (int, string) { return asUser(a, tableOwner, method, path, body) }
	var ds struct{ Items []struct{ ID string } }
	if _, b := send("GET", "/decisions?resource=mod_line", ""); json.Unmarshal([]byte(b), &ds) != nil || len(ds.Items) != 1 {
		t.Fatalf("no decision of mod_line: %s", b)
	}
	dec := ds.Items[0].ID
	code, b := send("POST", "/decision_versions", `{"decision_id":"`+dec+`","table":`+emptyTable+`}`) // no row: every request is refused
	if code != 201 {
		t.Fatalf("the draft: %d %s", code, b)
	}
	draft := idOf(t, b)
	line := func(memo string) string {
		return `{"resource":"mod_lines","op":"create","body":{"memo":"` + memo + `"}}`
	}
	activation := `{"resource":"decisions","op":"activate","id":"` + dec + `","if_match":"*","body":{"active_version_id":"` + draft + `"}}`
	_, b = send("GET", "/decisions/"+dec, "")
	var d struct{ Version json.Number }
	_ = json.Unmarshal([]byte(b), &d)
	activation = strings.Replace(activation, `"*"`, d.Version.String(), 1)
	batch := func(ops ...string) (int, string) {
		return send("POST", "/batch", `{"operations":[`+strings.Join(ops, ",")+`]}`)
	}
	if code, b := batch(line("before"), activation, line("after")); code != 403 || !strings.Contains(b, `"index":2`) {
		t.Errorf("a write before the activation and one after it: %d %s, want 403 of the third", code, b)
	}
	if n := rowsIn(t, pool, "mod_lines"); n != 0 {
		t.Errorf("%d lines committed by a batch that failed", n)
	}

	var before, activated error
	err := Do(a.Context(t.Context()), As(Principal{Actor: tableOwner, Kind: KindPerson}), func(tx Tx) error {
		_, before = tx.Create("mod_line", map[string]any{"memo": "before"})
		_, activated = tx.Action("decision", dec, "activate", map[string]any{"active_version_id": draft})
		return nil
	})
	if before != nil || !errors.Is(activated, ErrForbidden) || !strings.Contains(fmt.Sprint(activated), onlyRequests) || !errors.Is(err, ErrForbidden) || rowsIn(t, pool, "mod_lines") != 0 {
		t.Errorf("before %v, the activation %v, Do %v, %d lines: want nil, the refusal of code twice, none", before, activated, err, rowsIn(t, pool, "mod_lines"))
	}
	if code, b := batch(line("one"), line("two")); code != 200 || rowsIn(t, pool, "mod_lines") != 2 {
		t.Errorf("without the activation: %d %s", code, b)
	}
}

// A Hook's Writer write inside an AsHandler Do keeps the module's mark: the rows the app wrote for the module, per resource and op, judge it, with
// Outer. A person's Do, a handler's api write and a resource the module has no row for do not get it, and the refusal fails the Do loudly.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestTheWritesAHookAsksInAModulesDoOrApiAreTheModulesOwn(t *testing.T) {
	m, opt := plugHandler(Handler{Name: "app_mod"})
	a, pool := modApp(t, opt)
	ctx := a.Context(t.Context())

	if err := Do(ctx, AsHandler(m), create("mod_hooked", map[string]any{"body": "gated"})); err != nil {
		t.Fatalf("the module's note whose Hook writes a gated line: %v", err)
	}
	modSeen.mu.Lock()
	gated := modSeen.gated
	modSeen.mu.Unlock()
	if len(gated) != 1 || gated[0].Handler != "app_mod" || gated[0].Actor != "" || gated[0].Outer == nil || gated[0].Outer.Resource != "mod_hooked" {
		t.Errorf("the line was judged as %+v, want the module's request with the note as Outer", gated)
	}
	if n := rowsIn(t, pool, "mod_gateds"); n != 1 {
		t.Errorf("%d gated lines, want 1", n)
	}

	// the module has no row on mod_closed: the third party's Hook cannot use the module's authority there
	err := Do(ctx, AsHandler(m), create("mod_hooked", map[string]any{"body": "closed"}))
	if !errors.Is(err, ErrForbidden) || rowsIn(t, pool, "mod_closeds") != 0 || rowsIn(t, pool, "mod_hookeds") != 1 {
		t.Errorf("a write to a resource the module has no row for: %v (%d closed, %d notes), want ErrForbidden, 0 and the first note only", err, rowsIn(t, pool, "mod_closeds"), rowsIn(t, pool, "mod_hookeds"))
	}

	// a person's Do has no mark, so the row for the module does not admit the person's line
	if err := Do(ctx, As(ann), create("mod_hooked", map[string]any{"body": "gated"})); !errors.Is(err, ErrForbidden) || rowsIn(t, pool, "mod_gateds") != 1 {
		t.Errorf("a person's note whose Hook writes a gated line: %v (%d lines), want ErrForbidden and the one line", err, rowsIn(t, pool, "mod_gateds"))
	}

	// a handler's api write is the module's own request, as its Do is: the writes its Hook asks for keep the mark
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mod_hookeds", strings.NewReader(`{"body":"gated"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handlerAPI(a.h, "app_mod").ServeHTTP(w, req)
	if w.Code != http.StatusCreated || rowsIn(t, pool, "mod_gateds") != 2 {
		t.Errorf("a handler's api write named like the module: %d with %d lines, want 201 and two lines", w.Code, rowsIn(t, pool, "mod_gateds"))
	}
}

// z0.Allowed(tx.Context(), ...) inside fn reads the Do's own transaction, not a dry run on another one. A version the Do activated after
// a yes makes the next answer no (a rule); a yes promises nothing: the Hook refuses the write that follows and the Do fails.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAllowedInADoReadsTheDosOwnTransaction(t *testing.T) {
	a, pool := modApp(t, owned)
	ctx := a.Context(t.Context())
	owner := Principal{Actor: tableOwner, Kind: KindPerson}
	line := Request{Resource: "mod_line", Op: OpCreate, New: map[string]any{"memo": "q"}}
	var dec, draft string
	if err := Do(ctx, byRequest(owner), func(tx Tx) error {
		ds, err := tx.List("decision", 1, Eq("resource", "mod_line"))
		if err != nil || len(ds) != 1 {
			return errors.Join(err, errors.New("no decision of mod_line"))
		}
		dec, _ = ds[0]["id"].(string)
		v, err := tx.Create("decision_version", map[string]any{"decision_id": ds[0]["id"], "table": tableOf("[]")}) // no row: every request is refused
		draft, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var yes, no error
	err := Do(ctx, byRequest(owner), func(tx Tx) error {
		yes = Allowed(tx.Context(), line, ann)
		if _, err := tx.Action("decision", dec, "activate", map[string]any{"active_version_id": draft}); err != nil {
			return err
		}
		no = Allowed(tx.Context(), line, ann)
		return nil
	})
	if err != nil || yes != nil || !errors.Is(no, ErrForbidden) {
		t.Errorf("Do %v, before the activation %v, after it %v: want nil, nil, ErrForbidden (the question reads the Do's own transaction)", err, yes, no)
	}
	if n := rowsIn(t, pool, "mod_lines"); n != 0 {
		t.Errorf("%d lines written by a question", n)
	}

	// a yes, then the Hook refuses the write: the Do fails with the Hook's refusal
	a2, pool2 := modApp(t)
	var asked, wrote error
	err = Do(a2.Context(t.Context()), As(ann), func(tx Tx) error {
		asked = Allowed(tx.Context(), Request{Resource: "mod_hooked", Op: OpCreate, New: map[string]any{"body": "refuse"}}, ann)
		_, wrote = tx.Create("mod_hooked", map[string]any{"body": "refuse"})
		return nil
	})
	if asked != nil || wrote == nil || err == nil || rowsIn(t, pool2, "mod_hookeds") != 0 {
		t.Errorf("the rules said %v, the write answered %v, the Do %v (%d notes): want a yes, then an error from both, and no note", asked, wrote, err, rowsIn(t, pool2, "mod_hookeds"))
	}
}

// AsHandler from the context of a request (RevokeGrant's documented ctx): the person's token, actor, claims and scope check do not ride on the
// module's request. A scope-checked token that does not name the resource would refuse the module's write, and a rule would see a Principal.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAsHandlerFromARequestsContextCarriesNoPrincipalAndNoScopeCheck(t *testing.T) {
	m, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	pctx := authConfig{}.into(a.Context(t.Context()), Principal{Actor: "ann", Kind: KindPerson, Scopes: []string{"nothing:read"}, CheckScopes: true})
	if _, ok := PrincipalFrom(pctx); !ok {
		t.Fatal("the request's context carries no Principal")
	}
	if err := Do(pctx, AsHandler(m), create("mod_rowed", map[string]any{"body": "m"})); err != nil {
		t.Fatalf("the module's write from a scope-checked request's context: %v", err)
	}
	modSeen.mu.Lock()
	defer modSeen.mu.Unlock()
	if n := len(modSeen.asked); n != 1 || modSeen.askers[0] || modSeen.asked[0].Actor != "" || modSeen.asked[0].Kind != model.KindUnknown {
		t.Errorf("the rule was asked %+v (principal %v), want one request with no actor, no kind and no Principal", modSeen.asked, modSeen.askers)
	}
}

// As(p) from a context a handler marked (a handler's api call that reaches a module's code): p's write is p's own, never the handler's or a
// module's. A row on $request.handler alone would admit it as the module if As kept the mark.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAsClearsAMarkTheContextCarries(t *testing.T) {
	a, _ := modApp(t)
	marked := model.WithActor(a.Context(t.Context()), model.Actor{Handler: "app_mod"})
	if err := Do(marked, As(ann), create("mod_internal", map[string]any{})); !errors.Is(err, ErrForbidden) {
		t.Errorf("a person's write from a marked context: %v, want ErrForbidden", err)
	}
}

// ---- module_move ----

// ModStep is a resource with one declared move, the write a module's Need may name by the name of the move.
type ModStep struct{ Schema }

func (ModStep) Fields() []Field {
	return []Field{String("body").MaxLen(20).Default(""), Enum("status").Values("open", "done").Default("open")}
}
func (ModStep) Actions() []Action { return []Action{Act("finish").Sets("status", "done").From("open")} }

// stepNew is an App of ModStep with the rows given, on a scratch PostgreSQL database, and the error New answered.
func stepNew(t *testing.T, rows string, opts ...Option) (*App, *pgxpool.Pool, error) {
	t.Helper()
	schemas := []Interface{ModStep{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(seedTables(table{ModStep{}, rows}), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(seedTables(table{ModStep{}, rows}), append([]Option{WithPool(pool), quick}, opts...)...)...)
	if a != nil {
		after(t, a.Close)
	}
	return a, pool, err
}

// A Need names a write operation or a move the resource declares: a name that is neither is refused at assembly, naming it.
func TestANeedMayNameAMoveOfItsResource(t *testing.T) {
	t.Parallel()
	_, o := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_step", "nope"}}})
	_, err := pgNew(t, []Interface{ModStep{}}, o)
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "neither a write operation nor an action") {
		t.Errorf("a Need of a name that is no action:New answered %v", err)
	}
	_, o = plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_step", "finish"}}})
	if _, err := pgNew(t, []Interface{ModStep{}}, o); err != nil && strings.Contains(err.Error(), "neither a write operation nor an action") {
		t.Errorf("a Need of an action of the resource was refused at assembly: %v", err)
	}
}

// The start checks the row of a move by the move's name, as the rows ask a move: a row for the create alone does not admit the module to
// the move, and with the row the module makes the move through its Do.
func TestTheStartChecksTheRowOfAMove(t *testing.T) {
	t.Parallel()
	const mod = `{"key":"mod","when":{"all":[{"field":"$request.handler","eq":"app_mod"},{"field":"$request.action","in":[%s]}]},"then":{"effect":"allow"}}`
	needs := []Need{{"mod_step", OpCreate}, {"mod_step", "finish"}}

	_, o := plugHandler(Handler{Name: "app_mod", Needs: needs})
	_, _, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create","patch"`, 1)+"]", o)
	if err == nil || !strings.Contains(err.Error(), "mod_step") || !strings.Contains(err.Error(), "finish") || strings.Contains(err.Error(), "to create") {
		t.Fatalf("no row for the move: New answered %v, want a refusal that names the move and not the create", err)
	}

	m, o := plugHandler(Handler{Name: "app_mod", Needs: needs})
	a, pool, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create","finish"`, 1)+"]", o)
	if err != nil {
		t.Fatalf("New with the rows: %v", err)
	}
	ctx := a.Context(t.Context())
	var id string
	if err := Do(ctx, AsHandler(m), func(tx Tx) error {
		rec, err := tx.Create("mod_step", map[string]any{})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatalf("the module's create: %v", err)
	}
	if err := Do(ctx, AsHandler(m), func(tx Tx) error { _, err := tx.Action("mod_step", id, "finish", nil); return err }); err != nil {
		t.Errorf("the module's move: %v", err)
	}
	var status string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM mod_steps WHERE id = $1`, id).Scan(&status); err != nil || status != "done" {
		t.Errorf("the record is %q (%v), want done", status, err)
	}
}

// A Need may name a get: the read of a record of the resource as the handler, which is what check A of the handler's write of an edge makes of the target.
// The start admits the Need when a row lets the handler get, and refuses it, naming the resource and the get, when no row does.
func TestANeedMayNameAGet(t *testing.T) {
	t.Parallel()
	const mod = `{"key":"mod","when":{"all":[{"field":"$request.handler","eq":"app_mod"},{"field":"$request.action","in":[%s]}]},"then":{"effect":"allow"}}`
	needs := []Need{{"mod_step", OpCreate}, {"mod_step", OpGet}}

	_, o := plugHandler(Handler{Name: "app_mod", Needs: needs})
	_, _, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create"`, 1)+"]", o)
	if err == nil || !strings.Contains(err.Error(), "mod_step") || !strings.Contains(err.Error(), "get") || strings.Contains(err.Error(), "to create") || strings.Contains(err.Error(), "neither a write operation") {
		t.Fatalf("no row for the get: New answered %v, want a refusal that names the resource and the get, and not the create", err)
	}

	_, o = plugHandler(Handler{Name: "app_mod", Needs: needs})
	if _, _, err := stepNew(t, "["+strings.Replace(mod, "%s", `"create","get"`, 1)+"]", o); err != nil {
		t.Fatalf("New with a row for the get: %v", err)
	}

	// a get is a Need's, not an Only's: an Only names a write
	_, o = plugHandler(Handler{Name: "app_mod", Only: []Need{{"mod_step", OpGet}}})
	if _, err := pgNew(t, []Interface{ModStep{}}, o); err == nil || !strings.Contains(err.Error(), "neither a write operation nor an action") {
		t.Errorf("an Only that names a get: New answered %v, want the refusal of a name that is no write", err)
	}
}

// ---- plugin ----

// z0.Plugin and WithPlugin. Every test runs the command ddl, which needs no database: it reads the declarations and the
// options as New does.

// ddlOf is the ddl command over schemas and opts: its exit code, its output and its error text.
func ddlOf(schemas []Interface, opts ...Option) (code int, out, errText string) {
	var o, e syncBuffer
	code = run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, opts...)
	return code, o.String(), e.String()
}

// The handle WithPlugin returns writes as the plugin: it names it and carries the mark an app accepts. A name that is empty, twice, `z0`, in
// upper case or under the prefix z0_ is exit 2; a name with an underline is the handler's own rule, which a plugin keeps.
func TestAPluginIsOneHandler(t *testing.T) {
	t.Parallel()
	h, o := WithPlugin(Plugin{Name: "mod", Handler: Handler{Name: "ignored"}})
	if h.Name != "mod" || h.mark == nil || h.mark.Name != "mod" {
		t.Errorf("the handle of the plugin mod: name %q, mark %v, want mod", h.Name, h.mark)
	}
	if c := newConfig([]Option{o}); len(c.marks) != 3 || c.marks[0].Name != "mod" { // the plugin's, then core's z0_flow and z0_retention
		t.Errorf("the marks of an app with the plugin mod: %d", len(c.marks))
	}
	plug := func(name string) Option { _, o := WithPlugin(Plugin{Name: name}); return o }
	for name, opts := range map[string][]Option{
		"empty":     {plug("")},
		"twice":     {plug("mod"), plug("mod")},
		"z0":        {plug("z0")},
		"z0 prefix": {plug("z0_x")},
		"upper":     {plug("Ab")},
	} {
		if code, _, e := ddlOf([]Interface{Scrap{}}, opts...); code != 2 || !strings.Contains(e, "Plugin.Name") {
			t.Errorf("%s: ddl exits %d: %q, want 2", name, code, e)
		}
	}
	if code, _, e := ddlOf([]Interface{Scrap{}}, plug("a_b")); code != 0 {
		t.Errorf("the name a_b: ddl exits %d: %q, want 0 (the handler's own rule)", code, e)
	}
	// a plugin with no Func has no outbox: the ddl is the app's own
	_, plain, _ := ddlOf([]Interface{Scrap{}})
	if _, with, _ := ddlOf([]Interface{Scrap{}}, plug("mod")); with != plain {
		t.Error("a plugin with no Func changed the ddl: it must make no z0_outbox")
	}
}

// A plugin's schemas join the app's: after them, before core's; an app type that embeds a plugin's type, or is the same type, replaces it; any
// other clash is today's error.
func TestAPluginsSchemasJoinTheApps(t *testing.T) {
	t.Parallel()
	_, o := WithPlugin(Plugin{Name: "mod", Schemas: []Interface{Tidbit{}}})
	rs, err := newConfig([]Option{o}).resources([]Interface{Scrap{}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rs {
		names = append(names, r.Name)
	}
	if i, j, k := slices.Index(names, "scrap"), slices.Index(names, "tidbit"), slices.Index(names, "outbox_message"); i != 0 || j != 1 || k != 2 { // core's own: the outbox's, then the decisions
		t.Errorf("the resources %v: want the app's, the plugin's, core's", names)
	}
	if code, out, e := ddlOf([]Interface{Scrap{}}, o); code != 0 || !strings.Contains(out, `"tidbits"`) {
		t.Errorf("a plugin's schema served unlisted: exit %d %q", code, e)
	}

	type base = Tidbit
	type Tidbit struct{ base } // the app's own Tidbit embeds the plugin's: the plugin's is dropped, the app's is served once
	code, out, e := ddlOf([]Interface{Tidbit{}}, o)
	if code != 0 || strings.Count(out, `CREATE TABLE "tidbits"`) != 1 {
		t.Errorf("an app type that embeds the plugin's: exit %d, %d tables, %q", code, strings.Count(out, `CREATE TABLE "tidbits"`), e)
	}
	code, out, e = ddlOf([]Interface{base{}}, o)
	if code != 0 || strings.Count(out, `CREATE TABLE "tidbits"`) != 1 { // the same type: the app's list replaces the plugin's, no second declaration
		t.Errorf("the same type listed by the app and by the plugin: exit %d, %d tables, %q, want the one resource", code, strings.Count(out, `CREATE TABLE "tidbits"`), e)
	}
}

// The settings of a plugin are under its name: a key is `<Name>.area.name`; core's keys are not the plugin's and an app's own go through no plugin.
func TestAPluginSettingIsUnderItsName(t *testing.T) {
	t.Parallel()
	mine := &Setting[int]{Key: "mod.api.max", Default: 5, Min: 1, Max: 9}
	foreign := &Setting[int]{Key: "other.api.max", Default: 5, Min: 1, Max: 9}
	plug := func(ss ...AnySetting) Option { _, o := WithPlugin(Plugin{Name: "mod", Settings: ss}); return o }
	if code, _, e := ddlOf([]Interface{Scrap{}}, plug(mine)); code != 0 {
		t.Errorf("a key under the plugin's name: exit %d %q", code, e)
	}
	code, _, e := ddlOf([]Interface{Scrap{}}, plug(mine, foreign))
	if code != 2 || !strings.Contains(e, "other.api.max") || !strings.Contains(e, `"mod"`) {
		t.Errorf("a key under another name: exit %d %q, want 2 naming the key and the plugin", code, e)
	}
}

// A plugin field that would be ignored is refused at New, exit 2: half an owner pair, a Session with no Pages, a second Storage.
func TestAPluginFieldThatWouldBeIgnoredIsRefused(t *testing.T) {
	t.Parallel()
	verify := func(context.Context, string) (Principal, error) { return Principal{}, ErrInvalidToken }
	key := func(o string) (string, error) { return o, nil }
	resolve := func(Tx, string) (string, error) { return "", nil }
	st := func() Plugin { return Plugin{Name: "st", Storage: &fakeStorage{}} }
	second := st()
	second.Name = "st2"
	for name, tc := range map[string]struct {
		opts []Option
		want string
	}{
		"OwnerKey alone":           {[]Option{plugOpt(Plugin{Name: "mod", OwnerKey: key})}, "OwnerKey and OwnerResolve"},
		"OwnerResolve alone":       {[]Option{plugOpt(Plugin{Name: "mod", OwnerResolve: resolve})}, "OwnerKey and OwnerResolve"},
		"Session.Verify, no Pages": {[]Option{plugOpt(Plugin{Name: "mod", Session: Session{Verify: verify}})}, "Session is given with no Pages"},
		"Session.Cookie, no Pages": {[]Option{plugOpt(Plugin{Name: "mod", Session: Session{Cookie: "__Host-s"}})}, "Session is given with no Pages"},
		"Session.Login, no Pages":  {[]Option{plugOpt(Plugin{Name: "mod", Session: Session{Login: "/login"}})}, "Session is given with no Pages"},
		"a second Storage":         {[]Option{plugOpt(st()), plugOpt(second)}, "Storage"},
	} {
		if code, _, e := ddlOf([]Interface{Scrap{}}, tc.opts...); code != 2 || !strings.Contains(e, tc.want) {
			t.Errorf("%s: ddl exits %d: %q, want 2 naming %q", name, code, e, tc.want)
		}
	}
	if code, _, e := ddlOf([]Interface{Scrap{}}, plugOpt(Plugin{Name: "mod", OwnerKey: key, OwnerResolve: resolve}), plugOpt(st())); code != 0 {
		t.Errorf("the pair, and one Storage: exit %d %q, want 0", code, e)
	}
}

// plugOpt is the Option of WithPlugin.
func plugOpt(p Plugin) Option { _, o := WithPlugin(p); return o }

// fakeStorage is a Storage that keeps nothing.
type fakeStorage struct{ Storage }

// ---- plugin_paths ----

// The flags of a route (Public, Authorization, CrossOrigin) belong to the route that declares them, and no plugin
// can take the path of another. A (Method, Path) or an ID given by two plugins, and a bearer route on the public path of another plugin, are
// refused at the start (exit 2), the text naming both plugins; each plugin's own routes, public and bearer, still start.
func TestAPluginRoutesAreItsOwn(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	token := Route{Method: "POST", Path: "/a/token", ID: "a_token", Public: true, Authorization: true, CrossOrigin: true, Handler: h}
	plug := func(name string, rs ...Route) Option {
		_, o := WithPlugin(Plugin{Name: name, Routes: rs})
		return o
	}
	for name, c := range map[string]struct {
		b    Route
		want string // "" starts
	}{
		"own route":           {Route{Method: "POST", Path: "/b/token", ID: "b_token", Public: true, Authorization: true, CrossOrigin: true, Handler: h}, ""},
		"own bearer route":    {Route{Method: "GET", Path: "/b/me", ID: "b_me", Handler: h}, ""},
		"path of the other":   {Route{Method: "POST", Path: "/a/token", ID: "b_token", Public: true, Authorization: true, CrossOrigin: true, Handler: h}, "route POST /a/token is given twice (by a, b)"},
		"ID of the other":     {Route{Method: "POST", Path: "/b/token", ID: "a_token", Public: true, Handler: h}, `route ID "a_token" is given twice (by a, b)`},
		"bearer on the other": {Route{Method: "GET", Path: "/a/token", ID: "b_token", Handler: h}, "public or behind the token, never both"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, _, e := ddlOf([]Interface{Scrap{}}, plug("a", token), plug("b", c.b))
			if (code == 0) != (c.want == "") || !strings.Contains(e, c.want) {
				t.Errorf("ddl exits %d: %q, want %q", code, e, c.want)
			}
		})
	}
}

// ---- plugin_prune ----

// The Prune of a plugin is called by the hourly loop of the app (the one that purges the Idempotency-Keys), on every tick, with the context of
// the app, and an error of one plugin neither stops the loop nor the Prune of the next.
func TestAPluginsPruneRunsOnEveryTickAndItsErrorStopsNothing(t *testing.T) {
	t.Parallel()
	tuneOf(t).purgeEvery.Set(5 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0) })
	var failing, healthy, ofApp atomic.Int32
	_, one := WithPlugin(Plugin{Name: "pruner_a", Prune: func(ctx context.Context) error {
		failing.Add(1)
		if a, _ := ctx.Value(appKey{}).(*App); a != nil {
			ofApp.Add(1)
		}
		return errors.New("the job failed")
	}})
	_, two := WithPlugin(Plugin{Name: "pruner_b", Prune: func(context.Context) error { healthy.Add(1); return nil }})
	if _, err := pgNew(t, []Interface{Lobby{}, Mailing{}}, one, two); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(pgtest.Patience)
	for failing.Load() < 3 || healthy.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("after %v the jobs ran %d and %d times: a failing job must neither stop the loop nor the next job", pgtest.Patience, failing.Load(), healthy.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if failing.Load() != ofApp.Load() {
		t.Errorf("%d of %d calls had the context of the app", ofApp.Load(), failing.Load())
	}
}

// A plugin with no Prune adds no job, and an app without a plugin runs the loop as before.
func TestAPluginWithNoPruneAddsNoJob(t *testing.T) {
	t.Parallel()
	_, plain := WithPlugin(Plugin{Name: "pruneless"})
	c := newConfig([]Option{plain})
	if len(c.prunes) != 0 {
		t.Errorf("%d jobs for a plugin that gave none", len(c.prunes))
	}
	_, withJob := WithPlugin(Plugin{Name: "pruner", Prune: func(context.Context) error { return nil }})
	if c = newConfig([]Option{plain, withJob}); len(c.prunes) != 1 || c.prunes[0].name != "pruner" {
		t.Errorf("jobs %+v, want one named pruner", c.prunes)
	}
}

// ---- bind ----

// bound is what the Bind of a plugin of the tests was given, each time: the Host, and how many tables, owners and names the database had then.
type bound struct {
	hosts []Host
	rows  []int
}

// boundTo is a plugin of schemas that keeps in b what its Bind is given and fails with fail.
func boundTo(name string, b *bound, fail error, schemas ...Interface) Option {
	_, o := WithPlugin(Plugin{Name: name, Schemas: schemas, Bind: func(h Host) error {
		var n int
		err := h.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM decisions) + (SELECT count(*) FROM z0_owner) + (SELECT count(*) FROM z0_known)`).Scan(&n)
		b.hosts, b.rows = append(b.hosts, h), append(b.rows, n)
		return errors.Join(err, fail)
	}, Start: func(context.Context) error {
		if len(b.hosts) == 0 {
			return errors.New("the Start ran before the Bind")
		}
		return nil
	}, Routes: []Route{{Method: "GET", Path: "/" + name, ID: name, Summary: "Look", Handler: http.NotFoundHandler()}}})
	return o
}

// Each command that runs code of a plugin on the database binds every plugin once, before the start writes its first row, with a pool that works and the names of every scope,
// those of a plugin that is listed later among them.
func TestAPluginIsBoundOnceBeforeAnythingIsWritten(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{"New": nil, "mcp": {"mcp"}, "init": {"init", "--owner", "ann"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := fromDDL(t, crewDDL(t))
			var early, late bound
			opts := []Option{boundTo("early", &early, nil, Lookout{}), boundTo("late", &late, nil, Sailor{}), seedOf(harbourTable)}
			env := envOf("DATABASE_URL", u, "Z0_OWNER", "ann")
			if args == nil {
				a, err := port(t, u, "ann", []Interface{Harbour{}}, opts...)
				if err != nil {
					t.Fatal(err)
				}
				a.Close()
			} else {
				var o, e syncBuffer
				if code := run(t.Context(), args, env, strings.NewReader(""), &o, &e, []Interface{Harbour{}}, opts...); code != 0 {
					t.Fatalf("exit %d: %s", code, e.String())
				}
			}
			if !slices.Equal(early.rows, []int{0}) || !slices.Equal(late.rows, []int{0}) {
				t.Fatalf("the rows written at each bind: %v and %v, want one bind each and none", early.rows, late.rows)
			}
			want, err := Scopes([]Interface{Harbour{}}, opts...)
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(want)
			if got := early.hosts[0].Scopes; !slices.Equal(got, slices.Compact(want)) || !slices.Contains(got, "sailors:create") || !slices.Contains(got, "routes:late") {
				t.Errorf("the scopes of the host:\n%v\nwant\n%v", got, want)
			}
			for _, h := range []Host{early.hosts[0], late.hosts[0]} { // the app's own, then those of the plugins, whatever the order these are listed in
				var names []string
				for _, s := range h.Schemas {
					names = append(names, ResourceName(s))
				}
				if !slices.Equal(names, []string{"harbour", "lookout", "sailor"}) {
					t.Errorf("the schemas of the host: %q", names)
				}
			}
			early.hosts[0].Scopes[0] = "changed"
			if late.hosts[0].Scopes[0] == "changed" {
				t.Error("two plugins share one list of scopes")
			}
		})
	}
}

// The pool of a Host is the app's: that of WithPool, which stays open when the app closes, or the one z0 made, which closes with it. A database that has not the
// tables of the app is refused before anything is bound to it.
func TestAPluginIsGivenThePoolOfTheAppOnceItsTablesFit(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	given, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(given.Close)
	for name, opts := range map[string][]Option{"DATABASE_URL": nil, "WithPool": {WithPool(given)}} {
		var b bound
		a, err := port(t, u, "ann", []Interface{Harbour{}}, append(opts, boundTo("early", &b, nil, Lookout{}, Sailor{}), seedOf(harbourTable))...)
		if err != nil {
			t.Fatal(err)
		}
		if len(b.hosts) != 1 || (b.hosts[0].pool == given) != (opts != nil) {
			t.Fatalf("%s: bound %d times, or to a pool of another", name, len(b.hosts))
		}
		a.Close()
		if err := b.hosts[0].pool.Ping(t.Context()); (err == nil) != (opts != nil) {
			t.Errorf("%s: the pool of the host after the app closed: %v", name, err)
		}
	}
	var never bound
	if _, err := port(t, fromDDL(t), "ann", []Interface{Harbour{}}, boundTo("early", &never, nil, Lookout{}, Sailor{}), seedOf(harbourTable)); err == nil || len(never.hosts) != 0 {
		t.Errorf("a database with no table: %v, bound %d times", err, len(never.hosts))
	}
}

// A command that reads the declarations alone opens nothing and binds nothing.
func TestTheCommandsOfTheDeclarationsBindNothing(t *testing.T) {
	t.Parallel()
	never := 0
	_, o := WithPlugin(Plugin{Name: "bound", Bind: func(Host) error { never++; return nil }})
	dir := t.TempDir()
	pgtest.Own(t) // migrate wipes it
	dev := fromDDL(t)
	for _, args := range [][]string{{"ddl"}, {"migrate", "diff", "-dir", dir, "init"}, {"migrate", "check", "-dir", dir}, {"help"}} {
		var out, e syncBuffer
		if code := run(t.Context(), args, envOf("Z0_DEV_DATABASE_URL", dev), nil, &out, &e, []Interface{Harbour{}}, o); code != 0 {
			t.Errorf("%v: exit %d: %s", args, code, e.String())
		}
	}
	if never != 0 {
		t.Errorf("the plugin was bound %d times", never)
	}
}

// The SQL of a plugin that writes a rule goes into no migration, and its functions do: what they do when they run is not read.
func TestThePluginsSQLWritesNoRule(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // migrate wipes it
	dev := fromDDL(t)
	const function = "CREATE OR REPLACE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN DELETE FROM flows; RETURN NEW; END $$;\n"
	for text, want := range map[string]string{
		function: "",
		function + "UPDATE decisions SET name = 'x';\n":                                                              "the SQL of the plugin rules, line 2: UPDATE on decisions",
		function + "CREATE OR REPLACE TRIGGER t BEFORE INSERT ON flow_versions FOR EACH ROW EXECUTE FUNCTION f();\n": "the SQL of the plugin rules, line 2: CREATE TRIGGER on flow_versions",
	} {
		_, o := WithPlugin(Plugin{Name: "rules", SQL: func([]Interface) (string, error) { return text, nil }})
		dir := t.TempDir()
		for _, args := range [][]string{{"ddl"}, {"migrate", "diff", "-dir", dir, "init"}, {"migrate", "check", "-dir", dir}} {
			var out, e syncBuffer
			code := run(t.Context(), args, envOf("Z0_DEV_DATABASE_URL", dev), nil, &out, &e, []Interface{Harbour{}}, o)
			if want == "" && code == 0 {
				continue
			}
			if want == "" || code != 2 || out.String() != "" || !strings.Contains(e.String(), want) {
				t.Errorf("%v of %q: exit %d %q %q", args, want, code, out.String(), e.String())
			}
		}
	}
}

// A Bind that fails refuses the start and init --owner: the error names the plugin, the plugins after it are not bound, and nothing is written.
func TestABindThatFailsRefusesTheStart(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	var early, late bound
	opts := func() []Option {
		return []Option{boundTo("early", &early, errors.New("no harbour in sight"), Lookout{}), boundTo("late", &late, nil, Sailor{}), seedOf(harbourTable)}
	}
	writesNothing(t, u, func() {
		if a, err := port(t, u, "ann", []Interface{Harbour{}}, opts()...); a != nil || !strings.HasPrefix(err.Error(), "the plugin early: no harbour in sight") {
			t.Errorf("the start: %v", err)
		}
		var o, e syncBuffer
		if code := run(t.Context(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Harbour{}}, opts()...); code != 1 || !strings.Contains(e.String(), "the plugin early: no harbour in sight") {
			t.Errorf("init --owner: exit %d: %s", code, e.String())
		}
	})
	if len(early.hosts) != 2 || len(late.hosts) != 0 {
		t.Errorf("bound %d and %d times, want the first alone, once for each command", len(early.hosts), len(late.hosts))
	}
}

// ---- pages ----

// The tests of WithPages: the cookie, the Sec-Fetch rules, the admission, the api of a page and the declaration.

const sidCookie = "__Host-sid"

var (
	fetchSame  = []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "cors"}
	fetchNone  = []string{"Sec-Fetch-Site", "none", "Sec-Fetch-Mode", "cors"}
	fetchCross = []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "cors"}
	fetchSite  = []string{"Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "cors"}
	navCross   = []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}
	navSame    = []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}
	cookieOf   = func(v string) []string { return []string{"Cookie", sidCookie + "=" + v} }
)

func hdrs(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// sessionVerifier is the Verifier of the Session of the tests: the value of the cookie names what it answers. calls counts its calls, tokens
// the values it was asked about.
func sessionVerifier(calls *atomic.Int32, tokens *[]string) Verifier {
	var mu sync.Mutex
	return func(ctx context.Context, tok string) (Principal, error) {
		calls.Add(1)
		mu.Lock()
		*tokens = append(*tokens, tok)
		mu.Unlock()
		switch tok {
		case "sess", "same":
			return Principal{Actor: "lan", Kind: KindPerson, Scopes: []string{"a"}, Audience: restAud, Claims: map[string]any{"token_kind": "browser"}}, nil
		case "robot":
			return Principal{Actor: "lan", Kind: Kind("robot"), Audience: restAud}, nil
		case "agent":
			return Principal{Actor: "lan", Kind: KindAgent, Audience: restAud}, nil
		case "mcpaud":
			return Principal{Actor: "lan", Kind: KindPerson, Audience: mcpAud}, nil
		case "down":
			return Principal{}, errors.New("the store did not answer")
		case "panic":
			panic("boom")
		case "noactor":
			return Principal{Audience: restAud}, nil
		}
		return Principal{}, fmt.Errorf("expired: %w", ErrInvalidToken)
	}
}

// pageSeen is what the handler of the pages, the middleware and the public handlers saw.
type pageSeen struct {
	mu         sync.Mutex
	pages      []pageRow
	outside    []string // the Cookie header of each request that reached the middleware outside the prefix
	logout     []string // the Cookie header the public /logout got
	mwPaths    []string
	internals  []bool
	handlers   []string
	actors     []string
	kinds      []Kind
	principals []Principal // PrincipalFrom of each request the rule was asked
}

type pageRow struct {
	method, path, auth, cookie, keep string
	p                                Principal
	has                              bool
	actor                            string
	kind                             Kind
}

func (s *pageSeen) lastPage() pageRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pages) == 0 {
		return pageRow{}
	}
	return s.pages[len(s.pages)-1]
}

func (s *pageSeen) pageCount() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.pages) }
func (s *pageSeen) mwCount() int   { s.mu.Lock(); defer s.mu.Unlock(); return len(s.mwPaths) }

type pageFix struct {
	app      *App
	bearer   *atomic.Int32 // calls of the verifier of WithAuth
	sess     *atomic.Int32 // calls of the verifier of the Session
	tokens   []string
	seen     *pageSeen
	override bool
	rewrite  map[string]string // the path a middleware sets for a path
}

// newPages is an app with Order, WithAuth, a login and a logout at public paths and WithPages("/app"). The page at /app/call?m=&to=&body= calls
// the api as the page; /app/cache sets a Cache-Control and a Vary of its own. Z0_TRUSTED_ORIGINS holds https://evil.example.
func newPages(t *testing.T, opts ...Option) *pageFix {
	t.Helper()
	f := &pageFix{bearer: &atomic.Int32{}, sess: &atomic.Int32{}, seen: &pageSeen{}}
	s := f.seen
	login := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if r.URL.Path == "/logout" {
			s.logout = append(s.logout, r.Header.Get("Cookie"))
		}
		s.mu.Unlock()
		_, _ = io.WriteString(w, "login")
	})
	res, _, _ := resourceOf(Order{})
	spy := withSpy(res.Name, func(ctx context.Context, req Request) {
		a := model.ActorFrom(ctx)
		p, _ := PrincipalFrom(ctx)
		s.mu.Lock()
		s.internals, s.handlers, s.actors, s.kinds = append(s.internals, req.Handler != ""), append(s.handlers, req.Handler), append(s.actors, a.ID), append(s.kinds, a.Kind)
		s.principals = append(s.principals, p)
		s.mu.Unlock()
	})
	pages := func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, has := PrincipalFrom(r.Context())
			a := model.ActorFrom(r.Context())
			s.mu.Lock()
			s.pages = append(s.pages, pageRow{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), cookie: r.Header.Get("Cookie"), keep: r.Header.Get("X-Keep"), p: p, has: has, actor: a.ID, kind: a.Kind})
			s.mu.Unlock()
			switch r.URL.Path {
			case "/app/cache":
				w.Header().Set("Cache-Control", "public, max-age=60")
				w.Header().Set("Vary", "Accept")
				w.Header().Set("Content-Security-Policy", "script-src 'self'; frame-ancestors *")
				w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			case "/app/call":
				q := r.URL.Query()
				req := httptest.NewRequest(q.Get("m"), q.Get("to"), strings.NewReader(q.Get("body")))
				if q.Get("ctx") != "none" { // "none": a page that calls api with a context that is not its request's (a goroutine, a fresh request)
					req = req.WithContext(r.Context())
				}
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				api.ServeHTTP(rec, req)
				w.WriteHeader(rec.Code)
				_, _ = w.Write(rec.Body.Bytes())
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path == "/app/override" {
				rec := httptest.NewRecorder()
				api.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"number":"W"}`)).WithContext(r.Context()))
				w.WriteHeader(rec.Code)
				return
			}
			_, _ = io.WriteString(w, "page")
		})
	}
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f.override && r.Header.Get("X-Method-Override") != "" {
				r.Method = r.Header.Get("X-Method-Override")
			}
			if to, ok := f.rewrite[r.URL.Path]; ok { // a middleware that routes by its own rules
				r.URL.Path = to
			}
			s.mu.Lock()
			s.mwPaths = append(s.mwPaths, r.URL.Path)
			if !strings.HasPrefix(r.URL.Path, "/app") && r.URL.Path != "/login" && r.URL.Path != "/logout" {
				s.outside = append(s.outside, r.Header.Get("Cookie"))
			}
			s.mu.Unlock()
			w.Header().Set("X-Mw", "ran")
			next.ServeHTTP(w, r)
		})
	})
	all := append([]Option{WithAuth(authRes, verifier(f.bearer), "https://idp.example.com"), mw, spy, plugPublic(login, "/login", "/logout"),
		plugPages("/app", pages, Session{Cookie: sidCookie, Verify: sessionVerifier(f.sess, &f.tokens), Login: "/login"})}, allowAllSeed([]Interface{Order{}})...)
	all = append(all, opts...)
	// the database of the test gets the tables of this very app, as `ddl` prints them
	var out, errs syncBuffer
	if code := run(t.Context(), []string{"ddl"}, envOf("Z0_TRUSTED_ORIGINS", "https://evil.example"), nil, &out, &errs, []Interface{Order{}}, all...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	url := fromDDL(t, out.String())
	env := envOf("Z0_TRUSTED_ORIGINS", "https://evil.example", "DATABASE_URL", url)
	a, err := newApp(context.Background(), resourcesOf(t, Order{}), env, io.Discard, newConfig(all))
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f.app = a
	return f
}

func (f *pageFix) do(method, target string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.Host = "localhost"
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Add(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	return w
}

// The cookie is read only under the prefix; outside it, the API and /mcp are bearer only.
func TestPagesTheCookieIsReadOnlyUnderThePrefix(t *testing.T) {
	t.Parallel()
	f := newPages(t, plugCrossOrigin("/hook"))
	for _, c := range []struct{ method, path string }{{"GET", "/orders"}, {"POST", "/batch"}, {"POST", "/mcp"}, {"GET", "/apple"}, {"GET", "/openapi.json"}, {"GET", "/"}} {
		w := f.do(c.method, c.path, hdrs(cookieOf("sess"), fetchSame)...)
		if w.Code != 401 || strings.Contains(w.Header().Get("WWW-Authenticate"), "error=") {
			t.Errorf("%s %s with only the cookie: %d %v", c.method, c.path, w.Code, w.Header())
		}
	}
	if n := f.sess.Load(); n != 0 {
		t.Errorf("the session verifier was called %d times outside the prefix", n)
	}
	// a Bearer and a cookie: the Bearer's principal, and the handler sees no session cookie
	if w := f.do("GET", "/orders", hdrs(bearerOf("rest"), []string{"Cookie", sidCookie + "=sess; theme=dark"}, fetchSame)...); w.Code != 200 {
		t.Fatalf("a bearer outside the prefix: %d %s", w.Code, w.Body)
	}
	if n := f.sess.Load(); n != 0 || len(f.seen.outside) != 1 || f.seen.outside[0] != "theme=dark" {
		t.Errorf("outside the prefix the handler saw the cookies %q (verifier calls %d), want only theme=dark", f.seen.outside, n)
	}
	// identity's public logout still gets its own cookie
	f.do("POST", "/logout", hdrs(cookieOf("sess"), fetchSame)...)
	if len(f.seen.logout) != 1 || f.seen.logout[0] != sidCookie+"=sess" {
		t.Errorf("the public /logout saw %q", f.seen.logout)
	}
	// the paths z0 itself serve reach the middleware without the session cookie; the preflight of a WithCrossOrigin path is core's own answer
	// (204), and reaches neither the middleware nor the session
	before := len(f.seen.outside)
	cookies := []string{"Cookie", sidCookie + "=sess; theme=dark"}
	f.do("GET", "/healthz", hdrs(cookies, fetchSame)...)
	f.do("GET", "/_explorer", hdrs(cookies, fetchSame)...)
	pre := f.do("OPTIONS", "/hook", hdrs(cookies, []string{"Origin", "https://evil.example", "Access-Control-Request-Method", "POST"})...)
	seen := f.seen.outside[before:]
	if len(seen) != 2 || pre.Code != 204 || pre.Header().Get("Access-Control-Allow-Methods") != "POST" || f.sess.Load() != 0 {
		t.Fatalf("/healthz and /_explorer reached the middleware %d times, want 2; the preflight of /hook: %d %v (session calls %d), want core's 204", len(seen), pre.Code, pre.Header(), f.sess.Load())
	}
	for i, c := range seen {
		if c != "theme=dark" {
			t.Errorf("request %d of /healthz, /_explorer: the middleware saw the cookies %q, want only theme=dark", i, c)
		}
	}
	// a visitor (WithAnonymous) outside the prefix carries no session cookie either
	v := newPages(t, WithAnonymous(), plugCrossOrigin("/hook"))
	v.do("GET", "/orders", hdrs(cookies, fetchSame)...)
	if len(v.seen.outside) != 1 || v.seen.outside[0] != "theme=dark" || v.sess.Load() != 0 {
		t.Errorf("a visitor: the middleware saw the cookies %q (verifier calls %d), want only theme=dark", v.seen.outside, v.sess.Load())
	}
}

// The raw path: what path.Clean would change is never served by the API's handler, and never passed on.
func TestPagesAPathThatIsNotCleanIsRefused(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, p := range []string{"/app/../orders", "/app/%2e%2e/orders", "/app//orders", "/app/./x", "/app/x/..", "/app//"} {
		for _, h := range [][]string{hdrs(cookieOf("sess"), fetchSame), hdrs(bearerOf("rest"))} {
			if w := f.do("GET", p, h...); w.Code != 404 {
				t.Errorf("GET %s: %d, want 404", p, w.Code)
			}
		}
	}
	if f.seen.pageCount() != 0 || f.seen.mwCount() != 0 || f.sess.Load() != 0 || f.bearer.Load() != 0 {
		t.Errorf("an unclean path reached something: pages %d, middleware %d, verifiers %d %d", f.seen.pageCount(), f.seen.mwCount(), f.sess.Load(), f.bearer.Load())
	}
	// a clean path, its own root and a trailing slash are the pages'; /apple is not under /app
	for _, p := range []string{"/app", "/app/", "/app/orders"} {
		if w := f.do("GET", p, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 200 {
			t.Errorf("GET %s: %d, want the page", p, w.Code)
		}
	}
	if w := f.do("GET", "/apple", hdrs(cookieOf("sess"), fetchSame)...); w.Code != 401 || f.seen.lastPage().path == "/apple" {
		t.Errorf("/apple: %d", w.Code)
	}
}

// Under the prefix an Authorization header of any scheme is the API's, never a fall back to the cookie.
func TestPagesAnAuthorizationHeaderIsNeverAFallBackToTheCookie(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name   string
		values []string
		want   int
	}{{"basic", []string{"Basic eDp5"}, 401}, {"empty", []string{""}, 401}, {"bad bearer", []string{"Bearer nope"}, 401}, {"malformed", []string{"Bearer a b"}, 400}, {"two", []string{"Bearer rest", "Bearer rest"}, 400}} {
		for _, extra := range [][]string{fetchSame, navCross, navSame} {
			req := httptest.NewRequest("GET", "/app/orders", nil)
			req.Host = "localhost"
			req.Header["Authorization"] = c.values
			for i := 0; i+1 < len(extra); i += 2 {
				req.Header.Add(extra[i], extra[i+1])
			}
			req.Header.Add("Cookie", sidCookie+"=sess")
			w := httptest.NewRecorder()
			f.app.ServeHTTP(w, req)
			if w.Code != c.want {
				t.Errorf("%s with %v: %d, want %d", c.name, extra, w.Code, c.want)
			}
		}
	}
	if f.sess.Load() != 0 || f.seen.pageCount() != 0 {
		t.Errorf("the session verifier was called %d times, the page reached %d times", f.sess.Load(), f.seen.pageCount())
	}
	// a good Bearer under the prefix reaches the page as the bearer's principal, and the cookie is not read
	if w := f.do("GET", "/app/orders", hdrs(bearerOf("rest"), cookieOf("nope"), fetchSame)...); w.Code != 200 || f.seen.lastPage().actor != "ann" || f.sess.Load() != 0 {
		t.Errorf("a bearer under the prefix: %d, actor %q, session calls %d", w.Code, f.seen.lastPage().actor, f.sess.Load())
	}
}

// No visitor under the prefix, with WithAnonymous too.
func TestPagesThereIsNoVisitorUnderThePrefix(t *testing.T) {
	t.Parallel()
	f := newPages(t, WithAnonymous())
	for _, c := range []struct {
		name, method string
		hdr          []string
		want         int
	}{
		{"navigating GET, no credential", "GET", navSame, 303},
		{"fetch, no credential", "GET", fetchSame, 401},
		{"curl, no credential", "GET", nil, 401},
		{"cross-site POST with the cookie", "POST", hdrs(cookieOf("sess"), fetchCross, []string{"Origin", "https://evil.example"}), 401},
		{"same-site POST with the cookie", "POST", hdrs(cookieOf("sess"), fetchSite, []string{"Origin", "https://evil.example"}), 401},
	} {
		if w := f.do(c.method, "/app/orders", c.hdr...); w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
	}
	if f.seen.pageCount() != 0 || f.seen.mwCount() != 0 || f.sess.Load() != 0 {
		t.Errorf("a request with no credential reached the page (%d) or the middleware (%d), or the verifier (%d)", f.seen.pageCount(), f.seen.mwCount(), f.sess.Load())
	}
}

// The cookie is read only for the same origin, or a navigating GET or HEAD.
func TestPagesTheCookieIsReadOnlyForTheSameOrigin(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	f.override = true
	evil := []string{"Origin", "https://evil.example"}
	for _, c := range []struct {
		name, method string
		hdr          []string
		want         int
		called       bool
	}{
		{"same-origin POST", "POST", fetchSame, 200, true},
		{"none POST", "POST", fetchNone, 200, true},
		{"cross-site POST, trusted origin", "POST", hdrs(fetchCross, evil), 401, false},
		{"same-site POST, trusted origin", "POST", hdrs(fetchSite, evil), 401, false},
		{"cross-site fetch GET", "GET", hdrs(fetchCross, evil), 401, false},
		{"cross-site navigating GET", "GET", navCross, 200, true},
		{"cross-site navigating HEAD", "HEAD", navCross, 200, true},
		{"cross-site navigating POST", "POST", hdrs(navCross, evil), 401, false},
		{"no fetch metadata (curl)", "GET", nil, 401, false},
		{"Origin alone", "GET", evil, 401, false},
		{"two Sec-Fetch-Site lines", "GET", []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Site", "same-origin"}, 401, false},
		{"two Sec-Fetch-Site lines on a navigation", "GET", []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}, 303, false},
		{"two Sec-Fetch-Mode lines", "GET", []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Mode", "navigate"}, 401, false},
		{"a value in another case", "GET", []string{"Sec-Fetch-Site", "Same-Origin"}, 401, false},
	} {
		before := f.sess.Load()
		hdr := hdrs(cookieOf("sess"), c.hdr)
		w := f.do(c.method, "/app/orders", hdr...)
		if w.Code != c.want || (f.sess.Load() > before) != c.called {
			t.Errorf("%s: %d (called %v), want %d (called %v)", c.name, w.Code, f.sess.Load() > before, c.want, c.called)
		}
		if w.Code == 401 && w.Code == c.want && c.method == "GET" && c.hdr != nil && w.Header().Get("Location") != "" {
			t.Errorf("%s: a 401 with a Location", c.name)
		}
	}
	// a navigating GET that a method-override middleware turns into a POST: the page is still read only, so its write through the api is refused
	if w := f.do("GET", "/app/override", hdrs(cookieOf("sess"), navCross, []string{"X-Method-Override", "POST"})...); w.Code != 403 {
		t.Errorf("a navigating GET turned into a POST by a middleware wrote through the api: %d", w.Code)
	}
}

// Sec-Fetch-Dest: a cross-site or same-site request carries the cookie only as a top-level document navigation, one Sec-Fetch-Dest: document. A frame
// (iframe, frame, embed, object), two Dest lines and none are no credential, and with no credential not even a 303 to the login.
func TestPagesAFramedPageGetsNoSession(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, site := range []string{"cross-site", "same-site"} {
		nav := []string{"Sec-Fetch-Site", site, "Sec-Fetch-Mode", "navigate"}
		for _, c := range []struct {
			name string
			dest []string
			want int
		}{
			{"iframe", []string{"Sec-Fetch-Dest", "iframe"}, 401},
			{"frame", []string{"Sec-Fetch-Dest", "frame"}, 401},
			{"embed", []string{"Sec-Fetch-Dest", "embed"}, 401},
			{"object", []string{"Sec-Fetch-Dest", "object"}, 401},
			{"two Dest lines, document first", []string{"Sec-Fetch-Dest", "document", "Sec-Fetch-Dest", "iframe"}, 401},
			{"two Dest lines, document twice", []string{"Sec-Fetch-Dest", "document", "Sec-Fetch-Dest", "document"}, 401},
			{"none", nil, 401},
			{"another case", []string{"Sec-Fetch-Dest", "Document"}, 401},
			{"document", []string{"Sec-Fetch-Dest", "document"}, 200},
		} {
			for _, m := range []string{"GET", "HEAD"} {
				before := f.sess.Load()
				w := f.do(m, "/app/orders", hdrs(cookieOf("sess"), nav, c.dest)...)
				if called := f.sess.Load() > before; w.Code != c.want || called != (c.want == 200) || (c.want == 401 && w.Header().Get("Location") != "") {
					t.Errorf("%s %s %s: %d (verifier called %v) Location %q, want %d", site, m, c.name, w.Code, called, w.Header().Get("Location"), c.want)
				}
			}
			// without a cookie a framed navigation is no redirect to the login (no login page inside a foreign frame)
			if w := f.do("GET", "/app/orders", hdrs(nav, c.dest)...); (w.Code == 303) != (c.want == 200) || w.Code == 200 {
				t.Errorf("%s %s with no cookie: %d", site, c.name, w.Code)
			}
		}
	}
	// the same origin is as before: a framed page of its own origin is a fetch that carries the cookie (the answer says frame-ancestors)
	for _, dest := range [][]string{{"Sec-Fetch-Dest", "iframe"}, {"Sec-Fetch-Dest", "empty"}, nil, {"Sec-Fetch-Dest", "document", "Sec-Fetch-Dest", "iframe"}} {
		for _, m := range []string{"GET", "POST"} {
			if w := f.do(m, "/app/orders", hdrs(cookieOf("sess"), navSame[:4], dest)...); w.Code != 200 {
				t.Errorf("same-origin %s with Dest %v: %d, want 200", m, dest, w.Code)
			}
		}
	}
	if w := f.do("GET", "/app/orders", hdrs(cookieOf("sess"), fetchNone, []string{"Sec-Fetch-Dest", "iframe"})...); w.Code != 200 {
		t.Errorf("none with Dest iframe: %d", w.Code)
	}
}

// The cookie goes through the admission of a bearer.
func TestPagesTheCookieIsAdmittedAsABearerIs(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		tok  string
		want int // of a fetch; a navigating GET is 303 where this is 401
	}{{"nope", 401}, {"mcpaud", 401}, {"down", 503}, {"panic", 500}, {"noactor", 500}} {
		w := f.do("GET", "/app/orders", hdrs(cookieOf(c.tok), fetchSame)...)
		n := f.do("GET", "/app/orders", hdrs(cookieOf(c.tok), navSame)...)
		wantNav := map[int]int{401: 303}[c.want]
		if wantNav == 0 {
			wantNav = c.want
		}
		if w.Code != c.want || n.Code != wantNav {
			t.Errorf("%s: fetch %d, navigation %d, want %d and %d", c.tok, w.Code, n.Code, c.want, wantNav)
		}
		if c.want == 503 && w.Header().Get("Retry-After") != "1" {
			t.Errorf("503 without Retry-After")
		}
		if strings.Contains(w.Body.String(), "boom") {
			t.Errorf("the panic's value is in the answer")
		}
	}
	if f.seen.pageCount() != 0 {
		t.Errorf("a refused session reached the page")
	}
	// a kind that is no kind is unknown, as for a bearer; and the principal is the one a bearer with the same verifier answer gets
	f.do("GET", "/app/orders", hdrs(cookieOf("robot"), fetchSame)...)
	if r := f.seen.lastPage(); r.actor != "lan" || r.kind != KindUnknown || r.p.Kind != KindUnknown {
		t.Errorf("a principal of an unknown kind: actor %q kind %v principal kind %v", r.actor, r.kind, r.p.Kind)
	}
	f.do("GET", "/app/orders", hdrs(cookieOf("agent"), fetchSame)...)
	if r := f.seen.lastPage(); r.kind != KindAgent {
		t.Errorf("an agent's session is kind %v", r.kind)
	}
	g2 := newPagesWith(t, func(ctx context.Context, tok string) (Principal, error) {
		return Principal{Actor: "lan", Kind: KindPerson, Scopes: []string{"a"}, Audience: restAud, Claims: map[string]any{"token_kind": "browser"}}, nil
	})
	g2.do("GET", "/app/orders", hdrs(cookieOf("x"), fetchSame)...)
	g2.do("GET", "/app/orders", hdrs(bearerOf("x"))...)
	g2.seen.mu.Lock()
	rows := g2.seen.pages
	g2.seen.mu.Unlock()
	if len(rows) != 2 || !rows[0].has || !reflect.DeepEqual(rows[0].p, rows[1].p) || rows[0].kind != rows[1].kind || rows[0].actor != rows[1].actor {
		t.Errorf("the principal of the cookie and of the bearer differ: %+v", rows)
	}
}

// newPagesWith is newPages where the verifier of WithAuth and of the Session is v.
func newPagesWith(t *testing.T, v Verifier) *pageFix {
	t.Helper()
	f := &pageFix{bearer: &atomic.Int32{}, sess: &atomic.Int32{}, seen: &pageSeen{}}
	pages := func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, has := PrincipalFrom(r.Context())
			a := model.ActorFrom(r.Context())
			f.seen.mu.Lock()
			f.seen.pages = append(f.seen.pages, pageRow{method: r.Method, path: r.URL.Path, p: p, has: has, actor: a.ID, kind: a.Kind})
			f.seen.mu.Unlock()
		})
	}
	opts := append([]Option{WithAuth(authRes, v, "https://idp.example.com"), plugPublic(http.NotFoundHandler(), "/login"),
		plugPages("/app", pages, Session{Cookie: sidCookie, Verify: v, Login: "/login"})},
		allowAllSeed([]Interface{Order{}})...)
	a, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig(append(opts, pgStore(t, []Interface{Order{}}, opts...))))
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f.app = a
	return f
}

// Under a prefix the login is under it too, and the page to come back to is the one the browser asked: whether a proxy took the prefix off
// (WithBasePath says it) or this program did (http.StripPrefix). A header names no prefix, and what was taken off is never another host.
func TestPagesUnderAPrefixGoToTheLoginUnderIt(t *testing.T) {
	t.Parallel()
	const page = "/app/x?y=1"
	based, plain := newPages(t, WithBasePath("/base/")).app, newPages(t).app
	cut := func(n int) http.Handler { // what takes the first n bytes of the path off, whatever they are
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r2 := r.Clone(r.Context())
			r2.URL.Path, r2.URL.RawPath = r.URL.Path[n:], ""
			plain.ServeHTTP(w, r2)
		})
	}
	for _, c := range []struct {
		name string
		h    http.Handler
		sent string
		root string
	}{
		{"a proxy took it off", based, page, "/base"},
		{"this program takes it off", http.StripPrefix("/base", plain), "/base" + page, "/base"},
		{"both", http.StripPrefix("/in", based), "/in" + page, "/base/in"},
		{"no prefix", plain, page, ""},
		{"a prefix that is another host", cut(len("//evil.example")), "//evil.example" + page, ""},
		{"a prefix that a browser reads as another host", cut(len(`/\evil.example`)), `/\evil.example` + page, ""},
		{"a slash", cut(1), "/" + page, ""},
	} {
		r := httptest.NewRequest("GET", "http://localhost"+page, nil)
		r.RequestURI = c.sent
		if r.URL.Path = strings.TrimSuffix(c.sent, "?y=1"); c.sent == page {
			r.URL.Path = "/app/x"
		}
		for i := 0; i+1 < len(navSame); i += 2 {
			r.Header.Add(navSame[i], navSame[i+1])
		}
		r.Header.Set("X-Forwarded-Prefix", "/evil")
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, r)
		if want := c.root + "/login?return=" + url.QueryEscape(c.root+page); w.Code != 303 || w.Header().Get("Location") != want {
			t.Errorf("%s: %d Location %q, want 303 %q", c.name, w.Code, w.Header().Get("Location"), want)
		}
	}
}

// No credential, a navigation goes to the login and anything else is a 401.
func TestPagesNoCredentialGoesToTheLoginOrIs401(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, m := range []string{"GET", "HEAD"} {
		w := f.do(m, "/app/invoices/7?a=1&b=x%20y", navSame...)
		want := "/login?return=" + url.QueryEscape("/app/invoices/7?a=1&b=x%20y")
		if w.Code != 303 || w.Header().Get("Location") != want {
			t.Errorf("%s: %d Location %q, want 303 %q", m, w.Code, w.Header().Get("Location"), want)
		}
	}
	if w := f.do("GET", "/app", navCross...); w.Code != 303 || w.Header().Get("Location") != "/login?return=%2Fapp" {
		t.Errorf("the prefix itself: %d %q", w.Code, w.Header().Get("Location"))
	}
	w := f.do("GET", "/app/x", fetchSame...)
	if w.Code != 401 || w.Header().Get("Content-Type") != "application/problem+json" || w.Header().Get("Location") != "" {
		t.Errorf("a fetch with no credential: %d %v", w.Code, w.Header())
	}
	if w := f.do("POST", "/app/x", navSame...); w.Code != 401 {
		t.Errorf("a navigating POST with no credential: %d", w.Code)
	}
	if w := f.do("GET", "/login"); w.Code != 200 || w.Body.String() != "login" {
		t.Errorf("the login without a credential: %d", w.Code)
	}
	if f.bearer.Load() != 0 || f.sess.Load() != 0 || f.seen.pageCount() != 0 {
		t.Errorf("a request with no credential called a verifier or reached the page")
	}
}

// A person who opens "/" is sent to the pages, under the prefix the app is served at, signed in or not, with WithAnonymous too; a program, a script, a frame and
// a write there have the API's answer, as an app with no pages has for everybody. A page of the app's own at "/", which its middleware serves, comes first.
func TestPagesTheBareAddressLeadsAPersonToThem(t *testing.T) {
	t.Parallel()
	signedIn := hdrs(cookieOf("sess"), navSame)
	frame := []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "iframe"}
	for name, c := range map[string]struct {
		app  *App
		root string
	}{
		"as it is":          {newPages(t).app, ""},
		"under a prefix":    {newPages(t, WithBasePath("/base")).app, "/base"},
		"open to a visitor": {newPages(t, WithAnonymous()).app, ""},
	} {
		f := &pageFix{app: c.app}
		for what, hdr := range map[string][]string{"a link": navCross, "typed": {"Sec-Fetch-Site", "none", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}, "signed in": signedIn} {
			for _, m := range []string{"GET", "HEAD"} {
				w := f.do(m, "/?to=//evil.example", append([]string{"Accept", "application/vnd.z0+json", "X-Forwarded-Prefix", "//evil.example"}, hdr...)...)
				if h := w.Header(); w.Code != 303 || h.Get("Location") != c.root+"/app" || h.Get("Cache-Control") != "no-store" || !strings.Contains(strings.Join(h.Values("Vary"), ","), "Sec-Fetch-Mode") {
					t.Errorf("%s, %s %s: %d %v", name, m, what, w.Code, h)
				}
			}
		}
		for what, hdr := range map[string][]string{"a program": nil, "a script": fetchSame, "a frame": frame} {
			if w := f.do("GET", "/", append([]string{"Accept", "application/vnd.z0+json"}, hdr...)...); w.Code != 401 || w.Header().Get("Location") != "" {
				t.Errorf("%s, %s: %d %v", name, what, w.Code, w.Header())
			}
		}
		if w := f.do("GET", "/", append([]string{"Authorization", "Bearer no-such-token"}, navSame...)...); w.Code != 401 {
			t.Errorf("%s, a token in a browser: %d", name, w.Code)
		}
		// a token that is somebody's has the answer of the API, wherever it is sent from: only a request of nobody is led
		for accept, want := range map[string]string{"application/vnd.z0+json": "", "text/html,*/*": c.root + "/_explorer"} {
			if w := f.do("GET", "/", append([]string{"Accept", accept, "Authorization", "Bearer rest"}, navSame...)...); w.Header().Get("Location") != want || want == "" && w.Code != 200 {
				t.Errorf("%s, somebody's token in a browser, %s: %d %v", name, accept, w.Code, w.Header())
			}
		}
		if w := f.do("POST", "/", navSame...); w.Code == 303 {
			t.Errorf("%s, a write: %d", name, w.Code)
		}
	}
	own := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				_, _ = io.WriteString(w, "my shop")
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	if w := newPages(t, WithAnonymous(), own).do("GET", "/", navSame...); w.Code != 200 || w.Body.String() != "my shop" {
		t.Errorf("a page of the app's own at the address: %d %s", w.Code, w.Body)
	}
}

// Two cookies, or a value that is no token, are no credential; quotes are read as net/http reads them.
func TestPagesTheShapeOfTheCookie(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name string
		hdr  []string
		want int
	}{
		{"one", cookieOf("sess"), 200},
		{"quoted", cookieOf(`"sess"`), 200},
		{"among others", []string{"Cookie", "a=b; " + sidCookie + "=sess; c=d"}, 200},
		{"two in one line", []string{"Cookie", sidCookie + "=sess; " + sidCookie + "=sess"}, 303},
		{"two lines", []string{"Cookie", sidCookie + "=sess", "Cookie", sidCookie + "=sess"}, 303},
		{"a space", []string{"Cookie", sidCookie + "=se ss"}, 303},
		{"empty", cookieOf(""), 303},
		{"a comma", cookieOf("a,b"), 303},
		{"another name", []string{"Cookie", "sid=sess"}, 303},
		{"without the prefix of the name", []string{"Cookie", "z0_sid=sess"}, 303},
	} {
		if w := f.do("GET", "/app/x", hdrs(c.hdr, navSame)...); w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
	}
	for _, tok := range f.tokens {
		if tok != "sess" {
			t.Errorf("the verifier was asked about %q", tok)
		}
	}
	if len(f.tokens) != 3 {
		t.Errorf("the verifier was called %d times, want 3 (the three good cookies)", len(f.tokens))
	}
}

// The page sees no Authorization header and no session cookie; its other cookies and headers are kept.
func TestPagesThePageSeesNoCredential(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	f.do("GET", "/app/x", hdrs([]string{"Cookie", "a=b; " + sidCookie + "=sess; c=d", "X-Keep", "yes"}, navSame)...)
	if r := f.seen.lastPage(); r.cookie != "a=b; c=d" || r.keep != "yes" || r.auth != "" || r.actor != "lan" {
		t.Errorf("the page saw %+v", r)
	}
	f.do("GET", "/app/x", hdrs(bearerOf("rest"), cookieOf("zzz"), []string{"X-Keep", "yes"}, fetchSame)...)
	if r := f.seen.lastPage(); r.cookie != "" || r.keep != "yes" || r.auth != "" || r.actor != "ann" {
		t.Errorf("a page reached by a bearer saw %+v", r)
	}
}

// Every answer under the prefix is no-store and varies on the cookie.
func TestPagesEveryAnswerUnderThePrefixIsNoStore(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name, path string
		hdr        []string
		want       int
	}{
		{"200", "/app/x", hdrs(cookieOf("sess"), fetchSame), 200},
		{"a handler that set public", "/app/cache", hdrs(cookieOf("sess"), fetchSame), 200},
		{"303", "/app/x", navSame, 303},
		{"401", "/app/x", fetchSame, 401},
		{"503", "/app/x", hdrs(cookieOf("down"), fetchSame), 503},
		{"500", "/app/x", hdrs(cookieOf("panic"), fetchSame), 500},
		{"404 of an unclean path", "/app/../x", hdrs(cookieOf("sess"), fetchSame), 404},
		{"a bearer", "/app/x", bearerOf("rest"), 200},
		{"a bad bearer", "/app/x", bearerOf("nope"), 401},
	} {
		w := f.do("GET", c.path, c.hdr...)
		vary := strings.Join(w.Header().Values("Vary"), ",")
		if w.Code != c.want || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(vary, "Cookie") || !strings.Contains(vary, "Authorization") {
			t.Errorf("%s: %d Cache-Control %q Vary %q", c.name, w.Code, w.Header().Get("Cache-Control"), vary)
		}
		if c.path == "/app/cache" && !strings.Contains(vary, "Accept") {
			t.Errorf("the Vary of the page was lost: %q", vary)
		}
	}
	// outside the prefix the rule of a bearer is unchanged: private, no-cache, Vary: Authorization only
	if w := f.do("GET", "/orders", bearerOf("rest")...); w.Header().Get("Cache-Control") != "private, no-cache" || strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Cookie") {
		t.Errorf("outside the prefix: %v", w.Header())
	}
}

// Framing: every answer under the prefix refuses to be framed, and a policy of the handler is kept beside z0's directive (a browser applies every
// Content-Security-Policy header, so Add keeps the handler's script-src and Set would erase it).
func TestPagesEveryAnswerUnderThePrefixRefusesFraming(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name, path string
		hdr        []string
		want       int
	}{
		{"200", "/app/x", hdrs(cookieOf("sess"), fetchSame), 200},
		{"a handler with its own policy", "/app/cache", hdrs(cookieOf("sess"), fetchSame), 200},
		{"303", "/app/x", navSame, 303},
		{"401", "/app/x", fetchSame, 401},
		{"503", "/app/x", hdrs(cookieOf("down"), fetchSame), 503},
		{"500", "/app/x", hdrs(cookieOf("panic"), fetchSame), 500},
		{"404 of an unclean path", "/app/../x", hdrs(cookieOf("sess"), fetchSame), 404},
		{"a bearer", "/app/x", bearerOf("rest"), 200},
		{"a bad bearer", "/app/x", bearerOf("nope"), 401},
		{"a framed navigation", "/app/x", hdrs(cookieOf("sess"), navCross[:4], []string{"Sec-Fetch-Dest", "iframe"}), 401},
	} {
		w := f.do("GET", c.path, c.hdr...)
		if w.Code != c.want || !slices.Contains(w.Header().Values("Content-Security-Policy"), "frame-ancestors 'none'") || !slices.Equal(w.Header().Values("X-Frame-Options"), []string{"DENY"}) {
			t.Errorf("%s: %d Content-Security-Policy %q X-Frame-Options %q", c.name, w.Code, w.Header().Values("Content-Security-Policy"), w.Header().Values("X-Frame-Options"))
		}
	}
	w := f.do("GET", "/app/cache", hdrs(cookieOf("sess"), fetchSame)...)
	if !slices.Contains(w.Header().Values("Content-Security-Policy"), "script-src 'self'; frame-ancestors *") {
		t.Errorf("the policy of the handler was erased: %q", w.Header().Values("Content-Security-Policy"))
	}
	// outside the prefix z0 sets neither
	if w := f.do("GET", "/orders", bearerOf("rest")...); w.Header().Get("Content-Security-Policy") != "" || w.Header().Get("X-Frame-Options") != "" {
		t.Errorf("outside the prefix: %v", w.Header())
	}
}

// A declaration that opens a hole is a setup error.
func TestPagesTheDeclarationIsChecked(t *testing.T) {
	t.Parallel()
	v := verifier(&atomic.Int32{})
	ok := func(http.Handler) http.Handler { return http.NotFoundHandler() }
	sess := func(cookie, login string) Session { return Session{Cookie: cookie, Verify: v, Login: login} }
	pub := plugPublic(http.NotFoundHandler(), "/login", "/other/page")
	auth := WithAuth(authRes, v, "https://idp.example.com")
	for _, c := range []struct {
		name string
		opts []Option
		ok   bool
	}{
		{"right", []Option{auth, pub, plugPages("/app", ok, sess(sidCookie, "/login"))}, true},
		{"deeper prefix", []Option{auth, pub, plugPages("/ui/app", ok, sess(sidCookie, "/login"))}, true},
		{"no WithAuth", []Option{pub, plugPages("/app", ok, sess(sidCookie, "/login"))}, false},
		{"twice", []Option{auth, pub, plugPages("/app", ok, sess(sidCookie, "/login")), plugPages("/app", ok, sess(sidCookie, "/login"))}, false},
		{"prefix /", []Option{auth, pub, plugPages("/", ok, sess(sidCookie, "/login"))}, false},
		{"prefix /app/", []Option{auth, pub, plugPages("/app/", ok, sess(sidCookie, "/login"))}, false},
		{"prefix app", []Option{auth, pub, plugPages("app", ok, sess(sidCookie, "/login"))}, false},
		{"prefix empty", []Option{auth, pub, plugPages("", ok, sess(sidCookie, "/login"))}, false},
		{"prefix not clean", []Option{auth, pub, plugPages("/a/../app", ok, sess(sidCookie, "/login"))}, false},
		{"a resource", []Option{auth, pub, plugPages("/orders", ok, sess(sidCookie, "/login"))}, false},
		{"under a resource", []Option{auth, pub, plugPages("/orders/x", ok, sess(sidCookie, "/login"))}, false},
		{"/mcp", []Option{auth, pub, plugPages("/mcp", ok, sess(sidCookie, "/login"))}, false},
		{"/batch", []Option{auth, pub, plugPages("/batch", ok, sess(sidCookie, "/login"))}, false},
		{"/openapi.json", []Option{auth, pub, plugPages("/openapi.json", ok, sess(sidCookie, "/login"))}, false},
		{"/catalogue.json", []Option{auth, pub, plugPages("/catalogue.json", ok, sess(sidCookie, "/login"))}, false},
		{"/_explorer", []Option{auth, pub, plugPages("/_explorer", ok, sess(sidCookie, "/login"))}, false},
		{"/healthz", []Option{auth, pub, plugPages("/healthz", ok, sess(sidCookie, "/login"))}, false},
		{"/.well-known", []Option{auth, pub, plugPages("/.well-known", ok, sess(sidCookie, "/login"))}, false},
		{"under /.well-known", []Option{auth, pub, plugPages("/.well-known/x", ok, sess(sidCookie, "/login"))}, false},
		{"a public path", []Option{auth, pub, plugPages("/login", ok, sess(sidCookie, "/login"))}, false},
		{"over a public path", []Option{auth, pub, plugPages("/other", ok, sess(sidCookie, "/login"))}, false},
		{"WithCrossOrigin under it", []Option{auth, pub, plugCrossOrigin("/app/x"), plugPages("/app", ok, sess(sidCookie, "/login"))}, false},
		{"a cookie without __Host-", []Option{auth, pub, plugPages("/app", ok, sess("sid", "/login"))}, false},
		{"only __Host-", []Option{auth, pub, plugPages("/app", ok, sess("__Host-", "/login"))}, false},
		{"a cookie name with a space", []Option{auth, pub, plugPages("/app", ok, sess("__Host-a b", "/login"))}, false},
		{"a Login that is not public", []Option{auth, pub, plugPages("/app", ok, sess(sidCookie, "/signin"))}, false},
		{"no Login", []Option{auth, pub, plugPages("/app", ok, sess(sidCookie, ""))}, false},
		{"nil pages", []Option{auth, pub, plugPages("/app", nil, sess(sidCookie, "/login"))}, false},
		{"nil Verify", []Option{auth, pub, plugPages("/app", ok, Session{Cookie: sidCookie, Login: "/login"})}, false},
	} {
		a, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig(append(append([]Option(nil), c.opts...), pgStore(t, []Interface{Order{}}, c.opts...))))
		if a != nil {
			a.Close()
		}
		if (err == nil) != c.ok || (err != nil && exitCode(err) != 2) {
			t.Errorf("%s: err %v (exit %d), want ok=%v", c.name, err, exitCode(err), c.ok)
		}
	}
	// a function that makes no handler
	if _, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig([]Option{auth, pub, plugPages("/app", func(http.Handler) http.Handler { return nil }, sess(sidCookie, "/login")), pgStore(t, []Interface{Order{}}, auth, pub,
		plugPages("/app", func(http.Handler) http.Handler { return nil }, sess(sidCookie, "/login")))})); err == nil || exitCode(err) != 2 {
		t.Errorf("a function that made no handler: %v", err)
	}
}

// A request reaches the pages by the mark authenticate gave it, never by its path: a middleware that rewrites the path changes neither.
func TestPagesAreReachedByTheMarkAndNotByThePath(t *testing.T) {
	t.Parallel()
	f := newPages(t, WithAnonymous())
	// a marked request to the pages whose path a middleware sets to the API's is still the page's, and never the API's
	f.rewrite = map[string]string{"/app/x": "/orders"}
	if w := f.do("GET", "/app/x", hdrs(cookieOf("sess"), fetchSame)...); w.Code != 200 || w.Body.String() != "page" || f.seen.lastPage().path != "/orders" {
		t.Errorf("a marked request rewritten to /orders: %d %q, the page saw %q", w.Code, w.Body, f.seen.lastPage().path)
	}
	// a request of the API, a visitor's or a bearer's, whose path a middleware sets under the prefix is never a page's
	f.rewrite = map[string]string{"/orders": "/app/x"}
	n := f.seen.pageCount()
	for _, h := range [][]string{nil, bearerOf("rest")} {
		if w := f.do("GET", "/orders", h...); w.Body.String() == "page" || f.seen.pageCount() != n {
			t.Errorf("a request of the API (%v) rewritten to /app/x reached the page: %d %q", h, w.Code, w.Body)
		}
	}
	// /apple is not under /app, whatever string it starts with
	if w := f.do("GET", "/apple", bearerOf("rest")...); w.Body.String() == "page" || f.seen.pageCount() != n {
		t.Errorf("a bearer on /apple reached the page: %d %q", w.Code, w.Body)
	}
}

// The pages run inside the WithMiddleware chain.
func TestPagesRunInsideTheMiddlewareChain(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	w := f.do("GET", "/app/x", hdrs(cookieOf("sess"), fetchSame)...)
	if w.Header().Get("X-Mw") != "ran" || f.seen.mwCount() != 1 || f.seen.pageCount() != 1 {
		t.Errorf("the middleware: %v, %d, pages %d", w.Header(), f.seen.mwCount(), f.seen.pageCount())
	}
}

// The api of a page carries the page's principal, never Internal or a handler; no /mcp; reads only for a page reached by a read.
func TestPagesTheAPIOfAPage(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	// the page is asked by GET (a read) unless the test says otherwise; it makes the call its query names through the api
	via := func(page, m, to, body string, hdr ...string) *httptest.ResponseRecorder {
		return f.do(page, "/app/call?"+url.Values{"m": {m}, "to": {to}, "body": {body}}.Encode(), hdr...)
	}
	call := func(m, to, body string, hdr ...string) *httptest.ResponseRecorder {
		return via("GET", m, to, body, hdr...)
	}
	// a read: the principal's actor and kind, not Internal, no handler
	if w := call("GET", "/orders", "", hdrs(cookieOf("sess"), navCross)...); w.Code != 200 {
		t.Fatalf("a read through the api: %d %s", w.Code, w.Body)
	}
	s := f.seen
	s.mu.Lock()
	n := len(s.internals)
	var in bool
	var h, a string
	var k Kind
	var pr Principal
	if n > 0 {
		in, h, a, k, pr = s.internals[n-1], s.handlers[n-1], s.actors[n-1], s.kinds[n-1], s.principals[n-1]
	}
	s.mu.Unlock()
	if n == 0 || in || h != "" || a != "lan" || k != KindPerson {
		t.Errorf("the rule saw internal=%v handler=%q actor=%q kind=%v (%d asks)", in, h, a, k, n)
	}
	if page := f.seen.lastPage(); !page.has || !reflect.DeepEqual(pr, page.p) {
		t.Errorf("the api of a page carried the principal %+v, the page had %+v", pr, page.p)
	}
	// /mcp is refused, in every form, for a page that may write (a same-origin POST) and for one that may not
	for _, to := range []string{"/mcp", "//mcp", "/./mcp", "/mcp/../mcp"} {
		if w := via("POST", "POST", to, `{}`, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 403 || !strings.Contains(w.Body.String(), "MCP") {
			t.Errorf("the api of a page reached %s by a POST: %d %s", to, w.Code, w.Body)
		}
		if w := call("GET", to, ``, hdrs(cookieOf("sess"), navSame)...); w.Code != 403 || !strings.Contains(w.Body.String(), "MCP") {
			t.Errorf("the api of a page reached %s by a GET: %d %s", to, w.Code, w.Body)
		}
	}
	// a page reached by GET or HEAD writes nothing: POST, PATCH, DELETE and a move are refused; reads are allowed
	for _, m := range []string{"POST", "PATCH", "DELETE", "PUT"} {
		for _, hdr := range [][]string{hdrs(cookieOf("sess"), navCross), hdrs(cookieOf("sess"), navSame), hdrs(bearerOf("rest"))} {
			if w := call(m, "/orders", `{"number":"X"}`, hdr...); w.Code != 403 {
				t.Errorf("%s through the api of a page reached by a read: %d %s", m, w.Code, w.Body)
			}
		}
	}
	if w := call("POST", "/orders/00000000-0000-4000-8000-000000000000/move", `{}`, hdrs(cookieOf("sess"), navCross)...); w.Code != 403 {
		t.Errorf("a move through the api of a page reached by a read: %d", w.Code)
	}
	if w := call("HEAD", "/orders", "", hdrs(cookieOf("sess"), navCross)...); w.Code != 200 {
		t.Errorf("a HEAD through the api of a page reached by a read: %d", w.Code)
	}
	// a page reached by HEAD is a read too: its writes are refused
	for _, m := range []string{"POST", "PATCH", "DELETE", "PUT"} {
		if w := via("HEAD", m, "/orders", `{"number":"X"}`, hdrs(cookieOf("sess"), navCross)...); w.Code != 403 {
			t.Errorf("%s through the api of a page reached by HEAD: %d", m, w.Code)
		}
	}
	// a page that calls api with a context that is not its request's (no mark) writes and reads nothing, even when the page was reached by a write
	s.mu.Lock()
	asked := len(s.internals)
	s.mu.Unlock()
	for _, m := range []string{"GET", "POST"} {
		q := url.Values{"m": {m}, "to": {"/orders"}, "body": {`{"number":"X"}`}, "ctx": {"none"}}.Encode()
		if w := f.do("POST", "/app/call?"+q, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 403 {
			t.Errorf("%s through the api of a page with no mark: %d %s", m, w.Code, w.Body)
		}
	}
	s.mu.Lock()
	reached := len(s.internals) - asked
	s.mu.Unlock()
	if reached != 0 {
		t.Errorf("a call of a page with no mark reached the rule %d times", reached)
	}
	// a same-origin POST page writes
	if w := via("POST", "POST", "/orders", `{"number":"W"}`, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 201 {
		t.Errorf("a write through the api of a same-origin page: %d %s", w.Code, w.Body)
	}
}

func TestRulesAreOfTheModulesOwn(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{
		harbourTable, firstTable("flow", "core", ""),
		`{"name":"extra","resource":"sailor","table":{},"extend":true}`,
		`{"name":"first","resource":"sailor","record":{}}`,
		flowSeed("foreign", `{"trigger":{"type":"harbour.create"}}`),
		flowSeed("foreign", `{"trigger":{"at":{"resource":"harbour","field":"arrival"}}}`),
		flowSeed("foreign", `{"steps":[{"operationId":"create_harbour"}]}`),
		flowSeed("foreign", `{"steps":[{"compensate":{"operationId":"delete_harbour"}}]}`),
		flowSeed("foreign", `{"steps":[{"each":{"operationId":"list_harbours"}}]}`),
		flowSeed("foreign", `{"steps":[{"each":{"operationId":"list_sailors"},"steps":[{"operationId":"create_harbour"}]}]}`),
		flowSeed("foreign", `{"steps":[{"wait":{"record":{"resource":"harbour"},"until":{"field":"n","eq":"x"}}}]}`),
	} {
		_, o := WithPlugin(Plugin{Name: "crew", Schemas: []Interface{Sailor{}}, Rules: platform.Of([]byte("[" + entry + "]"))})
		c := newConfig([]Option{o})
		rs, err := c.resources([]Interface{Harbour{}})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.rulesFault(rs); err == nil || !strings.Contains(err.Error(), "crew") {
			t.Errorf("entry %s: %v", entry, err)
		}
	}
}

func TestOnlyTheFirstTablesOfModulesExcludeChoices(t *testing.T) {
	t.Parallel()
	_, third := WithPlugin(Plugin{Name: "third", Schemas: []Interface{Harbour{}}})
	c := newConfig([]Option{crew(nil, sailorTable), third})
	rs, err := c.resources(nil)
	if err != nil {
		t.Fatal(err)
	}
	set := c.readyMade(rs)
	for _, resource := range []string{"sailor", "lookout", "harbour"} {
		v := set.View(resource)
		_, _, ok, err := set.Make(resource, map[string]any{"template": map[string]any{"name": "owners"}})
		if resource == "sailor" {
			if !ok || err == nil || !strings.Contains(err.Error(), "crew") || len(v.Templates) != 0 {
				t.Errorf("a first table: %v, %v", v, err)
			}
		} else if !ok || err != nil || len(v.Templates) != 5 {
			t.Errorf("no first table for %s: %v, %v", resource, v, err)
		}
	}
}

func TestAPluginWithANeedStartsClosedAndOpens(t *testing.T) {
	t.Parallel()
	openCrew(t)
}

//testhygiene:serial slog.SetDefault: it reads the process log
func TestAnOwnerPutsATableInForceThatLeavesANeedUnmet(t *testing.T) {
	write, activate := openCrew(t)
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	activate(noTable("sailor", "closed"))
	for _, want := range []string{"WARN", "crew", "sailor", "create", "an owner chooses the rule on the screen, over the API or over MCP"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("activation warning lacks %q: %s", want, logs.String())
		}
	}
	if err := write(); !errors.Is(err, ErrForbidden) {
		t.Fatalf("after: %v", err)
	}
}

func openCrew(t *testing.T) (func() error, func(string)) {
	t.Helper()
	u := fromDDL(t, crewDDL(t))
	h, o := WithPlugin(Plugin{Name: "crew", Schemas: []Interface{Sailor{}, Lookout{}}, Handler: Handler{Needs: crewNeeds}})
	code, out, _, errs := lookAll(t, u, "ann", []Interface{Harbour{}}, o)
	if code != 0 || !strings.Contains(out, `the handler "crew"`) || !strings.Contains(out, "MCP") {
		t.Errorf("check: %d %s %s", code, out, errs)
	}
	var log syncBuffer
	c := newConfig([]Option{o})
	rs, err := c.resources([]Interface{Harbour{}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", "ann"), &log, c)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	for _, want := range []string{`warning: the handler "crew"`, "sailor", "create", "an owner chooses the rule on the screen, over the API or over MCP"} {
		if !strings.Contains(log.String(), want) || !strings.Contains(out, strings.TrimPrefix(want, "warning: ")) {
			t.Errorf("missing %q in start or check: %s / %s", want, log.String(), out)
		}
	}
	write := func() error {
		return Do(a.Context(t.Context()), AsHandler(h), func(tx Tx) error { _, e := tx.Create("sailor", map[string]any{"n": "test"}); return e })
	}
	if err := write(); !errors.Is(err, ErrForbidden) {
		t.Fatalf("before: %v", err)
	}
	ask := via(model.WithActor(t.Context(), model.Actor{ID: "ann", Kind: KindPerson}), a)
	post := func(path string, body any) string {
		var headers []string
		if strings.HasSuffix(path, "/activate") {
			_, rec := ask("GET", strings.TrimSuffix(path, "/activate"), nil)
			headers = []string{"If-Match", fmt.Sprintf(`"%.0f"`, defOfJSON(t, rec)["version"])}
		}
		code, b := ask("POST", path, body, headers...)
		if code < 200 || code >= 300 {
			t.Fatalf("%s: %d %s", path, code, b)
		}
		return defOfJSON(t, b)["id"].(string)
	}
	d := post("/decisions", map[string]any{"name": "sailors", "resource": "sailor"})
	activate := func(entry string) {
		v := post("/decision_versions", map[string]any{"decision_id": d, "table": defOfJSON(t, entry)["table"]})
		post("/decisions/"+d+"/activate", map[string]any{"active_version_id": v})
	}
	activate(sailorTable)
	if err := write(); err != nil {
		t.Fatal(err)
	}
	return write, activate
}

func moduleBuild(t *testing.T, src string, vendor bool) string {
	t.Helper()
	d := t.TempDir()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for f, content := range map[string]string{"go.mod": "module example.com/x\n\ngo 1.27.5\n\nrequire github.com/agentum-cloud/z0 v0.0.0\nreplace github.com/agentum-cloud/z0 => " + root + "\n", "main.go": src} {
		if err := os.WriteFile(d+"/"+f, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(src, "example.com/x/app") {
		if err := os.Mkdir(d+"/app", 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d+"/app/schema.go", []byte(`package app
import "github.com/agentum-cloud/z0"
type Note struct{ z0.Schema }
func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text")} }`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := generate.Generate(d + "/app/..."); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		cmd := osexec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = d
		cmd.Env = append(os.Environ(), "GOWORK=off")
		b, e := cmd.CombinedOutput()
		return string(b), e
	}
	if vendor {
		if out, e := run("mod", "tidy"); e != nil {
			t.Fatal(out, e)
		}
		if out, e := run("mod", "vendor"); e != nil {
			t.Fatal(out, e)
		}
	}
	mode := "-mod=mod"
	if vendor {
		mode = "-mod=vendor"
	}
	out, e := run("build", mode, ".")
	if e == nil {
		t.Error("program built")
	}
	return out
}

func TestAModuleOutsideZ0CannotNameTheDoor(t *testing.T) {
	t.Parallel()
	for _, vendor := range []bool{false, true} {
		out := moduleBuild(t, `package main
 import "github.com/agentum-cloud/z0/internal/platform"
 func main(){_ = platform.Of(nil)}`, vendor)
		if !strings.Contains(out, "use of internal package github.com/agentum-cloud/z0/internal/platform not allowed") {
			t.Error(out)
		}
	}
}

func TestAProgramThatBringsARuleDoesNotBuild(t *testing.T) {
	t.Parallel()
	out := moduleBuild(t, `package main
 import "github.com/agentum-cloud/z0"
 import "example.com/x/app"
 func main(){
 _ = z0.WithSeed(nil)
 _ = z0.Plugin{Seed:nil}
 _ = app.Seed
 }`, false)
	for _, want := range []string{"undefined: z0.WithSeed", "unknown field Seed in struct literal of type z0.Plugin", "undefined: app.Seed"} {
		if !strings.Contains(out, want) {
			t.Error(out)
		}
	}
}

func TestAModulesTypeIsNotReplaced(t *testing.T) {
	t.Parallel()
	type Sailor struct{ ableSailor }
	schemas := []Interface{Harbour{}, Sailor{}}
	for _, cmd := range []string{"ddl", "check", "serve"} {
		var out, err syncBuffer
		if code := run(t.Context(), []string{cmd}, envOf(), nil, &out, &err, schemas, crew(nil, sailorTable)); code != 2 || !strings.Contains(err.String(), "embeds") || !strings.Contains(err.String(), "crew") || !strings.Contains(err.String(), "Sailor") ||
			!strings.Contains(err.String(), "current version") || !strings.Contains(err.String(), "copy") || !strings.Contains(err.String(), "migrate lint -n 1") {
			t.Errorf("%s: %d %s", cmd, code, err.String())
		}
	}
}

// Even a program in the same tree has no test fixtures outside go test.
func TestANonTestCannotUseFixtures(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/go.mod", []byte("module github.com/agentum-cloud/z0/checkfixture\n\ngo 1.27.5\nrequire github.com/agentum-cloud/z0 v0.0.0\nreplace github.com/agentum-cloud/z0 => "+root+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file := dir + "/main.go"
	if err := os.WriteFile(file, []byte(`package main
 import "github.com/agentum-cloud/z0/internal/platform"
 func main(){platform.Fixture(nil)}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := osexec.CommandContext(t.Context(), "go", "run", "-mod=mod", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "platform.Fixture is for tests alone") {
		t.Errorf("%v: %s", err, out)
	}
	if err := os.WriteFile(file, []byte(`package main
 import "github.com/agentum-cloud/z0/pgtest"
 func main(){ _ = pgtest.DSN() }`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd = osexec.CommandContext(t.Context(), "go", "run", "-mod=mod", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "pgtest.DSN is for tests alone") {
		t.Errorf("%v: %s", err, out)
	}

}

func TestApplicationGetsNoConnection(t *testing.T) {
	t.Parallel()
	for _, typ := range []reflect.Type{reflect.TypeFor[Tx](), reflect.TypeFor[Host]()} {
		for _, f := range reflect.VisibleFields(typ) {
			if f.IsExported() && (f.Name == "Pool" || strings.Contains(f.Type.String(), "pgx")) {
				t.Error(typ, f.Name)
			}
		}
		ptr := reflect.PointerTo(typ)
		for i := 0; i < ptr.NumMethod(); i++ {
			m := ptr.Method(i)
			if m.Name == "SQL" || strings.Contains(m.Type.String(), "pgx") {
				t.Error(typ, m.Name)
			}
		}
	}
}

// Confirmation is available only on a cookie POST. Each attempt consumes the
// check, including a refused attempt for another account.
func TestPagesConfirmationChecksOneDirectLogin(t *testing.T) {
	t.Parallel()
	person := func(actor, kind string) Principal {
		return Principal{Actor: actor, Audience: restAud, Kind: KindPerson, Claims: map[string]any{"token_kind": kind}}
	}
	s := Session{Cookie: sidCookie, Verify: func(context.Context, string) (Principal, error) {
		return person("ann", "session"), nil
	}}
	a := authConfig{resource: authRes, pages: &pagesConfig{session: s}, verify: func(_ context.Context, actor string) (Principal, error) {
		return person(actor, "access"), nil
	}}
	for _, tc := range []struct {
		method, actor string
		allow         bool
	}{{"GET", "ann", false}, {"POST", "bob", false}, {"POST", "ann", true}} {
		req := httptest.NewRequest(tc.method, "/app/confirm", nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: sidCookie, Value: "sess"})
		called := false
		a.pageSession(httptest.NewRecorder(), req, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			called = true
			ctx, ok := platform.Confirm(r.Context(), tc.actor)
			if ok != tc.allow {
				t.Errorf("%s for %s: accepted %v", tc.method, tc.actor, ok)
			}
			if p, found := PrincipalFrom(ctx); ok && (!found || p.Actor != "ann" || p.Claims["token_kind"] != "access") {
				t.Error("confirmation did not use the matching direct login")
			}
			if _, again := platform.Confirm(r.Context(), "ann"); again {
				t.Error("reused confirmation")
			}
		}), "", func(status int, _, _ string) { t.Fatalf("page refused: %d", status) })
		if !called {
			t.Fatal("page was not reached")
		}
	}
}
