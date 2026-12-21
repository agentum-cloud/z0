// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	appr "github.com/agentum-cloud/z0/internal/approval"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
)

// outboxResource is the name of core's view of the outbox.
const outboxResource = "outbox_message"

// outboxMessage is core's: one row of the outbox (one message of one handler) as a record, read through the view outbox_messages (model.OutboxView)
// and judged by the permission table in force of the resource, like any other. It exists only in an app with a handler (config.extra). It is
// ReadOnly: no write reaches it. Its two actions, retry (a dead row goes back to pending) and discard (a dead row, or an orphan, goes), are served
// by core's overrides (outboxOverrides): they write z0_outbox at READ COMMITTED, which no SERIALIZABLE transaction reads, and insert no outbox row, so
// no handler hears of them. The statements are Store.OutboxSteps'.
// Law: Outbox.requeue_only_dead
type outboxMessage struct{ Schema }

// readOnly marks the resource a view (Resource.ReadOnly): the one place a schema says it, unexported so no app can.
func (outboxMessage) readOnly() bool { return true }

// Fields lists the view's columns, in the order of model.OutboxView. The id of a record is the row's message_id; event_id is the id of the event
// the handlers share.
func (outboxMessage) Fields() []Field {
	return []Field{
		String("handler").MaxLen(100).Filter().Comment("The handler this row is for."),
		String("resource").MaxLen(40).Filter().Comment("The resource the write was on."),
		String("record_id").MaxLen(36).Filter().NotEdge().Comment("The record the write touched. Not an edge: the record may be gone."),
		String("op").MaxLen(20).Filter().Comment("The operation of the write: create, update, patch, delete or restore."),
		Enum("status").Values(model.MsgPending, model.MsgClaimed, model.MsgDelivered, model.MsgDead).Filter().Comment("pending, claimed by a runner, delivered, or dead after too many claims."),
		Int("attempts").Comment("The claims made so far."),
		Time("due_at").Comment("When the row may next be claimed."),
		String("last_error").MaxLen(500).Optional().Comment("The error of the last failed delivery."),
		String("action").MaxLen(100).Optional().Comment("The name of the move the write was, none for a plain write."),
		String("request_id").MaxLen(100).Optional().NotEdge().Comment("The id of the request that made the write."),
		String("event_id").MaxLen(36).Filter().NotEdge().Comment("The id of the event: the rows of its handlers share it."),
	}
}

// Actions: retry puts a dead row back to pending with no attempt; discard deletes a dead row, or an orphan (Store.Discard). Both are served by an
// override of core's, never by the engine.
func (outboxMessage) Actions() []Action {
	return []Action{Act("retry").Sets("status", model.MsgPending).From(model.MsgDead), Act("discard")}
}

// outboxOverrides are the two overrides of the actions of outbox_message in rs, and the runner of a /batch of them (a bulk requeue is a batch of
// retries): none when it is not there (no handler). st is nil for the OpenAPI document alone, whose handlers never run.
func (c config) outboxOverrides(rs []model.Resource, st *postgres.Store) []rest.Option {
	i := slices.IndexFunc(rs, func(r model.Resource) bool { return r.Name == outboxResource })
	if i < 0 {
		return nil
	}
	peers := rs[i].Peers
	var o []rest.Option
	var rows []string
	for _, move := range []string{"retry", "discard"} {
		rows = append(rows, move+"_"+outboxResource)
		o = append(o, rest.WithOverride(move+"_"+outboxResource, outboxAct(peers, st, move), outboxDoc(move)))
	}
	run := func(ctx context.Context, items []rest.OutsideItem, dry bool) (int, error) {
		return outboxRun(ctx, peers, st, items, dry)
	}
	return append(o, rest.WithOutside(run, rows...), rest.WithOutsideRead(outboxTarget))
}

