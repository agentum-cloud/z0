// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// A client's delete is the engine's: the edge oauth_client of the grant is a cascade, so the delete ends EVERY live grant of the client as an inner write
// (the rows of oauth_grant judge it, the outbox row of each is left, the trigger revokes its tokens), all in the one transaction of the delete.

// deleteClientAsModule deletes the client with this client_id through the engine, as the module (the row of the app for $request.handler = identity).
func deleteClientAsModule(t *testing.T, m *Module, clientID string) error {
	t.Helper()
	var id string
	if err := m.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL`, clientID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error {
		_, err := tx.Delete("oauth_client", id)
		return err
	})
}

// personDeletesClients is the row of oauth_client that lets a person delete a client; the grants of it end only as the rows of oauth_grant let that person.
const personDeletesClients = `{"key":"person-deletes-clients","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

// personReadsClients lets a person read a client: a refusal of the Hook of a delete is told (a 422 with its text) to a person who may get the client, and is
// the answer of a missing record to one who may not.
const personReadsClients = `{"key":"person-reads-clients","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

// personEndsAnyGrant is the row of oauth_grant that lets a person end any grant: the row a person who deletes a client needs (the grants of the
// client are theirs to end: `Outer` is no atom of a row).
const personEndsAnyGrant = `{"key":"person-ends-any-grant","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

// deleteClientAsPerson deletes the client through the engine as the person (a call of the API takes the same path).
func deleteClientAsPerson(t *testing.T, m *Module, uid, clientID string) error {
	t.Helper()
	var id string
	if err := m.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL`, clientID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return z0.Do(appCtx(m), z0.As(z0.Principal{Actor: uid, Kind: z0.KindPerson}), func(tx z0.Tx) error {
		_, err := tx.Delete("oauth_client", id)
		return err
	})
}

// clientsHeard is a handler of oauth_client that selects every write: an outbox row is made for each.
func clientsHeard() z0.Option {
	return withHandler(z0.Handler{Name: "clients", Resources: []string{"oauth_client"},
		Func:  func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(context.Context, z0.Request) []string { return []string{"heard"} }})

}

// deleteRig is a provider with ann and bob, each with a consent to one client (and tokens of it), and an app whose rows of oauth_grant are rows (ahead of
// the persons' consents, the persons' own deletes and the module's) and that hears every write of a grant.
func deleteRig(t *testing.T, rows ...string) (m *Module, pool *pgxpool.Pool, c cfx, ann string) {
	t.Helper()
	m, pool, _ = pm(t)
	ann = signed(t, m, "ann@example.com", goodPassword, true)
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	for i := range rows {
		rows[i] = strings.ReplaceAll(rows[i], "BOB", bob) // a row names bob's id as BOB
	}
	seed := strings.Replace(grantRows(append(rows, personCreates, personPatches)...), moduleClientRow, moduleClientRow+","+personDeletesClients+","+personReadsClients, 1)
	servedWith(m, z0.WithSeed([]byte(seed)), grantsHeard())
	c = newClient(t, pool, nil)
	issued(t, m, c, "ann@example.com")
	issued(t, m, c, "bob@example.com")
	return m, pool, c, ann
}

const clientLiveGrants = "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL"

func deleteOutbox(t *testing.T, pool *pgxpool.Pool, clientID string) int {
	t.Helper()
	return countRows(t, pool, `SELECT count(*) FROM z0_outbox o JOIN oauth_grants g ON g.id = o.record_id WHERE o.resource = 'oauth_grant' AND o.op = 'delete' AND o.handler = 'grants' AND g.client_id = $1`, clientID)
}

func TestAClientDeleteEndsEachLiveGrantWithAnOutboxRow(t *testing.T) {
	t.Parallel()
	m, pool, c, _ := deleteRig(t)
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 2 {
		t.Fatalf("%d live grants before, want 2", n)
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n == 0 {
		t.Fatal("no live token before")
	}
	if err := deleteClientAsModule(t, m, c.id); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 0 {
		t.Errorf("%d grants of a deleted client are live", n)
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND deleted_at IS NOT NULL", c.id); n != 2 {
		t.Errorf("%d grants ended by the engine's delete, want 2", n)
	}
	if n := deleteOutbox(t, pool, c.id); n != 2 {
		t.Errorf("%d outbox rows of the grants' deletes, want 2 (one each)", n)
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n != 0 {
		t.Errorf("%d tokens of a deleted client are live", n)
	}
	// a restore is refused and brings nothing back
	var id string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1`, c.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error { _, err := tx.Restore("oauth_client", id); return err }); err == nil {
		t.Error("a deleted client was restored")
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 0 {
		t.Errorf("a restore brought %d grants back", n)
	}
}

// A row of the app that refuses the delete of one grant fails the client's delete, loudly, and leaves the client, every grant and every token as they were.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAClientDeleteAGrantRowRefusesFailsLoudly(t *testing.T) {
	m, pool, c, _ := deleteRig(t, `{"key":"keep-bobs","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"actor_id","eq":"BOB"}]},"then":{"effect":"deny"}}`)
	live := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id)
	out := logInto(t)
	err := deleteClientAsModule(t, m, c.id)
	if err == nil || !strings.Contains(err.Error(), "still names this one in oauth_client_id") { // a child the rows refuse makes the delete of its parent 409 referenced (a cascade child is judged by its own rows)
		t.Fatalf("the delete: %v, want a refusal that says a live grant still names the client", err)
	}
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", c.id); n != 1 {
		t.Errorf("the client is gone (%d live rows)", n)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 2 {
		t.Errorf("%d live grants after the refusal, want 2", n)
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n != live {
		t.Errorf("%d live tokens after the refusal, want %d", n, live)
	}
	if n := deleteOutbox(t, pool, c.id); n != 0 {
		t.Errorf("%d outbox rows of a refused delete", n)
	}
	_ = out
}

// A PERSON who deletes a client needs the rows that let them end every grant of it: a row of oauth_grant for their own grants only fails the delete,
// loudly, and the client, its grants and its tokens stay as they were; with a row that lets them end any grant the delete ends them all.
func TestAPersonsClientDeleteNeedsARowThatEndsEveryGrant(t *testing.T) {
	t.Parallel()
	m, pool, c, ann := deleteRig(t) // own-delete: a person ends their own grants only (bob's is another's)
	live := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id)
	err := deleteClientAsPerson(t, m, ann, c.id)
	if err == nil {
		t.Fatal("a person's delete of a client ended the grant of another person")
	}
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", c.id); n != 1 {
		t.Errorf("the client is gone (%d live rows)", n)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 2 {
		t.Errorf("%d live grants after the refusal, want 2", n)
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n != live {
		t.Errorf("%d live tokens after the refusal, want %d", n, live)
	}
	if n := deleteOutbox(t, pool, c.id); n != 0 {
		t.Errorf("%d outbox rows of a refused delete", n)
	}

	m, pool, c, ann = deleteRig(t, personEndsAnyGrant)
	if err := deleteClientAsPerson(t, m, ann, c.id); err != nil {
		t.Fatalf("with the row: %v", err)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 0 {
		t.Errorf("%d grants stay live", n)
	}
	if n := deleteOutbox(t, pool, c.id); n != 2 {
		t.Errorf("%d outbox rows, want 2", n)
	}
}

// A row that hides a grant from reads (the Hook of the delete lists raw, so no row of the app hides one from the list) does not keep it live.
func TestAReadRowThatHidesAGrantDoesNotKeepItLiveWhenItsClientIsDeleted(t *testing.T) {
	t.Parallel()
	m, pool, c, _ := deleteRig(t, `{"key":"hide-reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"deny"}}`)
	if err := deleteClientAsModule(t, m, c.id); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 0 {
		t.Errorf("%d grants stay live behind a row that hides them", n)
	}
	if n := deleteOutbox(t, pool, c.id); n != 2 {
		t.Errorf("%d outbox rows, want 2", n)
	}
}

// manyGrants makes n live grants of the client by SQL, each of its own audience and naming the client's row (the edge a delete of the client follows).
func manyGrants(t *testing.T, pool *pgxpool.Pool, actor, clientID string, n int) {
	t.Helper()
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind, oauth_client_id)
		SELECT gen_random_uuid(), 1, now() + g * interval '1 millisecond', now(), $1, $2, 'notes:read', 'https://a.example.com/' || g, 'person', (SELECT id FROM oauth_clients WHERE client_id = $2) FROM generate_series(1, $3) g`, actor, clientID, n)
}

// More than one page of grants (200) is all listed: every one ends.
//
//testhygiene:serial one write of 450 grants; under the load of the parallel tests it ended in SQLSTATE 40001 ("too many concurrent writes")
func TestAClientDeleteEndsMoreGrantsThanOnePageHolds(t *testing.T) {
	m, pool, c, ann := deleteRig(t)
	manyGrants(t, pool, ann, c.id, 450)
	if err := deleteClientAsModule(t, m, c.id); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 0 {
		t.Errorf("%d grants stay live", n)
	}
	if n := deleteOutbox(t, pool, c.id); n != 452 {
		t.Errorf("%d outbox rows, want 452", n)
	}
}

// With more live grants than one delete ends (the writes a chain may queue) the delete is refused, before anything is written, and says to end the
// grants first through the API (a person's /batch of their deletes: endGrantsInBatches makes them, a hundred a request); the delete that follows
// succeeds. There is no method of the module for it any more.
//
//testhygiene:serial writes of 1202 grants; under the load of the parallel tests it ended in SQLSTATE 40001 ("too many concurrent writes")
func TestAClientWithMoreGrantsThanOneDeleteEndsIsRefusedUntilTheyAreEnded(t *testing.T) {
	m, pool, c, ann := deleteRig(t, personEndsAnyGrant)
	manyGrants(t, pool, ann, c.id, 1200)
	err := deleteClientAsPerson(t, m, ann, c.id)                           // a person is told the reason; a module is given the answer of a missing record
	if err == nil || !strings.Contains(err.Error(), "delete them first") { // core's 409 referenced: more live grants than one delete holds
		t.Fatalf("the delete: %v, want core's referenced error that says to delete them first", err)
	}
	err = deleteClientAsModule(t, m, c.id)
	if err == nil {
		t.Fatal("the module's delete of a client with 1202 grants succeeded")
	}
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", c.id); n != 1 {
		t.Errorf("the client is gone (%d live rows)", n)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 1202 {
		t.Errorf("%d live grants after the refusal, want 1202", n)
	}
	if n := endGrantsInBatches(t, m, ann, c.id); n != 13 { // 1202 grants, a hundred a request
		t.Errorf("%d requests of grant deletes, want 13", n)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 0 {
		t.Errorf("%d live grants after the batches", n)
	}
	if n := deleteOutbox(t, pool, c.id); n != 1202 {
		t.Errorf("%d outbox rows of the grants' deletes, want 1202", n)
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n != 0 {
		t.Errorf("%d tokens live after the batches", n)
	}
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", c.id); n != 1 {
		t.Errorf("the batches deleted the client (%d live rows)", n)
	}
	if err := deleteClientAsPerson(t, m, ann, c.id); err != nil {
		t.Errorf("the delete after the grants ended: %v", err)
	}
}

// The cap is exact: the delete of the client is one of the writes a chain may queue, so a client with 999 live grants is ended by its delete, and one
// with 1000 (the cap) or 1001 is refused with core's referenced error (delete them first, a POST /batch counting as one request). The rig makes two grants already.
func TestAClientWithExactlyTheCapOfGrantsIsRefusedWithTheReferencedError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		more, live int
		refused    bool
	}{{997, 999, false}, {998, 1000, true}, {999, 1001, true}} {
		t.Run(fmt.Sprint(tc.live), func(t *testing.T) {
			t.Parallel()
			m, pool, c, ann := deleteRig(t, personEndsAnyGrant)
			manyGrants(t, pool, ann, c.id, tc.more)
			err := deleteClientAsPerson(t, m, ann, c.id)
			switch {
			case !tc.refused && err != nil:
				t.Fatalf("%d live grants: %v", tc.live, err)
			case tc.refused && (err == nil || !strings.Contains(err.Error(), "delete them first")):
				t.Fatalf("%d live grants: %v, want core's referenced error", tc.live, err)
			}
			want := tc.live
			if !tc.refused {
				want = 0
			}
			if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != want {
				t.Errorf("%d live grants after the delete, want %d", n, want)
			}
		})
	}
}

// endGrantsInBatches ends the live grants of the client as the advice of the 409 says: a person's POST /batch of their deletes, a hundred operations a
// request (the most a batch holds), each request one transaction of the engine as that person, under the rows that let them end any grant. It is the
// engine's own path of a batch (the rows judge every delete, the Hook and the outbox row of each are made); the rig has no token to send it over HTTP.
func endGrantsInBatches(t *testing.T, m *Module, uid, clientID string) (requests int) {
	t.Helper()
	for {
		rows, err := m.pool.Query(context.Background(), `SELECT id::text FROM oauth_grants WHERE client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL ORDER BY created_at, id LIMIT 100`, clientID)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if len(ids) == 0 {
			return requests
		}
		if err := z0.Do(appCtx(m), z0.As(z0.Principal{Actor: uid, Kind: z0.KindPerson}), func(tx z0.Tx) error {
			for _, id := range ids {
				if _, err := tx.Delete("oauth_grant", id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("request %d of the batches: %v", requests+1, err)
		}
		requests++
	}
}

// pausing is the module's spy that holds the first write of a consent, inside its transaction, until the test lets it go.
type pausing struct {
	reached, release chan struct{}
	once             sync.Once
}

func (p *pausing) heard(z0.Request, z0.Principal) {
	p.once.Do(func() {
		close(p.reached)
		<-p.release
	})
}

// A consent that reads the client and then waits while the client is deleted, in two SERIALIZABLE transactions: one of them aborts, the consent runs
// again, finds the client gone and writes nothing: no live grant of a deleted client is left.
func TestAConsentRacingTheDeleteOfItsClientLeavesNoLiveGrant(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	servedWith(m, z0.WithSeed([]byte(grantRows(personCreates, personPatches))), grantsHeard())
	c := newClient(t, pool, nil)
	a := browse(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal), nil)
	if w = a.login(reqID(w), "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("the login: %d", w.Code)
	}
	bs := a.bs()
	cl, ok, err := m.client(t.Context(), pool, c.id)
	if err != nil || !ok {
		t.Fatalf("the client: %v %v", ok, err)
	}
	p := &pausing{reached: make(chan struct{}), release: make(chan struct{})}
	m.Spy(p.heard)
	done := make(chan error, 1)
	go func() { done <- m.writeGrant(appCtx(m), bs, cl, []string{"notes:read"}, []string{apiRes}) }()
	select {
	case <-p.reached:
	case <-time.After(20 * time.Second):
		t.Fatal("the consent never asked")
	}
	if err := deleteClientAsModule(t, m, c.id); err != nil { // commits while the consent holds its snapshot
		t.Fatal(err)
	}
	close(p.release)
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the consent never ended")
	}
	if !errors.Is(err, errNotAllowed) {
		t.Errorf("the consent of a deleted client: %v, want errNotAllowed", err)
	}
	if n := countWhere(t, pool, "oauth_grants", clientLiveGrants, c.id); n != 0 {
		t.Errorf("%d live grants of a deleted client", n)
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1", c.id); n != 0 {
		t.Errorf("%d grants written for a deleted client", n)
	}
}

// A registration, an eviction that makes room for one, and Prune are the engine's writes: each leaves the outbox row of its create or delete.
func TestARegistrationAnEvictionAndPruneLeaveOutboxRows(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	servedWith(m, z0.WithSeed([]byte(grantSeed)), clientsHeard())
	m.reg.dcrMax.Default = 2
	rows := func(op string) int {
		return countRows(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_client' AND op = $1 AND handler = 'clients'`, op)
	}
	first := dynamicClient(t, m, "First", cb)
	dynamicClient(t, m, "Second", cb)
	if n := rows("create"); n != 2 {
		t.Errorf("%d outbox rows of the registrations, want 2", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_client' AND op = 'create' AND (actor IS NULL OR actor = '')`); n != 2 {
		t.Errorf("%d of them with no actor, want 2 (a visitor registered)", n)
	}
	exec(t, pool, `UPDATE oauth_clients SET created_at = now() - interval '2 days' WHERE client_id = $1`, first.id)
	dynamicClient(t, m, "Third", cb) // at the limit: the oldest unused (First) goes
	if n := rows("create"); n != 3 {
		t.Errorf("%d outbox rows of the registrations, want 3", n)
	}
	if n := rows("delete"); n != 1 {
		t.Errorf("%d outbox rows of the eviction, want 1", n)
	}
	exec(t, pool, `UPDATE oauth_clients SET created_at = now() - interval '30 days' WHERE source = 'dynamic' AND deleted_at IS NULL`)
	if n, err := m.Prune(appCtx(m)); err != nil || n < 2 {
		t.Fatalf("Prune: %d %v", n, err)
	}
	if n := rows("delete"); n != 3 {
		t.Errorf("%d outbox rows of the deletes after Prune, want 3", n)
	}
	if n := countWhere(t, pool, "oauth_clients", "source = 'dynamic' AND deleted_at IS NULL"); n != 0 {
		t.Errorf("%d registered clients live after Prune", n)
	}
}

// A registered client whose grants were revoked and not deleted (a release before the engine ended them) is pruned too, and the Hook of its delete
// ends those grants: Prune takes as many clients a Do as the writes of their grants allow, so three clients with 400 such grants each (1203 writes) are
// all deleted, not refused for ever on the same batch.
func TestPruneDeletesClientsWhoseGrantsAreRevokedInBatchesThatFitTheCap(t *testing.T) {
	t.Parallel()
	m, pool, c, ann := deleteRig(t)
	var ids []string
	for range 3 {
		x := newClient(t, pool, nil)
		manyGrants(t, pool, ann, x.id, 400)
		exec(t, pool, `UPDATE oauth_grants SET revoked_at = now() WHERE client_id = $1`, x.id)
		exec(t, pool, `UPDATE oauth_clients SET source = 'dynamic', created_at = now() - interval '30 days' WHERE client_id = $1`, x.id)
		ids = append(ids, x.id)
	}
	if n, err := m.Prune(appCtx(m)); err != nil || n != 3 {
		t.Fatalf("Prune: %d %v, want 3 clients and no error", n, err)
	}
	for _, id := range ids {
		if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", id); n != 0 {
			t.Errorf("client %s still live", id)
		}
		if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND deleted_at IS NULL", id); n != 0 {
			t.Errorf("%d grants of client %s left undeleted", n, id)
		}
	}
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", c.id); n != 1 {
		t.Errorf("Prune deleted the client that holds live grants")
	}
}

