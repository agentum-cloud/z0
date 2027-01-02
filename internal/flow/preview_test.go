// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

func TestPreviewStops(t *testing.T) {
	t.Parallel()
	o := Ops{c: testCatalogue()}
	const call = `{"stepId":"send","operationId":"create_payout","requestBody":{"amount":"$steps.a.x"}}`
	const list = `"operationId":"list_payouts","parameters":{"amount":"$input.amount"}`
	const event = `{"type":"refund_request.create"}`
	const hidden = `{"type":"refund_request.patch","criteria":{"field":"$new.status","eq":null}}`
	const due = `{"at":{"resource":"refund_request","field":"due"}}`
	for _, tc := range []struct {
		trigger, steps, status, code, field string
		complete                            bool
	}{
		{event, `{"stepId":"a",` + list + `}`, "blocked", "value", "/steps/0/parameters/amount", false},
		{event, `{"stepId":"a","each":{` + list + `,"fields":["id"],"steps":[]}}`, "blocked", "value", "/steps/0/each/parameters/amount", false},
		{event, `{"stepId":"a","operationId":"get_payout","parameters":{"id":"$input.id"}},` + call, "would_call", "", "", false},
		{event, `{"stepId":"a","compute":{"x":false},"end":{"field":"$steps.a.x","eq":false}},` + call, "ended", "", "", true},
		{event, `{"stepId":"a","compute":{"x":false},"when":{"field":"$input.amount","eq":null}}`, "computed", "", "", true},
		{event, `{"stepId":"a","compute":{"x":1},"when":{"not":{"field":"$input.amount","eq":null}}},` + call, "skipped", "value", "/steps/1/requestBody", false},
		{event, `{"stepId":"a","compute":{"x":1},"when":{"not":{"field":"$input.amount","eq":null}}},{"stepId":"b","compute":{"y":1},"when":{"all":[{"field":"$steps.a.x","eq":1},{"not":{"field":"$input.amount","eq":null}}]}}`, "skipped", "", "", true},
		{event, `{"stepId":"a","compute":{"x":1},"when":{"not":{"field":"$input.amount","eq":null}}},{"stepId":"b","compute":{"y":1},"when":{"field":"$steps.a.x","eq":1}}`, "skipped", "when", "/steps/1/when", false},
		{event, `{"stepId":"a","compute":{"x":"$steps.absent.x"}}`, "blocked", "missing_output", "/steps/0/compute/x", false},
		{event, `{"stepId":"a","wait":{"record":{"resource":"payout","id":"$input.amount"},"until":{"field":"amount","eq":1}}}`, "blocked", "value", "/steps/0/wait/record/id", false},
		{event, `{"stepId":"a","wait":{"record":{"resource":"payout","id":"$input.id"},"until":{"field":"amount","eq":1},"deadline":"$input.status"}}`, "blocked", "not_shown", "/steps/0/wait/deadline", false},
		{event, `{"stepId":"a","each":{"operationId":"list_payouts","parameters":{"amount":"$input.status"}},"steps":[]}`, "blocked", "not_shown", "/steps/0/each/parameters/amount", false},
		{event, `{"stepId":"a","compute":{"a":{"/":[1,0]},"b":"$input.status"}}`, "blocked", "not_shown", "/steps/0/compute/b", false},
		{event, `{"stepId":"a","compute":{"b":{"/":[1,0]},"a":"$input.status"}}`, "blocked", "not_shown", "/steps/0/compute/a", false},
		{event, `{"stepId":"a","compute":{"b":{"/":[1,0]},"a":{"/":[1,0]}}}`, "blocked", "value", "/steps/0/compute/a", false},
		{hidden, `{"stepId":"a","compute":{"x":true}}`, "not_evaluated", "not_shown", "/trigger/criteria/field", false},
		{due, `{"stepId":"a","compute":{"x":true}}`, "not_evaluated", "not_shown", "/trigger/at/field", false},
	} {
		var def any
		if err := model.Unmarshal([]byte(`{"trigger":`+tc.trigger+`,"steps":[`+tc.steps+`]}`), &def); err != nil {
			t.Fatal(err)
		}
		in := previewInput{record: model.Record{"amount": nil, "id": model.NewID()}, source: "current"}
		out := o.preview("id", def, in, time.Now())
		rows := out["steps"].([]model.Record)
		stop := rows[0]
		if tc.status == "not_evaluated" {
			stop = out
		} else if tc.status == "skipped" {
			stop = rows[1]
			if tc.complete && stop["status"] != "skipped" {
				t.Error(rows)
			}
		} else if len(rows) > 1 && rows[1]["status"] != "not_evaluated" {
			t.Error(rows)
		}
		if rows[0]["status"] != tc.status || out["complete"] != tc.complete || versionlifeStr(stop, "code") != tc.code || tc.field != "" && stop["field"] != base+tc.field {
			b, _ := json.Marshal(out)
			t.Errorf("%s %s: %s", tc.trigger, tc.steps, b)
		}
	}
}

func TestPreviewLimits(t *testing.T) {
	t.Parallel()
	o := Ops{c: testCatalogue()}
	for _, tc := range []struct {
		step, code, field string
		size              int
	}{
		{`"compute":{"x":"$input.status"}`, "too_large", "/compute", maxComputedBytes},
		{`"operationId":"create_payout","requestBody":{"amount":"$input.status"}`, "limit", "", model.MaxJSONBytes},
	} {
		var def any
		if err := model.Unmarshal([]byte(`{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"a",`+tc.step+`}]}`), &def); err != nil {
			t.Fatal(err)
		}
		in := previewInput{source: "current", record: model.Record{"status": strings.Repeat("x", tc.size)}}
		out := o.preview("id", def, in, time.Now())
		row := out["steps"].([]model.Record)[0]
		if row["code"] != tc.code || row["field"] != base+"/steps/0"+tc.field || row["status"] != "blocked" || row["outputs"] != nil || row["requestBody"] != nil {
			t.Errorf("%s: got %v at %v", tc.code, row["code"], row["field"])
		}
	}
}

func TestPreviewDeadline(t *testing.T) {
	t.Parallel()
	o := Ops{c: testCatalogue()}
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, val := range []any{nil, "2001-01-01T00:00:00Z", "2031-01-01T00:00:00Z"} {
		input := map[string]any{"id": model.NewID(), "status": val}
		s := Step{Wait: &WaitFor{Resource: "refund_request", ID: "$input.id", Deadline: "$input.status"}}
		row := model.Record{}
		def := map[string]any{"trigger": map[string]any{"type": "refund_request.create"}}
		o.previewWait(row, "/step", s, o.Env(def, nil, Reading{Input: input}, at))
		want, _, err := endOf(t.Context(), at, model.Record{"input": input}, s.Wait, nil)
		if err != nil {
			if row["code"] != "value" || row["field"] != "/step/wait/deadline" {
				t.Error(row)
			}
			continue
		}
		wait, _ := row["wait"].(model.Record)
		if row["status"] != "waiting" || row["code"] != "future_unknown" || wait["deadline"] != model.TimeText(want) {
			t.Error(row, want)
		}
	}
}
