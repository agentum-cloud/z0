// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// The resources of the start probe tests: each one has a rule that answers a request with no user in its own way.
type (
	ProbeOpen   struct{ Schema } // lets everyone in, as the rule of z0 init does while devNoLogin is true
	ProbeClosed struct{ Schema } // refuses a request with no user
	ProbeGet    struct{ Schema } // lets only a get in
	ProbeMove   struct{ Schema } // lets only the move pay in
	ProbeErr    struct{ Schema } // fails
	ProbePanic  struct{ Schema } // panics
	ProbeNarrow struct{ Schema } // allows a scope that matches no record at run time (created_by is the empty actor)
	ProbeBare   struct{ Schema } // no rule at all
	ProbeSaw    struct{ Schema } // notes a request that has no user and is not a visitor
	ProbeReads  struct{ Schema } // reads, ignores the error, then allows
	ProbeRecord struct{ Schema } // allows a create by the record's name, then refuses a request with no user
	ProbeAssert struct{ Schema } // the same, reading the name with a type assertion that panics when there is no record
	ProbeSystem struct{ Schema } // lets only the system in
	ProbeFile   struct{ Schema } // has a File field and lets only a create in: the upload asks the rule for a create, so the probe names it
)

var probeSaw atomic.Bool

func probeFields() []Field { return []Field{String("name").MaxLen(20).Optional()} }

func (ProbeOpen) Fields() []Field   { return probeFields() }
func (ProbeClosed) Fields() []Field { return probeFields() }
func (ProbeGet) Fields() []Field    { return probeFields() }
func (ProbeErr) Fields() []Field    { return probeFields() }
func (ProbePanic) Fields() []Field  { return probeFields() }
func (ProbeNarrow) Fields() []Field { return probeFields() }
func (ProbeBare) Fields() []Field   { return probeFields() }
func (ProbeSaw) Fields() []Field    { return probeFields() }
func (ProbeReads) Fields() []Field  { return probeFields() }
func (ProbeRecord) Fields() []Field { return probeFields() }
func (ProbeAssert) Fields() []Field { return probeFields() }
func (ProbeSystem) Fields() []Field { return probeFields() }
func (ProbeMove) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid").Default("new")}
}
func (ProbeMove) Moves() []Move { return []Move{MoveTo("pay", "status", "paid").From("new")} }

func (ProbeFile) Fields() []Field {
	return []Field{File("doc").Optional().MaxSize(1 << 10).Accept("image/png")}
}
func (ProbeFile) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op == OpCreate {
			return Allow(), nil
		}
		return Deny(), nil
	}
}
func (ProbeOpen) Policy() Rule { return allowAll }
func (ProbeSystem) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Kind == KindSystem {
			return Allow(), nil
		}
		return Deny(), nil
	}
}
func (ProbeClosed) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "" {
			return Deny(), nil
		}
		return Allow(), nil
	}
}
func (ProbeGet) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op == OpGet {
			return Allow(), nil
		}
		return Deny(), nil
	}
}
func (ProbeMove) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Move == "pay" {
			return Allow(), nil
		}
		return Deny(), nil
	}
}
func (ProbeErr) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Decision{}, errors.New("rule failed") }
}
func (ProbePanic) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { panic("rule panicked") }
}
func (ProbeNarrow) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		return Allow(Eq("created_by", req.Actor)), nil
	}
}
func (ProbeSaw) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "" && !req.Anonymous {
			probeSaw.Store(true)
		}
		return Deny(), nil
	}
}

func (ProbeReads) Policy() Rule {
	return func(_ context.Context, r Reader, _ Request) (Decision, error) {
		_, _ = r.List("probe_reads", 1) // an error of the database is ignored: the probe must not take the answer for a refusal
		return Allow(), nil
	}
}
func (ProbeRecord) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op == OpCreate && req.New["name"] == "pub" {
			return Allow(), nil
		}
		if req.Actor == "" {
			return Deny(), nil
		}
		return Allow(), nil
	}
}
func (ProbeAssert) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op == OpCreate && req.New["name"].(string) == "pub" {
			return Allow(), nil
		}
		if req.Actor == "" {
			return Deny(), nil
		}
		return Allow(), nil
	}
}

