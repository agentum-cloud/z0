// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
)

// Who may have asked for a write of a rule or a flow. In the application of these tests the rows say yes to everybody, so nothing but the question of
// the engine refuses.

// Scribble is an ordinary record: the permitted write made first in each transaction.
type Scribble struct{ Schema }

func (Scribble) Fields() []Field { return []Field{String("note").MaxLen(20)} }

type callbackKey struct{}

func (Scribble) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		if call, ok := ctx.Value(callbackKey{}).(func(context.Context, string)); ok {
			call(ctx, "hook")
		}
		return nil
	}
}

// Meddler is an ordinary record whose Hook writes what its fields say, whoever makes it; one that is deep makes a second one, which does.
type Meddler struct{ Schema }

func (Meddler) Fields() []Field {
	return []Field{String("resource").MaxLen(40), String("op").MaxLen(20), String("target").MaxLen(36).Optional(), JSON("body").Optional(), Bool("deep").Default(false)}
}

func (Meddler) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		w := WriterFrom(ctx)
		if _, err := w.Create("scribble", map[string]any{"note": "beside it"}); err != nil {
			return err
		}
		resource, _ := rec["resource"].(string)
		id, _ := rec["target"].(string)
		body, _ := rec["body"].(map[string]any)
		if rec["deep"] == true {
			next := maps.Clone(rec)
			for _, k := range []string{"id", "version", "created_at", "created_by", "created_kind", "updated_at", "updated_by", "deep"} {
				delete(next, k)
			}
			_, err := w.Create("meddler", next)
			return err
		}
		switch rec["op"] {
		case "create":
			_, err := w.Create(resource, body)
			return err
		case "patch":
			return w.Patch(resource, id, body)
		case "update":
			return w.Update(resource, id, body)
		case "delete":
			return w.Delete(resource, id)
		}
		return w.Restore(resource, id)
	}
}

func init() {
	for _, s := range []Interface{Scribble{}, Meddler{}} {
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
}

var originSchemas = []Interface{Scribble{}, Meddler{}}

// controlWrite is one write of a rule or a flow, or of a request of approval or a vote about one: op is an operation, the name of an action, or a write of a set.
type controlWrite struct {
	resource, op, id string
	body             map[string]any
}

func (c controlWrite) String() string { return c.op + " " + c.resource }

// do makes c in a Do.
func (c controlWrite) do(tx Tx) (err error) {
	switch c.op {
	case "create":
		_, err = tx.Create(c.resource, c.body)
	case "create if absent":
		_, _, err = tx.CreateIfAbsentOn(c.resource, "name", c.body)
	case "patch":
		_, err = tx.Patch(c.resource, c.id, c.body)
	case "update":
		_, err = tx.Update(c.resource, c.id, c.body)
	case "delete":
		_, err = tx.Delete(c.resource, c.id)
	case "restore":
		_, err = tx.Restore(c.resource, c.id)
	case "patch a set of":
		_, err = tx.PatchWhere(c.resource, c.body, Eq("id", c.id))
	case "delete a set of":
		_, err = tx.DeleteWhere(c.resource, Eq("id", c.id))
	default:
		_, err = tx.Action(c.resource, c.id, c.op, c.body)
	}
	return err
}

// asker is a road that asks over HTTP: the status and the answer.
type asker func(method, path string, body any, h ...string) (int, string)

// ask makes c through r.
func (c controlWrite) ask(r asker) (int, string) {
	all := "/" + c.resource + "s"
	one := all + "/" + c.id
	at := func() string {
		if c.op == "restore" || c.op == "erase" { // it was made and deleted
			return `"2"`
		}
		_, b := r("GET", one, nil)
		var rec struct{ Version json.Number }
		_ = json.Unmarshal([]byte(b), &rec)
		return `"` + rec.Version.String() + `"`
	}
	switch c.op {
	case "create":
		return r("POST", all, c.body)
	case "patch":
		return r("PATCH", one, c.body, "If-Match", at(), "Content-Type", "application/merge-patch+json")
	case "update":
		return r("PUT", one, c.body, "If-Match", at())
	case "delete":
		return r("DELETE", one, nil, "If-Match", at())
	case "restore", "erase":
		return r("POST", one+"/"+c.op, nil, "If-Match", at())
	}
	return r("POST", one+"/"+c.op, c.body, "If-Match", at())
}

// originWorld is an application that runs with the plugin crew, whose owner is ann.
type originWorld struct {
	t    *testing.T
	a    *App
	u    string
	url  string
	crew Handler
	opts []Option
	kept atomic.Pointer[context.Context] // of the last request that the road /crew/act served
	act  atomic.Pointer[func(context.Context) error]
	n    int
}

func newOriginWorld(t *testing.T, extra ...Option) *originWorld {
	t.Helper()
	pollOf(t)
	w := &originWorld{t: t}
	crew, plug := WithPlugin(Plugin{Name: "crew",
		Handler: Handler{Resources: []string{"scribble"}, Func: func(context.Context, http.Handler, Event) error { return nil }},
		Routes: []Route{{Method: "POST", Path: "/crew/act", ID: "crew_act", Summary: "Act", Status: http.StatusNoContent,
			Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				ctx := r.Context()
				w.kept.Store(&ctx)
				if f := w.act.Load(); f != nil {
					if err := (*f)(ctx); err != nil {
						rw.WriteHeader(http.StatusForbidden)
						return
					}
				}
				rw.WriteHeader(http.StatusNoContent)
			})}},
	})
	w.crew = crew
	open := withOpenFlowRules()
	w.opts = append(allowAllSeed(originSchemas), seedTables(openTables()...)...)
	w.opts = append(w.opts, open, plug, asTestActor, quick, withTuning(tuneOf(t)))
	w.opts = append(w.opts, extra...)
	w.u = pgDB(t, originSchemas, w.opts...)
	var err error
	if w.a, err = port(t, w.u, "ann", originSchemas, w.opts...); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(w.a)
	t.Cleanup(ts.Close)
	w.url = ts.URL
	return w
}

// by is the road of a request from outside, of the actor and kind who ("ann:person").
func (w *originWorld) by(who string) asker {
	return func(method, path string, body any, h ...string) (int, string) {
		w.t.Helper()
		code, _, b := hdo(w.t, method, w.url+path, bodyText(body), append([]string{"X-Test-Actor", who}, h...)...)
		return code, b
	}
}

func bodyText(body any) string {
	if m, ok := body.(map[string]any); body == nil || ok && m == nil {
		return ""
	}
	b, _ := json.Marshal(body)
	return string(b)
}

// via is the road through the api of a handler, or of a page, under ctx.
func via(ctx context.Context, api http.Handler) asker {
	return func(method, path string, body any, h ...string) (int, string) {
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(bodyText(body)))
		r.Host = "localhost"
		r.Header.Set("Content-Type", "application/json")
		for i := 0; i < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
}

// own makes a record as ann, by a request of hers, and gives its id.
func (w *originWorld) own(resource string, body map[string]any) string {
	w.t.Helper()
	code, b := w.by("ann:person")("POST", "/"+resource+"s", body)
	if code != 201 {
		w.t.Fatalf("ann's %s: %d %s", resource, code, b)
	}
	return idOf(w.t, b)
}

func (w *originWorld) name() string { w.n++; return fmt.Sprintf("n%d", w.n) }

func (w *originWorld) decision() string {
	return w.own("decision", map[string]any{"name": w.name()})
}

func (w *originWorld) version(d string) string {
	return w.own("decision_version", map[string]any{"decision_id": d, "table": json.RawMessage(emptyTable)})
}

func (w *originWorld) gone(resource, id string) string {
	w.t.Helper()
	if code, b := (controlWrite{resource, "delete", id, nil}).ask(w.by("ann:person")); code != 204 {
		w.t.Fatalf("ann deletes %s: %d %s", resource, code, b)
	}
	return id
}

func requestOf(operation, id string, input map[string]any) map[string]any {
	return map[string]any{"operation": operation, "record_id": id, "input": input, "expires_at": inAnHour()}
}

const delayDef = `{"steps":[{"stepId":"d","delay":"1h"}]}`

// writes is every write of a rule, a flow, a request about one and a vote on that, each on records of its own that ann made by requests.
func (w *originWorld) writes() []controlWrite {
	w.t.Helper()
	d, f := w.decision(), w.own("flow", map[string]any{"name": w.name()})
	table, def := map[string]any{"decision_id": d, "table": json.RawMessage(emptyTable)}, map[string]any{"flow_id": f, "definition": json.RawMessage(delayDef)}
	d2, f2 := w.decision(), w.own("flow", map[string]any{"name": w.name()})
	v2, fv2 := w.version(d2), w.own("flow_version", map[string]any{"flow_id": f2, "definition": json.RawMessage(delayDef)})
	about := func() string { return w.own("approval_request", requestOf("delete_decision", d, map[string]any{})) }
	yes := func(r string) map[string]any { return map[string]any{"approval_request_id": r, "verdict": "approve"} }
	name := func() map[string]any { return map[string]any{"name": w.name()} }
	return []controlWrite{
		{"decision", "create", "", name()},
		{"decision", "create if absent", "", name()},
		{"decision", "patch", w.decision(), map[string]any{"title": "x"}},
		{"decision", "patch a set of", w.decision(), map[string]any{"title": "x"}},
		{"decision", "update", w.decision(), name()},
		{"decision", "activate", d2, map[string]any{"active_version_id": v2}},
		{"decision", "delete", w.decision(), nil},
		{"decision", "delete a set of", w.decision(), nil},
		{"decision", "restore", w.gone("decision", w.decision()), nil},
		{"decision", "erase", w.gone("decision", w.decision()), nil},
		{"decision_version", "create", "", table},
		{"decision_version", "delete", w.version(d), nil},
		{"flow", "create", "", name()},
		{"flow", "patch", w.own("flow", name()), map[string]any{"title": "x"}},
		{"flow", "activate", f2, map[string]any{"active_version_id": fv2}},
		{"flow", "delete", w.own("flow", name()), nil},
		{"flow", "restore", w.gone("flow", w.own("flow", name())), nil},
		{"flow_version", "create", "", def},
		{"flow_version", "delete", w.own("flow_version", def), nil},
		{"approval_request", "create", "", requestOf("delete_decision", d, map[string]any{})},
		{"approval_request", "cancel", about(), nil},
		{"approval_request", "delete", about(), nil},
		{"approval_request", "delete a set of", about(), nil},
		{"approval_request", "restore", w.gone("approval_request", about()), nil},
		{"approval_request", "erase", w.gone("approval_request", about()), nil},
		{"approval_request", "create", "", requestOf("cancel_approval_request", about(), map[string]any{})},
		{"approval", "create", "", yes(about())},
		{"approval", "delete", w.own("approval", yes(about())), nil},
		{"approval", "create", "", yes(model.NewID())},
	}
}

// dump is every rule and flow, request of approval, vote, record and event of the application.
func dump(t *testing.T, u string) string {
	t.Helper()
	return oneText(t, u, `SELECT concat_ws(E'\n',
		(SELECT string_agg(x::text, E'\n' ORDER BY id) FROM decisions x), (SELECT string_agg(x::text, E'\n' ORDER BY id) FROM decision_versions x),
		(SELECT string_agg(x::text, E'\n' ORDER BY id) FROM flows x), (SELECT string_agg(x::text, E'\n' ORDER BY id) FROM flow_versions x),
		(SELECT string_agg(x::text, E'\n' ORDER BY id) FROM approval_requests x), (SELECT string_agg(x::text, E'\n' ORDER BY id) FROM approvals x),
		(SELECT string_agg(x::text, E'\n' ORDER BY id) FROM scribbles x), (SELECT string_agg(x::text, E'\n' ORDER BY id) FROM meddlers x),
		(SELECT string_agg(concat_ws(' ', resource, record_id, op, handler), E'\n' ORDER BY id) FROM z0_outbox))`)
}

