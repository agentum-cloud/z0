// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// Guard protects a service that has no authentication from the browser of its user. On every connection the Host must be an IP
// address, localhost, or one of hosts (the names of a deployment, from Z0_ALLOWED_HOSTS; matched exactly, in lower case, without the
// port; no wildcard): a page of another site that makes the browser resolve its own name to the address of this service (DNS
// rebinding) is then read as same-origin, and would read and delete every record. A deploy behind a proxy that forwards the Host
// of its public name lists that name. Every connection also has the cross-origin protection of net/http: a write that a browser
// sends from another origin is refused (but for the exact origins of origins, from Z0_TRUSTED_ORIGINS), a request without Origin or Sec-Fetch-Site (curl, a program, an MCP client) is not. The exact paths of cross
// have the Host check only: their handler judges another origin itself. cross is keyed by [CrossKey], the method and the path of an operation.
func Guard(h http.Handler, hosts []string, cross map[string]bool, origins ...string) http.Handler {
	cop := http.NewCrossOriginProtection()
	for _, o := range origins { // validated by the caller: a bad one is a start error, never a silent drop
		_ = cop.AddTrustedOrigin(o)
	}
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		problem(w, http.StatusForbidden, codeInvalidOrigin, "a browser request from another origin cannot write here")
	}))
	hosted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !knownHost(r.Host, hosts) {
			problem(w, http.StatusForbidden, codeInvalidHost, "the Host of a request must be an IP address, localhost or a name of Z0_ALLOWED_HOSTS; to accept this name, add it there")
			return
		}
		h.ServeHTTP(w, r)
	})
	guarded := cop.Handler(hosted)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Crossed(cross, r) {
			hosted.ServeHTTP(w, r)
			return
		}
		guarded.ServeHTTP(w, r)
	})
}

// CrossKey is the key of an operation in the set Guard takes: its method and path. An empty method is any method.
func CrossKey(method, path string) string { return method + " " + path }

// Crossed says r is a request of an operation in cross: its method and path, or any method of its path. A preflight (OPTIONS with an
// Access-Control-Request-Method) is the preflight of the method it asks for, so that one method opened never opens another.
func Crossed(cross map[string]bool, r *http.Request) bool {
	method := r.Method
	if asked := r.Header.Get("Access-Control-Request-Method"); method == http.MethodOptions && asked != "" {
		method = asked
	}
	return cross[CrossKey(method, r.URL.Path)] || cross[CrossKey("", r.URL.Path)]
}

// RequestHeaders is the one list of the request headers z0 itself reads (docs/stability.md): the Access-Control-Allow-Headers of the
// preflight core answers. Nothing is reflected from Access-Control-Request-Headers. The MCP-Protocol-Version, Mcp-Session-Id, Mcp-Method,
// Mcp-Name and Last-Event-ID are the ones the MCP transport of /mcp reads (the Mcp-Param-* of a tool's header parameters cannot be listed:
// CORS has no wildcard, and no tool of z0 declares one); If-None-Match is the one a public document (the JWKS) reads.
var RequestHeaders = strings.Join([]string{"Authorization", "Content-Type", "Content-Disposition", "If-Match", "If-None-Match", "Idempotency-Key", headerApproval, headerRequestID,
	"MCP-Protocol-Version", "Mcp-Session-Id", "Mcp-Method", "Mcp-Name", "Last-Event-ID"}, ", ")

// knownHost says host (with or without a port) is empty (HTTP/1.0 sends none, a browser never does), an IP address, localhost, or one of extra.
func knownHost(host string, extra []string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil || host == "localhost" || host == "" {
		return true
	}
	return slices.Contains(extra, host)
}
