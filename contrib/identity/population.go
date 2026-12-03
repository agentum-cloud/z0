// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// Population lists the principals present for the lock-out test of a policy (contrib/policy: `policy.WithPopulation(m.Population)`): every
// user who is not disabled or deleted, as a person, and every live key as the agent or service it was declared (an agent key acts as its
// user with the key behind it, as its token says). A key declared with no kind (minted before the kind existed) is not counted: it has no
// kind to decide with. An error of the database is an error: the policy then refuses to activate (closed).
func (m *Module) Population(ctx context.Context) ([]lifecycle.Present, error) {
	rows, err := m.pool.Query(ctx, `SELECT id::text, '', 'person' FROM users WHERE disabled_at IS NULL AND deleted_at IS NULL
		UNION ALL
		SELECT k.actor, CASE WHEN d.kind = 'agent' THEN k.id::text ELSE '' END, d.kind
		FROM api_keys k JOIN identity.key_digest d ON d.key_id = k.id JOIN users u ON u.id::text = k.actor
		WHERE k.deleted_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now()) AND u.disabled_at IS NULL AND u.deleted_at IS NULL
			AND d.kind IN ('agent', 'service')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lifecycle.Present
	for rows.Next() {
		var p lifecycle.Present
		var kind string
		if err := rows.Scan(&p.Actor, &p.Via, &kind); err != nil {
			return nil, err
		}
		p.Kind = z0.ParseKind(kind)
		out = append(out, p)
	}
	return out, rows.Err()
}