// probeEnv is the environment of a serve on the memory store, or on a PostgreSQL database of its own with the tables of schemas.
func probeEnv(t *testing.T, pg bool, schemas []Interface, kv ...string) func(string) string {
	t.Helper()
	if !pg {
		return envOf(append([]string{"Z0_STORE", "memory"}, kv...)...)
	}
	url := scratch(t)
	ddl, err := migrate.DDL(resourcesOf(t, schemas...))
	if err != nil {
		t.Fatal(err)
	}
	exec(t, url, ddl)
	return envOf(append([]string{"DATABASE_URL", url}, kv...)...)
}

// serveOf runs serve until it prints "serving on" (then stops it) or ends by itself.
func serveOf(t *testing.T, getenv func(string) string, schemas []Interface, opts ...Option) (code int, out, errs string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var o, e syncBuffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, nil, getenv, nil, &o, &e, schemas, opts...) }()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(o.String(), "serving on") {
			cancel()
			return <-done, o.String(), quiet(e.String())
		}
		select {
		case c := <-done:
			return c, o.String(), quiet(e.String())
		default:
		}
	}
	t.Fatal("serve did not start or stop")
	return 0, "", ""
}

// quiet is the stderr without the lines about the timeouts of the PostgreSQL role, which the test database always prints.
func quiet(s string) string {
	var keep []string
	for _, l := range strings.SplitAfter(s, "\n") {
		if !strings.Contains(l, "(unbounded)") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "")
}

// freePort is a port nothing listens on now.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func plural(t *testing.T, s Interface) string { return resourcesOf(t, s)[0].Plural }

// A rule that lets a request with no user in decides the start: loopback warns, outside loopback refuses before a port is bound, the
// acknowledgement lets it listen with a warning, and only the value 1 is one. On both stores.
func TestStartProbeDecidesBeforeAnythingIsBound(t *testing.T) {
	for _, pg := range []bool{false, true} {
		name := map[bool]string{false: "memory", true: "postgres"}[pg]
		t.Run(name, func(t *testing.T) {
			schemas := []Interface{ProbeOpen{}}
			p := plural(t, ProbeOpen{})
			port := freePort(t)
			off := "0.0.0.0:" + port

			code, out, errs := serveOf(t, probeEnv(t, pg, schemas, "Z0_LISTEN", "127.0.0.1:0"), schemas)
			want := "z0: warning: " + p + " let a request with no user in (rule of probe_open: get, list, create, update, patch, delete, restore); fine on this machine, refused outside it\n"
			if code != 0 || !strings.Contains(out, "serving on") || errs != want {
				t.Errorf("loopback: %d %q %q", code, out, errs)
			}

			code, out, errs = serveOf(t, probeEnv(t, pg, schemas, "Z0_LISTEN", off), schemas)
			refusal, _ := noSignIn([]openResource{{plural: p, name: "probe_open", ruled: true, ops: []string{"get", "list", "create", "update", "patch", "delete", "restore"}}}, off, "")
			if code != 2 || out != "" || errs != refusal {
				t.Errorf("outside loopback: %d %q %q", code, out, errs)
			}
			ln, err := net.Listen("tcp", off) // nothing was bound
			if err != nil {
				t.Errorf("the refusal left the port bound: %v", err)
			} else {
				_ = ln.Close()
			}

			code, out, errs = serveOf(t, probeEnv(t, pg, schemas, "Z0_LISTEN", off, "Z0_ALLOW_NO_SIGN_IN", "1"), schemas)
			if code != 0 || !strings.Contains(out, "serving on") || errs != "z0: warning: Z0_ALLOW_NO_SIGN_IN=1: "+p+" are open to anyone who reaches "+off+"\n" {
				t.Errorf("acknowledged: %d %q %q", code, out, errs)
			}

			for _, v := range []string{"yes", "0", "true", " 1"} {
				code, out, errs = serveOf(t, probeEnv(t, pg, schemas, "Z0_LISTEN", off, "Z0_ALLOW_NO_SIGN_IN", v), schemas)
				if code != 2 || out != "" || !strings.Contains(errs, "Z0_ALLOW_NO_SIGN_IN=") {
					t.Errorf("value %q: %d %q %q", v, code, out, errs)
				}
			}
		})
	}
}

