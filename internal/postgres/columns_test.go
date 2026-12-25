// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The statements of the outbox and of the keys name their columns: a column put at the front and another in the middle of
// the table definition (a scratch copy of it here) moves the SELECT list, the receivers and the INSERT together, and the
// values stay with their names.
func TestStatementsFollowTheTableDefinitionByName(t *testing.T) {
	t.Parallel()
	orig := model.OutboxTable
	cp := orig
	cp.Columns = slices.Concat([]model.Column{{Name: "front", Type: "text", Null: true}}, orig.Columns[:4],
		[]model.Column{{Name: "middle", Type: "text", Null: true}}, orig.Columns[4:])
	if got := selectList(cp); !strings.HasPrefix(got, `"front", "id"::text, "handler", "resource", "record_id"::text, "middle", "op", "version"`) {
		t.Errorf("select list: %s", got)
	}
	var id, op string
	rs := receivers(cp, map[string]any{"id": &id, "op": &op})
	if len(rs) != len(cp.Columns) || rs[1] != any(&id) || rs[6] != any(&op) || rs[0] == nil || rs[5] == nil {
		t.Errorf("receivers: %v", rs)
	}
	ins := insertStmt(cp, map[string]string{"id": "$1", "op": "$2", "status": "'pending'"})
	want := `INSERT INTO "z0_outbox" ("front", "id", "handler", "resource", "record_id", "middle", "op", "version", `
	if !strings.HasPrefix(ins, want) || !strings.Contains(ins, `VALUES (NULL, $1, NULL, NULL, NULL, NULL, $2, NULL, `) || !strings.Contains(ins, "'pending'") {
		t.Errorf("insert: %s", ins)
	}
}
