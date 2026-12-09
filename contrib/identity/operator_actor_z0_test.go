// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The name of the operator is reserved: whatever rows the application wrote, a write by an actor named cli that is not the operator's own command
// (the context key only a command sets) is refused by the Hook of the user, the client and the grant. An app's own verifier that minted such a
// principal reaches the engine and stops at the Hook.
func TestAPrincipalNamedCliWithoutTheOperatorsKeyWritesNothing(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	grants := `{"name":"oauth_grant","resource":"oauth_grant","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + allowAllRow + `]}}`
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), z0.WithDecisionTables([]string{ownerID}),
		z0.WithSeed([]byte(`[`+userEntry(allowAllRow)+`,`+clientEntry(allowAllRow)+`,`+grants+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ctx := context.Background()
	acct, err := AddUser(ctx, pool, "ann@example.com", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	cid, _, err := AddClient(ctx, pool, ClientSpec{Name: "erp", RedirectURIs: []string{cb}, Scopes: []string{"openid"}, Trusted: true, Method: authBasic})
	if err != nil {
		t.Fatal(err)
	}
	manyGrants(t, pool, acct.ID, cid, 1)
	var clientRow, grantRow string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM oauth_clients WHERE client_id = $1`, cid).Scan(&clientRow); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM oauth_grants WHERE client_id = $1`, cid).Scan(&grantRow); err != nil {
		t.Fatal(err)
	}
	asCli := func(fn func(tx z0.Tx) error) error {
		return z0.Do(app.Context(ctx), z0.As(z0.Principal{Actor: operatorActor, Kind: z0.KindPerson}), fn)
	}
	for name, fn := range map[string]func(tx z0.Tx) error{
		"patch of the redirects of a trusted client": func(tx z0.Tx) error {
			_, e := tx.Patch("oauth_client", clientRow, map[string]any{"redirect_uris": []any{"https://evil.example/cb"}})
			return e
		},
		"delete of a user":  func(tx z0.Tx) error { _, e := tx.Delete("user", acct.ID); return e },
		"delete of a grant": func(tx z0.Tx) error { _, e := tx.Delete("oauth_grant", grantRow); return e },
	} {
		if err := asCli(fn); err == nil || !strings.Contains(err.Error(), "operator") {
			t.Errorf("%s by a principal named cli with no operator key: %v, want the refusal naming the operator", name, err)
		}
	}
	var uris string
	var live int
	if err := pool.QueryRow(ctx, `SELECT redirect_uris::text FROM oauth_clients WHERE id = $1`, clientRow).Scan(&uris); err != nil || strings.Contains(uris, "evil") {
		t.Errorf("the redirects of the client are %s (%v)", uris, err)
	}
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM users WHERE deleted_at IS NULL) + (SELECT count(*) FROM oauth_grants WHERE deleted_at IS NULL)`).Scan(&live); err != nil || live != 2 {
		t.Errorf("%d live users and grants, want the 2 the refused deletes left (%v)", live, err)
	}
	// the operator's own command is not affected
	yes := true
	if err := SetClient(ctx, pool, cid, ClientChange{Trusted: &yes}); err != nil {
		t.Errorf("SetClient, the operator's own command: %v", err)
	}
}
