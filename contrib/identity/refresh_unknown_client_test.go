// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0"
)

// RefreshLimits (rotate): a family whose client is not found when it rotates (gone between the authentication and the rotation) takes the caps of a
// public client, the stricter, never the uncapped limits: a family unused for 10 days (public 7, every client's 30) is refused as a capped one is,
// with nothing written, while one unused for an hour passes the caps and is used.
func TestARefreshOfAnUnknownClientTakesThePublicCaps(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	ctx := appCtx(m)
	hand := func(idle string) string {
		rt := prefixRefresh + randomID(32)
		exec(t, pool, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, created_at, expires_at, principal_kind, client_id)
			VALUES ($1, 'refresh', gen_random_uuid()::text, $2, 'notes:read offline_access', $3, now() - $4::interval, 'pwd', now() - $4::interval, now() + interval '1 day', 'person', 'gone')`,
			z0.DigestOf(rt), uid, m.cfg.Resource, idle)
		return rt
	}
	live := func(rt string) (n int) {
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM token WHERE digest = $1 AND used_at IS NULL AND deleted_at IS NULL`, z0.DigestOf(rt)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	rt := hand("10 days")
	if _, refused, err := m.rotate(ctx, rt, "", "gone", nil, false); err != nil || refused != "invalid_grant" {
		t.Errorf("a family of an unknown client unused for 10 days: refused %q, %v, want invalid_grant", refused, err)
	}
	if live(rt) != 1 {
		t.Error("the refused rotation wrote: the token is no longer live")
	}
	rt = hand("1 hour") // the control: within the caps the rotation uses the token (whatever the rows of session then say)
	if _, refused, err := m.rotate(ctx, rt, "", "gone", nil, false); err != nil || live(rt) != 0 {
		t.Errorf("the control, a family of an unknown client unused for an hour: refused %q, %v, live %d, want the token used", refused, err, live(rt))
	}
}
