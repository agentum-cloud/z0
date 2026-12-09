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

	"github.com/agentum-cloud/z0/internal/model"
)

// The resources of the start probe tests: the table of each answers a request with no user in its own way (rowsOf, s32_r2_helpers_test.go).
type (
	ProbeOpen   struct{ Schema } // lets everyone in, as the table of z0 init does while devNoLogin is true
	ProbeClosed struct{ Schema } // refuses a request with no user
	ProbeGet    struct{ Schema } // lets only a get in
	ProbeNarrow struct{ Schema } // allows a scope that matches no record at run time
	ProbeBare   struct{ Schema } // no table at all
	ProbeSaw    struct{ Schema } // its spy notes a request that has no user and is not a visitor; its table refuses every request
	ProbeReads  struct{ Schema } // its table reads the other records of the resource, then allows
	ProbeRecord struct{ Schema } // allows a create by the record's name, then refuses a request with no user
	ProbeFile   struct{ Schema } // has a File field and lets only a create in: the upload asks the table for a create, so the probe names it
)

var probeSaw atomic.Bool

func probeFields() []Field { return []Field{String("name").MaxLen(20).Optional()} }

func (ProbeOpen) Fields() []Field   { return probeFields() }
func (ProbeClosed) Fields() []Field { return probeFields() }
func (ProbeGet) Fields() []Field    { return probeFields() }
func (ProbeNarrow) Fields() []Field { return probeFields() }
func (ProbeBare) Fields() []Field   { return probeFields() }
func (ProbeSaw) Fields() []Field    { return probeFields() }
func (ProbeReads) Fields() []Field  { return probeFields() }
func (ProbeRecord) Fields() []Field { return probeFields() }

func (ProbeFile) Fields() []Field {
	return []Field{File("doc").Optional().MaxSize(1 << 10).Accept("image/png")}
}

// probeRowOnAction allows the requests whose action is action.
func probeRowOnAction(action string) string {
	return `[{"key":"` + action + `","when":{"field":"$request.action","eq":"` + action + `"},"then":{"effect":"allow"}}]`
}

const (
	probeSignedInRow = `{"key":"signed-in","when":{"field":"$actor.present","eq":true},"then":{"effect":"allow"}}`
	probeClosed      = `[` + probeSignedInRow + `]`
	// probeRefuse refuses every request.
	probeRefuse = `[{"key":"none","when":{"field":"$request.action","ne":null},"then":{"effect":"deny"}}]`
	// probeNarrow allows a scope that no record has now (and a create of no record).
	probeNarrow = `[{"key":"never","when":{"field":"name","eq":"never"},"then":{"effect":"allow"}}]`
	// probeRecord allows a create by the record's name, then every request with a user.
	probeRecord = `[{"key":"pub-create","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"name","eq":"pub"}]},"then":{"effect":"allow"}},` +
		probeSignedInRow + `]`
	// probeReadsInputs count the records of the resource: the table reads the store (one input, as an aggregate does).
	probeReadsInputs = `[{"name":"n","value":{"count":{"resource":"probe_reads","where":{"field":"name","ne":null}}}}]`
	probeReadsRows   = `[{"key":"counted","when":{"field":"$input.n","gte":0},"then":{"effect":"allow"}}]`
)

// probeReadsSeed is the seed of the table of ProbeReads.
func probeReadsSeed() []Option {
	return seedInputsTables(inputsTable{ProbeReads{}, probeReadsInputs, probeReadsRows})
}

// probeEnv is the environment of a serve on the memory store, or on a PostgreSQL database of its own with the tables of schemas.
func probeEnv(t *testing.T, pg bool, schemas []Interface, kv ...string) func(string) string {
	t.Helper()
	if !pg {
		return envOf(append([]string{"Z0_STORE", "memory"}, kv...)...)
	}
	url := scratch(t)
	exec(t, url, seededDDL(t, schemas))
	return envOf(append([]string{"DATABASE_URL", url}, kv...)...)
}

