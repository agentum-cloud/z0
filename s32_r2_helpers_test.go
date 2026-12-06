// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"reflect"
)

// The tables of the test resources whose Go rule was ported (15.7 S32, second half of the root tests): each resource of the files below
// has the rows of its rule in rowsOf (allow_test.go), and the spy of the rule that recorded what it was asked, in spyOf.
func init() {
	for _, s := range []Interface{Docket{}, FolioLine{}, Variant{}, Alpha{}, HidOvr{}, ProbeOpen{}} { // operations_node, part, rules, setting_resource, startprobe
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	for _, t := range []table{
		{Ticket{}, ticketRows()},     // policy_range
		{Folio{}, folioRows},         // part (the writers: Request.Writers)
		{Slipnote{}, slipnoteRows},   // unless
		{ProbeClosed{}, probeClosed}, // startprobe
		{ProbeGet{}, probeRowOnAction("get")},
		{ProbeFile{}, probeRowOnAction("create")},
		{ProbeNarrow{}, probeNarrow},
		{ProbeRecord{}, probeRecord},
		{ProbeSaw{}, probeRefuse},
	} {
		rowsOf[reflect.TypeOf(t.of)] = t.rows
	}
	spyOf[reflect.TypeOf(Folio{})] = folioSpy
	spyOf[reflect.TypeOf(ProbeSaw{})] = func(_ context.Context, req Request) { // a request with no user that is not a visitor reached the table
		if req.Actor == "" && !req.Anonymous {
			probeSaw.Store(true)
		}
	}
}

// inputsTable is the table of one resource that reads other records: its rows, and the named inputs they read, a JSON array of
// {"name", "value"} (docs/policy.md "Inputs and aggregates"). The rows of rowsOf have none.
type inputsTable struct {
	of           Interface
	inputs, rows string
}

// seedInputsTables seeds the tables ts, and no other: seedTables for tables with inputs.
func seedInputsTables(ts ...inputsTable) []Option {
	var tables []map[string]any
	for _, t := range ts {
		r, _, err := resourceOf(t.of)
		if err != nil {
			return nil
		}
		tb := tableOf(t.rows)
		tb["inputs"] = json.RawMessage(t.inputs)
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tb})
	}
	b, _ := json.Marshal(tables)
	return []Option{WithSeed(b)} // no owner: the decision resources stay closed, as in seedTables
}
