// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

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
// no handler hears of them. The statements are Store.Requeue and Store.Discard.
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

// outboxOverrides are the two overrides of the actions of outbox_message in rs: none when it is not there (no handler). st is nil for the
// OpenAPI document alone, whose handlers never run.
func (c config) outboxOverrides(rs []model.Resource, st *postgres.Store) []rest.Option {
	i := slices.IndexFunc(rs, func(r model.Resource) bool { return r.Name == outboxResource })
	if i < 0 {
		return nil
	}
	var o []rest.Option
	for _, move := range []string{"retry", "discard"} {
		o = append(o, rest.WithOverride(move+"_"+outboxResource, outboxAct(rs[i].Peers, st, move), outboxDoc(move)))
	}
	return o
}

// outboxDoc is the operation object of the override of move.
func outboxDoc(move string) map[string]any {
	problem := map[string]any{"application/problem+json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/problem"}}}
	answer := func(text string) map[string]any { return map[string]any{"description": text, "content": problem} }
	summary := "Put a dead outbox row back to pending"
	if move == "discard" {
		summary = "Delete a dead outbox row, or an orphan"
	}
	return map[string]any{
		"summary":    summary,
		"parameters": pathParams("/{id}/" + move),
		"responses": map[string]any{
			"204":     map[string]any{"description": "done"},
			"404":     answer("no such row, or the policy hides it"),
			"409":     answer("not_dead: the row is not one this action may change; stale: it changed after it was judged"),
			"default": answer("an error"),
		},
	}
}

// outboxAct serves move on one row. The row and the two questions (a get, then the action) are read in ONE snapshot, as the principal of the
// request, so the values the policy judged are the engine's own; the statement then carries them in its WHERE (postgres.OutboxJudged) and
// changes the row only if they are still there. A row the get refuses is not found (404); the action refused is 403.
func outboxAct(peers map[string]model.Resource, st *postgres.Store, move string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		p := principal(model.ActorFrom(ctx))
		qctx, ok := questionAs(ctx, p)
		if !ok {
			outboxProblem(w, http.StatusForbidden, model.CodeRefused, "forbidden")
			return
		}
		// the get question only hides what the policy hides: a token that holds the scope of the action alone (each operation has its own) reads
		// the row it acts on, as a move of any resource reads its record. AsOperation refuses a checked token without that scope (naming it) and
		// otherwise gives the context with the check of the token off, for the get; the action's own question below stays checked.
		res := peers[outboxResource]
		gctx, err := engine.AsOperation(qctx, res, res.ScopeName(model.OpPatch, move))
		if err != nil {
			if !WriteInsufficientScope(w, r, err) {
				outboxProblem(w, http.StatusForbidden, model.CodeRefused, "forbidden")
			}
			return
		}
		var (
			j       postgres.OutboxJudged
			refusal error
			hidden  bool
		)
		id := model.CanonicalID(r.PathValue("id"))
		err = st.View(qctx, func(tx model.Tx) error {
			j, refusal, hidden = postgres.OutboxJudged{}, nil, false
			rec, found, err := tx.Get(outboxResource, id)
			if err != nil {
				return err
			}
			if !found {
				hidden = true
				return nil
			}
			switch err := engine.AllowedIn(gctx, tx, peers, model.Request{Resource: outboxResource, Op: model.OpGet, Old: rec}); {
			case errors.Is(err, model.ErrForbidden):
				hidden = true
				return nil
			case err != nil:
				return err
			}
			next := map[string]any{}
			if move == "retry" {
				next["status"] = model.MsgPending
			}
			switch err := engine.AllowedIn(qctx, tx, peers, model.Request{Resource: outboxResource, Op: model.OpPatch, Action: move, Old: rec, New: next}); {
			case errors.Is(err, model.ErrForbidden):
				refusal = err
				return nil
			case err != nil:
				return err
			}
			j = judgedOf(id, rec)
			return nil
		})
		switch {
		case err != nil:
			slog.ErrorContext(ctx, "z0: the outbox row cannot be read", "error", err)
			outboxProblem(w, http.StatusInternalServerError, "internal_error", "the request could not be run")
			return
		case hidden:
			outboxProblem(w, http.StatusNotFound, "not_found", "no such outbox row")
			return
		case refusal != nil:
			if !WriteInsufficientScope(w, r, refusal) {
				code := model.CodeRefused
				if errors.Is(refusal, model.ErrUndetermined) {
					code = model.CodeUndetermined
				}
				outboxProblem(w, http.StatusForbidden, code, "forbidden")
			}
			return
		}
		if move == "retry" {
			err = st.Requeue(ctx, j)
		} else {
			err = st.Discard(ctx, j)
		}
		switch {
		case err == nil:
			// no audit row and no outbox row by design: this line is the trace of who changed what (a discard deletes a message never delivered)
			a := model.ActorFrom(ctx)
			slog.InfoContext(ctx, "z0: outbox row "+move, "actor", a.ID, "via", a.Via, "move", move, "message_id", id, "status", j.Status, "attempts", j.Attempts)
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, postgres.ErrOutboxGone):
			outboxProblem(w, http.StatusNotFound, "not_found", "no such outbox row")
		case errors.Is(err, postgres.ErrOutboxNotDead):
			outboxProblem(w, http.StatusConflict, "not_dead", "the row is not one this action may change")
		case errors.Is(err, postgres.ErrOutboxStale):
			outboxProblem(w, http.StatusConflict, "stale", "the row changed after it was judged: read it again")
		default:
			slog.ErrorContext(ctx, "z0: the outbox action failed", "move", move, "error", err)
			outboxProblem(w, http.StatusInternalServerError, "internal_error", "the request could not be run")
		}
	})
}

// judgedOf is the values the policy judged of the stored record rec of the row id, as the statements of postgres.OutboxJudged carry them.
func judgedOf(id string, rec map[string]any) postgres.OutboxJudged {
	j := postgres.OutboxJudged{MessageID: id}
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
