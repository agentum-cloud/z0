// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
	"testing"
)

// The database keeps what the rows of the API do not: a key row is never deleted nor soft-deleted (a client may hold a JWKS that lists it), and a
// retire_at, once set, never changes, whatever writes to the table.
func TestTheTriggerKeepsTheKeyRowsAndTheirEnd(t *testing.T) {
	r, _, _ := keysRig(t)
	ctx := context.Background()
	refused := func(what, q, want string) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, q); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want a refusal that says %q", what, err, want)
		}
	}
	refused("a raw delete", `DELETE FROM signing_keys WHERE status = 'active'`, "never deleted")
	refused("a delete of every row", `DELETE FROM signing_keys`, "never deleted")
	r.exec(t, `UPDATE signing_keys SET status = 'retired', retire_at = now() + interval '1 hour' WHERE status = 'active'`)
	refused("a later retire_at", `UPDATE signing_keys SET retire_at = now() + interval '2 hours' WHERE status = 'retired'`, "never changes")
	refused("a retire_at taken away", `UPDATE signing_keys SET retire_at = NULL WHERE status = 'retired'`, "retire_at for a retired key only")
	refused("a soft delete", `UPDATE signing_keys SET deleted_at = now() WHERE status = 'retired'`, "never deleted")
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'retired'`); n != 1 {
		t.Errorf("the retired key is gone or changed: %d", n)
	}
}
