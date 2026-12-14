// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// The schedule of the signing keys (Prune, the setting identity.keys.rotate_every): 0 is off and changes nothing however old the active key is;
// a period the active key has passed makes a next key, and a later run moves it in once the horizon has passed.
func TestTheScheduleRotatesAnOldKeyOnlyWhenTheSettingIsOn(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithKeyEncryptionKey(kek(t)), WithJWKSMaxAge(0))
	ctx := appCtx(m)
	var first string
	if err := pool.QueryRow(ctx, `SELECT kid FROM signing_keys WHERE status = 'active'`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET created_at = now() - interval '2 hours'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "true") != 1 {
		t.Fatalf("rotate_every 0 made a key: %v, %d rows", err, keysWhere(t, pool, "true"))
	}
	m.keys.rotate = dur("identity.keys.rotate_every", "a test's period", time.Hour, 0, 3650*day)
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "status = 'next'") != 1 || keysWhere(t, pool, "status = 'active' AND kid = '"+first+"'") != 1 {
		t.Fatalf("a key past the period did not make the next key: %v", err)
	}
	time.Sleep(20 * time.Millisecond) // the next key may sign: the max-age is 0
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "status = 'active' AND kid <> '"+first+"'") != 1 || keysWhere(t, pool, "status = 'retired' AND kid = '"+first+"'") != 1 {
		t.Fatalf("the next key was not rotated in: %v", err)
	}
	if err := m.rotateDue(ctx); err != nil || keysWhere(t, pool, "true") != 2 { // the new key is young: nothing more
		t.Errorf("a young key made another: %v, %d rows", err, keysWhere(t, pool, "true"))
	}
}

// moduleCreatesClientsRow is the row of the app for the module's own create of a declared client.
const moduleCreatesClientsRow = `{"key":"module-creates-clients","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`

// WithClients: the module makes each declared client at the start when no live client has its ID, with the secret the app gave (kept as a
// digest), as a static client; a client that exists is left as it is, whatever the declaration says now; the rows must admit the module's create.
func TestWithClientsMakesEachDeclaredClientOnceWithTheAppsSecret(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	secret := strings.Repeat("s", 40)
	spec := ClientSpec{ID: "declared-1", Name: "Declared", RedirectURIs: []string{cb}, Scopes: []string{"a"}, Method: authBasic, Secret: secret, Signup: modeClosed}
	seedWith := func(clientRows ...string) z0.Option {
		return z0.WithSeed([]byte(`[` + grantEntry + `,` + signingEntry(moduleKeysActions) + `,` + clientEntry(clientRows...) + `,` + keyEntry(moduleKeyRow) + `]`))
	}
	pool := newDB(t, nil)
	k := kek(t)
	start := func(s ClientSpec) error {
		m, err := New(ctx, pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithScopes("a"), WithKeyEncryptionKey(k), WithClients(s))
		if err != nil {
			return err
		}
		t.Cleanup(m.Close)
		app, err := startApp(m, seedWith(moduleClientRow, moduleCreatesClientsRow))
		if err == nil {
			app.Close()
		}
		return err
	}
	if err := start(spec); err != nil {
		t.Fatal(err)
	}
	c, found, err := readClient(ctx, pool, spec.ID)
	if err != nil || !found || c.source != sourceStatic || c.name != "Declared" || !c.secretOK(secret) || c.secretOK("other") {
		t.Fatalf("the declared client as read: %+v %v %v", c, found, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM oauth_client_secrets WHERE secret LIKE '%`+secret+`%'`); n != 0 {
		t.Error("the secret is stored in the clear")
	}
	exec(t, pool, `UPDATE oauth_clients SET name = 'Renamed here' WHERE client_id = $1`, spec.ID)
	again := spec
	again.Name = "Declared again"
	if err := start(again); err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT count(*) FROM oauth_clients WHERE client_id = 'declared-1' AND name = 'Renamed here' AND version = 1`); n != 1 {
		t.Errorf("a restart changed or remade the declared client: %d", n)
	}
	// without the row for the module's create the app does not start
	noRow := newDB(t, nil)
	m, err := New(ctx, noRow, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithScopes("a"), WithKeyEncryptionKey(k), WithClients(spec))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if app, err := startApp(m, seedWith(moduleClientRow)); err == nil {
		app.Close()
		t.Error("the start without the row for the module's create of a client")
	}
}
