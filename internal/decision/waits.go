// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// What waits for a second person. The rows ask for an approval with tests of the request a write cites: `$request.approval_request eq null`, and
// a count of the votes on it. A refused write waits when the same table allows it to ONE run that cites a request everybody else approved: the
// whole table is asked once more with that run's facts in place of these, so what is said to wait passes for that run by the judge's own rule.
// Lifting the rows, or each test by itself, would promise an approval that no votes make good.
//
// The word is one bit more than the 403 has, so it is given only where it tells the caller nothing new: with every test they have not been
// told put as unknown, each row is TRUE or FALSE for that run, or has no such test ([word.tells]).
// Law: Controls.waits_passes_lifted

// citedSource is the one name of the request a write cites.
const citedSource = "$request.approval_request"

// allVotes is how many votes everybody else gives: more than a row counts. A row that refuses more votes than that is left without a word.
const allVotes = "1000000"

// citedBy is how the rows of a table read the request a write cites.
type citedBy struct {
	reads  bool            // a row reads it, itself or through an input
	odd    bool            // a row compares it with something else than null: no run stands for every other, and the table gives no word
	inputs map[string]bool // the inputs that read it
}

// citations is the [citedBy] of rows, which share inputs.
func citations(rows []planRow) citedBy {
	c := citedBy{inputs: map[string]bool{}}
	if len(rows) == 0 {
		return c
	}
	reads := func(name string) bool {
		in, isInput := strings.CutPrefix(name, "$"+condition.InputSlot+".")
		return name == citedSource || isInput && c.inputs[in]
	}
	for _, in := range rows[0].inputs { // each reads the inputs before it
		eachValueName(in.Value, func(name string, _ bool) { c.inputs[in.Name] = c.inputs[in.Name] || reads(name) })
	}
	for _, r := range rows {
		if r.when == nil {
			continue
		}
		eachName(*r.when, func(name string, _ bool) { c.reads = c.reads || reads(name) })
		r.when.Atoms(func(a *condition.Node) {
			c.odd = c.odd || a.Field == citedSource && !isNullTest(*a)
			for _, v := range a.Vals {
				eachValueName(v, func(name string, _ bool) { c.odd = c.odd || name == citedSource })
			}
		})
	}
	return c
}

// Waits says of a write of resource that the rows have just refused whether it only waits for the votes of others, and whether that may be
// said ([model.Resource.Waits]): req is the request that was refused, rec the record it was judged on (the stored one, or the one the write
// leaves), row the row the refusal names ("" when it is not of this record alone) and holds judges a condition on rec. It reads, and nothing
// that judges a write reads its answer.
// Law: Controls.word_waits
func (j *Judge) Waits(resource string) model.WaitsFunc {
	return func(ctx context.Context, rd model.Reader, req model.Request, rec model.Record, row string, holds func(model.Cond) (bool, error)) (bool, error) {
		if req.Actor == "" || req.Anonymous || ctx.Value(activatingKey{}) != nil { // nobody asks, or by another table than the one in force
			return false, nil
		}
		_, p, err := j.inForce(rd, resource)
		if err != nil || p == nil || p.Closed != "" || !p.cited.reads || p.cited.odd {
			return false, err
		}
		cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
		if err != nil {
			return false, err
		}
		w := &word{sight: sight{j: j, ctx: ctx, rd: rd, p: p, req: req, cr: cr, holds: holds, once: true}, rec: rec, inputs: map[string]bool{}}
		if model.IsProbe(ctx) {
			w.probed = req.Old
		}
		if err := w.approved(); err != nil {
			return false, err
		}
		// (first what may be told: [Plan.passes] asks the hidden facts too, and the time of a refusal would tell what they are)
		if told, err := w.tells(row); err != nil || !told {
			return false, err
		}
		return w.run.passes(w.runs, cr, holds)
	}
}