// A row of the app that refuses the module's delete of a client makes the eviction fail loudly (the registration that wanted room is undone, the
// client that was to go stays) and makes Prune return the error, the clients staying.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARowThatRefusesTheModulesDeleteOfAClientFailsTheEvictionAndPrune(t *testing.T) {
	m, pool, _ := pm(t)
	refuse := `{"key":"keep","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"name","eq":"Protected"}]},"then":{"effect":"deny"}}`
	servedWith(m, z0.WithSeed([]byte("["+grantEntry+","+signingEntry(moduleKeysActions)+","+clientEntry(refuse, moduleClientRow, openRegistrationRow)+","+keyEntry(moduleKeyRow)+"]")))
	m.reg.dcrMax.Default = 1
	kept := dynamicClient(t, m, "Protected", cb)
	exec(t, pool, `UPDATE oauth_clients SET created_at = now() - interval '30 days' WHERE client_id = $1`, kept.id)
	out := logInto(t)
	rm, merr := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "client_name": "Next"}, false)
	if merr != nil {
		t.Fatal(merr)
	}
	_, err := m.insertDynamic(appCtx(m), z0.Principal{}, "test", registrationRecord(randomID(24), rm), rm)
	if err == nil || errors.Is(err, errRegistrationFull) || errors.Is(err, z0.ErrForbidden) {
		t.Errorf("the registration that needed room: %v, want a failure that is neither the full table nor the caller's refusal", err)
	}
	if n := countWhere(t, pool, "oauth_clients", "source = 'dynamic' AND deleted_at IS NULL"); n != 1 {
		t.Errorf("%d live registered clients, want the protected one only", n)
	}
	if _, err := m.Prune(appCtx(m)); !errors.Is(err, z0.ErrForbidden) && !errors.Is(err, z0.ErrNotFound) { // a module is given the answer of a missing record
		t.Errorf("Prune: %v, want the refusal", err)
	}
	if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND deleted_at IS NULL", kept.id); n != 1 {
		t.Errorf("Prune deleted the protected client")
	}
	if !strings.Contains(out.String(), "oauth_client") {
		t.Errorf("the refusal is not logged:\n%s", out.String())
	}
}
