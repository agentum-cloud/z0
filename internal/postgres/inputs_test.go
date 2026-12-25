// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// The rows an erase masks are found by the predicate of namingInput: the record_id, or a jsonb containment of {"<reference member>": "<id>"} on the
// input, under a GIN jsonb_path_ops index. Over 3,000 rows of each table the plan has no Seq Scan (the statement ran inside one SERIALIZABLE
// transaction, where a scan of a table takes a lock on all of it: M4 of the G4 security review), and an id that is only the text of another member
// is not a match.
func TestTheMaskOfAnEraseReadsTheIndexesAndNamesOnlyReferences(t *testing.T) {
	t.Parallel()
	dept := model.Resource{Name: "dept", Plural: "depts"}
	transfer := model.Resource{Name: "transfer", Plural: "transfers", Fields: []model.Field{{Name: "from_id", Type: model.Ref, Target: "dept"}}}
	approval := model.Resource{Name: "approval_request", Plural: "approval_requests", Contains: []string{"input"},
		Partials: []model.Partial{{Name: "approval_requests_record_id_all_idx", Columns: []string{"record_id"}}},
		Fields:   []model.Field{{Name: "resource", Type: model.String}, {Name: "record_id", Type: model.String, Optional: true}, {Name: "input", Type: model.JSON, Optional: true}}}
	run := model.Resource{Name: "flow_run", Plural: "flow_runs", Contains: []string{"input"},
		Partials: []model.Partial{{Name: "flow_runs_record_id_all_idx", Columns: []string{"record_id"}}},
		Fields:   []model.Field{{Name: "record_id", Type: model.String, Optional: true}, {Name: "input", Type: model.JSON, Optional: true}}}
	s := newStore(t, model.Link([]model.Resource{dept, transfer, approval, run})).(*postgres.Store)
	const (
		target = "00000000-0000-4000-8000-000000000001"
		other  = "00000000-0000-4000-8000-000000000002"
	)
	err := s.RunForTest(t.Context(), func(tx pgx.Tx) error {
		for _, sql := range []string{
			`INSERT INTO approval_requests (id, version, created_at, updated_at, resource, record_id, input)
			 SELECT gen_random_uuid(), 1, now(), now(), 'dept', gen_random_uuid()::text, jsonb_build_object('from_id', gen_random_uuid()::text, 'n', i) FROM generate_series(1, 3000) i`,
			`INSERT INTO flow_runs (id, version, created_at, updated_at, record_id, input)
			 SELECT gen_random_uuid(), 1, now(), now(), gen_random_uuid()::text, jsonb_build_object('from_id', gen_random_uuid()::text, 'n', i) FROM generate_series(1, 3000) i`,
			// the matches: the record, the reference member; the others: the text of a member that is no reference, another record
			`INSERT INTO approval_requests (id, version, created_at, updated_at, resource, record_id, input) VALUES
			 ('00000000-0000-4000-8000-00000000a001', 1, now(), now(), 'dept', '` + target + `', '{"name":"x"}'),
			 ('00000000-0000-4000-8000-00000000a002', 1, now(), now(), 'transfer', NULL, '{"from_id":"` + target + `"}'),
			 ('00000000-0000-4000-8000-00000000a003', 1, now(), now(), 'transfer', NULL, '{"memo":"` + target + `"}'),
			 ('00000000-0000-4000-8000-00000000a004', 1, now(), now(), 'dept', '` + other + `', '{"from_id":"` + other + `"}'),
			 ('00000000-0000-4000-8000-00000000a005', 1, now(), now(), 'transfer', '` + target + `', '{"name":"x"}')`,
			`INSERT INTO flow_runs (id, version, created_at, updated_at, record_id, input) VALUES
			 ('00000000-0000-4000-8000-00000000b001', 1, now(), now(), '` + target + `', '{"name":"x"}'),
			 ('00000000-0000-4000-8000-00000000b002', 1, now(), now(), '` + other + `', '{"from_id":"` + target + `"}'),
			 ('00000000-0000-4000-8000-00000000b003', 1, now(), now(), '` + other + `', '{"memo":"` + target + `"}'),
			 ('00000000-0000-4000-8000-00000000b004', 1, now(), now(), '` + other + `', '{"from_id":"` + other + `"}')`,
			`ANALYZE approval_requests`, `ANALYZE flow_runs`,
		} {
			if _, err := tx.Exec(t.Context(), sql); err != nil {
				return err
			}
		}
		sqls, params := s.NamingSQLForTest("dept", []string{target})
		want := map[string][]string{
			"approval_request": {"00000000-0000-4000-8000-00000000a001", "00000000-0000-4000-8000-00000000a002"},
			"flow_run":         {"00000000-0000-4000-8000-00000000b001", "00000000-0000-4000-8000-00000000b002"},
		}
		for name, sql := range sqls {
			rows, err := tx.Query(t.Context(), sql, params[name]...)
			if err != nil {
				return err
			}
			got, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			slices.Sort(got)
			if !slices.Equal(got, want[name]) {
				t.Errorf("%s: the mask takes %v, want %v", name, got, want[name])
			}
			if _, err := tx.Exec(t.Context(), "SET LOCAL enable_seqscan = off"); err != nil {
				return err
			}
			rows, err = tx.Query(t.Context(), "EXPLAIN "+sql, params[name]...)
			if err != nil {
				return err
			}
			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			if plan := strings.Join(lines, "\n"); strings.Contains(plan, "Seq Scan") || !strings.Contains(plan, "Bitmap Index Scan") {
				t.Errorf("%s: the plan reads no index, or scans the table:\n%s", name, plan)
			}
			if _, err := tx.Exec(t.Context(), "RESET enable_seqscan"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
