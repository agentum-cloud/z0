// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

// W5-OD (Replay.override_do_is_inner): the Do an override makes as the request's own actor and Via is the row's own operation, so its writes
// ask no scope of the token; they are judged by their rows. A Do as any other actor or Via, Allowed, and a route that is no override stay checked.

// Carrier has the action dispatch, which the plugin "post" owns and serves by an override; Packet is the resource its Do creates (R2). The
// dispatch takes the label as its Input, so a cited Do's body is prepared and checked against the request (Tx.cited).
type Carrier struct{ Schema }

func (Carrier) Fields() []Field   { return []Field{String("label").MaxLen(10).Default("")} }
func (Carrier) Actions() []Action { return []Action{Act("dispatch").Input("label")} }

type Packet struct{ Schema }

func (Packet) Fields() []Field { return []Field{String("label").MaxLen(10).Default("")} }

var dispatchOnly = []Need{{"carrier", "dispatch"}}

// odServe is the handler of the override and of a plain route: the mode (X-Mode) says which authority its Do acts as.
func odServe(h *Handler, ran *atomic.Int32, late chan<- error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran.Add(1)
		p, _ := PrincipalFrom(r.Context())
		mode := r.Header.Get("X-Mode")
		q := p
		var auth Authority
		switch mode {
		case "as":
			auth = As(p)
		case "other-actor":
			q.Actor = "bob"
			auth = As(q)
		case "other-via":
			q.Via = "agent"
			auth = As(q)
		case "allowed":
			odAnswer(w, r, Allowed(r.Context(), Request{Resource: "packet", Op: OpCreate, New: map[string]any{"label": "q"}}, p))
			return
		default: // "" and "detached": AsHandlerFor of the request's principal
			auth = AsHandlerFor(*h, p)
		}
		run := func(ctx context.Context) error {
			return Do(ctx, auth, func(tx Tx) error {
				_, err := tx.Create("packet", map[string]any{"label": "x"})
				return err
			})
		}
		if mode == "detached" { // a goroutine that runs its Do after the request is over: the handler answers 202 and returns, its context is cancelled
			ctx := context.WithoutCancel(r.Context())
			go func() {
				<-r.Context().Done()
				late <- run(ctx)
			}()
			w.WriteHeader(http.StatusAccepted)
			return
		}
		odAnswer(w, r, run(r.Context()))
	})
}

// odAnswer is 201 for nil, the 403 insufficient_scope the API gives for a scope lacking, 403 forbidden for the rows' refusal, else 500.
func odAnswer(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{}`)
	case WriteInsufficientScope(w, r, err):
	case errors.Is(err, ErrForbidden):
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"forbidden"}`)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// odWorld is an app whose override of the dispatch (and the plain route POST /ping) Do a create of a packet; packetRows are the rows of Packet.
func odWorld(t *testing.T, mk appMaker, packetRows string) (w *flowWorld, ran *atomic.Int32, late <-chan error) {
	t.Helper()
	ran = new(atomic.Int32)
	lateCh := make(chan error, 1) // the result of the Do of a "detached" call, which runs after the answer
	var h Handler
	serve := odServe(&h, ran, lateCh)
	h, opt := WithPlugin(Plugin{Name: "post", Handler: Handler{Only: dispatchOnly, Needs: dispatchOnly}, Routes: []Route{
		{Method: "POST", Path: "/carriers/{id}/dispatch", ID: "dispatch_carrier", Handler: serve},
		{Method: "POST", Path: "/ping", ID: "ping_packet", Handler: serve}, // a route that overrides no action
	}})
	// the tokens are checked as a login narrowed to its scopes is: the app has WithAuth, so its catalogue is the one a Principal is checked against
	verify := func(_ context.Context, tok string) (Principal, error) {
		scopes, ok := odTokens[tok]
		if !ok {
			return Principal{}, ErrInvalidToken
		}
		return Principal{Actor: "ann", Kind: KindPerson, Audience: []string{"http://127.0.0.1"}, Scopes: scopes}, nil
	}
	opts := append([]Option{WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), opt},
		seedTables(table{Carrier{}, "[" + allowRow + "]"}, table{Packet{}, packetRows})...)
	w = worldOf(t, mk, []Interface{Carrier{}, Packet{}}, opts...)
	return w, ran, lateCh
}

