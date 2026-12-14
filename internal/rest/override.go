// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// override is the handler of a row that a module serves itself (WithOverride), in place of the row's run. The checks, in order: the
// Approval-Request of citing (400: an override binds none), a visitor (401: so a visitor gets one answer with or without an
// Idempotency-Key), no Idempotency-Key (a row that is not Idempotent ignores one, but a write that a client retries must not look replayed:
// 400), a request with no actor (403), and the scope of the row for the token (AsOperation: 403 insufficient_scope naming it). Then h runs with the context AsOperation returned, whose token is no
// more checked against the names of the schema, so the Do that h makes is judged by the rows alone: the context is also marked with the request's actor and Via, so a Do of h as that
// actor and Via (z0.As, z0.AsHandlerFor of PrincipalFrom) is the row's own operation, its writes asking no scope; a Do as another actor or
// Via stays checked. The row's If-Match and body are h's.
func (h resourceHandler) override(op operation, serve http.Handler) http.HandlerFunc {
	return h.citing(op, func(w http.ResponseWriter, req *http.Request) {
		a := model.ActorFrom(req.Context())
		switch {
		case a.Anonymous:
			Unauthenticated(w, req)
			return
		case len(req.Header.Values("Idempotency-Key")) > 0:
			problem(w, http.StatusBadRequest, codeInvalidHeader, "Idempotency-Key is not offered by this route: it is not replayed")
			return
		case a.ID == "":
			problem(w, http.StatusForbidden, model.CodeRefused, textForbidden)
			return
		}
		ctx, err := engine.AsOperation(req.Context(), h.r, op.Scope)
		if err != nil {
			h.forbidden(w, req, err)
			return
		}
		// the mark of an override only (upload, download and open call AsOperation too and carry none): the Do of h is the row's operation
		// Law: Replay.override_do_is_inner
		serve.ServeHTTP(w, req.WithContext(model.WithCovered(ctx, a.ID, a.Via)))
	})
}
