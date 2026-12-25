// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"

	"github.com/agentum-cloud/z0/internal/approval"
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
	outside   Outside   // WithOutside: the runner of the /batch items of the overrides that write outside a SERIALIZABLE transaction
	outsideOf map[string]bool
	// outsideRead is WithOutsideRead's: the read of the outbox row the create of an approval_request names
	outsideRead approval.Outside
}

// WithOutsideRead makes the create of an approval_request (its route, an MCP run through it, a /batch item) read the outbox row the request
// names by read, before the create's transaction opens (approval.Prefetch): no transaction waits on a second connection of the pool, and
// none that is SERIALIZABLE reads z0_outbox.
// Law: OverridePaths.outbox_right_revision
func WithOutsideRead(read approval.Outside) Option {
	return func(o *options) { o.outsideRead = read }
}

// OutsideItem is one /batch item of an override that writes outside the batch's SERIALIZABLE transaction: its row (operationId), the record
// and the approval_request it cites ("" for none), and the version its if_match (the If-Match of its route) names: 0 for none, -1 for a
// validator z0 did not issue or an empty header, which matches no version.
type OutsideItem struct {
	Row, ID, Cites string
	IfMatch        int64
}

// IfMatch is the version the If-Match header of req names, as a write's route reads it: 0 when there is none, or it is * (an outbox action
// takes the header when it is sent, so * is no condition: RFC 9110 13.1.1 makes it true for a row that exists, and the read answers 404 for
// one that does not), -1 for a validator z0 did not issue (weak, or not a version) and for a header with no member (empty: a list that no
// row's tag is in, so the condition is false), which match no version. ok is false when the header cannot be used (several, a list, or not
// quoted): the problem is answered. It never answers 428.
func IfMatch(w http.ResponseWriter, req *http.Request) (version int64, ok bool) {
	v := req.Header.Values("If-Match")
	switch {
	case len(v) == 0, len(v) == 1 && strings.TrimSpace(v[0]) == "*":
		return 0, true
	case strings.Trim(strings.Join(v, ","), ", \t") == "": // the elements of a list may be empty (RFC 9110 5.6.1.2)
		return -1, true
	}
	return ifMatch(w, req)
}

// Outside runs every item of a /batch whose rows are all overrides that write outside a SERIALIZABLE transaction (core's outbox actions, at
// READ COMMITTED), together: each item asked of its own row and judged, then every citation bound, then the statements, as the runner's own
// transactions make them (dry: the last one rolled back). It answers nil, or the error of the item at the index failed (a *model.Refusal, a
// *model.Answer, model.ErrApprovalRefused, or the server's own).
type Outside func(ctx context.Context, items []OutsideItem, dry bool) (failed int, err error)

// WithOutside makes /batch run the items of the rows ids (overrides, WithOverride) with run, never inside its SERIALIZABLE transaction: a
// batch of such items only is run, and a batch that mixes one with any other item is refused (400) before anything runs.
// Law: OverridePaths.batch_one_isolation
func WithOutside(run Outside, ids ...string) Option {
	return func(o *options) {
		o.outside = run
		if o.outsideOf == nil {
			o.outsideOf = map[string]bool{}
		}
		for _, id := range ids {
			o.outsideOf[id] = true
		}
	}
}

type overrides map[string]override

// describe is the OpenAPI operation of the row id: the module's own when it serves the row (under the row's id, with a copy of its
// responses, to which the bearer scheme adds its 401, and with what the row says of every request: its headers and its high impact), else spec.
func (m overrides) describe(id string, spec obj) obj {
	ov, ok := m[id]
	if !ok {
		return spec
	}
	out := maps.Clone(ov.doc)
	out["operationId"] = id
	responses, _ := out["responses"].(obj)
	answers := obj{}
	maps.Copy(answers, responses)
	out["responses"] = answers
	if _, has := out["parameters"]; !has { // the headers of the row (If-Match and its two refusals, Approval-Request), unless the module says them itself
		out["parameters"] = spec["parameters"]
		for _, status := range []string{"412", "428"} {
			if r, ok := spec["responses"].(obj)[status]; ok {
				answers[status] = r
			}
		}
	}
	if hi, ok := spec["x-z0-high-impact"]; ok {
		out["x-z0-high-impact"] = hi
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
// under the checks of overridden (no Idempotency-Key, the token's scope for this row alone, the row's own operation marked, the citation of an
// approval_request carried to its first Do) and then does the rest, through z0.Do, so the rows of the table judge what it writes. The row's
// own run is not used; its If-Match and its body are h's. Every path reaches h through those checks: the route, and MCP's run, which runs the
// route in process through the control a document offers on the row's scope alone (offered). The row is an action marked Served (Handler refuses one
// without the other): it says what h reads and that it takes no key. /batch refuses the row (400), unless WithOutside
// names it: h may commit a refusal of its own, which a batch would roll back. An id that is no row of the service is ignored here: the root
// package's start check refuses it.
// Law: OverridePaths.mcp_as_rest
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
