// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// G1 (Replay.first_run_scope_is_outer): the token is checked once, for the scope of the action the client asked, and that scope covers every
// write the action makes inside (a Hook's Writer, a step of the engine); the rows judge each inner write.

// Lodger is submitted by a move whose hook writes a line when its note is "line"; a create with the note "mint" writes one too. The hook
// ignores what its Writer says: the line is judged when the queue runs, after the hook.
type Lodger struct{ Schema }

func (Lodger) Fields() []Field {
	return []Field{String("note").MaxLen(10).Default(""), Enum("status").Values("draft", "submitted").Default("draft")}
}
func (Lodger) Actions() []Action {
	return []Action{Act("submit").Sets("status", "submitted").From("draft")}
}
func (Lodger) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action == "submit" && rec["note"] == "line" || req.Op == OpCreate && rec["note"] == "mint" {
			_, _ = WriterFrom(ctx).Create("lodger_note", map[string]any{"memo": "x"})
		}
		return nil
	}
}

type LodgerNote struct{ Schema }

func (LodgerNote) Fields() []Field { return []Field{String("memo").MaxLen(10).Default("")} }

// tokenOrAnn makes a request that holds X-Scopes ann's, with a token that holds exactly those scopes and is checked; any other request is
// ann's, unchecked. The actor a request already has (the owner of the tables, when a test activates rows) stays.
var tokenOrAnn = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if model.ActorFrom(r.Context()).ID == "" {
			a := model.Actor{ID: "ann", Kind: KindPerson}
			if s := r.Header.Get("X-Scopes"); s != "" {
				a.Token = &model.Token{Scopes: strings.Fields(s), Check: true}
			}
			r = r.WithContext(model.WithActor(r.Context(), a))
		}
		next.ServeHTTP(w, r)
	})
})

// lodgerSeeds are the tables of the two resources: the lodger lets everything through, its line the rows given.
func lodgerSeeds(lineRows string) []Option {
	return seedTables(table{Lodger{}, "[" + allowRow + "]"}, table{LodgerNote{}, lineRows})
}

// scoped is one request of ann holding exactly scopes (none: unchecked).
func (w *flowWorld) scoped(scopes, method, path, body string, h ...string) (int, string) {
	w.t.Helper()
	if scopes != "" {
		h = append(h, "X-Scopes", scopes)
	}
	code, _, b := hdo(w.t, method, w.base+path, body, h...)
	return code, b
}

// count is the number of rows of a table.
func (w *flowWorld) count(table string) (n int) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// lodger makes a lodger of the note, as ann unchecked, and answers its path and the ETag it has.
func (w *flowWorld) lodger(note string) (path, etag string) {
	w.t.Helper()
	code, b := w.scoped("", "POST", "/lodgers", `{"note":"`+note+`"}`)
	if code != 201 {
		w.t.Fatalf("a lodger: %d %s", code, b)
	}
	var r struct{ ID string }
	_ = json.Unmarshal([]byte(b), &r)
	path = "/lodgers/" + r.ID
	return path, w.etag(path)
}

// TestAnActionsScopeCoversTheWritesItMakesInside: the token holds the scope of the submit and none of the line; the line is written, and a
// client that writes the line itself is still asked for its scope. (It was: the submit was refused naming lodger_notes:create.)
func TestAnActionsScopeCoversTheWritesItMakesInside(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds("["+allowRow+"]")...)...)
		path, etag := w.lodger("line")
		if code, b := w.scoped("lodgers:submit", "POST", path+"/submit", "", "If-Match", etag); code != 200 || w.count("lodger_notes") != 1 {
			t.Errorf("the submit with its own scope: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
		code, b := w.scoped("lodgers:submit", "POST", "/lodger_notes", `{"memo":"y"}`)
		if got, scope := problemOf(b); code != 403 || got != "insufficient_scope" || scope != "lodger_notes:create" {
			t.Errorf("the client's own write of a line: %d %s", code, b)
		}
	})
}

