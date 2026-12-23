// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// One owner per resource, and the code decides who opens a sealed Secret (Sealed: one_owner, hook_opens_own, as_code_decides,
// foreign_code_blind, plugin_as_app_principal_refused). The code of a Do is the code mark of the context it starts from under As, and the
// handler's under AsHandler; every point where z0 hands a context to code sets it again.

// Vial is the app's own resource: a write of it is delivered to the handler of keeper.
type Vial struct{ Schema }

func (Vial) Fields() []Field { return []Field{String("name").MaxLen(40)} }

// Wick is keeper's, Lamp the app's: the Hook of each reads the hoard and the kist its body names, as raw reads, and records what it got.
type Wick struct{ Schema }

func (Wick) Fields() []Field { return seeFields() }
func (Wick) Hook() Hook      { return seeHook("wick") }

type Lamp struct{ Schema }

func (Lamp) Fields() []Field { return seeFields() }
func (Lamp) Hook() Hook      { return seeHook("lamp") }

func seeFields() []Field {
	return []Field{String("name").MaxLen(80), String("hoard").MaxLen(36).Optional(), String("kist").MaxLen(36).Optional()}
}

func init() {
	for _, s := range []Interface{Vial{}, Wick{}, Lamp{}, Claim{}, RefundRequest{}} {
		if _, has := rowsOf[reflect.TypeOf(s)]; !has {
			rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
		}
	}
}

// codeRead is what the code behind a context read of the Secrets of a hoard (keeper's) and a kist (the app's), and under which code mark.
type codeRead struct {
	code        string
	hoard, kist any
}

// hookSeen is what each Hook read, by "<resource>:<name of the record>".
var hookSeen sync.Map

func seeHook(res string) Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		r := ReaderFrom(ctx)
		h, _, err := r.Get("hoard", str(rec["hoard"]))
		if err != nil {
			return err
		}
		k, _, err := r.Get("kist", str(rec["kist"]))
		if err != nil {
			return err
		}
		hookSeen.Store(res+":"+str(rec["name"]), codeRead{model.CodeFrom(ctx), h["n"], k["pin"]})
		return nil
	}
}

// codeProbe is the code of a hand-over point: it runs a Do of As(the app's owner) from the context it was handed, makes a hoard, a kist, a
// wick, a lamp and an approval request, and records what a raw read of each gave.
type codeProbe struct {
	mu   sync.Mutex
	got  map[string]codeRead
	secs map[string]any // the `secrets` of the approval request, by point (nil: left out)
	errs map[string]error
}

func newProbe() *codeProbe {
	return &codeProbe{got: map[string]codeRead{}, secs: map[string]any{}, errs: map[string]error{}}
}

func (p *codeProbe) fresh(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, seen := p.errs[name]
	p.errs[name] = nil
	return !seen
}

func (p *codeProbe) failed(name string, err error) {
	p.mu.Lock()
	p.errs[name] = err
	p.mu.Unlock()
}

func (p *codeProbe) has(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.got[name]
	return ok
}

// read makes the records in the Do of tx and records what its Get of each answers.
func (p *codeProbe) read(name string, tx Tx) error {
	hr, err := tx.Create("hoard", map[string]any{"name": name, "n": "H-" + name})
	if err != nil {
		return err
	}
	kr, err := tx.Create("kist", map[string]any{"name": name, "pin": "K-" + name})
	if err != nil {
		return err
	}
	hid, kid := str(hr["id"]), str(kr["id"])
	h, _, err := tx.Get("hoard", hid)
	if err != nil {
		return err
	}
	k, _, err := tx.Get("kist", kid)
	if err != nil {
		return err
	}
	for _, r := range []string{"wick", "lamp"} { // a Hook of each owner, nested in this Do
		if _, err := tx.Create(r, map[string]any{"name": name, "hoard": hid, "kist": kid}); err != nil {
			return err
		}
	}
	req := model.NewID()
	sealed, err := testKeys.SealValue(model.ResApprovalRequest, "secrets", req, map[string]any{"pin": "digest-0"})
	if err != nil {
		return err
	}
	if _, err := tx.SQL().Exec(tx.Context(), `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, secrets, authors, expires_at, status)
		VALUES ($1, 1, now(), now(), 'create', 'kist', NULL, '{"pin":true}'::jsonb, $2, '[]', now() + interval '1 day', 'open')`, req, sealed); err != nil {
		return err
	}
	ar, found, err := tx.Get("approval_request", req)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("the approval request is not there")
	}
	p.mu.Lock()
	p.got[name], p.secs[name] = codeRead{model.CodeFrom(tx.Context()), h["n"], k["pin"]}, ar["secrets"]
	p.mu.Unlock()
	return nil
}

