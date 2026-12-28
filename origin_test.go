// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
