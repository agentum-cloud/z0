// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
	var c config // the seed rows name the handler app_mod, and a row naming no registered handler is refused (RT83 A3): register it unless the test did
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
	t.Cleanup(pool.Close)
	a, err := newEnv(processEnv(opts), schemas, append(modSeed(), append([]Option{WithPool(pool), quick}, opts...)...)...)
	if a != nil {
		t.Cleanup(a.Close)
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
	_, noOp := plugHandler(Handler{Name: "app_third", Needs: []Need{{"mod_note", OpList}}}) // a get is a Need's since G5e (the read check A makes); a list is none
	_, h := plugHandler(Handler{Name: "app_mod", Func: (&sink{}).handle})
	for name, c := range map[string]struct {
		opts []Option
		want string
	}{
		"twice":   {[]Option{o1, o2}, "given to two handlers"},
		"handler": {[]Option{o1, h}, "given to two handlers"},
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
		if err == nil || !strings.Contains(err.Error(), "given to two handlers") {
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

// A1, A3 (L6 one_authority_two_transports, hook_writes_inherit): one name with a Func and a handle sends ONE request on both transports: the
// api write-back and the Do of AsHandler are kind unknown with the mark and no actor, and a Hook's writes keep the mark on both (18.4a: the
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

// A2 (L6 one_name_one_request, replaces G14 one_name_two_paths): for ONE name with a Func and a handle, a row on the kind service refuses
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

// A version the Do itself activates decides the Do's later writes: the write after it is refused (the same Do's write before it, and the
// same write with no activation, pass).
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAVersionTheDoActivatedDecidesItsLaterWrites(t *testing.T) {
	a, pool := modApp(t, owned)
	ctx := a.Context(t.Context())
	owner := Principal{Actor: tableOwner, Kind: KindPerson}
	var before, after error
	var dec, draft string // a record is written once in a Do: the draft is made in another
	if err := Do(ctx, As(owner), func(tx Tx) error {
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
	err := Do(ctx, As(owner), func(tx Tx) error {
		_, before = tx.Create("mod_line", map[string]any{"memo": "before"})
		if _, err := tx.Action("decision", dec, "activate", map[string]any{"active_version_id": draft}); err != nil {
			return err
		}
		_, after = tx.Create("mod_line", map[string]any{"memo": "after"})
		return nil
	})
	if before != nil || !errors.Is(after, ErrForbidden) || !errors.Is(err, ErrForbidden) {
		t.Errorf("before %v, after %v, Do %v: want nil, ErrForbidden, ErrForbidden", before, after, err)
	}
	if n := rowsIn(t, pool, "mod_lines"); n != 0 {
		t.Errorf("%d lines committed by a Do that failed", n)
	}
	if err := Do(ctx, As(owner), create("mod_line", map[string]any{"memo": "plain"})); err != nil {
		t.Errorf("without the activation the write is refused: %v", err)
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

	// A3: a handler's api write is the module's own request, as its Do is: the writes its Hook asks for keep the mark (18.4a; they were unmarked)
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
	if err := Do(ctx, As(owner), func(tx Tx) error {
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
	err := Do(ctx, As(owner), func(tx Tx) error {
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
