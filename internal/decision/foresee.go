// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
	"github.com/agentum-cloud/z0/internal/wirejson"
)

// What the next start of the program finds in force, foreseen from a database that is only read (<app> check). The tables the start opens are named by
// what the start itself asks ([Judge.handed], [Judge.isFirst]), and each is judged by the check of its save; a table that is in force is compiled as the
// start and the requests compile it ([Judge.compile]).

// storedTx answers the reads of the decisions that the start and the judge make from what was read of a database. Any other read is none of theirs: it is
// that of the nil Tx, which panics, so that nobody takes it for an empty answer.
type storedTx struct {
	model.Tx
	decisions []model.Record
	versions  map[string]model.Record
	known     []string
}

func (s *storedTx) Known() ([]string, error) { return s.known, nil }

func (s *storedTx) Get(resource, id string) (model.Record, bool, error) {
	switch resource {
	case model.ResDecisionVersion:
		v, ok := s.versions[id]
		return v, ok, nil
	case model.ResDecision:
		i := slices.IndexFunc(s.decisions, func(d model.Record) bool { return d["id"] == id })
		if i < 0 {
			return nil, false, nil
		}
		return s.decisions[i], true, nil
	}
	return nil, false, fmt.Errorf("a read of %s, which was not read", resource)
}

func (s *storedTx) List(resource string, q model.Query) (out []model.Record, err error) {
	if resource != model.ResDecision {
		return nil, fmt.Errorf("a list of %s, which was not read", resource)
	}
	for _, d := range s.decisions {
		in, err := model.Matches(s, q.Filters, d)
		if err != nil {
			return nil, err
		}
		if in && (q.IncludeDeleted || model.IsLive(d)) && len(out) < q.Limit {
			out = append(out, d)
		}
	}
	return out, nil
}

// put makes table the version in force of the resource of t, as the start does.
func (s *storedTx) put(t seedTable, table any) {
	i := slices.IndexFunc(s.decisions, func(d model.Record) bool { return model.IsLive(d) && d["resource"] == t.Resource })
	if i < 0 {
		i = len(s.decisions)
		s.decisions = append(s.decisions, model.Record{"id": model.NewID(), "name": t.Name, "resource": t.Resource})
	}
	d, id := maps.Clone(s.decisions[i]), model.NewID()
	d["active_version_id"] = id
	s.decisions[i] = d
	s.versions[id] = model.Record{"id": id, "decision_id": d["id"], "table": table}
}

// Foresee is what the next start of this program leaves in force of the database that holds st, when it declares owners: tx and shut answer for it as the
// start's own do ([Judge.Start]), and unfit has a line for each fault of a table in force, or of a first table, that this program cannot
// read. It adds to st the flows that a first install saves, at the instant of ctx. The judge is asked nothing else after it.
func (j *Judge) Foresee(ctx context.Context, st *model.StoredRules, owners []string) (tx model.Tx, shut map[string]string, unfit []string, err error) {
	s := &storedTx{decisions: slices.Clone(st.Decisions), versions: maps.Clone(st.Versions), known: st.Known}
	if j.met, err = j.meet(s); err != nil {
		return nil, nil, nil, err
	}
	first, err := j.opens(owners, st.OwnersKeys)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, t := range j.seed {
		var def any
		if t.Definition == nil || !j.met.install || len(first) == 0 && len(owners) > 0 { // (the last: owners who were there before, for whom nothing is made again)
			continue
		}
		if err := wirejson.Unmarshal(t.Definition, &def); err != nil {
			return nil, nil, nil, err
		}
		st.FlowVersions = append(st.FlowVersions, model.StoredFlow{Flow: t.Name, Definition: def, Saved: model.AtFrom(ctx)})
	}
	for _, t := range first {
		table, err := j.firstTable(t, st.Flows)
		if err != nil {
			unfit = append(unfit, faultsOf(fmt.Sprintf("the first table of %q, the entry %q of Rules, with which the start is refused", t.Resource, t.Name), err)...)
			continue
		}
		s.put(t, table)
	}
	for _, d := range s.decisions {
		resource := versionlife.Str(d, "resource")
		v, ok := s.versions[versionlife.Str(d, "active_version_id")]
		if !model.IsLive(d) || !ok || v["decision_id"] != d["id"] { // nothing is in force: [inForce]
			continue
		}
		what := tableInForce(d)
		var err error
		if resource == "" { // a value table, which evaluate computes, and checks each time
			raw, _ := json.Marshal(v["table"]) // what was decoded encodes
			_, err = checkSavedTable(j.cat, "", raw)
		} else if p, _, _, fault := j.compile(resource, v["table"]); fault != nil {
			err = fault
		} else if p.Closed != "" {
			err = errors.New(p.Closed)
		}
		if err != nil {
			unfit = append(unfit, faultsOf(what, err)...)
		}
	}
	shut, err = j.Start(s)
	return s, shut, unfit, err
}

// tableInForce names the version in force of the decision d.
func tableInForce(d model.Record) string {
	of := ""
	if r := versionlife.Str(d, "resource"); r != "" { // else a value table
		of = fmt.Sprintf(" of %q", r)
	}
	return fmt.Sprintf("the table %q%s, version %s in force", versionlife.Str(d, "name"), of, versionlife.Str(d, "active_version_id"))
}

