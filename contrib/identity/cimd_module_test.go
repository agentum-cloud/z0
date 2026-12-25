// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// A changed client document ends the consents given to the old one as the MODULE: the engine deletes each grant (the Hook, the rows of oauth_grant
// for $request.handler = identity, the outbox row of the delete) in the transaction that stores the new document and revokes the tokens of the
// client.

// countRows runs a query that selects one count.
func countRows(t *testing.T, pool *pgxpool.Pool, q string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// logSink is a log sink the tests read while the app's goroutines may write to it.
type logSink struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logSink) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// logInto makes the default logger write to a sink until the test ends: the tests that use it do not run in parallel.
func logInto(t *testing.T) *logSink {
	t.Helper()
	out := &logSink{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return out
}

// withHandler is the Option of z0.WithPlugin of a plugin that is h alone, for a test that has no use for the Handler it returns.
func withHandler(h z0.Handler) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: h.Name, Handler: h})
	return o
}

// heard is the handler name of the resources that selects every write (the tag heard): an outbox row is made for each. The one double of a
// handler that hears writes.
func heard(name string, resources ...string) z0.Option {
	return withHandler(z0.Handler{Name: name, Resources: resources,
		Func:  func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(context.Context, z0.Request) []string { return []string{"heard"} }})
}

// grantsHeard is heard of oauth_grant.
func grantsHeard() z0.Option { return heard("grants", "oauth_grant") }

// grantRows is the seed of a provider's app on the shipped tables whose consent rows of oauth_grant are the given ones, in place of the shipped
// consent (a person's): ownConsent.
func grantRows(first ...string) string {
	return ShippedSeed(nil, nil, map[string][]func([]Row) []Row{"oauth_grant": ownConsent(first...)})
}

// ownConsent is the edit of the shipped table of oauth_grant whose consent rows are the test's own, in place of the shipped one.
func ownConsent(rows ...string) []func([]Row) []Row {
	return []func([]Row) []Row{Drop("identity-writes-grant"), Before(rows...)}
}

// changedDoc makes a consent to a document client under seed, then changes the document and ends its freshness: the next /authorize fetches it.
func changedDoc(t *testing.T, first ...func(clientID string) string) (r *docRig, access string) {
	t.Helper()
	r, _ = newDocRig(t, true, func(id string) z0.Option {
		var rows []string
		for _, f := range first {
			rows = append(rows, f(id))
		}
		return z0.WithSeed([]byte(grantRows(append(rows, personCreates, personPatches)...))) // the consent of the first step is the person's
	}, func(string) z0.Option { return grantsHeard() })
	signed(t, r.m, "ann@example.com", goodPassword, true)
	access = issued(t, r.m, r.client(), "ann@example.com")["access_token"].(string)
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"scope": "notes:write"}), 200, "")
	return r, access
}

func TestAChangedDocumentLeavesTheOutboxRowOfEachDelete(t *testing.T) {
	t.Parallel()
	r, access := changedDoc(t)
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= 500 {
		t.Fatalf("the changed document: %d %s", w.Code, w.Body)
	}
	if _, err := r.m.Verify(context.Background(), access); err == nil {
		t.Error("the token of the old consent still verifies")
	}
	rows := `SELECT count(*) FROM z0_outbox o JOIN oauth_grants g ON g.id = o.record_id WHERE o.resource = 'oauth_grant' AND o.op = 'delete' AND o.handler = 'grants'
		AND (o.actor IS NULL OR o.actor = '') AND g.client_id = $1 AND g.revoked_at IS NOT NULL AND g.deleted_at IS NOT NULL`
	if n := countRows(t, r.pool, rows, r.id); n != 1 {
		t.Errorf("%d outbox rows of the delete (op delete, no actor: the module's own write), want 1", n)
	}
}

// A deny row for the module refuses the revocation loudly: the document is not stored as changed, the grant and its tokens stand, nothing is left
// in the outbox, and the refusal is logged with the module.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAChangedDocumentTheModuleMayNotEndFailsLoudlyAndEndsNothing(t *testing.T) {
	// the row names the client: the start's own probe of the module's row (a record with no client) is not refused, a delete of this client's grant is
	r, access := changedDoc(t, func(id string) string {
		return `{"key":"no-module","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"client_id","eq":"` + id + `"}]},"then":{"effect":"deny"}}`
	})
	out := logInto(t)
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusServiceUnavailable {
		t.Errorf("a refused revocation answered %d, want 503", w.Code)
	}
	if _, err := r.m.Verify(context.Background(), access); err != nil {
		t.Errorf("the token of the consent after a refused revocation: %v", err)
	}
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", r.id); n != 1 {
		t.Errorf("%d live grants, want the one that was refused", n)
	}
	if n := countRows(t, r.pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant' AND op = 'delete'`); n != 0 {
		t.Errorf("%d outbox rows of a delete after a refusal", n)
	}
	if got := out.String(); !strings.Contains(got, "identity") || !strings.Contains(got, "oauth_grant") {
		t.Errorf("the refusal is not logged with the module and the resource:\n%s", got)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND scopes LIKE '%notes:write%' AND scopes NOT LIKE '%notes:read%'", r.id); n != 0 {
		t.Error("the changed document was stored although its revocation was refused")
	}
}

// A client with more grants than the thousand writes of a Do (18.7: the set delete has no cap) is ended in ONE transaction: every grant, one outbox
// row each, and the changed document is stored with them.
//
//testhygiene:serial writes of more than a thousand grants; under the load of the parallel tests it ended in SQLSTATE 40001 (a 503)
func TestAChangedDocumentEndsMoreGrantsThanOneTransactionMay(t *testing.T) {
	r, _ := changedDoc(t)
	const bulk = 1001 // past the thousand writes of a Do
	exec(t, r.pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		SELECT gen_random_uuid(), 1, now(), now(), (SELECT id FROM users LIMIT 1), $1, 'notes:read', 'https://api.example.com/' || n, 'person' FROM generate_series(1, $2) n`, r.id, bulk)
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= 500 {
		t.Fatalf("the changed document: %d %s", w.Code, w.Body)
	}
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", r.id); n != 0 {
		t.Errorf("%d live grants after the change", n)
	}
	if n := countRows(t, r.pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant' AND op = 'delete' AND handler = 'grants'`); n != bulk+1 {
		t.Errorf("%d outbox rows of a delete, want %d (the consent and the bulk)", n, bulk+1)
	}
	if n := countRows(t, r.pool, `SELECT count(DISTINCT request_id) FROM z0_outbox WHERE resource = 'oauth_grant' AND op = 'delete' AND handler = 'grants'`); n != 1 {
		t.Errorf("the grants were ended by %d requests, want one transaction", n)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND scopes = 'notes:write'", r.id); n != 1 {
		t.Error("the changed document was not stored")
	}
}