// outboxDoc is the operation object of the override of move.
func outboxDoc(move string) map[string]any {
	problem := map[string]any{"application/problem+json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/problem"}}}
	answer := func(text string) map[string]any { return map[string]any{"description": text, "content": problem} }
	summary := "Put a dead outbox row back to pending"
	if move == "discard" {
		summary = "Delete a dead outbox row, or an orphan"
	}
	ifMatch := map[string]any{"name": "If-Match", "in": "header", "required": false, "schema": map[string]any{"type": "string"},
		"description": "the ETag of the row from an earlier answer; when it is sent the action is refused with 412 if the row has changed"}
	return map[string]any{
		"summary":    summary,
		"parameters": append(pathParams("/{id}/"+move), ifMatch),
		"responses": map[string]any{
			"204":     map[string]any{"description": "done"},
			"404":     answer("no such row, or the policy hides it"),
			"409":     answer("not_dead: the row is not one this action may change; stale: it changed after it was judged; approval_refused: the request cited does not allow this run; contention: " + model.TextBusy),
			"412":     answer("the row changed since the If-Match version"),
			"default": answer("an error"),
		},
	}
}

// outboxAct serves move on one row: outboxRun of one item, citing the approval_request of the route (model.Pending), if any, with the version
// its If-Match names, if any (RFC 9110 13.1.1: a server that reads If-Match evaluates it).
func outboxAct(peers map[string]model.Resource, st *postgres.Store, move string) http.Handler {
	row := move + "_" + outboxResource
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		item := rest.OutsideItem{Row: row, ID: model.CanonicalID(r.PathValue("id"))}
		var ok bool
		if item.IfMatch, ok = rest.IfMatch(w, r); !ok {
			return
		}
		if p := model.PendingFrom(ctx); p.Take() {
			item.Cites = p.ID
		}
		_, err := outboxRun(ctx, peers, st, []rest.OutsideItem{item}, false)
		outboxReply(w, r, move, err)
	})
}

// outboxReply answers err of the route of move: 204 for none, the problem of a refusal, contention (409) and a timeout (503) as every route
// answers them, logged at model.FailLevel; any other error is the server's (500).
func outboxReply(w http.ResponseWriter, r *http.Request, move string, err error) {
	a, answered := errors.AsType[*model.Answer](err)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case answered:
		outboxProblem(w, a.Status, a.Code, a.Detail)
	case WriteInsufficientScope(w, r, err):
	case errors.Is(err, model.ErrApprovalRefused):
		outboxProblem(w, http.StatusConflict, model.CodeApprovalRefused, model.TextApprovalRefused)
	case errors.Is(err, model.ErrForbidden):
		code := model.CodeRefused
		if errors.Is(err, model.ErrUndetermined) {
			code = model.CodeUndetermined
		}
		outboxProblem(w, http.StatusForbidden, code, "forbidden")
	case errors.Is(err, model.ErrTimeout): // slow, not contended, even when the budget's error is a contention too
		slog.Log(r.Context(), model.FailLevel(err), "z0: the outbox action failed", "move", move, "error", err)
		outboxProblem(w, http.StatusServiceUnavailable, "timeout", "the write took longer than the server allows; send it again later")
	case errors.Is(err, model.ErrContention):
		slog.Log(r.Context(), model.FailLevel(err), "z0: the outbox action failed", "move", move, "error", err)
		outboxProblem(w, http.StatusConflict, "contention", model.TextBusy)
	default:
		slog.ErrorContext(r.Context(), "z0: the outbox action failed", "move", move, "error", err)
		outboxProblem(w, http.StatusInternalServerError, "internal_error", "the request could not be run")
	}
}