const onlyRequests = "only a request of a person, or of an agent they let in, writes rules and flows"

// nothing makes each of ws by try and says which of them wrote anything, and which was refused in other words than those of the question.
func (w *originWorld) nothing(road string, ws []controlWrite, try func(controlWrite) (said string, forbidden bool)) {
	w.t.Helper()
	var wrote, other []string
	before := dump(w.t, w.u)
	for i, c := range ws {
		said, forbidden := try(c)
		if now := dump(w.t, w.u); now != before {
			wrote, before = append(wrote, c.String()), now
		} else if unknown := c.resource == "approval" && i == len(ws)-1; !unknown && (!forbidden || !strings.Contains(said, onlyRequests)) { // (a vote on nothing is refused whoever makes it)
			other = append(other, c.String()+": "+said)
		}
	}
	if len(wrote) > 0 {
		w.t.Errorf("%s wrote %d of %d: %s", road, len(wrote), len(ws), strings.Join(wrote, ", "))
	}
	if len(other) > 0 {
		w.t.Errorf("%s, refused in other words:\n%s", road, strings.Join(other, "\n"))
	}
}

var originKinds = []Kind{KindPerson, KindAgent, KindUnknown}

// Law: Origin.explained
// No code of the program writes a rule or a flow, asks for the approval of such a write, takes one back or votes on one: whoever it says it is, through
// whatever it was given. A permitted record is written first in the same transaction, and after each the database is as it was.
func TestNoCodeOfTheProgramWritesAPolicy(t *testing.T) {
	t.Parallel()
	t.Run("through middleware during a live request", func(t *testing.T) {
		t.Parallel()
		seen := map[string]int{}
		mw := WithMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				call := func(ctx context.Context, road string) {
					code, body := via(ctx, next)("POST", "/flows", map[string]any{"name": road})
					seen[road]++
					if code != 403 || !strings.Contains(body, onlyRequests) {
						t.Errorf("%s: %d %s", road, code, body)
					}
				}
				next.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), callbackKey{}, call)))
			})
		})
		_, watch := WithPlugin(Plugin{Name: "watch", Handler: Handler{
			Resources: []string{"scribble"},
			Match: func(ctx context.Context, _ Request) []string {
				ctx.Value(callbackKey{}).(func(context.Context, string))(ctx, "match")
				return nil
			},
			Func: func(context.Context, http.Handler, Event) error { return nil },
		}})
		w := newOriginWorld(t, mw, watch)
		route := func(ctx context.Context) error {
			ctx.Value(callbackKey{}).(func(context.Context, string))(ctx, "route")
			return nil
		}
		w.act.Store(&route)
		before := countOf(t, w.u, "SELECT count(*) FROM flows")
		press := via(t.Context(), w.a)
		if code, b := press("POST", "/scribbles", map[string]any{"note": "one"}); code != 201 {
			t.Fatal(code, b)
		}
		if code, b := press("POST", "/crew/act", nil); code != 204 {
			t.Fatal(code, b)
		}
		if seen["hook"] == 0 || seen["match"] == 0 || seen["route"] == 0 || countOf(t, w.u, "SELECT count(*) FROM flows") != before {
			t.Errorf("calls %v, want all three and no new flow", seen)
		}
	})
	inDo := func(ctx func() context.Context, auth Authority) func(controlWrite) (string, bool) {
		return func(c controlWrite) (string, bool) {
			if c.op == "erase" { // a Tx has none
				return onlyRequests, true
			}
			err := Do(ctx(), auth, func(tx Tx) error {
				if _, err := tx.Create("scribble", map[string]any{"note": "first"}); err != nil {
					return err
				}
				return c.do(tx)
			})
			return fmt.Sprint(err), errors.Is(err, ErrForbidden)
		}
	}
	overHTTP := func(r asker) func(controlWrite) (string, bool) {
		return func(c controlWrite) (string, bool) {
			if strings.Contains(c.op, " ") { // no route writes a set
				return onlyRequests, true
			}
			code, b := c.ask(r)
			return fmt.Sprint(code, " ", b), code == 403
		}
	}
	for _, k := range originKinds {
		t.Run("in a Do as "+cmpKind(k), func(t *testing.T) {
			t.Parallel()
			w := newOriginWorld(t)
			ann := Principal{Actor: "ann", Kind: k}
			own := func() context.Context { return w.a.Context(t.Context()) } // a timer's, a Start's, a Prune's
			w.nothing("z0.As", w.writes(), inDo(own, As(ann)))
			w.nothing("z0.AsHandlerFor", w.writes(), inDo(own, AsHandlerFor(w.crew, ann)))
			if k == KindUnknown {
				w.nothing("z0.AsHandler", w.writes(), inDo(own, AsHandler(w.crew)))
			}
		})
		t.Run("through the api of a handler as "+cmpKind(k), func(t *testing.T) {
			t.Parallel()
			w := newOriginWorld(t)
			ann, api := Principal{Actor: "ann", Kind: k}, handlerAPI(w.a.h, "crew")
			ctx := w.a.Context(t.Context())
			w.nothing("the api with z0.As", w.writes(), overHTTP(via(WithAuthority(ctx, As(ann)), api)))
			w.nothing("the api with z0.AsHandlerFor", w.writes(), overHTTP(via(WithAuthority(ctx, AsHandlerFor(w.crew, ann)), api)))
			if k == KindUnknown {
				w.nothing("the api alone", w.writes(), overHTTP(via(ctx, api)))
			}
		})
		t.Run("in the request of ann, "+cmpKind(k), func(t *testing.T) {
			t.Parallel()
			w := newOriginWorld(t)
			ann, who := Principal{Actor: "ann", Kind: k}, "ann:"+string(k)
			press := w.by(who)
			w.nothing("a route", w.writes(), func(c controlWrite) (string, bool) {
				var err error
				f := func(ctx context.Context) error {
					var forbidden bool
					said := ""
					if said, forbidden = inDo(func() context.Context { return ctx }, As(ann))(c); !forbidden {
						err = errors.New(said)
						return err
					}
					err = fmt.Errorf("%w%s", ErrForbidden, said)
					return err
				}
				w.act.Store(&f)
				_, _ = press("POST", "/crew/act", nil)
				return fmt.Sprint(err), errors.Is(err, ErrForbidden)
			})
			none := func(context.Context) error { return nil }
			w.act.Store(&none)
			_, _ = press("POST", "/crew/act", nil)
			kept := func() context.Context { return context.WithoutCancel(*w.kept.Load()) }
			w.nothing("a Do in the context kept from it", w.writes(), inDo(kept, As(ann)))
			w.nothing("the api of a page in the context kept from it", w.writes(), overHTTP(via(model.WithActor(kept(), model.Actor{ID: "ann", Kind: k}), w.a.h)))

			for _, deep := range []bool{false, true} {
				w.nothing(fmt.Sprintf("a Hook below ann's own record (deep: %t)", deep), w.writes(), func(c controlWrite) (string, bool) {
					switch c.op { // what a Writer has
					case "create", "patch", "update", "delete", "restore":
					default:
						return onlyRequests, true
					}
					body := map[string]any{"resource": c.resource, "op": c.op, "deep": deep}
					if c.id != "" {
						body["target"] = c.id
					}
					if c.body != nil {
						body["body"] = c.body
					}
					code, b := press("POST", "/meddlers", body)
					return fmt.Sprint(code, " ", b), code == 403
				})
			}
			// a request of several writes, the first of them one that ann may make: all or none
			w.nothing("a Hook in a /batch", []controlWrite{{"flow", "create", "", map[string]any{"name": w.name()}}, {}}, func(c controlWrite) (string, bool) {
				if c.op == "" {
					return onlyRequests, true
				}
				code, b := press("POST", "/batch", map[string]any{"operations": []any{
					map[string]any{"resource": "decisions", "op": "create", "body": map[string]any{"name": w.name()}},
					map[string]any{"resource": "meddlers", "op": "create", "body": map[string]any{"resource": c.resource, "op": c.op, "body": c.body}},
				}})
				return fmt.Sprint(code, " ", b), code == 403
			})
		})
	}

	// the code of a plugin that the application calls: at the start, each hour, and to say who an owner is
	t.Run("the Start, the Prune and the OwnerResolve of a plugin", func(t *testing.T) {
		t.Parallel()
		w := newOriginWorld(t)
		for i, k := range originKinds {
			ann := As(Principal{Actor: "ann", Kind: k})
			w.nothing("Plugin.Prune, "+cmpKind(k), w.writes(), func(c controlWrite) (said string, forbidden bool) {
				var log bytes.Buffer
				w.a.prune(t.Context(), []pruneJob{{"crew", func(ctx context.Context) error {
					said, forbidden = inDo(func() context.Context { return ctx }, ann)(c)
					return nil
				}}}, &log)
				return said, forbidden
			})
			for _, c := range []controlWrite{{"flow", "create", "", map[string]any{"name": w.name()}}, {"decision", "activate", w.decision(), nil}} {
				if c.id != "" {
					c.body = map[string]any{"active_version_id": w.version(c.id)}
				}
				before := dump(t, w.u)
				_, starts := WithPlugin(Plugin{Name: "starter", Start: func(ctx context.Context) error {
					return Do(ctx, ann, func(tx Tx) error {
						if _, err := tx.Create("scribble", map[string]any{"note": "first"}); err != nil {
							return err
						}
						return c.do(tx)
					})
				}})
				_, err := port(t, w.u, "ann", originSchemas, append(w.opts, starts)...)
				if dump(t, w.u) != before {
					t.Errorf("Plugin.Start, %s, wrote: %s", cmpKind(k), c)
				}
				if err == nil || !strings.Contains(err.Error(), "the plugin starter") || !strings.Contains(err.Error(), onlyRequests) {
					t.Errorf("Plugin.Start, %s, %s: %v, want the start refused and the plugin named", cmpKind(k), c, err)
				}
			}
			before := dump(t, w.u)
			_, resolves := WithPlugin(Plugin{Name: "resolver", OwnerKey: func(o string) (string, error) { return o, nil }, OwnerResolve: func(tx Tx, key string) (string, error) {
				if _, err := tx.Create("scribble", map[string]any{"note": "first"}); err != nil {
					return "", err
				}
				_, err := tx.Create("flow", map[string]any{"name": w.name()})
				return key, err
			}})
			if _, err := port(t, w.u, fmt.Sprint("bob", i), originSchemas, append(w.opts, resolves)...); err == nil || !strings.Contains(err.Error(), onlyRequests) || dump(t, w.u) != before {
				t.Errorf("Plugin.OwnerResolve: %v, and the database changed: %t", err, dump(t, w.u) != before)
			}
		}
	})
}

func cmpKind(k Kind) string {
	if k == KindUnknown {
		return "of no kind"
	}
	return string(k)
}

