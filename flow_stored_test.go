// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// maskedRefunds is the table of the refunds for a flow whose get shows the fields of shown (a JSON list) and hides the rest: people do
// everything, the flow reads, and it does what the row given says (the action, with the fields it lists: a JSON list, "" for none).
func maskedRefunds(fid, shown, action, fields string) map[string]any {
	then := `"effect":"allow"`
	if fields != "" {
		then += `,"fields":` + fields
	}
	rows := []string{
		`{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`,
		`{"key":"flow-reads","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":` + shown + `}}`,
		`{"key":"flow-does","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","eq":"` + action + `"}]},"then":{` + then + `}}`,
	}
	t := tableOf("[" + strings.Join(rows, ",") + "]")
	t["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
	return t
}

// A flow's step is asked of the rules as the real request is: on the record as stored, not on the copy its account's get shows. An account whose
// get hides fields patches under a row that lists fields, and moves a record under a row that names the move only; neither step is refused for
// the fields the get hid (18.13: a patch is the stored record with the patch laid over it).
func TestAFlowStepOfAnAccountWhoseGetHidesFieldsRunsAsTheRealRequest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct {
			name, shown, action, fields, step, field string // the step names the refund by %s
			want                                     any
		}{
			{"patch", `["amount"]`, "patch", `["note"]`, `{"stepId":"fix","operationId":"patch_refund","parameters":{"id":"%s"},"requestBody":{"note":"m"}}`, "note", "m"},
			{"move", `["note"]`, "pay", "", `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"%s"}}`, "status", "paid"},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newFlowWorld(t, mk)
				id := w.make("/refunds", `{"amount":40,"note":"a"}`)
				fid, vid := w.flow("refund", defOf(fmt.Sprintf(c.step, id)))
				activateTable(t, w.app, "", Refund{}, maskedRefunds(fid, c.shown, c.action, c.fields))
				run := w.start(fid, vid, "bob", "", "k1")
				if got := w.ends(run); got != fl.RunCompleted {
					t.Fatalf("%s: %v", got, w.steps(run))
				}
				if _, r := w.call("GET", "/refunds/"+id, ""); r[c.field] != c.want {
					t.Errorf("the step made no effect: %v", r)
				}
			})
		}
	})
}
