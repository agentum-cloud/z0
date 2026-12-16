// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// RevokeGrant: a revocation no end user acts in (the operator or the host calls it) is the MODULE's own delete of the
// grant, judged by the row of the app for $request.handler = identity, never by a person's rows. A refusal or a grant the rows hide is an error to
// the caller, logged: the grant and its tokens are still live and the caller must know.

// moduleLogBuf is a log sink the tests read while the app's goroutines may write to it.
type moduleLogBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *moduleLogBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *moduleLogBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// logInto makes the default logger write to a buffer until the test ends. The tests that use it do not run in parallel.
func logInto(t *testing.T) *moduleLogBuf {
	t.Helper()
	out := &moduleLogBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return out
}

// A deny row for the module (put in force after the start, ahead of its allow) makes RevokeGrant return an error that says the grant is still
// live, matches z0.ErrForbidden and is logged with the module; the grant, its tokens and the outbox stand. The person's own DELETE /oauth_grants is another
// path: the handler ends the grant for the person (the mark identity too, but the kind person, not the module's own), so a row that names the module
// by its kind does not meet it, and it still works.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARevokeGrantTheModuleIsRefusedForIsAnErrorAndTheGrantStaysLive(t *testing.T) {
	l := newLeaving(t)
	gid, access, refresh := l.grant(t, l.ann)
	// the deny names a field of the record: a version that denies the module's delete of every grant is refused at its activation (its Need)
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", `{"key":"no-module","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","ne":"person"},{"field":"client_id","eq":"`+l.client+`"}]},"then":{"effect":"deny"}}`, ownGrants, moduleEndsGrants))
	out := logInto(t)
	found, err := l.r.m.RevokeGrant(l.r.app.Context(context.Background()), l.ann, l.client)
	switch {
	case err == nil || found:
		t.Fatalf("a deny row for the module: found %v, err %v, want an error and not found", found, err)
	case !errors.Is(err, z0.ErrForbidden) && !errors.Is(err, z0.ErrNotFound): // a deny of the delete may hide the grant from the module (z0's own answer)
		t.Errorf("the error matches neither z0.ErrForbidden nor z0.ErrNotFound: %v", err)
	case !strings.Contains(err.Error(), "still live"):
		t.Errorf("the error does not say the grant is still live: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "identity") || !strings.Contains(got, "oauth_grant") {
		t.Errorf("the refusal is not logged with the module and the resource:\n%s", got)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`' AND revoked_at IS NULL AND deleted_at IS NULL`); n != 1 || l.live(t, gid) != 2 {
		t.Errorf("a refused revocation ended something: %d grants live, %d tokens", n, l.live(t, gid))
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 200 {
		t.Errorf("the access token of the refused revocation: %d, want 200", c)
	}
	if c, body := l.refresh(t, refresh); c != 200 {
		t.Errorf("the refresh token of the refused revocation: %d %v", c, body)
	}
	if n := l.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant' AND op = 'delete'`); n != 0 {
		t.Errorf("%d outbox rows of a delete after a refusal", n)
	}
	// the person's own path does not meet the module's row: ann ends her own grant
	if c := l.del(t, l.annTok, "/oauth_grants/"+gid); c != 204 || l.live(t, gid) != 0 {
		t.Errorf("DELETE /oauth_grants with a deny row for the module only: %d, %d tokens live", c, l.live(t, gid))
	}
}