// A run of a flow is no request: a version that says so is not saved any more, and one that an older release left in force stops at the step, in an incident,
// with what it wrote before; `check` names it, and the owner reads the refusal in the run.
func TestAFlowWritesNoRule(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	d := w.decision()
	r := w.own("approval_request", requestOf("delete_decision", d, map[string]any{}))
	step := func(op string, act map[string]any) string {
		act["stepId"], act["operationId"] = "act", op
		b, _ := json.Marshal(act)
		return defOf(`{"stepId":"first","operationId":"create_scribble","requestBody":{"note":"first"}}`, string(b))
	}
	named := 0
	for op, act := range map[string]map[string]any{
		"create_decision": {"requestBody": map[string]any{"name": "by-a-flow"}},
		"patch_decision":  {"parameters": map[string]any{"id": d}, "requestBody": map[string]any{"title": "by-a-flow"}},
		"create_approval": {"requestBody": map[string]any{"approval_request_id": r, "verdict": "approve"}},
	} {
		def := step(op, act)
		f := w.own("flow", map[string]any{"name": w.name()})
		code, b := w.by("ann:person")("POST", "/flow_versions", map[string]any{"flow_id": f, "definition": json.RawMessage(def)})
		if control := op != "create_approval"; control != (code == 422 && strings.Contains(b, "module_resource") && strings.Contains(b, onlyRequests)) {
			t.Errorf("the save of a flow whose step is %s: %d %s", op, code, b)
		} else if control {
			named++
		}
		v := w.own("flow_version", map[string]any{"flow_id": f, "definition": json.RawMessage(delayDef)})
		activateFlowVersion(t, w.url, v)
		exec(t, w.u, `UPDATE flow_versions SET definition = '`+def+`' WHERE id = '`+v+`'`) // as an older release saved it
		control := func() string {
			return oneText(t, w.u, `SELECT concat_ws(' ', (SELECT string_agg(x::text, ',' ORDER BY id) FROM decisions x), (SELECT count(*) FROM approvals))`)
		}
		before := control()
		run := w.own("flow_run", map[string]any{"flow_id": f})
		eventually(t, "the run of "+op+" ends", func() bool {
			return countOf(t, w.u, `SELECT count(*) FROM flow_runs WHERE id = $1 AND status IN ('incident', 'completed')`, run) == 1
		})
		if status := oneText(t, w.u, `SELECT status || ' ' || coalesce(incident_code, '') FROM flow_runs WHERE id = '`+run+`'`); status != "incident forbidden" || control() != before {
			t.Errorf("a run whose step is %s: %s, and the rules and votes changed: %t", op, status, control() != before)
		}
		if n := countOf(t, w.u, `SELECT count(*) FROM flow_steps WHERE flow_run_id = $1 AND status = 'completed'`, run); n != 1 {
			t.Errorf("%s: %d steps completed, want the one before it", op, n)
		}
	}
	w.a.Close()
	_, found, _ := look(t, w.u, "ann", originSchemas, w.opts...)
	for _, line := range found {
		if !strings.Contains(line, "module_resource") || !strings.Contains(line, onlyRequests) {
			t.Errorf("check says %q", line)
		}
	}
	if len(found) != named {
		t.Errorf("check names %d flows, want %d: %q", len(found), named, found)
	}
}

// Law: Origin.vote_from_outside
// Code asks for the approval of an ordinary write, and votes on one, as it always could: what it may do there is rows.
func TestCodeAsksForTheApprovalOfAnOrdinaryWrite(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	j := w.own("scribble", map[string]any{"note": "x"})
	ctx := w.a.Context(t.Context())
	var r map[string]any
	step := func(what string, as string, fn func(Tx) error) {
		t.Helper()
		if err := Do(ctx, As(Principal{Actor: as, Kind: KindPerson}), fn); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	step("a request", "ann", func(tx Tx) (err error) {
		r, err = tx.Create("approval_request", requestOf("delete_scribble", j, map[string]any{}))
		return err
	})
	var v map[string]any
	step("a vote", "bob", func(tx Tx) (err error) {
		v, err = tx.Create("approval", map[string]any{"approval_request_id": r["id"], "verdict": "approve"})
		return err
	})
	step("its withdrawal", "bob", func(tx Tx) error { _, err := tx.Delete("approval", v["id"].(string)); return err })
	step("the cancel", "ann", func(tx Tx) error {
		_, err := tx.Action("approval_request", r["id"].(string), "cancel", nil)
		return err
	})
}

// A document drawn for code offers no control of a rule that code may not write, and one drawn for the owner offers them; z0.Allowed says of a person what a
// request of theirs would meet, whoever asks.
func TestWhatIsOfferedOfARuleIsWhatIsTaken(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	d := w.decision()
	doc := []string{"Accept", "application/vnd.z0+json"}
	_, owner := w.by("ann:person")("GET", "/decisions/"+d, nil, doc...)
	ctx := w.a.Context(t.Context())
	_, code := via(ctx, handlerAPI(w.a.h, "crew"))("GET", "/decisions/"+d, nil, doc...)
	offered := func(b string) (names []string) {
		var m struct {
			Controls map[string]json.RawMessage `json:"_controls"`
		}
		if err := json.Unmarshal([]byte(b), &m); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		for k := range m.Controls {
			names = append(names, k)
		}
		return names
	}
	for _, c := range []string{"patch", "delete"} {
		has := func(names []string) bool { return strings.Contains(" "+strings.Join(names, " ")+" ", " "+c+" ") }
		if !has(offered(owner)) || has(offered(code)) {
			t.Errorf("%s is offered to the owner in %v and to code in %v", c, offered(owner), offered(code))
		}
	}
	if !strings.Contains(" "+strings.Join(offered(code), " ")+" ", " evaluate ") {
		t.Errorf("evaluate, which writes nothing, is not offered to code: %v", offered(code))
	}
	if err := Allowed(ctx, Request{Resource: "flow", Op: OpCreate, New: map[string]any{"name": "x"}}, Principal{Actor: "ann", Kind: KindPerson}); err != nil {
		t.Errorf("may ann write a flow: %v", err)
	}
}

// What the page that changes a rule asks for: a dry run of the save, which says what is wrong and where and keeps nothing, and then the save itself.
func TestAnOwnerChecksARuleAndSavesIt(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	d := w.own("decision", map[string]any{"name": w.name()})
	ask := w.by("ann:person")
	table := func(title, value string) json.RawMessage {
		return json.RawMessage(`{"hit":"FIRST","outputs":[{"name":"fee","type":"int"}],"rows":[{"key":"all","title":"` + title + `","then":{"fee":` + value + `}}]}`)
	}
	check := func(table json.RawMessage) (int, string) {
		return ask("POST", "/batch", map[string]any{"dry_run": true, "operations": []any{
			map[string]any{"resource": "decision_versions", "op": "create", "body": map[string]any{"decision_id": d, "table": table, "reason": "a higher fee"}}}})
	}
	before := dump(t, w.u)
	if code, b := check(table("Phí của mọi người", "200")); code != 200 || !strings.Contains(b, `"dry_run":true`) || !strings.Contains(b, `"title":"Phí của mọi người"`) {
		t.Errorf("a check: %d %s", code, b)
	}
	if code, b := check(table("", "1.5")); code != 422 || !strings.Contains(b, `"field":"/table/rows/0/title"`) || !strings.Contains(b, `"field":"/table/rows/0/then/fee"`) || !strings.Contains(b, `"index":0`) {
		t.Errorf("a check of what cannot be saved: %d %s", code, b)
	}
	// the longest title there may be, and one more
	if code, b := check(table(strings.Repeat("ộ", 120), "200")); code != 200 {
		t.Errorf("a title of 120 characters: %d %s", code, b)
	}
	if code, b := check(table(strings.Repeat("ộ", 121), "200")); code != 422 || !strings.Contains(b, `"field":"/table/rows/0/title"`) {
		t.Errorf("a title of 121 characters: %d %s", code, b)
	}
	if dump(t, w.u) != before {
		t.Error("a check keeps something")
	}
	if code, b := ask("POST", "/decision_versions", map[string]any{"decision_id": d, "table": table("Phí của mọi người", "200")}); code != 201 || countOf(t, w.u, `SELECT count(*) FROM decision_versions WHERE decision_id = $1`, d) != 1 {
		t.Errorf("the save: %d %s", code, b)
	}
}

// Law: Origin.explained
// What an owner asks for by a request is written, on each road there is from outside, with all that z0 derives from it.
func TestAnOwnersOwnRequestStillWrites(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	for _, who := range []string{"ann:person", "ann:agent", "ann:"} {
		for i, ws := 0, w.writes(); i < len(ws)-1; i++ { // (the last is a vote on nothing)
			c := ws[i]
			if strings.Contains(c.op, " ") {
				continue
			}
			before := dump(t, w.u)
			if code, b := c.ask(w.by(who)); code < 200 || code > 299 || dump(t, w.u) == before {
				t.Errorf("%s asks to %s: %d %s", who, c, code, b)
			}
		}
	}
	if code, b := (controlWrite{"approval", "create", "", map[string]any{"approval_request_id": model.NewID(), "verdict": "approve"}}).ask(w.by("ann:person")); code != 422 || !strings.Contains(b, "unknown_reference") {
		t.Errorf("a vote on nothing: %d %s", code, b)
	}

	// /batch: each write is outermost, all of them or none
	d := model.NewID()
	table := map[string]any{"resource": "decision_versions", "op": "create", "body": map[string]any{"decision_id": d, "table": json.RawMessage(emptyTable)}}
	batch := func(name string) (int, string) {
		return w.by("ann:person")("POST", "/batch", map[string]any{"operations": []any{
			map[string]any{"resource": "decisions", "op": "create", "body": map[string]any{"id": d, "name": name}}, table}})
	}
	taken := w.name()
	w.own("decision", map[string]any{"name": taken})
	before := dump(t, w.u)
	if code, b := batch(taken); code < 400 || dump(t, w.u) != before {
		t.Errorf("a batch whose name is taken: %d %s", code, b)
	}
	if code, b := batch(w.name()); code != 200 || countOf(t, w.u, `SELECT count(*) FROM decision_versions WHERE decision_id = $1`, d) != 1 {
		t.Errorf("a batch: %d %s", code, b)
	}

	// MCP
	cs := mcpSession(t, w.url+"/mcp")
	name := w.name()
	if text, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/flows"), "control": "create", "input": map[string]any{"name": name}}); isErr || countOf(t, w.u, `SELECT count(*) FROM flows WHERE name = $1`, name) != 1 {
		t.Errorf("over MCP: %s", text)
	}

	// a delete with its cascade: the version, and the scan row of it, which only the engine writes
	f := w.own("flow", map[string]any{"name": w.name()})
	v := w.own("flow_version", map[string]any{"flow_id": f, "definition": json.RawMessage(delayDef)})
	exec(t, w.u, `INSERT INTO flow_scans (id, version, created_at, updated_at, flow_version_id, scanned_until, scan_reach) VALUES (gen_random_uuid(), 1, now(), now(), '`+v+`', now(), now())`)
	w.gone("flow_version", v)
	if n := countOf(t, w.u, `SELECT count(*) FROM flow_scans WHERE flow_version_id = $1 AND deleted_at IS NULL`, v); n != 0 {
		t.Errorf("%d scan rows live after their version", n)
	}

	// the task that the end of a schedule leaves
	f = w.own("flow", map[string]any{"name": w.name()})
	activateFlowVersion(t, w.url, w.own("flow_version", map[string]any{"flow_id": f, "definition": json.RawMessage(hourly)}))
	activateFlowVersion(t, w.url, w.own("flow_version", map[string]any{"flow_id": f, "definition": json.RawMessage(delayDef)}))
	if n := countOf(t, w.u, `SELECT count(*) FROM flow_tasks WHERE flow_id = $1`, f); n != 1 {
		t.Errorf("the schedule that ended left %d tasks, want 1", n)
	}

	// new owners: the start writes, and the open requests end
	r := w.own("approval_request", requestOf("delete_decision", w.decision(), map[string]any{}))
	w.a.Close()
	if _, err := port(t, w.u, "carol", originSchemas, w.opts...); err != nil {
		t.Fatal(err)
	}
	if status := oneText(t, w.u, `SELECT status FROM approval_requests WHERE id = '`+r+`'`); status != "cancelled" {
		t.Errorf("a request open at the hand-over is %s", status)
	}
}

