// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// App is the service of a set of schemas: the API, /openapi.json, the explorer and /mcp (unless [WithoutMCP]) behind one
// [http.Handler]. [Run] makes one and listens; an application that has its own server, router or authentication makes one with
// [New] and mounts it. Call [App.Close] when done.
type App struct {
	h          http.Handler
	closeStore func()
	stopPurge  context.CancelFunc
	stopOutbox func()
	purged     chan struct{}
	closed     sync.Once
	timeout    time.Duration // the deadline of the context of a request
}

// New validates the schemas, opens the store and returns the service. The schemas are the generated list (schema.All), or the
// types by hand. The store is the one [WithPool] or [InMemory] names, else the one the environment names: DATABASE_URL, or
// Z0_STORE=memory. New checks a database against the declarations, as Run does at start, and listens on nothing.
//
// A request has no actor unless a handler before the App gives its context one with [WithActor]; the actor fills created_by and
// updated_by, and owns the Idempotency-Keys of its requests. There is no authentication in z0 itself, so whoever reaches the App can
// read and delete every record. A request has 30 seconds to be answered: that is the deadline of its context, so a statement that runs
// longer is cancelled on the server. Every request must carry a Host that is an IP address, localhost or a name of Z0_ALLOWED_HOSTS (a
// comma list; the public name of a deployment behind a proxy goes there), else it is refused with 403 invalid_host.
func New(schemas []Interface, opts ...Option) (*App, error) {
	rs, err := resources(schemas)
	if err != nil {
		return nil, err
	}
	return newApp(context.Background(), rs, os.Getenv, os.Stderr, newConfig(opts))
}

// publicMark is in the context of a request to a WithPublic path while it runs through the middleware functions.
type publicMark struct{}

func newApp(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (*App, error) {
	hosts, err := allowedHosts(getenv("Z0_ALLOWED_HOSTS"))
	if err != nil {
		return nil, wrongSetup(err)
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return nil, err
	}
	api, err := newHandler(rs, store, c)
	if err != nil {
		closeStore()
		return nil, err
	}
	h := api
	if len(c.public) > 0 { // only a request marked below reaches a public handler, whatever path a middleware sets
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Context().Value(publicMark{}) == nil {
				api.ServeHTTP(w, r)
			} else if ph, ok := c.public[r.URL.Path]; ok { // the mark is cleared, and the actor a middleware set, and the token it added
				ph.ServeHTTP(w, stripped(r, model.WithActor(context.WithValue(r.Context(), publicMark{}, nil), model.Actor{})))
			} else {
				http.NotFound(w, r)
			}
		})
	}
	for i := len(c.mw) - 1; i >= 0; i-- {
		h = c.mw[i](h)
	}
	mw := h
	if c.auth != nil {
		a := *c.auth
		a.anon = c.anon
		h = authenticate(h, a, !c.noMCP)
		warnNoPolicy(rs, stderr)
	}
	if len(c.public) > 0 { // outside authenticate: exact path, no token, no actor, like /healthz; inside the one middleware chain
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := c.public[r.URL.Path]; ok {
				mw.ServeHTTP(w, stripped(r, context.WithValue(r.Context(), publicMark{}, true)))
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	pctx, stop := context.WithCancel(context.Background())
	a := &App{timeout: requestTimeout, h: rest.RequestID(rest.Guard(h, hosts), c.requestID), closeStore: closeStore, stopPurge: stop, purged: make(chan struct{})}
	a.stopOutbox = startOutbox(store, api, c)
	go func() { defer close(a.purged); purgeKeys(pctx, store, purgeEvery, stderr) }()
	return a, nil
}

// plainHost says h is made of ASCII letters, digits, - _ and . only (_ because a Docker or Compose service name has one): a host name as the Host header spells it (an IP address is allowed
// without being listed).
func plainHost(h string) bool {
	return strings.Trim(h, "abcdefghijklmnopqrstuvwxyz0123456789-_.") == ""
}

// allowedHosts splits the comma list of Z0_ALLOWED_HOSTS: trimmed, lower case, empty entries dropped. A name is exact, not a pattern: an
// entry that is not made of letters, digits, - _ and . (a wildcard, a port, a URL) is refused, so a list that looked like a pattern never silently allows less.
func allowedHosts(list string) ([]string, error) {
	var hosts []string
	for _, h := range strings.Split(list, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h == "" {
			continue
		} else if !plainHost(h) {
			return nil, fmt.Errorf("Z0_ALLOWED_HOSTS entry %q: a name is exact, only letters, digits, - _ and . (list api.example.com, not *.example.com, api.example.com:8443 or a URL)", h)
		}
		hosts = append(hosts, h)
	}
	return hosts, nil
}

// ServeHTTP serves every path of the service. A request whose Host is not an IP address, localhost or a name of Z0_ALLOWED_HOSTS (the
// public name of a deployment behind a proxy) is refused with 403 invalid_host (a page of another site can make a browser reach this
// address under its own name), and so is a cross-origin write of a browser (403 invalid_origin).
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()
	a.h.ServeHTTP(w, r.WithContext(ctx))
}

// Close stops what New started, the purge of old Idempotency-Keys and the delivery of a [WithHandler] handler, and closes the
// connection pool New opened; a pool given by [WithPool] stays open. It waits for the purge to stop and for the handler in flight (up
// to 30 seconds, then the message stays claimed until its lease ends), and may be called twice.
func (a *App) Close() {
	a.closed.Do(func() {
		a.stopPurge()
		<-a.purged
		a.stopOutbox()
		a.closeStore()
	})
}

// WithActor returns a context that names who is acting. A handler in front of the [App] that has authenticated the request calls
// it, and passes the request on with the new context. An id that is not valid text (a NUL byte, invalid UTF-8) is refused with
// 400 invalid_header before any rule runs; the id is never changed.
func WithActor(ctx context.Context, id string) context.Context {
	return model.WithActor(ctx, model.Actor{ID: id})
}

// WithPool makes the App use pool, which the caller opened and closes; [App.Close] leaves it open. It cannot be used with
// [InMemory] or Z0_STORE. A pool you build lacks the cancel-request watcher z0 sets on its own pool, so a cancelled request closes
// its connection instead of keeping it.
func WithPool(pool *pgxpool.Pool) Option { return func(c *config) { c.pool = pool } }

// InMemory makes the App keep its records in memory, lost at exit: for tests and trials. It cannot be used with [WithPool].
func InMemory() Option { return func(c *config) { c.memory = true } }
