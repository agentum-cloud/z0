// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"
)

// Option changes how New reaches the service.
type Option func(*Server)

// InProcessURL is the address a server made with InProcess is given, followed by the base path of the service: the
// handler has no host, and the address rule still holds for this one.
const InProcessURL = "http://z0.local"

// InProcess makes the server call h with each request, in this process and without a socket, as a reverse proxy that
// removes the base path of the address would: h sees the path without it. Everything else, the address rule included, is unchanged.
func InProcess(h http.Handler) Option {
	return func(s *Server) { s.client.Transport = inProcess{h: h, prefix: strings.TrimSuffix(s.base.prefix, "/")} }
}

type inProcess struct {
	h      http.Handler
	prefix string // the base path, without its last "/"
}

type clientKey struct{}

// client is the address of the caller of an MCP request, as the service sees it on its REST routes: the RemoteAddr of the connection and the
// X-Forwarded-For a proxy in front added.
type client struct {
	addr      string
	forwarded []string
}

// WithClient is ctx carrying the address of the caller of r, an MCP request over HTTP: each request InProcess makes for it carries that
// RemoteAddr and X-Forwarded-For, so the service keys its limits and its events on the caller, as on its REST routes.
func WithClient(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, clientKey{}, client{r.RemoteAddr, slices.Clone(r.Header.Values("X-Forwarded-For"))})
}

// localAddr is the address of a request InProcess makes for no caller over HTTP (stdio: the one local user).
const localAddr = "127.0.0.1:0"

// RoundTrip runs the handler on a copy of the request and returns what it wrote. It gives up when the request ends. A panic
// of the handler is logged and answers 500: it runs on a goroutine of its own, where nothing else would catch it.
func (t inProcess) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	c, ok := req.Context().Value(clientKey{}).(client)
	if !ok {
		c.addr = localAddr
	}
	r.RemoteAddr = c.addr
	r.Header.Del("X-Forwarded-For")
	for _, v := range c.forwarded {
		r.Header.Add("X-Forwarded-For", v)
	}
	p := "/" + strings.TrimPrefix(strings.TrimPrefix(r.URL.EscapedPath(), t.prefix), "/")
	r.URL.Path, r.URL.RawPath = p, p
	if u, err := url.PathUnescape(p); err == nil {
		r.URL.Path = u
	}
	r.RequestURI = r.URL.RequestURI()
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil {
				log.Printf("panic in the handler (%T)\n%s", p, debug.Stack()) // the type, never the value, which may hold the app's data
				rec = httptest.NewRecorder()
				rec.Header().Set("Content-Type", "application/problem+json")
				rec.WriteHeader(http.StatusInternalServerError)
				_, _ = rec.WriteString(`{"status":500,"title":"Internal Server Error"}`)
			}
		}()
		t.h.ServeHTTP(rec, r)
	}()
	select {
	case <-done:
		return rec.Result(), nil
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
}