// Law: Origin.pass_leaves_control
// The pass of retention is code: the rules, the requests about them and their votes stay where they are, however old, and they hold up no record behind
// them; nor does a record that its rows keep.
func TestRetentionLeavesTheRulesAndGoesOn(t *testing.T) {
	t.Parallel()
	u := pgDB(t, []Interface{Husk{}, Keepsake{}}, seedTables(openTables()...)...)
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	src := map[string]string{}
	for _, r := range []string{"approval", "keepsake"} {
		src["z0.data.keep_for@"+r] = day1
	}
	for _, r := range []string{"decision", "decision_version", "flow", "flow_version", "approval_request", "approval"} {
		src["z0.data.erase_after@"+r] = day1
	}
	schemas := []Interface{Husk{}, Keepsake{}}
	opts := append(append(allowAllSeed(schemas), seedTables(openTables()...)...), withOpenFlowRules(), withTuning(tuneOf(t)), WithPool(pool), asAnn, withSource(src))
	a, err := New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	make := func(plural string, body any) string {
		t.Helper()
		code, _, b := hdo(t, "POST", ts.URL+"/"+plural, bodyText(body))
		if code != 201 {
			t.Fatalf("%s: %d %s", plural, code, b)
		}
		return idOf(t, b)
	}
	// two votes, on a request about a rule and on one about a record, and the same two deleted long ago; the rule's are the older
	d, h := make("decisions", map[string]any{"name": "d"}), make("husks", map[string]any{"note": "x"})
	old := make("decisions", map[string]any{"name": "old"})
	kept, keptGone := make("keepsakes", map[string]any{"held": true}), make("keepsakes", map[string]any{"held": false})
	about := func(op, id string) (r, v string) {
		r = make("approval_requests", requestOf(op, id, map[string]any{}))
		return r, make("approvals", map[string]any{"approval_request_id": r, "verdict": "approve"})
	}
	rule, ruleVote := about("delete_decision", d)
	rec, recVote := about("delete_husk", h)
	rule2, ruleVote2 := about("delete_decision", d)
	rec2, recVote2 := about("delete_husk", h)
	execSQL(t, pool, `UPDATE decisions SET deleted_at = now() - interval '30 days' WHERE id = $1`, old)
	for i, id := range []string{ruleVote2, recVote2} {
		execSQL(t, pool, `UPDATE approvals SET deleted_at = now() - $2 * interval '1 day' WHERE id = $1`, id, 20-i)
	}
	for i, id := range []string{rule2, rec2} {
		execSQL(t, pool, `UPDATE approval_requests SET deleted_at = now() - $2 * interval '1 day' WHERE id = $1`, id, 20-i)
	}
	execSQL(t, pool, `UPDATE approvals SET created_at = now() - interval '10 days' WHERE id = $1`, ruleVote)
	execSQL(t, pool, `UPDATE approvals SET created_at = now() - interval '9 days' WHERE id = $1`, recVote)
	execSQL(t, pool, `UPDATE keepsakes SET created_at = now() - interval '10 days' WHERE id = $1`, kept)
	execSQL(t, pool, `UPDATE keepsakes SET created_at = now() - interval '9 days' WHERE id = $1`, keptGone)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	live := func(table, id string) string {
		t.Helper()
		return oneText(t, u, `SELECT coalesce((SELECT CASE WHEN deleted_at IS NULL THEN 'live' ELSE 'deleted' END FROM `+table+` WHERE id = '`+id+`'), 'erased')`)
	}
	for _, c := range []struct{ what, table, id, want string }{
		{"the vote about a rule", "approvals", ruleVote, "live"},
		{"the vote about a record, behind it", "approvals", recVote, "deleted"},
		{"the request about a rule", "approval_requests", rule, "live"},
		{"the request about a record", "approval_requests", rec, "live"},
		{"the deleted vote about a rule", "approvals", ruleVote2, "deleted"},
		{"the deleted request about a rule", "approval_requests", rule2, "deleted"},
		{"the deleted vote about a record", "approvals", recVote2, "erased"},
		{"the deleted request about a record", "approval_requests", rec2, "erased"},
		{"a deleted rule", "decisions", old, "deleted"},
		{"a record its rows keep", "keepsakes", kept, "live"},
		{"the record behind it", "keepsakes", keptGone, "deleted"},
	} {
		if got := live(c.table, c.id); got != c.want {
			t.Errorf("%s is %s, want %s", c.what, got, c.want)
		}
	}
	if s := log.String(); strings.Count(s, "\n") != 1 || !strings.Contains(s, "retention of keepsake: delete of keepsake "+kept) {
		t.Errorf("the pass says %q, want one line, of the record its rows keep", s)
	}
}

// The first refusal still appears once, even with a full page behind it.
func TestRetentionPassesAFullPageOfRefusals(t *testing.T) {
	t.Parallel()
	rs := []Interface{Keepsake{}}
	opts := allowAllSeed(rs)
	u := pgDB(t, rs, opts...)
	a, err := port(t, u, "ann", rs, opts...)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, u, `INSERT INTO keepsakes (id, version, created_at, updated_at, held)
		SELECT gen_random_uuid(), 1, now() - interval '10 days', now(), true FROM generate_series(1, `+fmt.Sprint(retentionBatch+1)+`);
		INSERT INTO keepsakes (id, version, created_at, updated_at, held) VALUES (gen_random_uuid(), 1, now() - interval '9 days', now(), false)`)
	live := "SELECT count(*) FROM keepsakes WHERE deleted_at IS NULL"
	err = a.keep(a.Context(t.Context()), "keepsake", time.Now().Add(-24*time.Hour), retentionBatch) // it asks for a page of refusals, and no more
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d records stay", retentionBatch)) || countOf(t, u, live) != retentionBatch+2 {
		t.Errorf("a pass that has met its limit goes on: %v", err)
	}
	err = a.keep(a.Context(t.Context()), "keepsake", time.Now().Add(-24*time.Hour), retentionHeld)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d records stay", retentionBatch+1)) ||
		countOf(t, u, "SELECT count(*) FROM keepsakes WHERE held = (deleted_at IS NOT NULL)") != 0 {
		t.Errorf("only the record behind the holds should go: %v", err)
	}
}

func TestRetentionNeverReadsAControlTable(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"decision", "decision_version", "flow", "flow_version"} {
		if ids, err := takeable(nil, name, &model.Query{}); err != nil || len(ids) != 0 {
			t.Errorf("%s: %v %v", name, ids, err)
		}
	}
}

// Keepsake is a resource whose rows let nobody delete a record that is held.
type Keepsake struct{ Schema }

func (Keepsake) Fields() []Field { return []Field{Bool("held")} }

func init() {
	rowsOf[reflect.TypeOf(Keepsake{})] = `[{"key":"held","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"held","eq":true}]},"then":{"effect":"deny"}},` + allowRow + `]`
}

// A page of nothing but rules is passed over, so that what lies behind it goes in the same pass.
func TestAPageOfRulesHoldsUpNothing(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	d, j := w.decision(), w.own("scribble", map[string]any{"note": "x"})
	exec(t, w.u, `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, authors, expires_at, status)
		SELECT gen_random_uuid(), 1, now() - interval '20 days', now(), 'delete_decision', 'decision', '`+d+`', '{}', '[]', now() + interval '1 day', 'open' FROM generate_series(1, `+fmt.Sprint(retentionBatch+1)+`)`)
	last := w.own("approval_request", requestOf("delete_scribble", j, map[string]any{}))
	exec(t, w.u, `UPDATE approval_requests SET created_at = now() - interval '10 days' WHERE id = '`+last+`'`)
	if err := w.a.keep(w.a.Context(t.Context()), "approval_request", time.Now().Add(-24*time.Hour), retentionHeld); err != nil {
		t.Error(err)
	}
	if n := countOf(t, w.u, `SELECT count(*) FROM approval_requests WHERE deleted_at IS NOT NULL`); n != 1 || countOf(t, w.u, `SELECT count(*) FROM approval_requests WHERE id = $1 AND deleted_at IS NOT NULL`, last) != 1 {
		t.Errorf("%d requests deleted, want the one about a record", n)
	}
}

// The deploy sees an incompatible step before starting the new program, even on a version written before the check.
func TestCheckNamesAnOldFlowThatWritesARule(t *testing.T) {
	t.Parallel()
	u, a := oldBuild(t, firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow), flowSeed("was", reads))
	a.Close()
	exec(t, u, `UPDATE flow_versions SET definition = jsonb_set(definition,'{steps,0,operationId}','"create_decision"')`)
	code, found, _ := look(t, u, "ann", []Interface{Umbrella{}, Cloakroom{}, Harbour{}}, seedOf(harbourTable))
	if code != 1 || !slices.ContainsFunc(found, func(line string) bool {
		return strings.Contains(line, `the flow "was"`) && strings.Contains(line, "in force") && strings.Contains(line, "create_decision") && strings.Contains(line, onlyRequests)
	}) {
		t.Fatalf("check: %d %q", code, found)
	}
}