// serveOf runs serve until it prints "serving on" (then stops it) or ends by itself; errs is without core's closed note (coreNote).
func serveOf(t *testing.T, getenv func(string) string, schemas []Interface, opts ...Option) (code int, out, errs string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var o, e syncBuffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, nil, getenv, nil, &o, &e, schemas, append(allowAllSeed(schemas), opts...)...) }()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(o.String(), "serving on") {
			cancel()
			return <-done, o.String(), strings.TrimPrefix(quiet(e.String()), coreNote)
		}
		select {
		case c := <-done:
			return c, o.String(), strings.TrimPrefix(quiet(e.String()), coreNote)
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
	t.Parallel()
	for _, pg := range []bool{true} {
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
			refusal, _ := noSignIn([]openResource{{plural: p, name: "probe_open", ops: []string{"get", "list", "create", "update", "patch", "delete", "restore"}}}, off, "")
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
	t.Parallel()
	for _, pg := range []bool{true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			t.Parallel()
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

// The probe asks the table what a request would: any allow, even a narrowed one, is open and names the operation; only a refusal is
// closed, and a resource with no table in an app that has some.
func TestStartProbeReadsTheTableAsARequestWould(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		schemas []Interface
		opts    []Option // the seed, when a schema has no table of rowsOf
		want    string   // what the loopback warning names, "" for closed
	}{
		{"only get", []Interface{ProbeGet{}}, nil, "(rule of probe_get: get)"},
		{"a File field, only a create", []Interface{ProbeFile{}}, nil, "(rule of probe_file: create)"},
		{"a narrowed allow", []Interface{ProbeNarrow{}}, nil, "(rule of probe_narrow: get, list"},
		{"no user refused", []Interface{ProbeClosed{}}, nil, ""},
		{"one open, one without a table", []Interface{ProbeGet{}, ProbeBare{}}, seedTables(table{ProbeGet{}, probeRowOnAction("get")}), "(rule of probe_get: get)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, errs := serveOf(t, envOf("DATABASE_URL", pgDB(t, tc.schemas, append(allowAllSeed(tc.schemas), tc.opts...)...), "Z0_LISTEN", "127.0.0.1:0"), tc.schemas, tc.opts...)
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

// Under WithAuth no request reaches a rule with no user: the verifier must name an actor (an empty one is a 500), a missing token is a
// 401 and a visitor is Anonymous. So the probe asks nothing, and an open rule starts anywhere.
func TestStartProbeSkipsAnAppWithAuthBecauseNoUserNeverReachesARule(t *testing.T) {
	t.Parallel()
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
	code, out, errs := serveOf(t, pgEnv(t, []Interface{ProbeOpen{}}, "Z0_LISTEN", "0.0.0.0:0"), []Interface{ProbeOpen{}}, auth)
	if code != 0 || !strings.Contains(out, "serving on") || strings.Contains(errs, "no user") {
		t.Errorf("WithAuth, open rule, outside loopback: %d %q %q", code, out, errs)
	}
}

// New and the stdio mcp command never probe: an embedding program has its own server, and stdio has no port.
func TestStartProbeIsNotRunByNewNorByStdioMCP(t *testing.T) {
	t.Parallel()
	var ne syncBuffer
	a, err := newApp(context.Background(), resourcesOf(t, ProbeOpen{}), envOf(), &ne, newConfig(append(allowAllSeed([]Interface{ProbeOpen{}}), pgStore(t, []Interface{ProbeOpen{}}, allowAllSeed([]Interface{ProbeOpen{}})...))))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if ne.String() != coreNote {
		t.Errorf("New printed more than core's closed note: %q", ne.String())
	}
	for env, want := range map[string]int{"": 1, "alice": 0} {
		var o, e syncBuffer
		run(context.Background(), []string{"mcp"}, pgEnv(t, []Interface{ProbeOpen{}}, "Z0_ACTOR", env, "Z0_LISTEN", "0.0.0.0:0"), strings.NewReader(""), &o, &e, []Interface{ProbeOpen{}}, allowAllSeed([]Interface{ProbeOpen{}})...)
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
	t.Parallel()
	schemas := []Interface{ProbeOpen{}, ProbeGet{}, ProbeFile{}}
	rs := resourcesOf(t, schemas...)
	a, err := newApp(context.Background(), rs, envOf(), os.Stderr, newConfig(append(allowAllSeed(schemas), pgStore(t, schemas, allowAllSeed(schemas)...))))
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
	t.Parallel()
	open := []openResource{{plural: "invoices", name: "invoice", ops: []string{"get", "list", "create"}}}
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
func (failingTx) Aggregate(string, model.Agg, string, []model.Where) (string, bool, error) {
	return "", false, errors.New("db down")
}

type failingStore struct{ model.Store }

func (s failingStore) View(ctx context.Context, fn func(model.Tx) error) error {
	return s.Store.View(ctx, func(tx model.Tx) error { return fn(failingTx{tx}) })
}

// An error of the database during the probe is not a refusal: a table that reads the store must not make the app look closed when the
// read fails. The probe returns the error, and serve (fail(1, err)) exits with it.
func TestStartProbeFailsOnAnErrorOfTheDatabase(t *testing.T) {
	t.Parallel()
	rs := resourcesOf(t, ProbeReads{})
	a, err := newApp(context.Background(), rs, envOf(), os.Stderr, newConfig(append(probeReadsSeed(), pgStore(t, []Interface{ProbeReads{}}, probeReadsSeed()...))))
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

// A panic of the judge during the probe (15.7 sec L3) is a refusal to start, which serve answers with exit 1, not a crash.
func TestStartProbeTurnsAPanicIntoARefusalToStart(t *testing.T) {
	t.Parallel()
	rs := resourcesOf(t, ProbeReads{})
	a, err := newApp(context.Background(), rs, envOf(), os.Stderr, newConfig(append(probeReadsSeed(), pgStore(t, []Interface{ProbeReads{}}, probeReadsSeed()...))))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for name, p := range a.peers {
		p.Policy = func(context.Context, model.Reader, model.Request) (model.Decision, error) {
			panic("a secret of the app")
		}
		a.peers[name] = p
	}
	open, err := a.openResources(context.Background(), rs, newConfig(nil))
	if err == nil || !strings.Contains(err.Error(), "panicked") || strings.Contains(err.Error(), "a secret of the app") || open != nil {
		t.Errorf("a judge that panics: %d open, %v", len(open), err)
	}
}

// The probe asks with no record, so a row on the record reads as the scope it is: ProbeRecord's create narrowed to the name "pub" is let
// in (an allow counts even when it narrows), and the row for a signed-in user is not.
func TestStartProbeSeesARowOnTheRecordAsAScope(t *testing.T) {
	t.Parallel()
	off := "0.0.0.0:" + freePort(t)
	schemas := []Interface{ProbeRecord{}}
	code, out, errs := serveOf(t, pgEnv(t, schemas, "Z0_LISTEN", off), schemas)
	if code != 2 || out != "" || !strings.Contains(errs, "(rule of probe_record: create)") {
		t.Errorf("a table that allows a create by the record: %d %q %q", code, out, errs)
	}
}
