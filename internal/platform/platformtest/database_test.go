// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package platformtest

import (
	"os"
	"testing"
)

// The module snapshots also run on one login. Their boundaries must give
// every table the same owner as a new application on two logins.
func TestModuleFixtureOwners(t *testing.T) {
	t.Parallel()
	for _, module := range []string{"identity", "audit"} {
		ddl, err := os.ReadFile("../../../contrib/" + module + "/testdata/schema.sql")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := Split(t, string(ddl), nil)
		var wrong []string
		if err := b.QueryRow(t.Context(), `SELECT ARRAY(SELECT tablename FROM pg_tables, public.z0_installation
 WHERE schemaname='public' AND tableowner<>CASE WHEN structure ? tablename::text THEN installer ELSE migrator END)`).Scan(&wrong); err != nil || len(wrong) != 0 {
			t.Errorf("%s: wrong owners %v: %v", module, wrong, err)
		}
	}
}
