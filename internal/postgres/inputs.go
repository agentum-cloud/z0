// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// The body of a request is kept in the input column of two tables of core: approval_requests and flow_runs. An erase of a record masks the
// inputs that name it, and the in_use check asks which live runs name it: both build the one WHERE of namingInput, so a run an erase would
// mask is a run that refuses it (Audit.erase_scrubs). The GIN index (jsonb_path_ops) of each input column answers the containment.

// inputTable is one of the two tables: keyed says its rows name the resource of their record (an approval request does; a run's record_id
// is the id alone, as the record that started it).
// also is what the mask takes away with the input: the reason of an approval request, which may say anything of the record.
type inputTable struct {
	resource string
	keyed    bool
	also     string
}

var inputTables = []inputTable{{model.ResApprovalRequest, true, ", reason = NULL"}, {model.ResFlowRun, false, ""}}

// namingInput is the condition over the rows of the input table it that name one of ids of the resource t, and its parameters ($1, then the
// ones the condition needs): the row's (resource, record_id) is the record, or a member of its input that the schema declares a reference
// to t (an edge into t: the field of the resource that names it) holds the id, which is a containment of {"<field>": "<id>"}. There is no
// search of the text of the input: a value that merely looks like the id does not match.
func namingInput(it inputTable, t *table, ids []string) (string, []any) {
	args := []any{ids}
	where := "record_id = ANY($1)"
	if it.keyed {
		args = append(args, t.r.Name)
		where = "resource = $2 AND " + where
	}
	docs := map[string]bool{}
	for _, in := range t.r.Inbound {
		for _, id := range ids {
			b, _ := json.Marshal(map[string]string{in.Field: id}) // a map of strings always marshals
			docs[string(b)] = true
		}
	}
	where = "(" + where + ")"
	if len(docs) > 0 {
		args = append(args, slices.Sorted(maps.Keys(docs)))
		where += fmt.Sprintf(" OR input @> ANY($%d::jsonb[])", len(args))
	}
	return where, args
}

// maskInputs replaces the input of every approval request and flow run that names a record of ids of t by the names of its members, each
// value {"changed":true}. It masks the run's step results too and takes away the reasons of the request and its votes. It is sent on
// tx.q and not on the writer: the announcement of the erase waits for the DELETE. On one login the ids of the masked approval requests are
// left in the setting z0.masked (local to the transaction), for a trail that keeps the input and the reasons in its own rows (contrib/audit).
func (tx *pgTx) maskInputs(t *table, ids []string) error {
	if tx.s.triggers {
		if _, err := tx.q.Exec(tx.ctx, tx.platformSQL(clearTrigger+`record_id = ANY($1)`), ids); err != nil {
			return err
		}
	}
	for _, it := range inputTables {
		at, ok := tx.s.tables[it.resource]
		if !ok {
			continue
		}
		where, args := namingInput(it, t, ids)
		if err := tooMany(args); err != nil {
			return err
		}
		sql := `UPDATE ` + at.name + ` SET input = CASE WHEN jsonb_typeof(input) = 'object'
 THEN (SELECT COALESCE(jsonb_object_agg(k, '{"changed":true}'::jsonb), '{}') FROM jsonb_object_keys(input) k) ELSE '{}'::jsonb END` + it.also + `
 WHERE input IS NOT NULL AND (` + where + `)`
		switch {
		case it.keyed && tx.Protected():
			// Law: Duties.bookkeeping
			sql = `SELECT "public"."z0_mask"(ARRAY(SELECT id FROM "public"."approval_requests" WHERE input IS NOT NULL AND (` + where + `)))`
		case it.keyed:
			sql = `WITH hit AS (` + sql + ` RETURNING id), said AS (UPDATE ` + tx.s.tables[model.ResApproval].name + ` SET reason = NULL WHERE reason IS NOT NULL AND approval_request_id IN (SELECT id FROM hit))
 SELECT set_config('z0.masked', (COALESCE(NULLIF(current_setting('z0.masked', true), ''), '[]')::jsonb || COALESCE(jsonb_agg(id), '[]'))::text, true) FROM hit`
		case it.resource == model.ResFlowRun:
			sql = `WITH hit AS (` + sql + ` RETURNING id) UPDATE ` + tx.s.tables[model.ResFlowStep].name + ` SET outcome =
 jsonb_build_object('ok', (SELECT COALESCE(jsonb_object_agg(k, '{"changed":true}'::jsonb), '{}') FROM jsonb_object_keys(outcome->'ok') k))
 WHERE flow_run_id IN (SELECT id FROM hit) AND jsonb_typeof(outcome->'ok') = 'object'`
		}
		if _, err := tx.q.Exec(tx.ctx, sql, args...); err != nil {
			return err
		}
	}
	return nil
}

// RunNames says whether a flow run of a live status names the record id of resource (model.Tx).
func (tx *pgTx) RunNames(resource, id string, live []string) (bool, error) {
	runs, ok := tx.s.tables[model.ResFlowRun]
	if !ok {
		return false, nil
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return false, err
	}
	where, args := namingInput(inputTable{resource: model.ResFlowRun}, t, []string{id})
	args = append(args, live)
	var found bool
	err = tx.q.QueryRow(tx.ctx, fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s WHERE status = ANY($%d) AND (%s))`, runs.name, len(args), where), args...).Scan(&found)
	return found, err
}