// Tells is which row refuses req on the record rec as the facts told to its caller have it ([model.Resource.Tells]). A 403 names a row to whoever sends the
// request; the document of a record names it to whoever reads the record, so it says no more than that reader could compute.
// Law: Controls.refused_tells_nothing_new
func (j *Judge) Tells(resource string) model.TellsFunc {
	return func(ctx context.Context, rd model.Reader, req model.Request, rec model.Record, holds func(model.Cond) (bool, error)) (model.RowName, bool, error) {
		var none model.RowName
		if req.Actor == "" || req.Anonymous || ctx.Value(activatingKey{}) != nil { // nobody asks, or by another table than the one in force
			return none, false, nil
		}
		_, p, err := j.inForce(rd, resource)
		if err != nil || p == nil || p.Closed != "" {
			return none, false, err
		}
		cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
		if err != nil {
			return none, false, err
		}
		w := &word{sight: sight{j: j, ctx: ctx, rd: rd, p: p, req: req, cr: cr, holds: holds, once: true, probed: req.Old}, rec: rec, inputs: map[string]bool{}, run: p, runs: req}
		if m, ok := p.res.ActionByName(req.Action); ok {
			w.given = m.Input // the probe leaves them out, and the request brings them
		}
		return w.refusing()
	}
}

// refusing is the row that the told facts say refuses the request, the one a 403 names: the first deny row that is TRUE, every deny row before it settled; or
// [defaultRow], when every row is FALSE. It has no key and is told when they say that a row allows it, and not told when a row they do not settle has a part in it, or one
// that is unknown to everybody.
// Law: Controls.refused_is_so
func (w *word) refusing() (row model.RowName, told bool, err error) {
	if told, err := w.fieldsTold(); err != nil || !told {
		return row, false, err
	}
	env := FactsOf(w.p.res, w.req, w.cr).env(w.p.res)
	allowed, unsure, unknown := false, false, false // by an allow row; whether one of them is not FALSE for sure; whether a deny row is unknown
	for i := range w.p.rows {
		r := &w.p.rows[i]
		v, settled, err := w.settles(env, r)
		switch {
		case err != nil:
			return row, false, err
		case r.then.Effect != deny:
			allowed = allowed || v == model.TriTrue
			unsure = unsure || v == model.TriUnknown
		case !settled:
			return row, false, nil
		case v == model.TriTrue:
			return r.name(), true, nil
		default:
			unknown = unknown || v == model.TriUnknown
		}
	}
	switch {
	case unknown || unsure && !allowed:
		return row, false, nil
	case allowed:
		return row, true, nil
	}
	return defaultRow, true, nil
}

// settles is what the told facts make of the row r, and whether they alone do.
func (w *word) settles(env condition.Env, r *planRow) (v model.Tri, settled bool, err error) {
	if r.when == nil {
		return model.TriTrue, true, nil
	}
	f, told, err := w.blind(env, r, r.when)
	if err != nil {
		return model.TriUnknown, false, err
	}
	v, constant := model.ConstOf(f)
	if !constant {
		if v, err = triOn(w.holds, f); err != nil {
			return v, false, err
		}
	}
	return v, told || v != model.TriUnknown, nil
}

// passes says the table allows req by cr on the record holds judges, the judge's own answer ([Plan.answer], then core's test of the scope).
func (p *Plan) passes(req model.Request, cr Credential, holds func(model.Cond) (bool, error)) (bool, error) {
	f, all, ok, _, err := p.Scope(req, cr)
	if err != nil || !ok || all {
		return ok && err == nil, err
	}
	return holds(f)
}

// word is the second question about one refused request on one record.
type word struct {
	sight
	rec    model.Record
	run    *Plan           // the plan with the inputs of the run that everybody else approved
	runs   model.Request   // the request of that run
	inputs map[string]bool // whether each input is told, as far as it was asked
	given  []string        // the fields that the request brings and the probe does not know: none is told
}

// approved makes the run: it cites a request that is no record's, and each input that reads the request is what the votes on it would make it.
// Law: Controls.others_spec
func (w *word) approved() error {
	w.runs = w.req
	w.runs.Approval = model.NewID()
	run := *w.p
	run.rows = slices.Clone(w.p.rows)
	inputs := slices.Clone(run.rows[0].inputs)
	for i, in := range inputs {
		if !w.p.cited.inputs[in.Name] {
			continue
		}
		v, err := w.votes(in.Value)
		if err != nil {
			return err
		}
		inputs[i].Value = v
		w.inputs[in.Name] = true // it is the same whatever the caller has not been told
	}
	for i := range run.rows {
		run.rows[i].inputs = inputs
	}
	w.run = &run
	return nil
}

// voteFields are the fields of a vote that a run has before anybody has voted; a test of another one cannot be answered.
var voteFields = []string{"approval_request_id", "verdict", "by_author", "created_by", "created_kind", "created_via"}