// outboxRun runs the outbox moves items, of one request (a route, or a /batch of them), as the principal of ctx, in three steps that each read
// only what they may:
//  1. each item asks AsOperation for its own row's scope (a checked token without it is refused, naming it), then ONE View (REPEATABLE READ)
//     reads every row and asks its questions as the principal: the get (a row it hides is not found, 404, as one not there), then the action
//     (a refusal is 403) for an item that cites nothing; an item whose If-Match names another revision is 412; the values judged and the
//     revision are kept;
//  2. the items that cite an approval_request are bound in ONE SERIALIZABLE transaction (approval.BindOutside), which reads no outbox row: each
//     request is checked against the row as the View read it (its version, the revision, never repeats), the action's question is asked of that
//     record with the citation verified, and the request is marked used; one refusal binds none;
//  3. the statements run in ONE READ COMMITTED transaction (Store.OutboxSteps), each by its row's key, judged values and revision: the first that
//     changes nothing rolls back the rest and answers its item's 404 or 409. A request bound in 2 then stays used with nothing done (fail closed).
//
// It answers nil, or the error of the item at the index failed. dry rolls the binding and the statements back.
// Law: OverridePaths.req_batch_is_the_retries
func outboxRun(ctx context.Context, peers map[string]model.Resource, st *postgres.Store, items []rest.OutsideItem, dry bool) (int, error) {
	res := peers[outboxResource]
	qctx, ok := questionAs(ctx, principal(model.ActorFrom(ctx)))
	if !ok {
		return -1, model.ErrForbidden //mutant:equivalent const-swap any negative index names no item (runOutside reads failed >= 0)
	}
	moves, gets := make([]string, len(items)), make([]context.Context, len(items))
	for i, it := range items {
		moves[i] = strings.TrimSuffix(it.Row, "_"+outboxResource)
		// the get question only hides what the policy hides: a token that holds the scope of the action alone reads the row it acts on, as a move
		// of any resource reads its record; the action's own question stays checked
		g, err := engine.AsOperation(qctx, res, res.ScopeName(model.OpPatch, moves[i]))
		if err != nil {
			return i, err
		}
		gets[i] = g
	}
	recs := make([]model.Record, len(items))
	failed, refusal := -1, error(nil) //mutant:equivalent const-swap the View's function sets both before any read
	err := st.View(qctx, func(tx model.Tx) error {
		failed, refusal = -1, nil //mutant:equivalent const-swap refusal nil: failed is read only beside a refusal, as no item
		for i, it := range items {
			rec, found, err := tx.Get(outboxResource, it.ID)
			if err != nil {
				return err
			}
			if found {
				switch err := engine.AllowedIn(gets[i], tx, peers, model.Request{Resource: outboxResource, Op: model.OpGet, Old: rec}); {
				case errors.Is(err, model.ErrForbidden):
					found = false
				case err != nil:
					return err
				}
			}
			if !found {
				failed, refusal = i, outboxAnswer(postgres.ErrOutboxGone)
				return nil
			}
			recs[i] = rec
			if it.IfMatch != 0 && it.IfMatch != model.Version(rec) { // the client's validator, from its GET (the revision guards the View to the statement)
				failed, refusal = i, &model.Answer{Status: http.StatusPreconditionFailed, Code: "precondition_failed", Detail: "the row changed since the If-Match version; read it again"}
				return nil
			}
			if it.Cites != "" { // the action's question counts the votes of the request: it is asked where the request is bound
				continue
			}
			switch err := engine.AllowedIn(qctx, tx, peers, outboxAsk(moves[i], rec)); {
			case errors.Is(err, model.ErrForbidden):
				failed, refusal = i, err
				return nil
			case err != nil:
				return err
			}
		}
		return nil
	})
	switch {
	case err != nil:
		return -1, err
	case refusal != nil:
		return failed, refusal
	}
	if slices.ContainsFunc(items, func(it rest.OutsideItem) bool { return it.Cites != "" }) {
		if failed, err := outboxBind(ctx, qctx, peers, st, items, moves, recs, dry); err != nil {
			return failed, err
		}
	}
	steps := make([]postgres.OutboxStep, len(items))
	for i, it := range items {
		steps[i] = postgres.OutboxStep{Judged: judgedOf(it.ID, recs[i]), Discard: moves[i] == "discard"}
	}
	if failed, err := st.OutboxSteps(ctx, steps, dry); err != nil {
		return failed, outboxAnswer(err)
	}
	if !dry {
		// no audit row and no outbox row by design: this line is the trace of who changed what (a discard deletes a message never delivered)
		a := model.ActorFrom(ctx)
		for i, s := range steps {
			slog.InfoContext(ctx, "z0: outbox row "+moves[i], "actor", a.ID, "via", a.Via, "move", moves[i], "message_id", s.Judged.MessageID, "status", s.Judged.Status, "attempts", s.Judged.Attempts)
		}
	}
	return -1, nil
}