// odTokens are the bearer tokens of the tests and the scopes each holds.
var odTokens = map[string][]string{"dispatch": {"carriers:dispatch"}, "create": {"packets:create"}, "ping": {"routes:ping_packet"}}

// odCall is a POST of the bearer token tok, in the mode given.
func odCall(w *flowWorld, tok, path, mode string) (int, string) {
	w.t.Helper()
	code, _, b := hdo(w.t, "POST", w.base+path, "", "Authorization", "Bearer "+tok, "X-Mode", mode)
	return code, b
}

const odDispatch = "/carriers/00000000-0000-4000-8000-000000000001/dispatch"

// TestAnOverridesDoIsTheRowsOwnOperation: a login narrowed to the row's scope (and no other) creates the record of another resource through the
// override's Do, as AsHandlerFor and as As of the request's principal, and in a goroutine whose Do runs after the request is answered and cancelled (2xx and the row).
// The same Do as another actor, as the same actor with another Via, and a question (Allowed) stay held to the create's own scope; a token that
// lacks the row's scope is refused before the handler; a route that is no override is checked.
func TestAnOverridesDoIsTheRowsOwnOperation(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w, ran, late := odWorld(t, mk, "["+allowRow+"]")
		for _, c := range []struct {
			name, scopes, path, mode string // scopes is the bearer token, by odTokens
			code                     int
			scope                    string // the scope the 403 names ("" for none)
			rows, runs               int    // packets the request leaves, and the handler runs it makes
		}{
			{"AsHandlerFor of the principal", "dispatch", odDispatch, "", 201, "", 1, 1},
			{"As of the principal", "dispatch", odDispatch, "as", 201, "", 1, 1},
			{"a goroutine that runs its Do after the request is over", "dispatch", odDispatch, "detached", 202, "", 1, 1},
			{"another actor", "dispatch", odDispatch, "other-actor", 403, "packets:create", 0, 1},
			{"the same actor with another Via", "dispatch", odDispatch, "other-via", 403, "packets:create", 0, 1},
			{"Allowed of the principal", "dispatch", odDispatch, "allowed", 403, "packets:create", 0, 1},
			{"a token without the row's scope", "create", odDispatch, "", 403, "carriers:dispatch", 0, 0},
			{"a route that is no override", "ping", "/ping", "", 403, "packets:create", 0, 1},
		} {
			before, ranBefore := w.count("packets"), ran.Load()
			code, b := odCall(w, c.scopes, c.path, c.mode)
			if c.mode == "detached" { // the answer came first; the Do is judged after the request's context is cancelled
				select {
				case err := <-late:
					if err != nil {
						t.Errorf("%s: the Do failed: %v", c.name, err)
					}
				case <-time.After(pgtest.Patience):
					t.Fatalf("%s: the Do did not run", c.name)
				}
			}
			if got, scope := problemOf(b); code != c.code || scope != c.scope || (c.scope != "" && got != "insufficient_scope") {
				t.Errorf("%s: %d %s, want %d naming %q", c.name, code, b, c.code, c.scope)
			}
			if n := w.count("packets") - before; n != c.rows {
				t.Errorf("%s: %d packets made, want %d", c.name, n, c.rows)
			}
			if n := int(ran.Load() - ranBefore); n != c.runs {
				t.Errorf("%s: the handler ran %d times, want %d", c.name, n, c.runs)
			}
		}
	})
}

// TestAnOverridesDoIsStillJudgedByItsRows: the rows of the written resource refuse the create (a deny row): 403 forbidden and no row, as
// AsHandlerFor and as As.
func TestAnOverridesDoIsStillJudgedByItsRows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w, _, _ := odWorld(t, mk, denyAction("create"))
		for _, mode := range []string{"", "as"} {
			code, b := odCall(w, "dispatch", odDispatch, mode)
			if got, _ := problemOf(b); code != 403 || !strings.Contains(b, "forbidden") || got == "insufficient_scope" || w.count("packets") != 0 {
				t.Errorf("mode %q: %d %s with %d packets, want a 403 forbidden of the rows and none", mode, code, b, w.count("packets"))
			}
		}
	})
}