// votes is what an input that reads the cited request computes for the run: of a count of votes, how many of those that everybody else gives
// it counts, and NULL (unknown) of anything else and of a count that no vote answers. A vote is an approval by one person who is not who asks, nor
// in the chain they act through, nor an author of the request. Who voted is tested with the condition itself, on a vote by a stranger and on one by each id
// the condition writes out; the writers of the record are told to nobody, and under a negation (`not {created_by intersects $request.writers}`)
// their answer is that of a voter who wrote nothing, whoever they are. An unusual condition leaves the word out, never makes it false.
// Law: Controls.votes_of_non_writers_wait
func (w *word) votes(v condition.Value) (condition.Value, error) {
	unknown := condition.Value{Kind: condition.Nil}
	if v.Kind != condition.Aggregate || model.Agg(v.Fn) != model.AggCount || v.Resource != model.ResApproval || v.Where == nil {
		return unknown, nil
	}
	c := &voteTests{}
	where, err := w.onVote(*v.Where, false, c)
	if err != nil || c.unsaid {
		return unknown, err
	}
	res := w.p.cat.Resources[model.ResApproval]
	own := append([]string{w.req.Actor}, model.ViaIDs(w.req.Via)...)
	by := func(id string) (model.Tri, error) {
		env := FactsOf(w.p.res, w.runs, w.cr).env(w.p.res)
		if request := env.Slots["request"].Rec; request["writers"] != nil { // none recorded stays unknown, as the judge reads it
			request["writers"] = []string{model.NewID()}
		}
		inHand(env, res, map[string]any{"approval_request_id": w.runs.Approval, "verdict": "approve", "by_author": false, "created_by": id, "created_kind": string(model.KindPerson)})
		f, err := where.Bind(env)
		if err != nil { // a shape of a where that no record in hand has: its answer is not known here
			return model.TriUnknown, nil //nolint:nilerr // no fault of the request, which was refused before: the word is left out
		}
		t, _ := model.ConstOf(f) // of a condition that still reads data TriUnknown
		return t, nil
	}
	switch t, err := by(model.NewID()); {
	case err != nil || t == model.TriUnknown:
		return unknown, err
	case t == model.TriTrue:
		return condition.Value{Kind: condition.Literal, Text: allVotes}, nil
	}
	n := 0
	for _, id := range slices.Compact(slices.Sorted(slices.Values(c.ids))) {
		if slices.Contains(own, id) {
			continue
		}
		t, err := by(id)
		if err != nil || t == model.TriUnknown || t == model.TriTrue && c.writers { // whether the one it names wrote the record is told to nobody
			return unknown, err
		}
		if t == model.TriTrue {
			n++
		}
	}
	return condition.Value{Kind: condition.Literal, Text: strconv.Itoa(n)}, nil
}

// voteTests is what a walk of the where of a count of votes finds: the texts it writes out (an id of a voter is one), whether it reads the
// writers of the record, and whether it reads what cannot be said of a vote nobody has given, or to this caller.
type voteTests struct {
	ids             []string
	writers, unsaid bool
}

// onVote is the where n of a count of votes, with each field of the record put as its value; neg says it is under a negation.
func (w *word) onVote(n condition.Node, neg bool, c *voteTests) (condition.Node, error) {
	if n.Op == model.All || n.Op == model.Any || n.Op == model.Not {
		n.Subs = slices.Clone(n.Subs)
		for i, s := range n.Subs {
			var err error
			if n.Subs[i], err = w.onVote(s, neg != (n.Op == model.Not), c); err != nil {
				return n, err
			}
		}
		return n, nil
	}
	if n.Op == model.Ne || n.Op == model.NotIn || n.Op == "lacks" {
		neg = !neg
	}
	c.unsaid = c.unsaid || !slices.Contains(voteFields, n.Field)
	n.Vals = slices.Clone(n.Vals)
	for i, v := range n.Vals {
		var err error
		if n.Vals[i], err = w.voteValue(v, neg, c); err != nil {
			return n, err
		}
	}
	return n, nil
}

