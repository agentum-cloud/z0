// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"testing"
)

// A removed version stays out of the life of a policy: it changes no status, and the head, an approval and a trail row never name it. Each rule
// is shown by a statement the database refuses, as the owner and as an app role.
func TestLifecycleARemovedVersionStaysOut(t *testing.T) {
	for _, role := range []string{"owner", "app"} {
		t.Run(role, func(t *testing.T) {
			c := newPG(t)
			ctx := context.Background()
			gone := draft(t, c, `{"schema":1,"v":1}`)
			okBy(t, c, "remove a draft", `UPDATE policy_versions SET deleted_at = now() WHERE id = $1`, gone)
			ghost := draft(t, c, `{"schema":1,"v":2}`) // a draft that is checked and removed in one statement
			okBy(t, c, "check and remove at once", `UPDATE policy_versions SET status = 'checked', deleted_at = now(), report = '{"findings":[]}', catalogue_hash = 'c1' WHERE id = $1`, ghost)
			live := draft(t, c, `{"schema":1,"v":3}`, "checked", "active")
			if role == "app" {
				okBy(t, c, "the app role", `SET ROLE `+appRole(t, c))
				t.Cleanup(func() { _, _ = c.Exec(ctx, `RESET ROLE`) })
			}
			refusedBy(t, c, "check a removed draft", `UPDATE policy_versions SET status = 'checked', report = '{"findings":[]}', catalogue_hash = 'c1' WHERE id = $1`, gone)
			refusedBy(t, c, "discard a removed draft", `UPDATE policy_versions SET status = 'discarded' WHERE id = $1`, gone)
			refusedBy(t, c, "activate a removed version", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, ghost)
			refusedBy(t, c, "the head at a removed version", `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`, ghost)
			okBy(t, c, "the head at a live version", `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`, live)
			refusedBy(t, c, "the head moved to a removed version", `UPDATE policy_head SET active_id = $1`, ghost)
			refusedBy(t, c, "previous at a removed version", `UPDATE policy_head SET previous_id = $1`, ghost)
			refusedBy(t, c, "an approval of a removed version", `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'ann', 'r', $1)`, ghost)
			if role == "owner" { // the trail row of a removed version can be reached only with the rule of status off
				okBy(t, c, "off", `ALTER TABLE policy_versions DISABLE TRIGGER policy_version_removed`)
				okBy(t, c, "a removed version made active", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, ghost)
				okBy(t, c, "on", `ALTER TABLE policy_versions ENABLE TRIGGER policy_version_removed`)
				refusedBy(t, c, "a trail row of a removed version", `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'activate', 'r', $1)`, ghost)
			}
			okBy(t, c, "a trail row of a live version", `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'activate', 'r', $1)`, live)
		})
	}
}
