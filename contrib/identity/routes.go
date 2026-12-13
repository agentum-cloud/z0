// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"

	"github.com/agentum-cloud/z0"
)

// routes are the routes the module serves itself, each declared with its operationId (z0.Route): the overrides of its actions, which the module
// owns through z0.Handler.Only. The start checks each against its row.
func (m *Module) routes() []z0.Route {
	return []z0.Route{{
		Method:  http.MethodPost,
		Path:    "/users/{id}/end_other_sessions",
		ID:      "end_other_sessions_user",
		Summary: "End every other login of the caller",
		Status:  http.StatusOK,
		Answer:  z0.Body{z0.Int("ended")},
		Handler: http.HandlerFunc(m.endOtherSessions),
	}}
}