// A closed app (the rule of z0 init with devNoLogin false) listens anywhere with nothing said, with the acknowledgement or without.
func TestStartProbeClosedAppListensAnywhereInSilence(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			schemas := []Interface{ProbeClosed{}}
			for _, kv := range [][]string{{"Z0_LISTEN", "0.0.0.0:0"}, {"Z0_LISTEN", "127.0.0.1:0"}, {"Z0_LISTEN", "0.0.0.0:0", "Z0_ALLOW_NO_SIGN_IN", "1"}} {
				code, out, errs := serveOf(t, probeEnv(t, pg, schemas, kv...), schemas)
				if code != 0 || !strings.Contains(out, "serving on") || errs != "" {
					t.Errorf("%v: %d %q %q", kv, code, out, errs)
				}
			}
		})
	}
}

// The probe asks as a request with no user and an unknown kind, never as the system: a rule that lets only the system in is closed, and
// serve listens anywhere in silence (the system never arrives over the network).
func TestStartProbeNeverAsksAsTheSystem(t *testing.T) {
	schemas := []Interface{ProbeSystem{}}
	for _, kv := range [][]string{{"Z0_LISTEN", "0.0.0.0:0"}, {"Z0_LISTEN", "127.0.0.1:0"}} {
		code, out, errs := serveOf(t, probeEnv(t, false, schemas, kv...), schemas)
		if code != 0 || !strings.Contains(out, "serving on") || errs != "" {
			t.Errorf("%v: %d %q %q", kv, code, out, errs)
		}
	}
}

// The probe asks the rule what a request would: any Allow, even a narrowed one, is open and names the operation; an error or a panic is
// open too, and says the rule could not be shown to deny; only a refusal is closed, and a resource with no rule in an app that has some.
func TestStartProbeReadsTheRuleAsARequestWould(t *testing.T) {
	for _, tc := range []struct {
		name    string
		schemas []Interface
		want    string // what the loopback warning names, "" for closed
	}{
		{"only get", []Interface{ProbeGet{}}, "(rule of probe_get: get)"},
		{"only a move", []Interface{ProbeMove{}}, "(rule of probe_move: pay)"},
		{"a File field, only a create", []Interface{ProbeFile{}}, "(rule of probe_file: create)"},
		{"a narrowed allow", []Interface{ProbeNarrow{}}, "(rule of probe_narrow: get, list"},
		{"an error", []Interface{ProbeErr{}}, "(rule of probe_err: get, list, create, update, patch, delete, restore (" + unshownText + "))"},
		{"a panic", []Interface{ProbePanic{}}, "(rule of probe_panic: get, list, create, update, patch, delete, restore (" + unshownText + "))"},
		{"no user refused", []Interface{ProbeClosed{}}, ""},
		{"one open, one without a rule", []Interface{ProbeGet{}, ProbeBare{}}, "(rule of probe_get: get)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errs := serveOf(t, envOf("Z0_STORE", "memory", "Z0_LISTEN", "127.0.0.1:0"), tc.schemas)
			if code != 0 || !strings.Contains(out, "serving on") {
				t.Fatalf("%d %q %q", code, out, errs)
			}
			if tc.want == "" {
				if strings.Contains(errs, "warning") {
					t.Errorf("a closed app warned: %q", errs)
				}
				return
			}
			if !strings.Contains(errs, tc.want) || strings.Contains(errs, plural(t, ProbeBare{})+" let") {
				t.Errorf("want %q, no ProbeBare: %q", tc.want, errs)
			}
		})
	}
}