// A row that hides the grant from the module is an error too (z0.ErrNotFound, never found false: that would read as "there was none to end"):
// the grant stays live and the refusal is logged.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARevokeGrantTheModuleCannotSeeIsAnErrorAndTheGrantStaysLive(t *testing.T) {
	l := newLeaving(t)
	gid, _, _ := l.grant(t, l.ann)
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", `{"key":"hide","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"client_id","eq":"`+l.client+`"}]},"then":{"effect":"deny"}}`, ownGrants, moduleEndsGrants))
	out := logInto(t)
	found, err := l.r.m.RevokeGrant(l.r.app.Context(context.Background()), l.ann, l.client)
	switch {
	case err == nil || found:
		t.Fatalf("a row that hides the grant from the module: found %v, err %v, want an error", found, err)
	case !errors.Is(err, z0.ErrNotFound) || !strings.Contains(err.Error(), "still live"):
		t.Errorf("the error: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "hide a grant from the module") {
		t.Errorf("the hidden grant is not logged:\n%s", got)
	}
	if l.live(t, gid) != 2 {
		t.Errorf("a revocation that could not see the grant ended its tokens: %d live", l.live(t, gid))
	}
}

// The rows of a person do not decide RevokeGrant: with rows that let no person read or end a grant, the module's row alone ends it, with the
// outbox row of the delete (no actor: the module's own write) and the tokens ended in the same commit. The person's own DELETE /oauth_grants is 404 with
// the same rows (a grant the person may not see is unknown to them): the two paths are not the same.
func TestARevokeGrantIsNotJudgedByThePersonsRows(t *testing.T) {
	t.Parallel()
	ev := &grantEvents{}
	l := newLeavingOn(t, []z0.Option{ev.option()})
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", `{"key":"no-person","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"deny"}}`, moduleEndsGrants))
	gid, access, refresh := l.grant(t, l.ann)
	other, _, _ := l.grant(t, l.bob)
	if c := l.del(t, l.bobTok, "/oauth_grants/"+other); c != 403 && c != 404 || l.live(t, other) != 2 {
		t.Fatalf("the person's own path with rows that refuse persons: %d, %d tokens live", c, l.live(t, other))
	}
	found, err := l.r.m.RevokeGrant(l.r.app.Context(context.Background()), l.ann, l.client)
	if err != nil || !found {
		t.Fatalf("RevokeGrant with rows that let no person act: found %v, err %v", found, err)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 401 || l.live(t, gid) != 0 {
		t.Errorf("the grant is ended and its tokens live: %d, %d live", c, l.live(t, gid))
	}
	if c, out := l.refresh(t, refresh); c != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the refresh token: %d %v", c, out)
	}
	if n := l.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant' AND op = 'delete' AND record_id = '`+gid+`' AND (actor IS NULL OR actor = '') AND handler = 'grants'`); n != 1 {
		t.Errorf("%d outbox rows of the module's delete (op delete, no actor), want 1", n)
	}
	if l.live(t, other) != 2 {
		t.Errorf("RevokeGrant ended the grant of another person: %d tokens live", l.live(t, other))
	}
}

// The row module-ends-grants is the module itself: no actor, and no visitor. The mark identity carried for a person of no known kind (an Actor
// with an empty Kind) or for the zero Principal (a visitor) does not end the grant of another person, and the module's own end still works.
func TestTheModuleRowEndsNoGrantForAMarkedUnknownOrVisitor(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	gid, _, _ := l.grant(t, l.bob)
	ctx := l.r.app.Context(context.Background())
	for name, p := range map[string]z0.Principal{"zero Principal": {}, "actor of an unknown kind": {Actor: l.ann}} {
		err := z0.Do(ctx, z0.AsHandlerFor(l.r.m.Self(), p), func(tx z0.Tx) error {
			_, e := tx.Delete("oauth_grant", gid)
			return e
		})
		if err == nil {
			t.Errorf("%s: AsHandlerFor(identity) ended the grant of another person", name)
		}
		if l.live(t, gid) != 2 {
			t.Fatalf("%s: the grant or its tokens are ended: %d live", name, l.live(t, gid))
		}
	}
	if found, err := l.r.m.RevokeGrant(ctx, l.bob, l.client); err != nil || !found || l.live(t, gid) != 0 {
		t.Errorf("the module's own end of a grant: found %v, err %v, %d tokens live", found, err, l.live(t, gid))
	}
}

// The start of the app refuses to run when no row of the table of oauth_grant admits the module, and names the module, the resource and the operation.
func TestAProviderAppWithNoRowForTheModuleDoesNotStart(t *testing.T) {
	t.Parallel()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	pool := identity.NewDB(t, nil)
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "http://localhost"},
		identity.WithScopes("notes:read", "notes:write"), identity.WithKeyEncryptionKey(kek))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := identity.NewApp(m.Resources(), m.Plugin(), z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()),
		z0.WithSeed([]byte(identity.ShippedSeed(m, nil, map[string][]func([]identity.Row) []identity.Row{"oauth_grant": {identity.Drop("module-ends-grants", "module-ends-cut-grants")}}))))
	if err == nil {
		app.Close()
		t.Fatal("the app started with no row for the module")
	}
	for _, want := range []string{`the handler "identity" has no row`, "oauth_grant", "delete"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the start error does not name %q: %v", want, err)
		}
	}
}
