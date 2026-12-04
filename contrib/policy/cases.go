// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentum-cloud/z0"
)

// standardOps are the operations; any other action is a move.
var standardOps = []string{"get", "list", "create", "update", "patch", "delete"}

// caseActor is who a case that names no actor acts as.
const caseActor = "case-actor"

// requestOf is the request a document's case stands for: the action "read" is a get, the other standard operations
// themselves, any other action a move. A request that is not anonymous has an actor. It holds no token and no record.
func requestOf(resource, action, kind, actor string, anonymous bool) z0.Request {
	req := z0.Request{Resource: resource, At: fixedAt, Anonymous: anonymous}
	switch {
	case action == "read":
		req.Op = z0.OpGet
	case slices.Contains(standardOps, action):
		req.Op = z0.Op(action)
	default:
		req.Move = action
	}
	if !anonymous {
		req.Kind, req.Actor = z0.Kind(kind), actor
		if req.Actor == "" {
			req.Actor = caseActor
		}
	}
	return req
}

// answerOf is what the compiled Rule of the version says of a request that holds no record: allow, deny, or depends (a record cell decides,
// and the filter it leaves is returned).
func answerOf(c *Compiled, req z0.Request) (answer string, f z0.Filter, err error) {
	p := c.plans[req.Resource]
	if p == nil || p.closed != "" {
		return deny, f, nil
	}
	f, all, ok, _, err := p.scope(req, Credential{})
	switch {
	case err != nil || !ok:
		return deny, f, err
	case all:
		return allow, f, nil
	}
	return "depends", f, nil
}

// caseFindings judges every case of the document by the Rule the document compiles to (never by the direct evaluator, so a case and the
// running policy cannot disagree on what a row means). A case whose answer rests on a record is judged on the record it names, by the engine's
// own matcher of the resource's schema. A case that disagrees, or that cannot be judged, is a finding that blocks. Results are in the order
// of the document.
func caseFindings(cat Catalogue, d Document, schemas map[string]z0.Interface) (fs []finding, results []any) {
	comp := Compile(d, cat, "")
	for i, c := range d.Cases {
		got, err := judgeCase(comp, c, schemas)
		res := "pass"
		if err != nil || got != c.Expect {
			res = "fail"
			detail := fmt.Sprintf("expected %s, the compiled rule says %s", c.Expect, got)
			if err != nil {
				detail = "cannot be judged: " + err.Error()
			}
			fs = append(fs, finding{Code: "case_failed", Severity: severityOf["case_failed"], Resource: c.Resource, Rows: []string{c.Key},
				Pointer: fmt.Sprintf("/cases/%d", i), Detail: detail})
		}
		results = append(results, map[string]any{"key": c.Key, "result": res})
	}
	return fs, results
}

func judgeCase(comp *Compiled, c Case, schemas map[string]z0.Interface) (string, error) {
	if !comp.Governs(c.Resource) {
		return "", fmt.Errorf("the document has no table for %s", c.Resource)
	}
	req := requestOf(c.Resource, c.Action, c.Kind, c.Actor, c.Anonymous)
	var rec map[string]any
	if len(c.Record) > 0 {
		dec := json.NewDecoder(bytes.NewReader(c.Record))
		dec.UseNumber()
		if err := dec.Decode(&rec); err != nil {
			return "", err
		}
		req.Writers = authorsOf(rec)
	}
	got, f, err := answerOf(comp, req)
	if err != nil || got != "depends" {
		return got, err
	}
	sch := schemas[c.Resource]
	if rec == nil || sch == nil {
		return got, fmt.Errorf("the answer depends on a record and the case names none, or the schema of %s is not known", c.Resource)
	}
	ok, err := z0.Match(sch, f, rec)
	if err != nil {
		return got, err
	}
	if ok {
		return allow, nil
	}
	return deny, nil
}
