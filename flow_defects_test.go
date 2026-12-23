// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"reflect"
	"strings"
	"testing"
)

// Cask has an Optional field, note, that the app of TestATriggerOnAFieldTheAppNoLongerHasIsAFault starts again without.
type Cask struct{ Schema }

var caskNoNote bool

func (Cask) Fields() []Field {
	fs := []Field{Int("amount").Min(0).Optional()}
	if !caskNoNote {
		fs = append(fs, String("note").MaxLen(20).Optional())
	}
	return fs
}

// FlowInvoice is an app resource whose name starts with flow_: the engine reserves its five resources only.
type FlowInvoice struct{ Schema }

func (FlowInvoice) Fields() []Field { return []Field{Int("amount").Min(0).Optional()} }

func init() {
	rowsOf[reflect.TypeOf(Cask{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(FlowInvoice{})] = "[" + allowRow + "]"
}

// TestATriggerOnAFieldTheAppNoLongerHasIsAFault: a version in force whose criteria read a field the app no longer has cannot be judged. A write of
// its trigger_type is a 500 that commits nothing (never "not met"), and a run started by hand is refused 422 hook_refused with the fault.
//
//testhygiene:serial writes caskNoNote, package state other tests share
func TestATriggerOnAFieldTheAppNoLongerHasIsAFault(t *testing.T) {
	quickPoll(t)
	caskNoNote = false
	t.Cleanup(func() { caskNoNote = false })
	boot := pgBoot(t, []Interface{Cask{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
	w, ts := boot()
	fid, vid := w.flow("casks", trigDef(`{"type":"cask.create","criteria":{"field":"$input.note","eq":"x"}}`, "1h"))
	activate(t, w.app, "", Cask{}, refundRows(fid))
	w.activateVersion(vid)
	w.make("/casks", `{"note":"x"}`)
	w.waitRuns(fid, 1) // while the app has the field, the criteria are judged and TRUE starts a run
	other := w.make("/casks", `{"note":"y"}`)

	caskNoNote = true
	w2 := restarted(t, w, ts, boot)
	if code, m := w2.call("POST", "/casks", `{"amount":1}`); code != 500 {
		t.Errorf("a write the version cannot be judged for: %d %v, want 500", code, m)
	}
	if _, page := w2.call("GET", "/casks", ""); len(page["items"].([]any)) != 2 {
		t.Errorf("the refused write committed: %v", page)
	}
	code, m := w2.call("POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+other+`"}`)
	if got := toJSON(m); code != 422 || m["code"] != "hook_refused" || !strings.Contains(got, "unknown_path") || strings.Contains(got, "criteria_not_met") {
		t.Errorf("a run by hand: %d %v", code, m)
	}
}

// TestAnAppResourceNamedFlowSomethingFiresItsTrigger: only the five resources of the engine start nothing; an app resource named flow_invoice does.
func TestAnAppResourceNamedFlowSomethingFiresItsTrigger(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{FlowInvoice{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		fid, vid := w.flow("invoices", trigDef(`{"type":"flow_invoice.create"}`, "1h"))
		activate(t, w.app, "", FlowInvoice{}, refundRows(fid))
		w.activateVersion(vid)
		w.make("/flow_invoices", `{"amount":1}`)
		w.waitRuns(fid, 1)
	})
}