// voteValue is [word.onVote] of one value.
func (w *word) voteValue(v condition.Value, neg bool, c *voteTests) (condition.Value, error) {
	switch {
	case v.Kind == condition.Literal && v.Str:
		c.ids = append(c.ids, v.Text)
	case v.Kind == condition.Ref && v.Slot == "request" && v.Field == "writers":
		c.writers, c.unsaid = true, c.unsaid || !neg
	case v.Kind == condition.Ref && (v.Slot == "request" || v.Slot == "actor"):
	case v.Kind == condition.Ref:
		text, ok := w.rec[v.Field].(string)
		told := v.Slot == condition.RecordSlot && ok
		if told {
			var err error
			if told, err = w.ref(v.Slot, v.Field); err != nil {
				return v, err
			}
		}
		if !told {
			c.unsaid = true
			return v, nil
		}
		c.ids = append(c.ids, text)
		return condition.Value{Kind: condition.Literal, Text: text, Str: true}, nil
	case v.Kind == condition.Aggregate || v.Kind == condition.Values || v.Kind == condition.Path:
		c.unsaid = true
	}
	v.Args = slices.Clone(v.Args)
	for i, a := range v.Args {
		var err error
		if v.Args[i], err = w.voteValue(a, neg, c); err != nil {
			return v, err
		}
	}
	return v, nil
}

// tells says the word tells the caller nothing that the refusal, which names row, and the facts told to them do not: for the run, each row is
// decided by told facts alone or reads no other; but for a deny row before the one named that reads no citation and is never unknown, which the
// refusal has said to be FALSE.
// Law: Controls.word_tells_nothing_new
func (w *word) tells(row string) (bool, error) {
	if ok, err := w.fieldsTold(); err != nil || !ok {
		return false, err
	}
	env := FactsOf(w.p.res, w.runs, w.cr).env(w.p.res)
	named := slices.IndexFunc(w.p.rows, func(r planRow) bool { return r.key == row })
	for i := range w.run.rows {
		r := &w.run.rows[i]
		_, settled, err := w.settles(env, r)
		if err != nil {
			return false, err
		}
		if !settled && (i >= named || r.then.Effect != deny || !w.sure(r.when)) {
			return false, nil
		}
	}
	return true, nil
}

// fieldsTold says which allow row gives the fields a write changes is told: no field is hidden from the caller, or no row lists any.
func (w *word) fieldsTold() (bool, error) {
	if len(FactsOf(w.p.res, w.req, w.cr).changed) == 0 || !slices.ContainsFunc(w.p.rows, func(r planRow) bool { return r.then.HasFields }) {
		return true, nil
	}
	err := w.load()
	return len(w.mask) == 0, err
}

// blind is the condition n of the row r of the run with every untold test unknown, and whether it has none.
func (w *word) blind(env condition.Env, r *planRow, n *condition.Node) (f model.Cond, told bool, err error) {
	switch n.Op {
	case model.All, model.Any, model.Not:
		subs := make([]model.Cond, len(n.Subs))
		told = true
		for i := range n.Subs {
			one := false
			if subs[i], one, err = w.blind(env, r, &n.Subs[i]); err != nil {
				return f, false, err
			}
			told = told && one
		}
		if n.Op == model.Not {
			return model.CondNot(subs[0]), told, nil
		}
		return model.Fold(n.Op, subs...), told, nil
	}
	if told, err = w.told(n); err != nil || !told {
		return model.CondTri(model.TriUnknown), false, err
	}
	f, err = w.run.bindNode(env, r.inputs, n)
	return f, true, err
}

// told says the caller could compute the atom n by reads they may already make, or that it speaks of them alone.
func (w *word) told(n *condition.Node) (bool, error) {
	if n.Field == "$request.writers" {
		return w.tried != nil || ofOwn(*n), nil
	}
	if ok, err := w.name(n.Field); err != nil || !ok {
		return false, err
	}
	return w.values(n.Vals)
}

// ofOwn says the atom n tests the writers of the record against the caller's own id or chain alone: its answer is the same whoever else wrote.
// Law: Controls.own_writers_test_names_nobody
func ofOwn(n condition.Node) bool {
	if n.Op != model.Intersects && n.Op != "has" && n.Op != "lacks" {
		return false
	}
	own := func(v condition.Value) bool {
		return v.Kind == condition.Ref && v.Slot == "actor" && (v.Field == "id" || v.Field == "via")
	}
	v := n.Vals[0]
	return own(v) || v.Kind == condition.SetVal && v.Fn == "set" && !slices.ContainsFunc(v.Args, func(a condition.Value) bool { return !own(a) })
}

// name is told of a name a condition reads: a field of the record, or $slot.f.
func (w *word) name(name string) (bool, error) {
	if rest, ok := strings.CutPrefix(name, "$"); ok {
		slot, f, _ := strings.Cut(rest, ".")
		return w.ref(slot, f)
	}
	return w.ref(condition.RecordSlot, name)
}