// TestAnInnerWriteIsJudgedByItsRows: the scope names of the token stay in $request.scopes for the rows of the line, which may ask for one; a
// token without it is refused the submit, and nothing is written.
func TestAnInnerWriteIsJudgedByItsRows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		rows := `[{"key":"scoped","when":{"field":"$request.scopes","has":"lodger_notes:create"},"then":{"effect":"allow"}}]`
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds(rows)...)...)
		path, etag := w.lodger("line")
		if code, b := w.scoped("lodgers:submit", "POST", path+"/submit", "", "If-Match", etag); code/100 == 2 || w.count("lodger_notes") != 0 {
			t.Errorf("a token without the line's name: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
		if code, b := w.scoped("lodgers:submit lodger_notes:create", "POST", path+"/submit", "", "If-Match", etag); code != 200 || w.count("lodger_notes") != 1 {
			t.Errorf("a token with it: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
	})
}

// TestARefusedInnerWriteFailsTheWholeRequest: the hook ignores its Writer and the rows refuse the line: the request fails, and the record, the
// outbox and the key stay as they were.
func TestARefusedInnerWriteFailsTheWholeRequest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		deny := `[{"key":"no","when":{"field":"$request.action","ne":null},"then":{"effect":"deny"}}]`
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds(deny)...)...)
		path, etag := w.lodger("line")
		w.quiet()
		outbox, keys := w.count("z0_outbox"), w.count("z0_idempotency")
		if code, b := w.scoped("", "POST", path+"/submit", "", "If-Match", etag, "Idempotency-Key", "k-1"); code/100 == 2 {
			t.Fatalf("the submit: %d %s", code, b)
		}
		w.quiet()
		if st := w.record(path)["status"]; st != "draft" || w.count("lodger_notes") != 0 || w.count("z0_outbox") != outbox || w.count("z0_idempotency") != keys {
			t.Errorf("after the refusal: status %v, %d lines, outbox %d (was %d), keys %d (was %d)", st, w.count("lodger_notes"), w.count("z0_outbox"), outbox, w.count("z0_idempotency"), keys)
		}
	})
}

// TestAnOutboxHandlerIsCheckedUnderItsOwnName: the commit of a submit by a token that holds only its scope wakes a handler, whose write of a line
// is let in by the row that names it; the same write by a client is refused by that row.
func TestAnOutboxHandlerIsCheckedUnderItsOwnName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickOutbox(t)
		var armed atomic.Bool
		wrote := make(chan int, 1)
		h := Handler{Name: "lodger_clerk", Resources: []string{"lodger"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
			if armed.Swap(false) {
				wrote <- apiDo(ctx, api, "POST", "/lodger_notes", `{"memo":"h"}`)
			}
			return nil
		}}
		rows := `[{"key":"clerk","when":{"field":"$request.handler","eq":"lodger_clerk"},"then":{"effect":"allow"}}]`
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn, withHandler(h)}, lodgerSeeds(rows)...)...)
		path, etag := w.lodger("")
		w.quiet()
		armed.Store(true)
		if code, b := w.scoped("lodgers:submit", "POST", path+"/submit", "", "If-Match", etag); code != 200 {
			t.Fatalf("the submit: %d %s", code, b)
		}
		select {
		case code := <-wrote:
			if code != 201 || w.count("lodger_notes") != 1 {
				t.Errorf("the handler's write: %d, %d lines", code, w.count("lodger_notes"))
			}
		case <-time.After(pgtest.Patience):
			t.Fatal("the handler did not run")
		}
		if code, b := w.scoped("lodger_notes:create", "POST", "/lodger_notes", `{"memo":"c"}`); code != 403 {
			t.Errorf("a client writes the line the handler may write: %d %s", code, b)
		}
	})
}

// TestABatchChecksEachItemsScope: the batch asks the scope of every item; an item without it is a 403 naming it, and nothing is committed.
func TestABatchChecksEachItemsScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds("["+allowRow+"]")...)...)
		path, _ := w.lodger("")
		id := strings.TrimPrefix(path, "/lodgers/")
		body := `{"operations":[{"resource":"lodgers","op":"create","body":{"note":"mint"}},{"resource":"lodgers","op":"delete","id":"` + id + `","if_match":1}]}`
		code, b := w.scoped("lodgers:create lodgers:read", "POST", "/batch", body)
		if got, scope := problemOf(b); code != 403 || got != "insufficient_scope" || scope != "lodgers:delete" {
			t.Errorf("the batch: %d %s", code, b)
		}
		if w.count("lodgers") != 1 || w.count("lodger_notes") != 0 {
			t.Errorf("after the refused batch: %d lodgers, %d lines", w.count("lodgers"), w.count("lodger_notes"))
		}
		if code, b = w.scoped("lodgers:create lodgers:read lodgers:delete", "POST", "/batch", body); code != 200 || w.count("lodger_notes") != 1 {
			t.Errorf("the batch with both scopes: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
	})
}

