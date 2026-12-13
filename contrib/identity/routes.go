// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"net/http"

	"github.com/agentum-cloud/z0"
)

// routes are the routes the module serves itself, each declared with its operationId (z0.Route): the overrides of its actions, which the module
// owns through z0.Handler.Only. The start checks each against its row.
func (m *Module) routes() []z0.Route {
	rs := []z0.Route{{
		Method:  http.MethodPost,
		Path:    "/users/{id}/end_other_sessions",
		ID:      "end_other_sessions_user",
		Summary: "End every other login of the caller",
		Status:  http.StatusOK,
		Answer:  z0.Body{z0.Int("ended")},
		Handler: http.HandlerFunc(m.endOtherSessions),
	}}
	for i, p := range m.providerPaths() { // the public documents (discovery, the JWKS): a script of any origin reads them
		d := z0.Route{Method: http.MethodGet, Path: p, ID: fmt.Sprintf("discovery_%d", i), Summary: "The discovery document (RFC 8414, OpenID Connect Discovery)",
			Public: true, CrossOrigin: true, Handler: publicDocument(m.serveMetadata)}
		if p == jwksPath {
			d.ID, d.Summary, d.Handler = "jwks", "The public signing keys (RFC 7517)", publicDocument(m.jwks)
		}
		rs = append(rs, d)
	}
	return rs
}