// outboxBind binds the approval_request every cited item names, all in ONE SERIALIZABLE transaction that reads no outbox row (recs are the rows
// as the View of outboxRun read them): it commits before any statement runs, and a refusal of one leaves every request as it was. dry checks
// every citation and rolls the transaction back: a dry run marks no request used.
// Law: OverridePaths.override_four_eyes
func outboxBind(ctx, qctx context.Context, peers map[string]model.Resource, st *postgres.Store, items []rest.OutsideItem, moves []string, recs []model.Record, dry bool) (int, error) {
	res := peers[outboxResource]
	ops := map[string]model.Operation{}
	for _, o := range model.Catalogue(res) {
		ops[o.ID] = o
	}
	failed := -1
	err := st.Do(ctx, func(tx model.Tx) error {
		failed = -1
		for i, it := range items {
			if it.Cites == "" {
				continue
			}
			ask := func(c context.Context) error {
				return engine.AllowedOn(model.Verified(qctx, model.VerifiedFrom(c)), tx, peers, outboxAsk(moves[i], recs[i]))
			}
			if err := appr.BindOutside(ctx, tx, ops[it.Row], res, it.ID, recs[i], it.Cites, ask); err != nil {
				failed = i
				return err
			}
		}
		if dry {
			return errDryBind
		}
		return nil
	})
	if errors.Is(err, errDryBind) {
		err = nil
	}
	return failed, err
}

// errDryBind rolls back the binding of a dry run: every request checked, none used.
var errDryBind = errors.New("z0: a dry run binds no approval_request")

// outboxAsk is the question of move on the stored row rec.
func outboxAsk(move string, rec model.Record) model.Request {
	next := map[string]any{}
	if move == "retry" {
		next["status"] = model.MsgPending
	}
	return model.Request{Resource: outboxResource, Op: model.OpPatch, Action: move, Old: rec, New: next}
}

// outboxAnswer is the answer of an error of a statement of an operator: 404 for a row that is not there, 409 for one that is not dead (not_dead)
// or that changed after it was judged (stale); any other error is the server's.
func outboxAnswer(err error) error {
	switch {
	case errors.Is(err, postgres.ErrOutboxGone):
		return &model.Answer{Status: http.StatusNotFound, Code: "not_found", Detail: "no such outbox row"}
	case errors.Is(err, postgres.ErrOutboxNotDead):
		return &model.Answer{Status: http.StatusConflict, Code: "not_dead", Detail: "the row is not one this action may change"}
	case errors.Is(err, postgres.ErrOutboxStale):
		return &model.Answer{Status: http.StatusConflict, Code: "stale", Detail: "the row changed after it was judged: read it again"}
	}
	return err
}

// outboxTarget is the read of the outbox row an approval_request names (approval.Outside), made before the request's create opens its
// transaction (approval.Prefetch: no transaction waits on a second connection, and no SERIALIZABLE one reads z0_outbox): in a View of its own,
// the row raw and the get question of the requester ctx carries, as the request's target is read for any other resource (a row they may not
// read is not found: unknown_reference, as one that is not there).
// Law: OverridePaths.outbox_right_revision
func outboxTarget(ctx context.Context, r model.Resource, id string) (model.Record, bool, error) {
	a, _ := ctx.Value(appKey{}).(*App)
	if a == nil {
		return nil, false, errors.New("z0: the context of a request on an outbox row is not one of an app")
	}
	st, ok := a.store.(*postgres.Store)
	if !ok {
		return nil, false, errors.New("z0: the outbox needs the PostgreSQL store")
	}
	var rec model.Record
	err := st.View(ctx, func(tx model.Tx) error {
		rec = nil
		got, found, err := tx.Get(r.Name, id)
		if err != nil || !found {
			return err
		}
		switch err := engine.AllowedIn(ctx, tx, a.peers, model.Request{Resource: r.Name, Op: model.OpGet, Old: got}); {
		case errors.Is(err, model.ErrForbidden):
			return nil
		case err != nil:
			return err
		}
		rec = got
		return nil
	})
	return rec, rec != nil, err
}

// judgedOf is the values the policy judged of the stored record rec of the row id, as the statements of postgres.OutboxJudged carry them.
func judgedOf(id string, rec map[string]any) postgres.OutboxJudged {
	j := postgres.OutboxJudged{MessageID: id, Revision: model.Version(rec)}
	j.Status, _ = rec["status"].(string)
	switch n := rec["attempts"].(type) {
	case json.Number:
		j.Attempts, _ = n.Int64()
	case int64:
		j.Attempts = n
	case int:
		j.Attempts = int64(n)
	}
	if s, ok := rec["last_error"].(string); ok {
		j.LastError = &s
	}
	switch t := rec["due_at"].(type) {
	case string:
		j.Due = t
	case time.Time:
		j.Due = model.TimeText(t)
	}
	return j
}

// outboxProblem answers with a problem document: the status, its title, the code and a sentence.
func outboxProblem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "title": http.StatusText(status), "code": code, "detail": detail})
}
