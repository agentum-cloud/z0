// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Option changes what Handler and OpenAPI make.
type Option func(*options)

type options struct {
	basePath string
	pages    map[string]extra // pages served at a fixed path, by pattern: "GET /_explorer"
	outbox   bool             // every write enqueues a message
}

// extra is what is not a resource, served beside them and linked from the entry under rel.
type extra struct {
	rel string
	h   http.HandlerFunc
}

// WithBasePath says the service is reached under path, such as "/api", when
// something in front of the handler removes it before the request arrives: a
// reverse proxy that strips a prefix. Under http.StripPrefix nothing is needed,
// since the handler reads the prefix from the request. A program that has the path
// in its environment passes it here; the library reads no environment itself.
func WithBasePath(path string) Option { return func(o *options) { o.basePath = path } }

// WithPage makes the handler serve h at pattern ("GET /_explorer"), beside the routes of the resources, and link it from the
// entry of the service under the relation rel ("service-doc"). It is how what is not a resource, such as the explorer or the
// OpenAPI document, is added without the handler knowing it.
func WithPage(rel, pattern string, h http.HandlerFunc) Option {
	return func(o *options) {
		if o.pages == nil {
			o.pages = map[string]extra{}
		}
		o.pages[pattern] = extra{rel, h}
	}
}

// WithOutbox makes every write of the handler enqueue a message in its transaction (the app has a handler for them); the
// Store must have the outbox table.
func WithOutbox() Option { return func(o *options) { o.outbox = true } }

var basePathForm = regexp.MustCompile(`^(/[A-Za-z0-9._~%!$&'()*+,;=:@-]+)+$`)

// newOptions applies opts; the base path is made to start with / and not end with one.
func newOptions(opts []Option) (options, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	if o.basePath != "" {
		o.basePath = strings.TrimRight(o.basePath, "/")
		if !basePathForm.MatchString(o.basePath) {
			return o, fmt.Errorf("the base path %q must be a path such as /api", o.basePath)
		}
	}
	return o, nil
}