// Notes are what whoever deploys is told of the versions in force that st holds, none of it a fault. unwritten has a line for each table and each flow that no
// person wrote ([writtenBy]), but those that core or a module of z0 gives in this release: they are known by their text, for a start that puts a table in force writes
// the same words whoever gave it. replaced names each table of a resource of core that a set of owners who are new takes the place of,
// for it differs from the one that such a set puts in force ([Judge.handed]); next says that the next start declares such a set. It is asked after [Judge.Foresee].
func (j *Judge) Notes(st *model.StoredRules) (unwritten, replaced []string, next bool, err error) {
	core, err := parseSeed(seedTables)
	if err != nil {
		return nil, nil, false, err
	}
	modules, err := seedOf(j.ofZ0)
	if err != nil {
		return nil, nil, false, err
	}
	ofZ0 := slices.Concat(core, modules)
	own, rest, err := j.handed()
	if err != nil {
		return nil, nil, false, err
	}
	handed := slices.DeleteFunc(slices.Concat(own, rest), func(t seedTable) bool { return !t.goesInForce(j.cat.Resources) })
	among := func(tables []seedTable, resource string, table any) (given, same bool) {
		for _, t := range tables {
			if resource != "" && t.isTable() && t.Resource == resource {
				given, same = true, same || versionlife.SameJSON(table, asStored(t, st.Flows))
			}
		}
		return given, same
	}
	for _, d := range st.Decisions {
		resource := versionlife.Str(d, "resource")
		v, ok := st.Versions[versionlife.Str(d, "active_version_id")]
		if !model.IsLive(d) || !ok || v["decision_id"] != d["id"] {
			continue
		}
		if from := writtenBy(versionlife.Str(v, "created_by"), versionlife.Str(v, "created_kind"), versionlife.Str(v, "reason")); from != "" {
			if _, same := among(ofZ0, resource, v["table"]); !same {
				unwritten = append(unwritten, tableInForce(d)+": "+from)
			}
		}
		if given, same := among(handed, resource, v["table"]); given && !same && ofCore(resource) {
			replaced = append(replaced, tableInForce(d))
		}
	}
	for _, f := range st.FlowVersions {
		if from := writtenBy(f.By, f.Kind, ""); f.InForce && from != "" && !slices.ContainsFunc(modules, func(t seedTable) bool {
			var def any
			return t.Definition != nil && t.Name == f.Flow && wirejson.Unmarshal(t.Definition, &def) == nil && versionlife.SameJSON(f.Definition, def)
		}) {
			unwritten = append(unwritten, fmt.Sprintf("the flow %q, version %s in force: %s", f.Flow, f.ID, from))
		}
	}
	return unwritten, replaced, len(j.met.owners) > 0, nil
}

// declaredBy is what the reason of a version says of a declaration beyond that it was one ([declaredReason]).
var declaredBy = regexp.MustCompile(` [0-9a-f]{64} \(request [^)]*\)`)

// writtenBy is where a version that no person wrote came from, as far as its row says it, and "" for one that bears the name of a person, or of an agent, which
// acts for somebody who let it in. A flow that runs is a service.
func writtenBy(by, kind, reason string) string {
	switch {
	case by != "" && kind == string(model.KindService):
		return fmt.Sprintf("written by the service %q", by)
	case by != "":
		return ""
	case reason != "":
		return "its reason says: " + declaredBy.ReplaceAllString(reason, "")
	}
	return "source unknown"
}

// asStored is the table of t as a version holds it, each flow by its id in flows; one that names a flow which is not there is that of no version.
func asStored(t seedTable, flows map[string]string) any {
	var doc any
	_ = wirejson.Unmarshal(t.Table, &doc) // CheckSeeds has read it
	table, _, _ := resolveFlowRefs(doc, func(name string) (string, bool) { id, ok := flows[name]; return id, ok })
	return table
}

// opens are the entries of the seed whose tables the start puts in force, what [Judge.meet] found being so and declared the keys of the sets of owners
// there were: as [Judge.declare] does it, in its order.
func (j *Judge) opens(owners, declared []string) (out []seedTable, err error) {
	_, key := ownersKey(owners)
	switch {
	case len(owners) > 0 && !slices.Contains(declared, key):
		j.met.owners = owners
		own, core, err := j.handed()
		if err != nil {
			return nil, err
		}
		out = slices.Concat(own, core)
	case len(owners) == 0 && j.met.install:
		out = slices.Clone(j.seed)
	case j.met.install:
		j.met.emptied = true
	}
	for _, t := range j.seed {
		if j.isFirst(t) {
			out = append(out, t)
		}
	}
	return slices.DeleteFunc(out, func(t seedTable) bool { return !t.goesInForce(j.cat.Resources) }), nil
}

// firstTable is the table of t as its save would store it: a flow that it names is the one in flows, or the one the start makes first.
func (j *Judge) firstTable(t seedTable, flows map[string]string) (any, error) {
	var doc any
	if err := wirejson.Unmarshal(t.Table, &doc); err != nil {
		return nil, err
	}
	table, fs, _ := resolveFlowRefs(doc, func(name string) (string, bool) {
		if id, ok := flows[name]; ok {
			return id, true
		}
		return model.NewID(), slices.ContainsFunc(j.seed, func(f seedTable) bool { return f.Definition != nil && f.Name == name })
	})
	if err := fs.err(); err != nil {
		return nil, err
	}
	_, err := checkVersionTable(j.cat, map[string]any{"resource": t.Resource}, map[string]any{"table": table})
	return table, err
}

// faultsOf is a line for each fault of err, the refusal of the table what.
func faultsOf(what string, err error) []string {
	var ce *condition.Error
	if !errors.As(err, &ce) || len(ce.Faults) == 0 {
		return []string{what + ": " + err.Error()}
	}
	out := make([]string, len(ce.Faults))
	for i, f := range ce.Faults {
		if f.Field != "" {
			f.Code = f.Field + ": " + f.Code
		}
		out[i] = what + ": " + f.Code + ": " + f.Detail
	}
	return out
}
