// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// A table that allows read to no principal present (only the system reads) and the meta rows that let every person confirm: no confirm could
// find its record, so the seed is refused as a lock-out, whether the table hides by a deny row or by the allow row it leaves out.
func TestSeedRefusesATableThatShowsNoPrincipalPresentTheRecord(t *testing.T) {
	a := newSettingsApp(t, "")
	for name, doc := range map[string]string{
		"an allow row of read for the system only": settingsRows(metaSettingsOne, `{"key":"w","title":"w","when":{"action":{"in":["create","update","patch"]}},"effect":"allow"}`,
			`{"key":"r","title":"r","when":{"action":{"eq":"read"},"kind":{"eq":"system"}},"effect":"allow"}`),
		"a deny row of read for every kind": settingsDoc(metaSettingsOne, `{"key":"noread","title":"n","when":{"action":{"eq":"read"},"kind":{"in":`+allKinds+`}},"effect":"deny"}`),
	} {
		ctx := context.Background()
		tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		err = Seed(seedCtx(ctx), tx, []byte(doc), "the first policy")
		_ = tx.Rollback(ctx)
		if err == nil || !strings.Contains(err.Error(), "could not be confirmed") {
			t.Errorf("%s: seed answered %v", name, err)
		}
	}
}
