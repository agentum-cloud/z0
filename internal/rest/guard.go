// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net"
	"net/http"
	"slices"
	"strings"
)

// Guard protects a service that has no authentication from the browser of its user. On a connection whose local address is a
// loopback address, the Host must be localhost, 127.0.0.1, [::1] or one of hosts (the names a reverse proxy on this machine
// forwards; matched exactly, in lower case, without the port; no wildcard): a page of another site that makes the browser resolve its own
// name to 127.0.0.1 (DNS rebinding) is then read as same-origin, and would read and delete every record. On any other address the
// Host is not checked (a proxy in front names the service as it likes). Every connection also has the cross-origin protection of
// net/http: a write that a browser sends from another origin is refused, a request without Origin or Sec-Fetch-Site (curl, a
// program, an MCP client) is not.
func Guard(h http.Handler, hosts []string) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		problem(w, http.StatusForbidden, codeInvalidOrigin, "a browser request from another origin cannot write here")
	}))
	return cop.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopback(r) && !localHost(r.Host, hosts) {
			problem(w, http.StatusForbidden, codeInvalidHost, "the Host of a request to a loopback address must be localhost, 127.0.0.1 or [::1]; to accept another name, add it to Z0_ALLOWED_HOSTS")
			return
		}
		h.ServeHTTP(w, r)
	}))
}

// loopback says the request came in on a loopback address of this machine.
func loopback(r *http.Request) bool {
	a, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return ok && a.IP.IsLoopback()
}

// localHost says host (with or without a port) names the machine itself or is one of extra.
func localHost(host string, extra []string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	switch host {
	case "localhost", "127.0.0.1", "::1", "[::1]":
		return true
	}
	return slices.Contains(extra, host)
}
