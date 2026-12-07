// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime/debug"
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

// RoundTrip runs the handler on a copy of the request and returns what it wrote. It gives up when the request ends. A panic
// of the handler is logged and answers 500: it runs on a goroutine of its own, where nothing else would catch it.
func (t inProcess) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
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
