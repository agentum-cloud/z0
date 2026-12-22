// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The hourly job of the module is the plugin's Prune (G7 P2a): the module hands core `Plugin.Prune`, and one pass of it does every step of the prune.

// refuseProtectedKey is the row of the app that refuses the module's delete of the key named protected (the rows of an app that keep a key).
const refuseProtectedKey = `{"key":"keep","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"name","eq":"protected"}]},"then":{"effect":"deny"}}`

// pruneRig is a provider whose app hears the writes of api_key and oauth_client, with a signed-up ann, one expired token of ann, one expired key of ann
// named protected, one registered client nobody consented to and that has outlived its time, and an active signing key past the period of
// identity.signing_key.rotate_every; keyRows go before the module's row of api_key.
func pruneRig(t *testing.T, keyRows ...string) (*Identity, *pgxpool.Pool) {
	t.Helper()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithJWKSMaxAge(0))
	m.keys.rotate = dur("identity.signing_key.rotate_every", "a test's period", time.Hour, 0, 3650*day)
	servedWith(m, shippedFor(m, map[string][]func([]Row) []Row{"oauth_client": {After(openRegistrationRow)}, "api_key": {Before(keyRows...)}}), heard("heard", "api_key", "oauth_client"))
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at)
		VALUES (encode(sha256('expired'::bytea), 'hex'), 'access', gen_random_uuid()::text, $1::uuid, '', '', now(), '', now() - interval '1 minute')`, ann)
	exec(t, pool, `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor_id, prefix, scopes, audience, kind, status, digest, minted_by_token, expires_at)
		VALUES (gen_random_uuid(), 1, now(), now(), 'protected', $1::uuid,'z0k_ffffff', 'notes:read', 'https://api.example.com', 'agent', 'active', encode(sha256('expired'::bytea), 'hex'), '', now() - interval '1 day')`, ann)
	dynamicClient(t, m, "Unused", cb)
	exec(t, pool, `UPDATE oauth_clients SET created_at = now() - interval '30 days' WHERE source = 'dynamic'`)
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET created_at = now() - interval '2 hours'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	return m, pool
}

// Go test (G7 P2a): one pass of the Plugin.Prune the module gives core ends (soft-deletes) an expired token, soft-deletes an expired key with its outbox row, deletes a
// registered client nobody uses and rotates a due key. The loop that calls it is core's (TestAPluginsPruneRunsOnEveryTickAndItsErrorStopsNothing).
func TestThePluginsPruneDoesEveryStepOfTheHourlyPass(t *testing.T) {
	t.Parallel()
	m, pool := pruneRig(t)
	if err := m.plugin().Prune(appCtx(m)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, pool, "token", "expires_at < now() AND deleted_at IS NULL"); n != 0 {
		t.Errorf("%d expired tokens left live", n)
	}
	if n := countWhere(t, pool, "api_keys", "name = 'protected' AND deleted_at IS NOT NULL AND version = 2"); n != 1 {
		t.Errorf("the expired key is not soft-deleted at a new version")
	}
	if n := countRows(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'api_key' AND op = 'delete' AND handler = 'heard'`); n != 1 {
		t.Errorf("%d outbox rows of the key's delete, want 1", n)
	}
	if n := countWhere(t, pool, "oauth_clients", "source = 'dynamic' AND deleted_at IS NULL"); n != 0 {
		t.Errorf("%d registered clients that nobody uses are left", n)
	}
	if n := keysWhere(t, pool, "status = 'next'"); n != 1 {
		t.Errorf("%d next keys, want the one the schedule publishes", n)
	}
}

// Go test (G7 review M3): the steps of the prune are independent. A row of the app that refuses the module's delete of one expired key makes the pass
// return that error, naming the step, and the other steps still ran: the token, the client and the scheduled rotation (which is what
// identity.signing_key.rotate_every is for), the hour after hour.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARefusedKeyDeleteStopsNeitherTheOtherStepsNorTheRotation(t *testing.T) {
	logInto(t) // the refusal is logged at error level: keep it out of the output
	m, pool := pruneRig(t, refuseProtectedKey)
	n, err := m.Prune(appCtx(m))
	if !errors.Is(err, z0.ErrForbidden) && !errors.Is(err, z0.ErrNotFound) { // a module is given the answer of a missing record
		t.Fatalf("the pass: %v, want the refusal", err)
	}
	if !strings.Contains(err.Error(), "keys:") {
		t.Errorf("the error does not name the step that failed: %v", err)
	}
	if n < 2 { // the token and the client
		t.Errorf("the pass counted %d rows, want the token and the client", n)
	}
	if k := countWhere(t, pool, "api_keys", "name = 'protected' AND deleted_at IS NULL"); k != 1 {
		t.Errorf("the refused key is gone (%d live)", k)
	}
	if k := countWhere(t, pool, "token", "expires_at < now() AND deleted_at IS NULL"); k != 0 {
		t.Errorf("%d expired tokens left live: a step before the keys did not run", k)
	}
	if k := countWhere(t, pool, "oauth_clients", "source = 'dynamic' AND deleted_at IS NULL"); k != 0 {
		t.Errorf("%d registered clients left: a step after the keys did not run", k)
	}
	if k := keysWhere(t, pool, "status = 'next'"); k != 1 {
		t.Errorf("%d next keys: the failed step stopped the scheduled rotation", k)
	}
}