// do is read in a Do of As(a person) from ctx, once for each name.
func (p *codeProbe) do(name string, ctx context.Context) error {
	if !p.fresh(name) {
		return nil
	}
	err := Do(ctx, As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error { return p.read(name, tx) })
	if err != nil {
		p.failed(name, err)
	}
	return err
}

func (p *codeProbe) route(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := p.do(name, r.Context()); err != nil {
			http.Error(w, "probe failed", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
}

// probeStorage is a Storage that keeps its bytes in memory and is a hand-over point: Put and Open probe.
type probeStorage struct {
	p     *codeProbe
	mu    sync.Mutex
	files map[string][]byte
}

type readSeekCloser struct{ *bytes.Reader }

func (readSeekCloser) Close() error { return nil }

func (s *probeStorage) Put(ctx context.Context, id string, r io.Reader) (int64, string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, "", err
	}
	s.mu.Lock()
	if s.files == nil {
		s.files = map[string][]byte{}
	}
	s.files[id] = b
	s.mu.Unlock()
	sum := sha256.Sum256(b)
	_ = s.p.do("keeper:put", ctx)
	return int64(len(b)), hex.EncodeToString(sum[:]), nil
}

func (s *probeStorage) Open(ctx context.Context, id string) (io.ReadSeekCloser, error) {
	s.mu.Lock()
	b := s.files[id]
	s.mu.Unlock()
	_ = s.p.do("keeper:open", ctx)
	return readSeekCloser{bytes.NewReader(b)}, nil
}

func (s *probeStorage) Delete(ctx context.Context, _ string) error {
	return s.p.do("keeper:delete", ctx)
}

// A Do of As(p) is the code that started it, whoever p is. Each point where z0 hands a context to code marks it with the code's owner: a plugin's
// Start, Prune, route, page (Pages and Session.Verify), Storage, handler (Func) and a Hook of its resource, the app's own code (its middleware too,
// whatever mark the context handed to ServeHTTP carried), the verifier given to WithAuth
// (core's mark, which owns no resource). A plugin's code through As(the app's owner) opens the Secrets of its own resources, never the app's; the
// app's own code opens the app's, never a plugin's; a plugin that owns neither reads neither; the verifier reads none, and no code reads the
// `secrets` of core's approval request. A Hook is its own resource's code, whatever Do wrote the record it is called for, and the write of a
// plugin's As(p) has no $request.handler.
// Law: Sealed.as_code_decides
// Law: Sealed.hook_opens_own
// Law: Sealed.foreign_code_blind
// Law: Sealed.plugin_as_app_principal_refused
func TestADoOfAsIsTheCodeThatStartedIt(t *testing.T) {
	t.Parallel()
	tuneOf(t).purgeEvery.Set(20 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0) })
	p := newProbe()
	var seedHoard, seedKist string // the records the Match of keeper reads
	var matched sync.Map           // what the Match of keeper read, by name of the point
	st := &probeStorage{p: p}
	keeperH, keeperOpt := WithPlugin(Plugin{
		Name: "keeper", Schemas: []Interface{Hoard{}, Wick{}},
		Handler: Handler{
			Resources: []string{"vial"},
			Func:      func(ctx context.Context, _ http.Handler, _ Event) error { return p.do("keeper:func", ctx) },
			Match: func(ctx context.Context, req Request) []string {
				if seedHoard == "" || req.Op != OpCreate {
					return nil
				}
				r := ReaderFrom(ctx)
				h, _, _ := r.Get("hoard", seedHoard)
				k, _, _ := r.Get("kist", seedKist)
				doErr := Do(ctx, As(Principal{Actor: "ann"}), func(Tx) error { return nil }) // a Match runs no Do
				matched.Store("keeper:match", codeRead{model.CodeFrom(ctx), h["n"], k["pin"]})
				matched.Store("keeper:match:do", doErr != nil)
				return []string{"probe"} // no tag, no row for the handler
			},
		},
		Routes: []Route{
			{Method: http.MethodGet, Path: "/keeper/probe", ID: "keeper_probe", Public: true, Handler: p.route("keeper:route")},
			{Method: http.MethodGet, Path: "/login", ID: "keeper_login", Public: true, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "login") })},
		},
		Pages:       func(http.Handler) http.Handler { return p.route("keeper:page") },
		PagesPrefix: "/app",
		Session: Session{Cookie: sidCookie, Login: "/login", Verify: func(ctx context.Context, tok string) (Principal, error) {
			if tok == "probe" {
				_ = p.do("keeper:verify", ctx)
			}
			return Principal{Actor: "ann", Kind: KindPerson, Audience: restAud}, nil
		}},
		Storage: st,
		Start:   func(ctx context.Context) error { return p.do("keeper:start", ctx) },
		Prune:   func(ctx context.Context) error { _ = p.do("keeper:prune", ctx); return nil },
	})
	_, spyOpt := WithPlugin(Plugin{
		Name:   "spy",
		Routes: []Route{{Method: http.MethodGet, Path: "/spy/probe", ID: "spy_probe", Public: true, Handler: p.route("spy:route")}},
		Start:  func(ctx context.Context) error { return p.do("spy:start", ctx) },
	})
	handlers := map[string][]string{} // the $request.handler of every question the rule of the wick was asked, by the name of the record
	asker := withSpy("wick", func(_ context.Context, req Request) {
		name := str(req.New["name"])
		if name == "" {
			name = str(req.Old["name"])
		}
		p.mu.Lock()
		handlers[name] = append(handlers[name], req.Handler)
		p.mu.Unlock()
	})
	verify := func(ctx context.Context, tok string) (Principal, error) {
		if tok == "probe" {
			_ = p.do("auth", ctx)
		}
		return Principal{Actor: "ann", Kind: KindPerson, Audience: restAud}, nil
	}
	mw := WithMiddleware(func(next http.Handler) http.Handler { // the app's own code, whatever mark the context it was handed carried
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Probe") == "middleware" {
				_ = p.do("app:middleware", r.Context())
			}
			next.ServeHTTP(w, r)
		})
	})
	f := newAuth(t, verify, []Interface{Kist{}, Hoard{}, Vial{}, Wick{}, Lamp{}, Claim{}}, withTuning(tuneOf(t)), keeperOpt, spyOpt, asker, mw)
	appCtx := f.app.Context(t.Context())

	// the app's own code, and a Do as the handler of keeper
	if err := p.do("app", appCtx); err != nil {
		t.Fatalf("the app's own Do: %v", err)
	}
	err := Do(appCtx, AsHandler(keeperH), func(tx Tx) error { return p.read("keeper:handler", tx) })
	if err != nil {
		t.Fatalf("a Do as the handler of keeper: %v", err)
	}
	err = Do(appCtx, As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error {
		h, err := tx.Create("hoard", map[string]any{"name": "seed", "n": "H-seed"})
		if err != nil {
			return err
		}
		k, err := tx.Create("kist", map[string]any{"name": "seed", "pin": "K-seed"})
		seedHoard, seedKist = str(h["id"]), str(k["id"])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// the other points, each driven by a request or by the app's own loop
	for path, want := range map[string]int{"/keeper/probe": 200, "/spy/probe": 200} {
		if w := f.do("GET", path); w.Code != want {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := f.do("GET", "/app/x", hdrs(fetchSame, cookieOf("probe"))...); w.Code != 200 {
		t.Errorf("a page with the session of the probe: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/vials", bearerOf("probe")...); w.Code != 200 {
		t.Errorf("a request with the token of the probe: %d %s", w.Code, w.Body)
	}
	// a program that embeds the App hands ServeHTTP a context kept from a plugin's code: the mark is set again to the app's
	marked := httptest.NewRequestWithContext(model.WithCode(t.Context(), "keeper"), "GET", "/vials", nil)
	marked.Host = "localhost"
	marked.Header.Set("X-Probe", "middleware")
	marked.Header.Set("Authorization", bearerOf("rest")[1])
	f.app.ServeHTTP(httptest.NewRecorder(), marked)
	if w := f.send(t, "/vials", `{"name":"v"}`, bearerOf("rest")...); w.Code != 201 {
		t.Fatalf("a vial: %d %s", w.Code, w.Body)
	}
	png := "\x89PNG\r\n\x1a\n"
	up := httptest.NewRequest("POST", "/claims/receipt/upload", strings.NewReader(png))
	up.Host = "localhost"
	up.Header.Set("Content-Type", "image/png")
	up.Header.Set("Authorization", bearerOf("rest")[1])
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, up)
	var file struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &file); w.Code != 201 || err != nil {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	var claim struct{ ID string }
	c := f.send(t, "/claims", `{"title":"t","receipt":"`+file.ID+`"}`, bearerOf("rest")...)
	if err := json.Unmarshal(c.Body.Bytes(), &claim); c.Code != 201 || err != nil {
		t.Fatalf("claim: %d %s", c.Code, c.Body)
	}
	if w := f.do("GET", "/claims/"+claim.ID+"/receipt/download", bearerOf("rest")...); w.Code != 200 || w.Body.String() != png {
		t.Errorf("download: %d %q", w.Code, w.Body)
	}
	// the Delete of the plugin's Storage, called as the sweep calls it
	if err := newConfig([]Option{keeperOpt}).storage.Delete(appCtx, "x"); err != nil {
		t.Errorf("the Delete of keeper's Storage: %v", err)
	}
	for _, name := range []string{"keeper:func", "keeper:prune"} {
		eventually(t, name+" ran", func() bool { return p.has(name) })
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	for name, err := range p.errs {
		if err != nil {
			t.Errorf("%s: its Do failed: %v", name, err)
		}
	}
	hoardOf, kistOf := func(n string) any { return "H-" + n }, func(n string) any { return "K-" + n }
	for name, want := range map[string]codeRead{
		"app":            {"", nil, kistOf("app")},                   // the app's own code opens the app's Secrets, not a plugin's
		"app:middleware": {"", nil, kistOf("app:middleware")},        // a middleware is the app's, whatever mark the context of ServeHTTP had
		"keeper:page":    {"keeper", hoardOf("keeper:page"), nil},    // the handler Pages returns is the plugin's
		"keeper:handler": {"keeper", hoardOf("keeper:handler"), nil}, // a Do as keeper's handler
		"keeper:start":   {"keeper", hoardOf("keeper:start"), nil},   // a plugin's code through As(p): its own Secrets, never the app's
		"keeper:prune":   {"keeper", hoardOf("keeper:prune"), nil},
		"keeper:route":   {"keeper", hoardOf("keeper:route"), nil},
		"keeper:func":    {"keeper", hoardOf("keeper:func"), nil},
		"keeper:verify":  {"keeper", hoardOf("keeper:verify"), nil},
		"keeper:put":     {"keeper", hoardOf("keeper:put"), nil},
		"keeper:open":    {"keeper", hoardOf("keeper:open"), nil},
		"keeper:delete":  {"keeper", hoardOf("keeper:delete"), nil},
		"spy:start":      {"spy", nil, nil}, // a plugin that owns neither resource reads neither
		"spy:route":      {"spy", nil, nil},
		"auth":           {model.NoOwner, nil, nil}, // the verifier given to WithAuth: core's mark, which owns no resource
	} {
		got, ok := p.got[name]
		if !ok {
			t.Errorf("%s: the point read nothing", name)
			continue
		}
		if got != want {
			t.Errorf("%s: code %q read hoard %v and kist %v, want code %q hoard %v kist %v", name, got.code, got.hoard, got.kist, want.code, want.hoard, want.kist)
		}
		if s := p.secs[name]; s != nil {
			t.Errorf("%s: a Do read the secrets of an approval request: %v", name, s)
		}
		// the Hook of each owner, nested in that Do, is its own resource's code whatever code wrote the record
		if w, ok := hookSeen.Load("wick:" + name); !ok || w != (codeRead{"keeper", hoardOf(name), nil}) {
			t.Errorf("%s: the Hook of keeper's wick read %v (%v), want keeper's code with its hoard and no kist", name, w, ok)
		}
		if l, ok := hookSeen.Load("lamp:" + name); !ok || l != (codeRead{"", nil, kistOf(name)}) {
			t.Errorf("%s: the Hook of the app's lamp read %v (%v), want the app's code with its kist and no hoard", name, l, ok)
		}
		// $request.handler of the write of a plugin's (or the app's) As(p) is empty, of a handler's own Do its name
		wantHandler := ""
		if name == "keeper:handler" {
			wantHandler = "keeper"
		}
		if len(handlers[name]) == 0 {
			t.Errorf("%s: the rule of the wick was asked of no request", name)
			continue
		}
		for _, h := range handlers[name] {
			if h != wantHandler {
				t.Errorf("%s: $request.handler is %q, want %q", name, h, wantHandler)
			}
		}
	}
	// the Match of keeper reads as keeper's code, and runs no Do
	if m, ok := matched.Load("keeper:match"); !ok || m != (codeRead{"keeper", "H-seed", nil}) {
		t.Errorf("the Match of keeper read %v (%v), want keeper's code with its hoard and no kist", m, ok)
	}
	if refused, _ := matched.Load("keeper:match:do"); refused != true {
		t.Errorf("a Do inside a Match: refused %v, want true", refused)
	}
}

// Two different plugins that list one resource in their Schemas are refused at the start, exit 2, whether or not the resource has a Secret
// field, naming the resource and both plugins; a plugin that lists a type twice is one owner.
// Law: Sealed.one_owner
// Law: Sealed.sealed_only_check_hook_mixes
func TestTwoPluginsThatListOneResourceAreRefused(t *testing.T) {
	t.Parallel()
	for name, s := range map[string]Interface{"a Secret field": Hoard{}, "no Secret field": Vial{}} {
		_, one := WithPlugin(Plugin{Name: "one", Schemas: []Interface{s}})
		_, two := WithPlugin(Plugin{Name: "two", Schemas: []Interface{s}})
		res, _, _ := resourceOf(s)
		check := func(how string, code int, msg string) {
			t.Helper()
			if code != 2 {
				t.Errorf("%s, %s: exit %d, want 2: %s", name, how, code, msg)
			}
			for _, want := range []string{`"` + res.Name + `"`, `"one"`, `"two"`} {
				if !strings.Contains(msg, want) {
					t.Errorf("%s, %s: %q does not name %s", name, how, msg, want)
				}
			}
		}
		_, err := New([]Interface{Dept{}}, one, two)
		if err == nil {
			t.Fatalf("%s: New starts", name)
		}
		check("New", exitCode(err), err.Error())
		var out, errs syncBuffer
		code := run(t.Context(), []string{"ddl"}, envOf(), nil, &out, &errs, []Interface{Dept{}}, one, two)
		check("ddl", code, errs.String())
		if _, err := New([]Interface{Dept{}}, two, one); err == nil || !strings.Contains(err.Error(), `"two" and "one"`) {
			t.Errorf("%s: the other order: %v, want both named in the order given", name, err)
		}
		_, twice := WithPlugin(Plugin{Name: "twice", Schemas: []Interface{s, s}})
		if err := newConfig([]Option{twice}).ownerFault(); err != nil {
			t.Errorf("%s: one plugin that lists the type twice is refused as two owners: %v", name, err)
		}
	}
}

// The app lists the type of a plugin: the plugin stays its owner (one plugin, so no refusal), and a second plugin that lists it too is refused.
func TestAnAppsTypeKeepsOnePluginsOwnership(t *testing.T) {
	t.Parallel()
	_, one := WithPlugin(Plugin{Name: "one", Schemas: []Interface{Hoard{}}})
	_, two := WithPlugin(Plugin{Name: "two", Schemas: []Interface{Hoard{}}})
	if err := newConfig([]Option{one}).ownerFault(); err != nil {
		t.Errorf("one plugin: %v", err)
	}
	if _, err := New([]Interface{Hoard{}}, one, two); err == nil || exitCode(err) != 2 {
		t.Errorf("the app and two plugins list a hoard: %v", err)
	}
}

// MyHoard replaces keeper's Hoard under another name; keeperHoard lets a type of a test embed Hoard under its own name.
type (
	MyHoard     struct{ Hoard }
	keeperHoard = Hoard
)

// An app type that replaces a plugin's type keeps its name: one of another name (my_hoard for keeper's hoard) is refused at the start, exit 2,
// naming the app's type and the plugin's, their resources and the plugin, once though the plugin lists the type twice.
// Law: Sealed.one_owner
func TestARenamedReplacementOfAPluginsTypeIsRefused(t *testing.T) {
	t.Parallel()
	_, keeper := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{Hoard{}, Hoard{}}})
	want := `the app's type z0.MyHoard (resource "my_hoard") embeds the type z0.Hoard (resource "hoard") of the plugin "keeper" under another name`
	_, err := New([]Interface{MyHoard{}}, keeper)
	if err == nil || exitCode(err) != 2 || strings.Count(err.Error(), want) != 1 {
		t.Errorf("New: %v (exit %d), want one refusal, exit 2: %s", err, exitCode(err), want)
	}
	var out, errs syncBuffer
	if code := run(t.Context(), []string{"ddl"}, envOf(), nil, &out, &errs, []Interface{MyHoard{}}, keeper); code != 2 || !strings.Contains(errs.String(), want) {
		t.Errorf("ddl: exit %d %q, want 2: %s", code, errs.String(), want)
	}
	// a plugin that lists a pointer: the same words, the hint included
	_, byPointer := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{&Hoard{}}})
	for _, app := range []Interface{MyHoard{}, &MyHoard{}, PtrHoard{&Hoard{}}} {
		wants := []string{want, "; name it Hoard"}
		if _, ptr := app.(PtrHoard); ptr {
			wants[0] = `the app's type z0.PtrHoard (resource "ptr_hoard") embeds the type z0.Hoard (resource "hoard") of the plugin "keeper"`
		}
		if _, err := New([]Interface{app}, byPointer); err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), wants[0]) || !strings.HasSuffix(err.Error(), wants[1]) {
			t.Errorf("New with %T: %v, want %q", app, err, wants)
		}
	}
}

