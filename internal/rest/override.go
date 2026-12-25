// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"errors"
	"net/http"

	"github.com/agentum-cloud/z0/internal/approval"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// override is the route of a row that a module serves itself (WithOverride), in place of the row's run. The checks, in order: a visitor (401:
// so a visitor gets one answer with or without an Idempotency-Key), no Idempotency-Key (a row that is not Idempotent ignores one, but a write
// that a client retries must not look replayed: 400), then overridden. The row's If-Match and body are the handler's.
func (h resourceHandler) override(op operation) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		switch {
		case model.ActorFrom(req.Context()).Anonymous:
			Unauthenticated(w, req)
			return
		case len(req.Header.Values("Idempotency-Key")) > 0:
			problem(w, http.StatusBadRequest, model.CodeInvalidHeader, "Idempotency-Key is not offered by this route: it is not replayed")
			return
		}
		ctx, err := overridden(req.Context(), h.r, op, h.id(req), model.CitationFrom(req.Context()))
		if err != nil {
			h.forbidden(w, req, err)
			return
		}
		req = req.WithContext(ctx)
		if op.Action.Served.AsksRows && !h.asked(w, req, op) {
			return
		}
		op.override.ServeHTTP(w, req.WithContext(model.WithAnswered(ctx, nil))) // the handler's own writes are no judgement of this request: its refusal is handed to no caller
	}
}

// asked puts the question of the marked row op (z0.Route.AsksRows) to the rows before its handler is called, in a snapshot of its own, and says whether
// they allow it; else it has answered: 404 for a record that is not there or that the caller may not read, the 403 or the 401 of a stronger login for
// a no. The context of req is the handler's own (overridden: the caller, the scope asked already, the citation pending), which is read here and
// not used up.
// Law: OverridePaths.hidden_is_refused
func (h resourceHandler) asked(w http.ResponseWriter, req *http.Request, op operation) bool {
	var found bool
	var no error // the rows' no: an answer of the View, not a failure of it
	err := h.store.View(req.Context(), func(tx model.Tx) (err error) {
		found, err = engine.AskAction(approval.Reading(req.Context(), tx, h.r.Peers), tx, h.r, *op.Action, h.id(req))
		if no = nil; errors.Is(err, model.ErrForbidden) {
			no, err = err, nil
		}
		return err
	})
	switch {
	case err != nil:
		h.fail(w, req, err)
	case !found:
		problem(w, http.StatusNotFound, model.CodeNotFound, model.TextNotFound)
	case no != nil:
		h.forbidden(w, req, no)
	default:
		return true
	}
	return false
}

// overridden is the context the handler of the override row op of r runs with, on every path (the route, and an MCP run through the route):
// a request with no actor is refused (ErrForbidden); the scope of the row is asked of the token (AsOperation: a refusal that
// names it), and is then no more checked against the names of the schema, so the Do of the handler is judged by the rows alone; the context is
// marked with the request's actor and Via, so a Do of the handler as that actor and Via (z0.As, z0.AsHandlerFor of PrincipalFrom) is the row's
// own operation, its writes asking no scope; a Do as another actor or Via stays checked. A citation rid of an approval_request ("" for none) is
// carried to the first Do (model.Pending), which binds it to its first write, the row's own on the record id; the raw citation binds nothing.
// Law: OverridePaths.paths_inner
func overridden(ctx context.Context, r model.Resource, op operation, id, rid string) (context.Context, error) {
	a := model.ActorFrom(ctx)
	if a.ID == "" {
		return nil, model.ErrForbidden
	}
	ctx, err := engine.AsOperation(ctx, r, op.Scope)
	if err != nil {
		return nil, err
	}
	ctx = model.Cite(ctx, "")
	if rid != "" {
		ctx = model.WithPending(ctx, &model.Pending{ID: rid, Op: op.Operation, Resource: r.Name, Record: id})
	}
	// the mark of an override only (upload, download and open call AsOperation too and carry none): the Do of h is the row's operation
	// Law: Replay.override_do_is_inner
	return model.WithCovered(ctx, a.ID, a.Via), nil
}

// offered says the control of op, a row a module serves (WithOverride), is offered to the request by the row's scope for its token
// (AsOperation). With no mark (z0.Route.AsksRows) that is all: the rows judge the writes of the Do, which no question about the row foresees, and an
// action that a module's Only claims refuses a client's own question. A visitor and a request with no actor get none. The law is of the routes
// that are controls: one with NoControl (shows) has none for any token, so MCP, which runs controls alone, does not run it and REST does.
// Law: OverridePaths.mcp_as_rest
func offered(req *http.Request, r model.Resource, op operation) bool {
	a := model.ActorFrom(req.Context())
	if a.Anonymous || a.ID == "" {
		return false
	}
	_, err := engine.AsOperation(req.Context(), r, op.Scope)
	return err == nil
}
