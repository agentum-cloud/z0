// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// rg3d-4: a body over its cap at a cross-origin route is a 413 that closes the connection, as at any other route: the CORS wrapper of the
// refusal does not hide the server's own requestTooLarge (net/http's Connection: close), so the rest of the body is never read.
func TestABodyOverItsCapAtACrossRouteClosesTheConnection(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ReadBody(w, AsCross(req), 16, func(model.Record) error { return nil })
	}))
	t.Cleanup(srv.Close)
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`{"a":"`+strings.Repeat("x", 56)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("a 64-byte body over a cap of 16 at a cross route: %d, Close %v, origin %q; want 413, the connection closed, any origin", resp.StatusCode, resp.Close, resp.Header.Get("Access-Control-Allow-Origin"))
	}
}
