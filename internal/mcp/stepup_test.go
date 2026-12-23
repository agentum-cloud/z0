// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Without a server that can answer 403 (stdio, a remote service) a scope refusal stays the tool result it was.
func TestAScopeRefusalWithNoStepUpStaysAToolResult(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="a:b"`)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"insufficient_scope","scope":"a:b"}`))
	}))
	t.Cleanup(ts.Close)
	r, isErr := start(t, ts.URL, "").call("open", map[string]any{"href": ""})
	if !isErr || r.Status != 403 || !strings.Contains(fmt.Sprint(r.Document), "scope:a:b") {
		t.Errorf("the tool result: %v %v", isErr, r)
	}
}
