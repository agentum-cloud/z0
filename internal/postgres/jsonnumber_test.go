// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The form z0 writes a number of a JSON field in is the form PostgreSQL's jsonb prints it in, so a Store gives back the bytes it was
// given: the table is pinned against the database, not against what we think numeric prints.
func TestTheNumberFormsOfAJSONFieldAreThoseOfPostgreSQL(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	for _, in := range []string{
		"0", "-0", "0.0", "-0.00", "12.50", "1e2", "1E+2", "1.50e1", "12.500e-1", "0e5", "0.0e-2", "1e-7", "0.5", "-12.5e1", "100",
		"1234567890123456789012345678901234567890", "0.000001234e3", "9.99e0", "1e999", "1e-999", "123456.789e-3", "-1e0",
		"1" + strings.Repeat("0", 998), "0." + strings.Repeat("0", 998) + "1",
	} {
		want := string(model.NormalizeJSON(json.Number(in)).(json.Number))
		var got string
		if err := pool.QueryRow(context.Background(), "SELECT ($1::text)::jsonb::text", in).Scan(&got); err != nil {
			t.Errorf("%s: PostgreSQL refuses it: %v", in, err)
		} else if got != want {
			t.Errorf("%s: PostgreSQL prints %s, z0 writes %s", in, got, want)
		}
	}
}
