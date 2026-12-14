// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "testing"

// A grant's client_id is a protocol id (its client's random id, or a Client Identifier URL that has no row): where the grant names the row of its client
// (oauth_client_id), the one is the other's client_id. The consent writes both from one read of the client, in one transaction; the foreign key cannot say
// it, so a test does. (RT91 R14, G5e T10.)
func TestAGrantsClientIDIsItsClientRowsClientID(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	signed(t, m, "bob@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	issued(t, m, c, "ann@example.com")
	issued(t, m, c, "bob@example.com")
	if n := countWhere(t, pool, "oauth_grants", "oauth_client_id IS NOT NULL"); n != 2 {
		t.Fatalf("%d grants name their client's row, want 2 (the consents of both)", n)
	}
	if n := countWhere(t, pool, "oauth_grants g JOIN oauth_clients c ON c.id = g.oauth_client_id", "c.client_id <> g.client_id"); n != 0 {
		t.Errorf("%d grants whose client_id is not their client row's client_id", n)
	}
}
