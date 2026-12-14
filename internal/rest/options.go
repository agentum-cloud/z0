// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
)

// Option changes what Handler and OpenAPI make.
type Option func(*options)

type options struct {
	basePath string
	bearer   bool // the service needs a bearer token: the OpenAPI document says so
	// routeScopes are the scopes of the routes behind the token, which the bearer scheme lists too
	routeScopes []string
	pages       map[string]extra  // pages served at a fixed path, by pattern: "GET /_explorer"
	docs        []Docs            // WithDocs: the routes' entries merged into the OpenAPI document
	files       *files            // WithFiles
	trustID     bool              // WithRequestIDHeader: a valid X-Request-Id is the id of the request
	links       map[string]string // WithLink: relation to path, linked from the entry with no route of its own

	overrides overrides // WithOverride: by operationId, the handler that serves a row of the table, and its OpenAPI operation
}

type overrides map[string]override

// describe is the OpenAPI operation of the row id: the module's own when it serves the row (under the row's id, with a copy of its
// responses, to which the bearer scheme adds its 401), else spec.
func (m overrides) describe(id string, spec obj) obj {
	ov, ok := m[id]
	if !ok {
		return spec
	}
	out := maps.Clone(ov.doc)
	out["operationId"] = id
	responses, _ := out["responses"].(obj)
	out["responses"] = obj{}
	if responses != nil {
		out["responses"] = maps.Clone(responses)
	}
	return out
}

// override is what serves a row of the table in place of its run: a module's handler, and the operation object of the document.
type override struct {
	h   http.Handler
	doc map[string]any
}

// WithOverride makes the handler serve the row with the operationId id by h, and the OpenAPI document describe it by doc (an operation
// object: its operationId is the row's, and it needs a "responses" member). The row keeps its path, its method and its scope: h is called
// under the checks of override (no Idempotency-Key, no Approval-Request, the token's scope for this row alone) and then does the rest,
// through z0.Do, so the rows of the table judge what it writes. The row's own run, its If-Match and its body are not used, and /batch
// never reaches h: it refuses the row. MCP's run reaches h through the control of the document, which a plugin's action of Only has none of (so
// MCP refuses it) and core's outbox_message actions have (so MCP runs them as REST does). An id that is no row of the service is ignored here: the
// root package's start check refuses it.
func WithOverride(id string, h http.Handler, doc map[string]any) Option {
	return func(o *options) {
		if o.overrides == nil {
			o.overrides = map[string]override{}
		}
		o.overrides[id] = override{h, doc}
	}
}

// WithLink links the entry of the service to path (from the root, with its query: "/catalogue.json?view=compact") under the relation
// rel, and serves nothing: the path is a page WithPage made, linked a second time with a query of its own.
func WithLink(rel, path string) Option {
	return func(o *options) {
		if o.links == nil {
			o.links = map[string]string{}
		}
		o.links[rel] = path
	}
}

// headerRequestID is the header that carries the id of a request, in the answer and (when WithRequestIDHeader) in the request.
const headerRequestID = "X-Request-Id"

// headerApproval is the header that cites an approval_request (model.Cite); approvalParam is its OpenAPI component parameter.
const (
	headerApproval = "Approval-Request"
	approvalParam  = "ApprovalRequest"
)

// WithRequestIDHeader makes the handler take the id of a request from its X-Request-Id header when that is a UUID version 4 in lower
// case (any other value is dropped, never logged, and replaced by an id of the handler's own): for a service behind a proxy that
// sets it. Without it every request gets an id of the handler's own.
func WithRequestIDHeader() Option { return func(o *options) { o.trustID = true } }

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

// WithBearer says every operation needs "Authorization: Bearer <token>", which the authentication of the root package checks before
// the handler: OpenAPI then declares the scheme, the 401 answer and the code unauthorized. The handler itself checks nothing. scopes are
// the names of the routes behind the token, which the description of the scheme lists after those of the resources.
func WithBearer(scopes ...string) Option {
	return func(o *options) { o.bearer, o.routeScopes = true, append(o.routeScopes, scopes...) }
}

// WithDocs merges d, the entries of the routes a module serves itself, into the document OpenAPI makes (the handler is not changed).
func WithDocs(d Docs) Option { return func(o *options) { o.docs = append(o.docs, d) } }

// WithPage makes the handler serve h at pattern ("GET /_explorer"), beside the routes of the resources, and link it from the
// entry of the service under the relation rel ("service-doc"), or under none when rel is "". It is how what is not a resource, such as the explorer or the
// OpenAPI document, is added without the handler knowing it.
func WithPage(rel, pattern string, h http.HandlerFunc) Option {
	return func(o *options) {
		if o.pages == nil {
			o.pages = map[string]extra{}
		}
		o.pages[pattern] = extra{rel, h}
	}
}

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
