// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"
	"time"
)

// Review P1 of W6-AF3 (Offboard: no path lowers credentials_changed_at): a stamp a day ahead of the clock (set by a replica whose clock led) is not
// lowered by the next credential change: the reset stamps one microsecond above it.
func TestACredentialStampAheadOfTheClockIsNotLowered(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET credentials_changed_at = now() + interval '1 day' WHERE id = $1`, uid)
	stampOf := func() (at time.Time) {
		t.Helper()
		if err := pool.QueryRow(context.Background(), `SELECT credentials_changed_at FROM users WHERE id = $1`, uid).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	ahead := stampOf()
	resetOf(t, m, uid)
	if got := stampOf(); !got.Equal(ahead.Add(time.Microsecond)) {
		t.Errorf("the stamp after a reset is %s, want one microsecond above the stored %s", got, ahead)
	}
}
