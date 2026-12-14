// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// A Comment is documentation: the DDL, and so every migration, is the same with and without it.
func TestACommentDoesNotChangeTheDDL(t *testing.T) {
	t.Parallel()
	plain, err := migrate.DDL(fixture)
	if err != nil {
		t.Fatal(err)
	}
	rs := slices.Clone(fixture)
	rs[0].Fields = slices.Clone(rs[0].Fields)
	rs[0].Fields[0].Comment = "How the customer reads it."
	got, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if got != plain {
		t.Errorf("a Comment changed the DDL:\n%s", got)
	}
}