// TestAToolCallCarriesTheScopeOfItsActionOverItsInnerWrite: on MCP a create with the scope of the lodger alone writes the line its hook asks for.
func TestAToolCallCarriesTheScopeOfItsActionOverItsInnerWrite(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeToken, []Interface{Lodger{}, LodgerNote{}}, lodgerSeeds("["+allowRow+"]")...)
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	tok := func(scopes string) string { return base64.RawURLEncoding.EncodeToString([]byte("u|" + scopes)) }
	cs, err := mcpWithToken(ts, tok("lodgers:create lodgers:list"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	text, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/lodgers"), "control": "create", "input": map[string]any{"note": "mint"}})
	if isErr || !strings.Contains(text, `"status":201`) {
		t.Fatalf("the create: %v %s", isErr, text)
	}
	if w := f.do("GET", "/lodger_notes", bearerOf(tok("lodger_notes:list"))...); w.Code != 200 || strings.Count(w.Body.String(), `"memo":"x"`) != 1 {
		t.Errorf("the lines: %d %s", w.Code, w.Body)
	}
}

// TestAMoveOfARunNeedsItsOwnScopeAlone: compensate and terminate cancel the open waits of the run, a write of flow_waits that the engine makes
// inside the action; a token that holds the scope of the action alone does both, by the route, as a form of the hypermedia document, and again
// as the replay of the key (which holds the token to that scope alone). A token without it is refused naming it, never a flow_waits scope.
func TestAMoveOfARunNeedsItsOwnScopeAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		move string
		form bool
	}{{"terminate", false}, {"compensate", false}, {"compensate", true}} {
		name := c.move
		if c.form {
			name += " by its form"
		}
		t.Run(name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				quickPoll(t)
				if c.move == "compensate" {
					tapDeletes(t, false) // the undo of the reservation
				}
				w := worldOf(t, mk, []Interface{Refund{}}, owned, withOpenFlowRules(), tokenOrAnn)
				var run string
				if c.move == "compensate" { // a run with a step to undo, before its wait
					_, run = flowAcrossWait(w)
					eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
				} else {
					_, run = waiting(t, w, "1h")
				}
				// the action's scope covers the reads its own route makes (the run, and the flow and version its record names): a token
				// that holds it alone acts, and the same token reads none of those records
				reads := "flow_runs:read"
				scope, path := "flow_runs:"+c.move, "/flow_runs/"+run
				etag := w.etag(path)
				code, b := w.scoped(reads, "POST", path+"/"+c.move, "", "If-Match", etag)
				if got, need := problemOf(b); code != 403 || got != "insufficient_scope" || need != scope {
					t.Fatalf("without the scope: %d %s", code, b)
				}
				if w.waitStatus(run) != fl.WaitWaiting {
					t.Fatalf("a refused move cancelled the wait: %v", w.waitStatus(run))
				}
				method, href, hdr := "POST", path+"/"+c.move, []string{"If-Match", etag}
				if c.form {
					if code, b := w.scoped(scope, "GET", path, ""); code != 403 || !strings.Contains(b, "flow_runs:read") {
						t.Fatalf("a get of the run with the scope of the move alone: %d %s", code, b)
					}
					_, doc := w.scoped(reads+" "+scope, "GET", path, "", "Accept", "application/vnd.z0+json")
					var d struct {
						Controls map[string]struct {
							Method, Href string
							Headers      map[string]string
						} `json:"_controls"`
					}
					if err := json.Unmarshal([]byte(doc), &d); err != nil || d.Controls[c.move].Href == "" {
						t.Fatalf("the form %s of the run: %v %s", c.move, err, doc)
					}
					ctl := d.Controls[c.move]
					method, href, hdr = ctl.Method, ctl.Href, nil
					for k, v := range ctl.Headers {
						hdr = append(hdr, k, v)
					}
				}
				hdr = append(hdr, "Idempotency-Key", "k-"+c.move)
				if code, b = w.scoped(scope, method, href, "", hdr...); code != 200 || w.waitStatus(run) != fl.WaitCancelled {
					t.Fatalf("the move with its scope alone: %d %s, the wait %v", code, b, w.waitStatus(run))
				}
				if code, b = w.scoped(scope, method, href, "", hdr...); code != 200 {
					t.Errorf("the replay with its scope alone: %d %s", code, b)
				}
				if code, b = w.scoped(scope, "GET", path, ""); code != 403 || !strings.Contains(b, "flow_runs:read") {
					t.Errorf("a get of the run with the scope of the move alone: %d %s", code, b)
				}
				if code, b = w.scoped(reads, method, href, "", hdr...); code != 403 || strings.Contains(b, "flow_waits") || !strings.Contains(b, scope) {
					t.Errorf("the replay without it: %d %s", code, b)
				}
			})
		})
	}
}