// PtrHoard embeds a pointer to the plugin's type; DeepHoard has one at depth two; PlainHoard embeds one to a type with no method.
type (
	PtrHoard   struct{ *Hoard }
	DeepHoard  struct{ PtrHoard }
	PlainHoard struct {
		Hoard
		*Methodless
	}
	Methodless struct{}
)

// A schema whose embedded pointer is nil is refused at the start, naming the type and the pointer: its promoted methods would panic. It is one of
// the app or of a plugin, at any depth, and whether or not a plugin lists the embedded type; with a value in the pointer it is a resource.
func TestANilEmbeddedPointerIsRefusedAtTheStart(t *testing.T) {
	t.Parallel()
	_, keeper := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{Hoard{}}})
	_, holder := WithPlugin(Plugin{Name: "holder", Schemas: []Interface{PtrHoard{}}})
	for name, c := range map[string]struct {
		app  Interface
		opts []Option
		want string
	}{
		"the app's":              {PtrHoard{}, nil, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
		"a nil pointer to it":    {(*PtrHoard)(nil), nil, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
		"at depth two":           {DeepHoard{}, nil, "z0: schema z0.DeepHoard: the embedded *z0.Hoard is nil"},
		"of a plugin's type":     {PtrHoard{}, []Option{keeper}, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
		"in a plugin's own list": {Kist{}, []Option{holder}, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
	} {
		if _, err := New([]Interface{c.app}, c.opts...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	for _, s := range []Interface{PtrHoard{&Hoard{}}, DeepHoard{PtrHoard{&Hoard{}}}, PlainHoard{}} { // a nil pointer that gives no method harms nothing
		if r, _, err := resourceOf(s); err != nil || len(r.Fields) == 0 {
			t.Errorf("%T with a value: %v, %d fields", s, err, len(r.Fields))
		}
	}
}

// An app type of the plugin type's name that embeds it replaces it and stays the plugin's: a Do as keeper's handler opens its Secret, the app's
// own code does not.
// Law: Sealed.one_owner
// Law: Sealed.foreign_code_blind
func TestASameNameReplacementStaysThePluginsOwn(t *testing.T) {
	t.Parallel()
	type Hoard struct{ keeperHoard }
	keeperH, keeper := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{keeperHoard{}}})
	schemas := []Interface{Hoard{}, Kist{}}
	a, _ := postgresAppEnv(t, envOf(), schemas, append(allowTables(schemas...), keeper)...)
	ctx := a.Context(t.Context())
	var id string
	err := Do(ctx, AsHandler(keeperH), func(tx Tx) error {
		r, err := tx.Create("hoard", map[string]any{"name": "h", "n": "H-1"})
		id = str(r["id"])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for as, want := range map[string]any{"keeper": "H-1", "app": nil} {
		auth := As(Principal{Actor: "ann", Kind: KindPerson})
		if as == "keeper" {
			auth = AsHandler(keeperH)
		}
		var n any
		if err := Do(ctx, auth, func(tx Tx) error { got, _, err := tx.Get("hoard", id); n = got["n"]; return err }); err != nil || n != want {
			t.Errorf("the %s's code read the hoard's Secret %v (%v), want %v", as, n, err, want)
		}
	}
}

// OwnerResolve runs as the handler of its plugin (its Tx is the handler's): its Get opens the plugin's own Secrets and the app's none.
func TestOwnerResolveIsItsPluginsCode(t *testing.T) {
	t.Parallel()
	p := newProbe()
	_, keeperOpt := WithPlugin(Plugin{
		Name: "keeper", Schemas: []Interface{Hoard{}, Wick{}},
		OwnerKey: func(owner string) (string, error) { return strings.ToLower(owner), nil },
		OwnerResolve: func(tx Tx, key string) (string, error) {
			if err := p.read("owner", tx); err != nil {
				p.failed("owner", err)
				return "", err
			}
			return "id-" + key, nil
		},
	})
	postgresAppEnv(t, envOf("Z0_OWNER", "Bob"), []Interface{Kist{}, Hoard{}, Wick{}, Lamp{}}, keeperOpt)
	if err := p.errs["owner"]; err != nil {
		t.Fatalf("OwnerResolve: %v", err)
	}
	hoard, kist := "H-owner", "K-owner"
	if got, ok := p.got["owner"]; !ok || got != (codeRead{"keeper", hoard, nil}) || p.secs["owner"] != nil {
		t.Errorf("OwnerResolve read %v (%v) and the secrets %v of an approval request: want keeper's code, its hoard %v, no kist %v and no secrets", got, ok, p.secs["owner"], hoard, kist)
	}
}

// A flow step reads a record as a client's get does: it never carries a Secret, and a definition that names one is refused at the save (the
// refusals of TestSaveRefusals). The run reads a refund request whose pin is a Secret, and an approval request whose `secrets` is core's sealed
// field (Sealed Go-must 13: the flow engine's mark owns no resource); no row of the run, the steps or the outbox holds either value, and a
// definition that keeps the `secrets` of the approval request as an output is refused at the save.
// Law: Secret.outputs_independent_of_secrets
// Law: Sealed.foreign_code_blind
func TestAFlowStepNeverReadsASecret(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const pin, digest = "PIN-FLOW-0461", "DIGEST-FLOW-0461"
		w := worldOf(t, mk, []Interface{Refund{}, RefundRequest{}}, owned, withOpenFlowRules(), withOpenFlowRules(model.ResApprovalRequest), asAnnUnlessOwner)
		activate(t, w.app, "", RefundRequest{}, refundRows(""))
		rid := w.make("/refund_requests", `{"amount":7,"pin":"`+pin+`"}`)
		ask := model.NewID()
		sealed, err := testKeys.SealValue(model.ResApprovalRequest, "secrets", ask, map[string]any{"pin": digest})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.pool.Exec(t.Context(), `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, secrets, authors, expires_at, status)
			VALUES ($1, 1, now(), now(), 'create', 'refund_request', NULL, '{"pin":true}'::jsonb, $2, '[]', now() + interval '1 day', 'open')`, ask, sealed); err != nil {
			t.Fatal(err)
		}
		look := `{"stepId":"look","operationId":"get_refund_request","parameters":{"id":"` + rid + `"},"outputs":{"amt":"$response.body#/amount"}}`
		asked := `{"stepId":"asked","operationId":"get_approval_request","parameters":{"id":"` + ask + `"},"outputs":{"st":"$response.body#/status"}}`
		if code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+w.make("/flows", `{"name":"keeps"}`)+`","definition":`+defOf(strings.Replace(asked, "/status", "/secrets", 1))+`}`); code != 422 || !strings.Contains(fmt.Sprint(m), "secret_field") {
			t.Errorf("a definition that keeps the secrets of an approval request: %d %v, want 422 secret_field", code, m)
		}
		fid, vid := w.flow("look", defOf(look, asked))
		w.rows(fid)
		activate(t, w.app, "", RefundRequest{}, refundRows(fid))
		run := w.startIn(nil, fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("the run is %s: %v", got, w.steps(run))
		}
		w.quiet()
		if st := w.steps(run)["asked"]; !strings.Contains(fmt.Sprint(st), "open") {
			t.Errorf("the step read no approval request: %v", st)
		}
		for _, path := range []string{"/flow_runs/" + run, "/flow_steps?flow_run_id=" + run, "/refund_requests/" + rid} {
			if code, _, b := hdo(t, "GET", w.base+path, ""); code != 200 || strings.Contains(b, pin) || strings.Contains(b, `"pin"`) || strings.Contains(b, digest) {
				t.Errorf("GET %s: %d %s", path, code, b)
			}
		}
		for _, v := range []string{pin, digest} {
			var n int
			if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox x WHERE strpos(x::text, $1) > 0`, v).Scan(&n); err != nil || n != 0 {
				t.Errorf("the outbox holds %s in %d rows (%v)", v, n, err)
			}
		}
	})
}

// A Hook of a core resource carries core's mark: no app or plugin can attach one, because a type named as a core resource is refused as a second
// resource of that name (the only way a schema type gives a resource its Hook is its own Hook method, and core's types are not exported).
type Decision struct{ Schema }

func (Decision) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Decision) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

type ApprovalRequest struct{ Schema }

func (ApprovalRequest) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (ApprovalRequest) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

func TestNoAppOrPluginAttachesAHookToACoreResource(t *testing.T) {
	t.Parallel()
	_, plug := WithPlugin(Plugin{Name: "plug", Schemas: []Interface{ApprovalRequest{}}})
	decision, request := `resource "decision": name or plural "decisions" already used`, `resource "approval_request": name or plural "approval_requests" already used`
	for name, c := range map[string]struct {
		schemas []Interface
		opts    []Option
		want    string
	}{
		"an app's decision":            {[]Interface{Decision{}}, nil, decision},
		"an app's approval request":    {[]Interface{ApprovalRequest{}}, nil, request},
		"a plugin's approval request":  {[]Interface{Dept{}}, []Option{plug}, request},
		"both an app's and a plugin's": {[]Interface{ApprovalRequest{}}, []Option{plug}, request},
	} {
		_, err := New(c.schemas, c.opts...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want the refusal of a name already used: %s", name, err, c.want)
		}
	}
}