func TestRoleMatrixOnPostgres18(t *testing.T) {
	t.Parallel()
	_, env := testdb.Roles(t)
	if code, _, why := do2(t, env, initSchemas, nil, "migrate", "platform"); code != 0 {
		t.Fatal(code, why)
	}

	ctx := t.Context()
	b, c, m := asLogin(t, env("DATABASE_URL")), asLogin(t, env("Z0_CONTROL_DATABASE_URL")), asLogin(t, env("Z0_MIGRATOR_DATABASE_URL"))
	admin := asLogin(t, env("Z0_INSTALLER_DATABASE_URL"))
	must := func(db *pgx.Conn, sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %s: %v", db.Config().User, sql, err)
		}
	}
	denied := func(db *pgx.Conn, sql string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, sql, args...)
		if e, ok := errors.AsType[*pgconn.PgError](err); !ok || e.Code != "42501" {
			t.Errorf("%s: %s: got %v, want insufficient privilege", db.Config().User, sql, err)
		}
	}
	none := func(db *pgx.Conn, sql string) {
		t.Helper()
		if tag, err := db.Exec(ctx, sql); err != nil || tag.RowsAffected() != 0 {
			t.Errorf("expected no visible rows for %s: %s %v", sql, tag, err)
		}
	}
	must(m, "CREATE TABLE public.orders(id uuid PRIMARY KEY); CREATE FUNCTION public.probe() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$")
	must(b, "INSERT INTO public.orders VALUES(gen_random_uuid())")
	denied(c, "SELECT * FROM public.orders")
	for _, db := range []*pgx.Conn{b, c, m} {
		for _, to := range []*pgx.Conn{b, c, m, admin} {
			if db != to {
				denied(db, "SET ROLE "+to.Config().User)
			}
		}
		for _, table := range duties.Tables(false, true) {
			q := "public." + table.Name
			if db == m {
				denied(db, "SELECT * FROM "+q)
			} else {
				must(db, "SELECT * FROM "+q+" LIMIT 0")
			}
			if table.Name == "outbox_messages" {
				continue
			}
			denied(db, "TRUNCATE "+q+" CASCADE")
			denied(db, "DROP TABLE "+q+" CASCADE")
			denied(db, "ALTER TABLE "+q+" ADD COLUMN probe boolean")
			denied(db, "CREATE TRIGGER probe AFTER DELETE ON "+q+" FOR EACH ROW EXECUTE FUNCTION public.probe()")
			if db == m || db == b && table.Business == "" || db == c && table.Control == "" {
				denied(db, "DELETE FROM "+q+" WHERE false")
				denied(db, "INSERT INTO "+q+" DEFAULT VALUES")
			}
		}
	}
	denied(m, "ALTER TABLE public.orders ADD FOREIGN KEY(id) REFERENCES public.decisions(id)")
	denied(m, "ALTER TABLE public.orders ADD FOREIGN KEY(id) REFERENCES public.decisions(id) ON DELETE CASCADE")
	if _, err := m.PgConn().CopyTo(ctx, &bytes.Buffer{}, "COPY public.decisions TO STDOUT"); err == nil {
		t.Error("migrator copied decisions")
	} else if e, ok := errors.AsType[*pgconn.PgError](err); !ok || e.Code != "42501" {
		t.Fatal(err)
	}
	denied(b, "CREATE TABLE public.unsafe(id int)")
	denied(b, "SET session_replication_role=replica")
	denied(b, "SET SESSION AUTHORIZATION "+c.Config().User)
	denied(b, "UPDATE public.z0_outbox SET resource='flow'")
	denied(c, "UPDATE public.z0_owner SET owners_key='x'")
	must(c, "UPDATE public.z0_owner SET ids=ids")
	must(c, "UPDATE public.flow_runs SET input=input")
	must(c, "UPDATE public.flow_steps SET outcome=outcome")
	denied(c, "UPDATE public.flow_steps SET status=status")
	denied(c, "DELETE FROM public.flow_steps WHERE false")
	denied(c, "INSERT INTO public.flow_steps DEFAULT VALUES")
	denied(c, "UPDATE public.flow_runs SET status=status")
	must(b, "UPDATE public.z0_outbox SET attempts=attempts")
	must(c, "SET search_path=pg_catalog")
	must(c, "INSERT INTO public.z0_outbox (id,handler,resource,record_id,op,version,created_at,status,attempts,due_at) VALUES(gen_random_uuid(),'x','flow_task',gen_random_uuid(),'create',1,now(),'pending',0,now())")
	must(b, "DELETE FROM public.z0_outbox WHERE resource='flow_task'")
	const request = "INSERT INTO public.approval_requests (id,version,created_at,updated_at,operation,resource,input,authors,expires_at,status) VALUES (gen_random_uuid(),1,now(),now(),'x',$1,'{}','[]',now(),'open')"
	for _, res := range model.ClosedResources() {
		denied(b, request, res)
		must(c, request, res)
	}
	must(b, request, "order")
	const vote = "INSERT INTO public.approvals (id,version,created_at,updated_at,verdict,by_author,approval_request_id) SELECT gen_random_uuid(),1,now(),now(),'approve',false,id FROM public.approval_requests WHERE "
	denied(b, vote+"control")
	must(c, vote+"control")
	must(b, vote+"NOT control")
	denied(b, "INSERT INTO public.approvals (id,version,created_at,updated_at,verdict,by_author,approval_request_id) VALUES (gen_random_uuid(),1,now(),now(),'approve',false,gen_random_uuid())")
	denied(b, "SET row_security=off; UPDATE public.approval_requests SET status='used' WHERE control")
	must(b, "RESET row_security")
	must(b, "SELECT 1 FROM public.flow_runs FOR SHARE")
	must(b, "SELECT id FROM public.z0_outbox FOR UPDATE SKIP LOCKED")
	none(b, "DELETE FROM public.approval_requests WHERE control")
	none(b, "UPDATE public.approval_requests SET input='{}' WHERE control")
	must(b, "UPDATE public.approval_requests SET input='{}' WHERE NOT control")
	denied(b, "INSERT INTO public.approval_requests (id,version,created_at,updated_at,operation,resource,input,authors,expires_at,status) SELECT id,1,now(),now(),'x','order','{}','[]',now(),'open' FROM public.approval_requests WHERE control ON CONFLICT (id) DO UPDATE SET resource='order'")
	none(b, "UPDATE public.approvals SET deleted_at=now() WHERE approval_request_id IN (SELECT id FROM public.approval_requests WHERE control)")
	denied(b, "UPDATE public.approval_requests SET resource='flow_task' WHERE NOT control")
	denied(b, "UPDATE public.approvals SET approval_request_id=(SELECT id FROM public.approval_requests WHERE control LIMIT 1)")
	must(c, "UPDATE public.approval_requests SET reason='x'")
	must(c, "UPDATE public.approvals SET reason='x'")
	// one request is masked: it and its votes have no reason any more, and every other keeps its own
	var one string
	if err := c.QueryRow(ctx, "SELECT approval_request_id FROM public.approvals ORDER BY id LIMIT 1").Scan(&one); err != nil {
		t.Fatal(err)
	}
	must(b, "SELECT * FROM public.z0_mask($1::uuid[])", []string{one})
	var gone, of, kept, others int
	if err := c.QueryRow(ctx, `SELECT count(*) FILTER (WHERE mine AND reason IS NULL), count(*) FILTER (WHERE mine), count(*) FILTER (WHERE NOT mine AND reason = 'x'), count(*) FILTER (WHERE NOT mine)
		FROM (SELECT id = $1 AS mine, reason FROM public.approval_requests UNION ALL SELECT approval_request_id = $1, reason FROM public.approvals) r`, one).Scan(&gone, &of, &kept, &others); err != nil || gone != of || of < 2 || kept != others || others < 2 {
		t.Errorf("one request masked: %d of its %d reasons are gone, and %d of the %d others kept: %v", gone, of, kept, others, err)
	}
	must(b, "SELECT * FROM public.z0_mask(ARRAY(SELECT id FROM public.approval_requests))")
	var left, all int // (of the requests and of their votes, those of a rule too, which the business login may not write itself)
	if err := c.QueryRow(ctx, "SELECT count(reason), count(*) FROM (SELECT reason FROM public.approval_requests UNION ALL SELECT reason FROM public.approvals) r").Scan(&left, &all); err != nil || left != 0 || all < 4 {
		t.Errorf("after the mask %d of %d requests and votes have their reason: %v", left, all, err)
	}
	const plant = "INSERT INTO public.z0_idempotency VALUES ('ann','taken','a','b',now(),"
	denied(b, plant+"true)")
	must(b, plant+"false)")
	none(c, "SELECT * FROM public.z0_idempotency")
	if _, err := c.Exec(ctx, plant+"true)"); err == nil {
		t.Error("key reused")
	} else if e, ok := errors.AsType[*pgconn.PgError](err); !ok || e.Code != "23505" {
		t.Fatal(err)
	}
	// Each mutation is rolled back. Check must identify the affected relation.
	for _, pair := range [][2]string{
		{"ALTER POLICY b ON public.approval_requests USING(true) WITH CHECK(true)", "approval_requests"},
		{"ALTER POLICY b ON public.approvals USING(true)", "approvals"},
		{"ALTER POLICY c ON public.z0_idempotency USING(true)", "z0_idempotency"},
		{"GRANT UPDATE ON public.decisions TO PUBLIC", "decisions"},
		{"GRANT UPDATE(name) ON public.flows TO " + b.Config().User, "flows"},
		{"GRANT SELECT ON public.orders TO " + c.Config().User, "orders"},
		{"ALTER TABLE public.orders ADD CONSTRAINT crossing FOREIGN KEY(id) REFERENCES public.decisions(id) NOT VALID", "crossing"},
		{"GRANT " + c.Config().User + " TO " + b.Config().User, b.Config().User},
	} {
		tx, err := admin.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, "SET LOCAL search_path=pg_catalog;"+pair[0]); err != nil {
			t.Fatal(pair[0], err)
		}
		inst, _, err := duties.Read(ctx, tx)
		if err != nil {
			t.Fatal(err)
		}
		if err = inst.Check(ctx, tx, true); err == nil || !strings.Contains(err.Error(), pair[1]) {
			t.Errorf("%s escaped check: %v", pair[0], err)
		}
		if err = tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
}
func asLogin(t *testing.T, u string) *pgx.Conn {
	t.Helper()
	db, err := pgx.Connect(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	return db
}

func protectedApp(t *testing.T, more ...Option) (*apFix, func(string) string) {
	t.Helper()
	_, get := testdb.Roles(t)
	schemas := []Interface{Bare{}}
	if code, _, why := do2(t, get, schemas, nil, "migrate", "platform"); code != 0 {
		t.Fatal(why)
	}
	code, ddl, why := do2(t, get, schemas, nil, "ddl")
	if code != 0 {
		t.Fatal(why)
	}
	m := asLogin(t, get("Z0_MIGRATOR_DATABASE_URL"))
	if _, err := m.Exec(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "Z0_OWNER" {
			return "n-alice"
		}
		return get(k)
	}
	a, err := newEnv(env, schemas, append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com")}, more...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return &apFix{t, a}, env
}

func TestControlBatchUsesOneTransaction(t *testing.T) {
	t.Parallel()
	f, get := protectedApp(t)
	const one = `{"op":"create","resource":"decisions","body":{"name":"batch_a"}}`
	for _, dry := range []string{"true", "false"} {
		code, body := f.do(apAlice, "POST", "/batch", `{"dry_run":`+dry+`,"operations":[`+one+`,{"op":"create","resource":"bares","body":{"n":"b"}}]}`)
		if code != 400 || !strings.Contains(body, "invalid_batch") {
			t.Fatalf("mixed: %d %s", code, body)
		}
	}
	if code, body := f.do(apAlice, "POST", "/batch", `{"operations":[`+one+","+one+`]}`); code != 409 {
		t.Fatalf("duplicate: %d %s", code, body)
	}
	if n := countOf(t, get("DATABASE_URL"), "SELECT count(*) FROM decisions WHERE name='batch_a'"); n != 0 {
		t.Fatal("partial batch")
	}
	if code, body := f.do(apAlice, "POST", "/batch", `{"operations":[`+one+`,{"op":"create","resource":"flows","body":{"name":"batch_b"}}]}`); code != 200 {
		t.Fatalf("control: %d %s", code, body)
	}
}

// Law: Duties.vote_dependency
func TestControlInputsSeeOnlyControlRows(t *testing.T) {
	t.Parallel()
	// A count of at least one tests existence. The second input lists the votes.
	table := coreWithRows(t, `{"resource":"decision","table":{"inputs":[
		{"name":"requests","value":{"count":{"resource":"approval_request"}}},
		{"name":"votes","value":{"values":{"resource":"approval","field":"created_by"}}}
	],"rows":[
		{"key":"has-request","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"title","eq":"pending"},{"field":"$input.requests","gte":1}]},"then":{"effect":"deny"}},
		{"key":"has-vote","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"title","eq":"voted"},{"field":"created_by","in":{"ref":"$input.votes"}}]},"then":{"effect":"deny"}}
	]}}`)
	f, _ := protectedApp(t, seedOf(table))
	vote := func(operation, input string) {
		t.Helper()
		id := f.make(apAlice, "/approval_requests", `{"operation":"`+operation+`","input":`+input+`,"expires_at":"`+inAnHour()+`"}`)
		if code, b := f.vote(apAlice, id); code != 201 {
			t.Fatalf("vote on %s: %d %s", operation, code, b)
		}
	}
	check := func(prefix string, want int) {
		t.Helper()
		for title, row := range map[string]string{"pending": "has-request", "voted": "has-vote"} {
			code, b := f.do(apAlice, "POST", "/decisions", `{"name":"`+prefix+title+`","title":"`+title+`"}`)
			if code != want || want == 403 && !strings.Contains(b, `"row":"`+row+`"`) {
				t.Errorf("%s %s: %d %s, want %d", prefix, row, code, b, want)
			}
		}
	}
	vote("create_bare", `{"n":"b"}`)
	check("business_", 201)
	vote("create_decision", `{"name":"another"}`)
	check("control_", 403)
}

func TestNoPrivilegedTxReachesApplicationCode(t *testing.T) {
	t.Parallel()
	var host Host
	var matched atomic.Bool
	_, plug := WithPlugin(Plugin{Name: "observe", Bind: func(h Host) error { host = h; return nil }, Handler: Handler{
		Resources: []string{"decision"}, Func: func(context.Context, http.Handler, Event) error { return nil },
		Match: func(ctx context.Context, req Request) []string {
			if req.New["name"] == "probe" {
				matched.Store(true)
				for _, res := range []string{"bare", "flow_run", "flow_step", "flow_wait", "flow_scan"} {
					if _, err := ReaderFrom(ctx).List(res, 1); err == nil {
						t.Errorf("Match read %s", res)
					}
				}
				for _, res := range []string{"approval_request", "approval"} {
					if rows, err := ReaderFrom(ctx).List(res, 1); err != nil || len(rows) != 0 {
						t.Errorf("Match read %d business rows of %s: %v", len(rows), res, err)
					}
				}
			}
			return nil
		},
	}})
	f, get := protectedApp(t, plug)
	expected, _ := pgx.ParseConfig(get("DATABASE_URL"))
	if host.pool == nil || host.pool.Config().ConnConfig.User != expected.User {
		t.Fatal("Host.Pool is not business")
	}
	if _, err := host.pool.Exec(t.Context(), `INSERT INTO approval_requests (id,version,created_at,updated_at,operation,resource,input,authors,expires_at,status) VALUES(gen_random_uuid(),1,now(),now(),'create_bare','bare','{}','[]',now()+interval '1 hour','open');
 INSERT INTO approvals(id,version,created_at,updated_at,verdict,by_author,approval_request_id) SELECT gen_random_uuid(),1,now(),now(),'approve',false,id FROM approval_requests WHERE NOT control`); err != nil {
		t.Fatal(err)
	}
	if code, out := f.do(apAlice, "POST", "/decisions", `{"name":"probe"}`); code != 201 || !matched.Load() {
		t.Fatalf("Match: %d %s", code, out)
	}
	if err := Do(f.a.Context(t.Context()), As(Principal{Actor: "n-alice", Kind: ParseKind("person")}), func(tx Tx) error {
		var who string
		if err := tx.raw.QueryRow(tx.Context(), "SELECT current_user").Scan(&who); err != nil {
			return err
		}
		if who != expected.User {
			t.Error("wrong login for Tx.SQL")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBusinessMigrationLeavesProtectedStateAlone(t *testing.T) {
	t.Parallel()
	_, get := testdb.Roles(t)
	dir := t.TempDir()
	scratch := pgtest.Scratch(t, "")
	env := func(k string) string {
		if k == "Z0_DEV_DATABASE_URL" {
			return scratch
		}
		return get(k)
	}
	if code, _, why := do2(t, env, initSchemas, nil, "migrate", "diff", "-dir", dir, "first"); code != 0 {
		t.Fatal(why)
	}
	sum := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "atlas.sum"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := sum()
	for _, args := range [][]string{{"diff", "-dir", dir, "again"}, {"lint", "-dir", dir}, {"check", "-dir", dir}} {
		if code, _, why := do2(t, env, initSchemas, nil, append([]string{"migrate"}, args...)...); code != 0 {
			t.Fatal(args, why)
		}
		if sum() != before {
			t.Fatalf("%v changed the migration hashes", args)
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range duties.Names(duties.Tables(true, true)) {
		if strings.Contains(string(raw), `"`+n+`"`) {
			t.Errorf("business file names %s", n)
		}
	}
}

func TestPlatformInstallRollsBack(t *testing.T) {
	t.Parallel()
	admin, get := testdb.Roles(t)
	// The third login fails after the platform and two roles have been created.
	bad := func(k string) string {
		if k == "Z0_MIGRATOR_DATABASE_URL" {
			return get("DATABASE_URL")
		}
		return get(k)
	}
	if code, _, why := do2(t, bad, initSchemas, nil, "migrate", "platform"); code == 0 || !strings.Contains(why, "already exists") {
		t.Fatal(code, why)
	}
	if countOf(t, admin, `SELECT count(*) FROM pg_class WHERE relnamespace='public'::regnamespace`) != 0 {
		t.Fatal("partial platform installation")
	}
	if code, _, why := do2(t, get, initSchemas, nil, "migrate", "platform"); code != 0 {
		t.Fatal("retry with the same logins", why)
	}
}

func TestProtectedMarkerCannotDowngrade(t *testing.T) {
	t.Parallel()
	_, get := protectedApp(t)
	for _, missing := range []string{"DATABASE_URL", "Z0_CONTROL_DATABASE_URL"} {
		env := func(k string) string {
			if k == missing {
				return ""
			}
			return get(k)
		}
		if a, err := newEnv(env, []Interface{Bare{}}); err == nil {
			a.Close()
			t.Errorf("started without %s", missing)
		}
	}
	_, custom := WithPlugin(Plugin{Name: "custom", OwnerKey: func(k string) (string, error) { return k, nil }, OwnerResolve: func(Tx, string) (string, error) { t.Fatal("called custom resolver"); return "", nil }})
	if a, err := newEnv(get, []Interface{Bare{}}, custom); err == nil {
		a.Close()
		t.Error("accepted custom OwnerResolve")
	} else if !strings.Contains(err.Error(), "OwnerResolve") {
		t.Fatal(err)
	}
	legacy := pgDB(t, []Interface{Bare{}})
	for _, address := range []string{legacy, "postgres://control:secret-value@127.0.0.1:1/db?connect_timeout=1"} {
		env := func(k string) string {
			if k == "Z0_CONTROL_DATABASE_URL" {
				return address
			}
			if address == legacy && k == "DATABASE_URL" {
				return legacy
			}
			return get(k)
		}
		if a, err := newEnv(env, []Interface{Bare{}}); err == nil {
			a.Close()
			t.Error("accepted a mismatched control pool")
		} else if strings.Contains(err.Error(), "secret-value") {
			t.Error("printed the control password")
		}
	}
	b, _ := pgx.ParseConfig(get("DATABASE_URL"))
	db := asLogin(t, get("Z0_INSTALLER_DATABASE_URL"))
	if _, err := db.Exec(t.Context(), "REVOKE SELECT ON public.z0_installation FROM "+b.User); err != nil {
		t.Fatal(err)
	}
	if a, err := newEnv(get, []Interface{Bare{}}); err == nil {
		a.Close()
		t.Error("started with unreadable marker")
	}
}

// The second check must reach the connection that still holds the people.
// Law: Kinds.checked_twice
func TestProtectedOwnersHeldThroughCommit(t *testing.T) {
	t.Parallel()
	f, get := protectedApp(t)
	ctx := f.a.Context(t.Context())
	m, b := asLogin(t, get("Z0_MIGRATOR_DATABASE_URL")), asLogin(t, get("DATABASE_URL"))
	if _, err := m.Exec(ctx, "CREATE TABLE public.users(id uuid PRIMARY KEY, credential boolean DEFAULT false)"); err != nil {
		t.Fatal(err)
	}
	id := model.NewID()
	if _, err := b.Exec(ctx, "INSERT INTO public.users(id) VALUES($1)", id); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Exec(ctx, "SET lock_timeout='150ms'"); err != nil {
		t.Fatal(err)
	}
	lookup := &ownerLookup{h: Handler{mark: f.a.marks[retentionHandler]}}
	var held pgx.Tx
	lookup.resolve, lookup.check = func(Tx, string) (string, error) { return id, nil }, func(ctx context.Context, tx pgx.Tx, _ map[string]string) error {
		held = tx
		var password bool
		if err := tx.QueryRow(ctx, "SELECT credential FROM public.users WHERE id=$1", id).Scan(&password); err != nil {
			return err
		}
		if password {
			return errors.New("credential changed")
		}
		return nil
	}
	c := config{judge: &dec.Judge{}, ownerLookup: lookup}
	tries := 0
	declare := func(_ map[string]string, check func() error) error {
		tries++
		return f.a.store.(*postgres.Store).ControlWrite(ctx, func(tx model.Tx) error {
			if err := tx.Know([]string{"held_probe"}); err != nil {
				return err
			}
			if _, err := b.Exec(ctx, "UPDATE public.users SET credential=true WHERE id=$1", id); err == nil {
				t.Fatal("credential changed under hold")
			} else if e, ok := errors.AsType[*pgconn.PgError](err); !ok || e.Code != "55P03" {
				t.Fatal(err)
			}
			if tries == 1 {
				if err := held.Conn().Close(ctx); err != nil {
					t.Fatal(err)
				}
			}
			return check()
		})
	}
	if err := holdOwners(ctx, f.a, c, []string{id}, declare); err == nil || tries != 1 {
		t.Fatalf("lost hold: %d attempts, %v", tries, err)
	}
	if err := holdOwners(ctx, f.a, c, []string{id}, declare); err != nil || tries != 2 {
		t.Fatalf("declaration ran %d times: %v", tries, err)
	}
	if _, err := b.Exec(ctx, "UPDATE public.users SET credential=true WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
}

// Law: Duties.no_planted_answer
func TestProtectedResultIsNeverReplayedAcrossLogins(t *testing.T) {
	t.Parallel()
	f, get := protectedApp(t)
	b := asLogin(t, get("DATABASE_URL"))
	if _, err := b.Exec(t.Context(), `INSERT INTO public.z0_idempotency VALUES ($1,'taken','a','b',now(),false)`, "n-alice"+model.ViaSep); err != nil {
		t.Fatal(err)
	}
	const body = `{"name":"saved"}`
	if code, out := f.do(apAlice, "POST", "/decisions", body, "Idempotency-Key", "taken"); code != 422 || !strings.Contains(out, model.CodeKeyReused) {
		t.Fatalf("collision %d %s", code, out)
	}
	var first string
	for range 2 {
		code, out := f.do(apAlice, "POST", "/decisions", body, "Idempotency-Key", "kept")
		if code != 201 || first != "" && first != out {
			t.Fatalf("own replay %d %s", code, out)
		}
		first = out
	}
	if n := countOf(t, get("DATABASE_URL"), "SELECT count(*) FROM z0_idempotency WHERE key='kept'"); n != 0 {
		t.Fatal("business read a control result")
	}
}

// The session begins with a writable path. Both a temp relation and an
// application function must be ignored when the pool reuses it.
// Law: Duties.writable_path
func TestProtectedControlSetsItsOwnPath(t *testing.T) {
	t.Parallel()
	_, get := protectedApp(t)
	ctx := t.Context()
	m := asLogin(t, get("Z0_MIGRATOR_DATABASE_URL"))
	if _, err := m.Exec(ctx, `CREATE FUNCTION public.current_database() RETURNS name LANGUAGE sql AS $$SELECT 'shadow'::name$$`); err != nil {
		t.Fatal(err)
	}
	pool := func(name string) *pgxpool.Pool {
		cfg, err := pgxpool.ParseConfig(get(name))
		if err != nil {
			t.Fatal(err)
		}
		cfg.MaxConns = 2
		if name == "Z0_CONTROL_DATABASE_URL" {
			cfg.MaxConns = 1
			cfg.ConnConfig.RuntimeParams["search_path"] = "public,pg_catalog"
		}
		p, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	b, c := pool("DATABASE_URL"), pool("Z0_CONTROL_DATABASE_URL")
	var db string
	if err := c.QueryRow(ctx, "SELECT current_database()").Scan(&db); err != nil || db != "shadow" {
		t.Fatalf("negative control: %s %v", db, err)
	}
	app, err := newEnv(get, []Interface{Bare{}}, WithPools(b, c), WithAuth(authRes, apVerify, "https://idp.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if _, err = c.Exec(ctx, "CREATE TEMP TABLE decisions(id uuid)"); err != nil {
		t.Fatal(err)
	}
	err = app.store.(*postgres.Store).Control().DoRaw(ctx, postgres.RunOptions{}, func(tx pgx.Tx, _ model.Tx) error {
		var path string
		if err := tx.QueryRow(ctx, "SELECT current_setting('search_path'),current_database()").Scan(&path, &db); err != nil {
			return err
		}
		if path != "pg_catalog" || db == "shadow" {
			return errors.New("control used the session path")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f := apFix{t, app}
	if code, out := f.do(apAlice, "POST", "/decisions", `{"name":"path_probe"}`); code != 201 {
		t.Fatalf("temp shadow: %d %s", code, out)
	}
}

func executeAs(t *testing.T, url, sql string) {
	t.Helper()
	db := asLogin(t, url)
	defer func() { _ = db.Close(t.Context()) }()
	if _, err := db.Exec(t.Context(), sql); err != nil {
		t.Fatal(err)
	}
}

func TestProtectionNamesEveryOtherGrantee(t *testing.T) {
	t.Parallel()
	admin, env := testdb.Roles(t)
	cfg, err := pgx.ParseConfig(env("Z0_INSTALLER_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	w, r, m := cfg.User+"writer", cfg.User+"reader", cfg.User+"member"
	if code, _, why := do2(t, env, initSchemas, nil, "migrate", "platform"); code != 0 {
		t.Fatal(why)
	}
	executeAs(t, admin, "CREATE ROLE "+w+"; CREATE ROLE "+r+"; CREATE ROLE "+m+"; GRANT "+cfg.User+" TO "+m+"; GRANT UPDATE ON decisions TO "+w+"; GRANT SELECT (name) ON flows TO "+r+"; GRANT CREATE ON SCHEMA public TO "+w)
	t.Cleanup(func() {
		db, e := pgx.Connect(context.Background(), admin)
		if e != nil {
			t.Error(e)
			return
		}
		defer func() { _ = db.Close(context.Background()) }()
		if _, e = db.Exec(context.Background(), "DROP OWNED BY "+w+","+r+","+m+"; DROP ROLE "+w+","+r+","+m); e != nil {
			t.Error(e)
		}
	})
	code, out, why := do2(t, env, initSchemas, nil, "check")
	why += out
	for _, want := range []string{w, r, m, "REVOKE UPDATE ON", "decisions", "SELECT (name)", "flows", "CREATE ON SCHEMA", "REVOKE " + cfg.User + " FROM", "DELETE ON public.decisions"} {
		if code == 0 || !strings.Contains(why, want) {
			t.Errorf("want %s, got %d %s", want, code, why)
		}
	}
}

func TestInstallerMustOwnDatabase(t *testing.T) {
	t.Parallel()
	admin, get := testdb.Roles(t)
	db := asLogin(t, admin)
	// The installer keeps CREATEROLE but no longer owns this scratch database.
	if _, err := db.Exec(t.Context(), "ALTER DATABASE "+pgx.Identifier{db.Config().Database}.Sanitize()+" OWNER TO CURRENT_USER"); err != nil {
		t.Fatal(err)
	}
	if code, _, why := do2(t, get, initSchemas, nil, "migrate", "platform"); code == 0 || !strings.Contains(why, "must own the database") {
		t.Errorf("non-owner: %d %s", code, why)
	}
	var roles []string
	for _, key := range []string{"DATABASE_URL", "Z0_CONTROL_DATABASE_URL", "Z0_MIGRATOR_DATABASE_URL"} {
		cfg, err := pgx.ParseConfig(get(key))
		if err != nil {
			t.Fatal(err)
		}
		roles = append(roles, cfg.User)
	}
	var left bool
	if err := db.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM pg_class WHERE relnamespace='public'::regnamespace)
 OR EXISTS (SELECT FROM pg_roles WHERE rolname=ANY($1::text[]))`, roles).Scan(&left); err != nil || left {
		t.Fatalf("objects or roles left after refusal: %t, %v", left, err)
	}
}

func TestManagedInstaller(t *testing.T) {
	t.Parallel()
	u, err := url.Parse(pgtest.DSN())
	if err != nil {
		t.Fatal(err)
	}
	prefix := "z0_" + strings.ReplaceAll(model.NewID(), "-", "")
	admin, installer := prefix+"admin", prefix+"inst"
	root := asLogin(t, pgtest.DSN())
	t.Cleanup(func() {
		for _, stmt := range []string{"DROP DATABASE IF EXISTS " + installer, "DROP ROLE IF EXISTS " + prefix + "biz," + prefix + "ctl," + prefix + "mig," + installer + "," + admin} {
			if _, err := root.Exec(context.Background(), stmt); err != nil {
				t.Error(err)
			}
		}
	})
	login := func(name, password string) string {
		u.User = url.UserPassword(name, password)
		return u.String()
	}
	create := func(db *pgx.Conn, name string) string {
		t.Helper()
		password := rand.Text()
		if err := pgx.BeginFunc(t.Context(), db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "CREATE ROLE "+name+" LOGIN CREATEDB CREATEROLE"); err != nil {
				return err
			}
			return duties.RolePassword(t.Context(), tx, name, password, false)
		}); err != nil {
			t.Fatal(err)
		}
		return password
	}
	provider := login(admin, create(root, admin))
	owner := create(asLogin(t, provider), installer)
	executeAs(t, login(installer, owner), "CREATE DATABASE "+installer)
	u.Path = "/" + installer
	get := envOf("Z0_PROTECTED", "1", "Z0_INSTALLER_DATABASE_URL", login(installer, owner),
		"DATABASE_URL", login(prefix+"biz", rand.Text()), "Z0_CONTROL_DATABASE_URL", login(prefix+"ctl", rand.Text()),
		"Z0_MIGRATOR_DATABASE_URL", login(prefix+"mig", rand.Text()))
	if code, _, why := do2(t, get, initSchemas, nil, "migrate", "platform"); code != 0 {
		t.Fatal(why)
	}
	code, ddl, why := do2(t, get, initSchemas, nil, "ddl")
	if code != 0 {
		t.Fatal(why)
	}
	executeAs(t, get("Z0_MIGRATOR_DATABASE_URL"), ddl)
	if code, out, why := do2(t, get, initSchemas, nil, "check"); code != 0 || !strings.Contains(out, admin) || !strings.Contains(out, "ADMIN only") {
		t.Fatal(code, out, why)
	}
	for _, option := range []string{"INHERIT TRUE, SET FALSE", "INHERIT FALSE, SET TRUE"} {
		executeAs(t, pgtest.DSN(), "GRANT "+installer+" TO "+admin+" WITH "+option)
		if code, out, why := do2(t, get, initSchemas, nil, "check"); code != 1 || !strings.Contains(why, "1 found") || !strings.Contains(out+why, "REVOKE "+installer+" FROM "+admin) {
			t.Error(option, code, out, why)
		}
	}
}

func TestAfterTheFirstDay(t *testing.T) {
	t.Parallel()
	admin, get := testdb.Roles(t)
	schemas := []Interface{Bare{}}
	m := get("Z0_MIGRATOR_DATABASE_URL")
	const objects = "CREATE SCHEMA reports; CREATE TYPE reports.kind AS ENUM ('a'); CREATE TABLE reports.notes(n reports.kind); CREATE MATERIALIZED VIEW reports.counts AS SELECT count(*) FROM reports.notes; CREATE PROCEDURE reports.call() LANGUAGE SQL AS 'SELECT 1'; CREATE VIEW public.shared AS SELECT 1 AS n; GRANT SELECT ON shared TO PUBLIC;"
	if code, _, why := do2(t, get, schemas, nil, "migrate", "platform"); code != 0 {
		t.Fatal(why)
	}
	_, ddl, _ := do2(t, get, schemas, nil, "ddl")
	executeAs(t, m, ddl+objects)
	executeAs(t, admin, "CREATE EXTENSION pg_stat_statements")
	executeAs(t, m, "ALTER TABLE bares RENAME TO goods; ALTER TABLE goods RENAME TO bares; ALTER TYPE reports.kind ADD VALUE 'b'; ALTER PROCEDURE reports.call() RENAME TO called; REFRESH MATERIALIZED VIEW reports.counts; CREATE FUNCTION public.z0_mask(integer) RETURNS int LANGUAGE SQL AS 'SELECT 1'")
	executeAs(t, get("DATABASE_URL"), "SELECT * FROM reports.counts; INSERT INTO reports.notes VALUES ('a')")
	check := func(want int, words ...string) {
		t.Helper()
		code, out, why := do2(t, get, schemas, nil, "check")
		if strings.Contains(out+why, get("Z0_CONTROL_DATABASE_URL")) {
			t.Fatal("control address in check")
		}
		if code != want {
			t.Errorf("check %d: %s %s", code, out, why)
		}
		for _, word := range words {
			if !strings.Contains(out+why, word) {
				t.Errorf("missing %s in %s %s", word, out, why)
			}
		}
	}
	check(0)
	installer, err := url.Parse(get("Z0_INSTALLER_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	b := asLogin(t, get("DATABASE_URL")).Config().User
	login, err := url.Parse(get("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	newPassword := rand.Text()
	db := asLogin(t, installer.String())
	if err := pgx.BeginFunc(t.Context(), db, func(tx pgx.Tx) error { return duties.RolePassword(t.Context(), tx, b, newPassword, false) }); err != nil {
		t.Fatal(err)
	}
	login.User = url.UserPassword(b, newPassword)
	before := get
	get = func(k string) string {
		if k == "DATABASE_URL" {
			return login.String()
		}
		return before(k)
	}
	check(0)
	restoreCopy(t, get, schemas)

	migrator := asLogin(t, m).Config().User
	executeAs(t, admin, "ALTER TABLE bares OWNER TO "+installer.User.Username())
	check(1, "wrong owner", "bares")
	executeAs(t, admin, "ALTER TABLE bares OWNER TO "+migrator)
	executeAs(t, m, "REVOKE INSERT ON bares FROM "+b)
	check(1, "INSERT", "bares")
	executeAs(t, m, "GRANT INSERT ON bares TO "+b)
	executeAs(t, admin, "GRANT UPDATE ON public.decisions TO "+b+"; REVOKE SELECT ON public.flow_tasks FROM "+b)
	check(1, "protected database", b+": excess UPDATE on decisions", b+": missing SELECT on flow_tasks")
	executeAs(t, admin, "REVOKE UPDATE ON public.decisions FROM "+b+"; GRANT SELECT ON public.flow_tasks TO "+b)
	extra := b + "extra"
	executeAs(t, admin, "CREATE ROLE "+extra+" LOGIN")
	t.Cleanup(func() {
		ctx := context.Background()
		db, err := pgx.Connect(ctx, admin)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = db.Close(ctx) }()
		if _, err = db.Exec(ctx, "DROP OWNED BY "+extra+"; DROP ROLE "+extra); err != nil {
			t.Error(err)
		}
	})
	control := asLogin(t, get("Z0_CONTROL_DATABASE_URL")).Config().User
	executeAs(t, admin, "GRANT "+control+" TO "+extra)
	check(1, "REVOKE "+control+" FROM "+extra)
	executeAs(t, admin, "REVOKE "+control+" FROM "+extra)
	executeAs(t, admin, "GRANT SELECT (name) ON flows TO "+extra)
	check(0, extra, "name")
	executeAs(t, admin, "GRANT UPDATE ON decisions TO "+extra+"; GRANT EXECUTE ON FUNCTION public.z0_mask(uuid[]) TO "+extra)
	check(1, extra, "UPDATE", "EXECUTE", "2 found", "extra read right")
	if a, err := newEnv(get, schemas); err == nil {
		a.Close()
		t.Fatal("start ignored a writer")
	} else if !strings.Contains(err.Error(), extra) {
		t.Fatal(err)
	}
}

//testhygiene:serial slog.SetDefault: it reads the process log
func TestALaterSlotOfAnInstalledModule(t *testing.T) {
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	rs := []Interface{Harbour{}}
	original := flowEntry("reads_sailor", "sailor")
	first := crew(nil, sailorTable, lookoutTable, original)
	next := crew(nil, sailorTable, lookoutTable, original, flowEntry("reads_lookout", "lookout"))
	for _, mode := range []string{"single", "protected"} {
		t.Run(mode, func(t *testing.T) {
			var admin, migrator string
			var get func(string) string
			if mode == "protected" {
				admin, get = testdb.Roles(t)
				migrator = get("Z0_MIGRATOR_DATABASE_URL")
				if code, _, why := do2(t, get, rs, []Option{first}, "migrate", "platform"); code != 0 {
					t.Fatal(why)
				}
			} else {
				admin = pgtest.Scratch(t, "")
				migrator, get = admin, envOf("DATABASE_URL", admin)
			}
			code, ddl, why := do2(t, get, rs, []Option{first}, "ddl")
			if code != 0 {
				t.Fatal(why)
			}
			executeAs(t, migrator, ddl)
			get = ownedEnv(get, []Option{owned})
			start := func(opts ...Option) string {
				t.Helper()
				from := len(logs.String())
				cfg := newConfig(opts)
				resources, err := cfg.resources(rs)
				if err != nil {
					t.Fatal(err)
				}
				var out syncBuffer
				app, err := newApp(t.Context(), resources, get, &out, cfg)
				if err != nil {
					t.Fatal(err)
				}
				app.Close()
				return logs.String()[from:]
			}
			start()
			start(first)
			if countOf(t, admin, `SELECT count(*) FROM flows WHERE name='reads_sailor' AND active_version_id IS NOT NULL`) != 1 {
				t.Error("the first flow of the new module is not in force")
			}
			executeAs(t, admin, `UPDATE flows SET deleted_at=now() WHERE name='reads_sailor'`)
			drafts := `SELECT count(*) FROM flows f JOIN flow_versions v ON v.flow_id=f.id `
			if mode == "protected" {
				executeAs(t, admin, `DROP TABLE public.flow_scans; UPDATE public.z0_installation SET structure=structure-'flow_scans'`)
				if code, _, why := do2(t, get, rs, []Option{next}, "migrate", "platform"); code != 0 {
					t.Fatal(why)
				}
				drafts += `JOIN z0_platform_flows b ON b.flow_id=f.id AND b.slot=f.name `
			}
			for range 2 {
				said := start(next)
				for _, name := range []string{"reads_sailor", "reads_lookout"} {
					if countOf(t, admin, drafts+`WHERE f.deleted_at IS NULL AND f.active_version_id IS NULL AND f.name='`+name+`'`) != 1 ||
						!strings.Contains(said, "flow="+name) || strings.Count(said, "NOT in force") != 2 {
						t.Errorf("want one draft and warning for %s: %s", name, said)
					}
				}
			}
			if countOf(t, admin, `SELECT count(*) FROM flows WHERE name='reads_sailor'`) != 2 {
				t.Fatal("the start must replace the deleted flow exactly once")
			}
		})
	}
}

type writeStatements struct {
	n     atomic.Int64
	begin atomic.Int64
}

func (s *writeStatements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if ctx.Value(s) == nil {
		return ctx
	}
	s.n.Add(1)
	if strings.HasPrefix(strings.ToLower(d.SQL), "begin") {
		s.begin.Add(1)
	}
	return ctx
}
func (*writeStatements) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestAnOrdinaryWriteOpensOnlyOneTransaction(t *testing.T) {
	t.Parallel()
	var s writeStatements
	app, _ := postgresAppWith(t, func(c *pgxpool.Config) { c.ConnConfig.Tracer = &s }, []Interface{Bare{}}, allowTables(Bare{})...)
	req := httptest.NewRequestWithContext(context.WithValue(t.Context(), &s, true), "POST", "/bares", strings.NewReader(`{"n":"one"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	t.Logf("%d statements", s.n.Load())
	if s.n.Load() != 7 || s.begin.Load() != 1 {
		t.Errorf("%d transactions", s.begin.Load())
	}
}

func TestProtectedPermissionErrorKeepsTheObject(t *testing.T) {
	t.Parallel()
	f, env := protectedApp(t)
	b := asLogin(t, env("DATABASE_URL"))
	executeAs(t, env("Z0_MIGRATOR_DATABASE_URL"), "REVOKE SELECT ON bares FROM "+b.Config().User)
	err := Do(f.a.Context(t.Context()), byRequest(Principal{Actor: "n-alice", Kind: KindPerson}), func(tx Tx) error {
		_, e := tx.raw.Exec(t.Context(), "SELECT * FROM bares")
		return e
	})
	if e, ok := errors.AsType[*pgconn.PgError](err); !ok || e.Code != "42501" || !strings.Contains(err.Error(), "bares") {
		t.Fatal(err)
	}
}

func TestMixedBatchDoesNotIdentifyABusinessRequest(t *testing.T) {
	t.Parallel()
	f, env := protectedApp(t)
	db := asLogin(t, env("DATABASE_URL"))
	var id string
	if err := db.QueryRow(t.Context(), `INSERT INTO approval_requests (id,version,created_at,updated_at,operation,resource,input,authors,expires_at,status) VALUES(gen_random_uuid(),1,now(),now(),'create_bare','bare','{}','[]',now()+interval '1 hour','open') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code, out := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"approvals","op":"create","body":{"approval_request_id":"bad","verdict":"approve"}},{"resource":"flows","op":"create","body":{"name":"never"}}]}`); code != 400 || !strings.Contains(out, "invalid_batch") {
		t.Errorf("invalid request id: %d %s", code, out)
	}
	for _, actor := range []string{apAlice, apBob} {
		for _, q := range []string{id, model.NewID()} {
			code, out := f.do(actor, "POST", "/batch", `{"operations":[{"resource":"approval_requests","op":"delete","id":"`+q+`","if_match":1},{"resource":"flows","op":"create","body":{"name":"never"}}]}`)
			if code != 400 || !strings.Contains(out, "invalid_batch") {
				t.Errorf("got %d %s", code, out)
			}
		}
	}
	const business = `{"resource":"bares","op":"create","body":{"n":"b"}}`
	for _, q := range []string{id, model.NewID()} {
		request := `{"resource":"approval_requests","op":"delete","id":"` + q + `","if_match":1}`
		for _, pair := range []string{request + "," + business, business + "," + request} {
			code, out := f.do(apBob, "POST", "/batch", `{"operations":[`+pair+`]}`)
			if code != 400 || !strings.Contains(out, "invalid_batch") {
				t.Errorf("beside a business write: %d %s", code, out)
			}
		}
	}
}

// Restore the same backup to a second database with the original roles.
func restoreCopy(t *testing.T, get func(string) string, schemas []Interface) {
	t.Helper()
	for _, tool := range []string{"pg_dump", "pg_restore"} {
		v, err := osexec.Command(tool, "--version").Output()
		if err != nil || !strings.Contains(string(v), " 18.") {
			if os.Getenv("CI") != "" {
				t.Fatalf("restore needs PostgreSQL 18 %s", tool)
			}
			t.Logf("restore needs PostgreSQL 18 %s", tool)
			return
		}
	}
	role := func(key string) string {
		cfg, err := pgx.ParseConfig(get(key))
		if err != nil {
			t.Fatal(err)
		}
		return cfg.User
	}
	other, err := url.Parse(pgtest.Scratch(t, "OWNER "+role("Z0_INSTALLER_DATABASE_URL")))
	if err != nil {
		t.Fatal(err)
	}
	copyURL := func(key string) string {
		if !strings.HasSuffix(key, "DATABASE_URL") {
			return get(key)
		}
		u, err := url.Parse(get(key))
		if err != nil {
			t.Fatal(err)
		}
		u.Path = other.Path
		return u.String()
	}
	executeAs(t, other.String(), "CREATE EXTENSION pg_stat_statements")
	inst := copyURL("Z0_INSTALLER_DATABASE_URL")
	m := role("Z0_MIGRATOR_DATABASE_URL")
	executeAs(t, inst, "GRANT CREATE ON DATABASE "+strings.TrimPrefix(other.Path, "/")+" TO "+m+"; GRANT CREATE ON SCHEMA public TO "+m)
	dump := filepath.Join(t.TempDir(), "application.dump")
	for _, cmd := range []*osexec.Cmd{
		osexec.Command("pg_dump", "-Fc", "-f", dump, get("Z0_INSTALLER_DATABASE_URL")),
		osexec.Command("pg_restore", "--exit-on-error", "--single-transaction", "--no-comments", "--dbname", inst, dump),
	} {
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	if code, out, why := do2(t, copyURL, schemas, nil, "check"); code != 0 {
		t.Fatal(code, out, why)
	}
	if countOf(t, copyURL("DATABASE_URL"), "SELECT count(*) FROM reports.notes") != 1 {
		t.Fatal("lost report rows")
	}
}

func TestControlPasswordOrRights(t *testing.T) {
	t.Parallel()
	admin, get := testdb.Roles(t)
	if code, _, why := do2(t, get, initSchemas, nil, "migrate", "platform"); code != 0 {
		t.Fatal(why)
	}
	ctl, err := url.Parse(get("Z0_CONTROL_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	wrong := rand.Text()
	ctl.User = url.UserPassword(ctl.User.Username(), wrong)
	bad := func(k string) string {
		if k == "Z0_CONTROL_DATABASE_URL" {
			return ctl.String()
		}
		return get(k)
	}
	code, out, why := do2(t, bad, initSchemas, nil, "check")
	if code == 0 || !strings.Contains(out+why, "password authentication failed") || strings.Contains(out+why, wrong) {
		t.Error("missing or unsafe authentication diagnostic")
	}
	executeAs(t, admin, "REVOKE SELECT ON z0_installation FROM "+ctl.User.Username())
	code, out, why = do2(t, get, initSchemas, nil, "check")
	if code == 0 || !strings.Contains(out+why, "missing SELECT on z0_installation") {
		t.Error(code, out, why)
	}
}