// WithUnsafeOpenAccess opens everything, so it is open off loopback too.
func TestStartProbeCountsWithUnsafeOpenAccessOpen(t *testing.T) {
	code, out, errs := serveOf(t, envOf("Z0_STORE", "memory", "Z0_LISTEN", "0.0.0.0:"+freePort(t)), []Interface{ProbeBare{}}, WithUnsafeOpenAccess())
	if code != 2 || out != "" || !strings.Contains(errs, plural(t, ProbeBare{})+" let a request with no user in") || !strings.Contains(errs, openAccessName) {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

// Under WithAuth no request reaches a rule with no user: the verifier must name an actor (an empty one is a 500), a missing token is a
// 401 and a visitor is Anonymous. So the probe asks nothing, and an open rule starts anywhere.
func TestStartProbeSkipsAnAppWithAuthBecauseNoUserNeverReachesARule(t *testing.T) {
	verify := func(context.Context, string) (Principal, error) { return Principal{Audience: restAud}, nil } // accepted, with no actor
	f := newAuth(t, verify, []Interface{ProbeSaw{}})
	p := plural(t, ProbeSaw{})
	if w := f.do("GET", "/"+p, bearerOf("tok")...); w.Code != 500 {
		t.Errorf("a verifier that names no actor: %d", w.Code)
	}
	if w := f.do("GET", "/"+p); w.Code != 401 {
		t.Errorf("no token: %d", w.Code)
	}
	if probeSaw.Load() {
		t.Error("a rule was asked for a request with no user under WithAuth")
	}
	auth := WithAuth(authRes, func(context.Context, string) (Principal, error) { return Principal{Actor: "a", Audience: restAud}, nil }, "https://idp.example.com")
	code, out, errs := serveOf(t, envOf("Z0_STORE", "memory", "Z0_LISTEN", "0.0.0.0:0"), []Interface{ProbeOpen{}}, auth)
	if code != 0 || !strings.Contains(out, "serving on") || strings.Contains(errs, "no user") {
		t.Errorf("WithAuth, open rule, outside loopback: %d %q %q", code, out, errs)
	}
}

// New and the stdio mcp command never probe: an embedding program has its own server, and stdio has no port.
func TestStartProbeIsNotRunByNewNorByStdioMCP(t *testing.T) {
	var ne syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, ProbeOpen{}), envOf("Z0_STORE", "memory"), &ne, newConfig([]Option{InMemory()}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if ne.String() != "" {
		t.Errorf("New printed: %q", ne.String())
	}
	for env, want := range map[string]int{"": 1, "alice": 0} {
		var o, e syncBuffer
		run(context.Background(), []string{"mcp"}, envOf("Z0_STORE", "memory", "Z0_ACTOR", env, "Z0_LISTEN", "0.0.0.0:0"), strings.NewReader(""), &o, &e, []Interface{ProbeOpen{}})
		if got := strings.Count(e.String(), "records you create have no owner; set Z0_ACTOR"); got != want || strings.Contains(e.String(), "let a request with no user in") || o.String() != "" {
			t.Errorf("Z0_ACTOR %q: %d times: %q %q", env, got, e.String(), o.String())
		}
	}
}

// countingStore counts the read-only transactions the probe opens.
type countingStore struct {
	model.Store
	views atomic.Int32
}

func (s *countingStore) View(ctx context.Context, fn func(model.Tx) error) error {
	s.views.Add(1)
	return s.Store.View(ctx, fn)
}

// The probe opens one read-only transaction for every resource, and does not write.
func TestStartProbeUsesOneReadOnlyTransaction(t *testing.T) {
	rs := resourcesOf(t, ProbeOpen{}, ProbeGet{}, ProbeMove{})
	a, err := newApp(context.Background(), rs, envOf("Z0_STORE", "memory"), os.Stderr, newConfig([]Option{InMemory()}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	cs := &countingStore{Store: a.store}
	a.store = cs
	open, err := a.openResources(context.Background(), rs, newConfig(nil))
	if err != nil || len(open) != 3 || cs.views.Load() != 1 {
		t.Errorf("%d open, %d views, %v", len(open), cs.views.Load(), err)
	}
}

// The texts of the docs are the ones the program prints.
func TestStartProbeTextsAreTheOnesInTheDocs(t *testing.T) {
	open := []openResource{{plural: "invoices", name: "invoice", ruled: true, ops: []string{"get", "list", "create"}}}
	doc, err := os.ReadFile("docs/auth.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ addr, ack string }{{"0.0.0.0:8080", ""}, {"127.0.0.1:8080", ""}, {"0.0.0.0:8080", "1"}} {
		text, _ := noSignIn(open, c.addr, c.ack)
		if !strings.Contains(string(doc), text) {
			t.Errorf("docs/auth.md does not hold the text for %v:\n%s", c, text)
		}
	}
}

// failingTx answers every read with an error of the database.
type failingTx struct{ model.Tx }

func (failingTx) Get(string, string) (model.Record, bool, error) {
	return nil, false, errors.New("db down")
}
func (failingTx) List(string, model.Query) ([]model.Record, error) {
	return nil, errors.New("db down")
}

type failingStore struct{ model.Store }

func (s failingStore) View(ctx context.Context, fn func(model.Tx) error) error {
	return s.Store.View(ctx, func(tx model.Tx) error { return fn(failingTx{tx}) })
}

// An error of the database during the probe is not a refusal: a rule that ignores the failed read and allows must not make the app
// look closed. The probe returns the error, and serve (fail(1, err)) exits with it.
func TestStartProbeFailsOnAnErrorOfTheDatabase(t *testing.T) {
	rs := resourcesOf(t, ProbeReads{})
	a, err := newApp(context.Background(), rs, envOf("Z0_STORE", "memory"), os.Stderr, newConfig([]Option{InMemory()}))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	open, err := a.openResources(context.Background(), rs, newConfig(nil))
	if err != nil || len(open) != 1 {
		t.Fatalf("a working store: %d open, %v", len(open), err)
	}
	a.store = failingStore{a.store}
	if open, err = a.openResources(context.Background(), rs, newConfig(nil)); err == nil || !strings.Contains(err.Error(), "db down") {
		t.Errorf("a failing store: %d open, %v", len(open), err)
	}
}

// The limit of the probe: it asks with no record. A rule that lets a request with no user in only for some record is not seen when it
// compares (ProbeRecord starts anywhere, and a create with the name "pub" is let in); one that cannot answer without a record (a type
// assertion on it panics) is refused outside loopback, unless acknowledged.
func TestStartProbeAsksWithNoRecord(t *testing.T) {
	off := "0.0.0.0:" + freePort(t)
	schemas := []Interface{ProbeRecord{}}
	if code, out, errs := serveOf(t, envOf("Z0_STORE", "memory", "Z0_LISTEN", off), schemas); code != 0 || !strings.Contains(out, "serving on") || errs != "" {
		t.Errorf("a rule that compares the record: %d %q %q", code, out, errs)
	}
	schemas = []Interface{ProbeAssert{}}
	code, out, errs := serveOf(t, envOf("Z0_STORE", "memory", "Z0_LISTEN", off), schemas)
	if code != 2 || out != "" || !strings.Contains(errs, "(rule of probe_assert: create ("+unshownText+"))") {
		t.Errorf("a rule that asserts on the record: %d %q %q", code, out, errs)
	}
	code, out, _ = serveOf(t, envOf("Z0_STORE", "memory", "Z0_LISTEN", off, "Z0_ALLOW_NO_SIGN_IN", "1"), schemas)
	if code != 0 || !strings.Contains(out, "serving on") {
		t.Errorf("acknowledged: %d %q", code, out)
	}
}