// ref is told of a reference: what the request says of the caller and of itself is theirs; a field of the record is when their get shows it.
func (w *word) ref(slot, f string) (bool, error) {
	switch slot {
	case "actor":
		return true, nil
	case "request":
		return f != "writers" || w.tried != nil, nil // (in a trial they are said, as every fact is)
	case "new", "old", condition.RecordSlot:
		if w.made {
			return true, nil
		}
		if slot != "old" && slices.Contains(w.given, f) {
			return false, nil
		}
		if slot == "new" && w.req.Op == model.OpCreate { // the caller's own body
			return true, nil
		}
		no, err := w.hidden(f)
		return !no, err
	case condition.InputSlot:
		return w.input(f)
	}
	return false, nil
}

// input is told of the input of that name; each reads the inputs before it alone.
func (w *word) input(name string) (bool, error) {
	if v, asked := w.inputs[name]; asked {
		return v, nil
	}
	for _, in := range w.run.rows[0].inputs {
		if in.Name == name {
			ok, err := w.value(in.Value)
			w.inputs[name] = ok
			return ok, err
		}
	}
	return false, nil
}

func (w *word) values(vs []condition.Value) (bool, error) {
	for _, v := range vs {
		if ok, err := w.value(v); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// value is told of a value. A read of records is when the caller could make it by their own list ([sight.reads]), or when it says no more than how many of
// them are about the caller ([pinned]); what it compares them with is told in either case. A path walks whatever is there, so the whole list
// has to be theirs: with the deleted records, which whoever lists the live ones may list too.
func (w *word) value(v condition.Value) (bool, error) {
	if v.Kind == condition.Ref {
		return w.ref(v.Slot, v.Field)
	}
	if ok, err := w.values(v.Args); err != nil || !ok {
		return false, err
	}
	switch {
	case v.Resource == "":
		return true, nil
	case v.Kind == condition.Path:
		return w.whole(v.Resource)
	}
	fields := []string{v.Field} // that it reads ("" of a count)
	if v.Where != nil {
		var err error
		ok := true
		v.Where.Atoms(func(a *condition.Node) {
			if !strings.HasPrefix(a.Field, "$") {
				fields = append(fields, a.Field)
			} else if ok && err == nil {
				ok, err = w.name(a.Field)
			}
			for _, x := range a.Vals {
				if ok && err == nil {
					ok, err = w.value(x)
				}
			}
		})
		if err != nil || !ok || w.once && pinned(w.run.cat.Resources[v.Resource], v) {
			return ok && err == nil, err
		}
	}
	return w.reads(v.Resource, v.Where, fields)
}

// pinned says v, a read of res with a where, counts the records about the caller and says nothing else of them: its where gives a field
// their id ([ownTest]), and none is of another field. That it is told is decided and no theorem: the number has the records about the caller that their list
// may hide (Controls.bare_own_count_tells), and nothing of a record about somebody else.
// Law: Controls.own_read_of_own_records
func pinned(res model.Resource, v condition.Value) bool {
	if v.Kind != condition.Aggregate || model.Agg(v.Fn) != model.AggCount {
		return false
	}
	field := ownTest(res, v.Where)
	alone := field != ""
	v.Where.Atoms(func(a *condition.Node) {
		alone = alone && (strings.HasPrefix(a.Field, "$") || a.Field == field)
	})
	return alone
}

// sure says the condition n reads no citation and is TRUE or FALSE whatever the record holds, and the same of the stored record and of the one
// the write leaves: each atom compares, with texts, numbers and nulls written out, a field that is never empty and that the write leaves as it
// is, or a fact of the request that is never missing.
func (w *word) sure(n *condition.Node) bool {
	ok := true
	n.Atoms(func(a *condition.Node) {
		slot, name, bound := strings.Cut(a.Field, ".")
		switch {
		case !bound || slot == "$old" && w.req.Old != nil:
			if !bound {
				name = a.Field
			}
			f, _ := w.p.res.Field(name)
			ok = ok && (isNullTest(*a) || !nullable(w.p.res, name))
			if w.req.Old != nil && w.req.New != nil {
				ok = ok && model.SameValue(f, w.req.Old[name], w.req.New[name])
			}
		default:
			ok = ok && slices.Contains([]string{"$request.action", "$request.kind", "$request.anonymous", "$request.handler", "$actor.present"}, a.Field)
		}
		ok = ok && (isNullTest(*a) || !slices.ContainsFunc(a.Vals, func(v condition.Value) bool { return v.Kind != condition.Literal }))
	})
	return ok
}
