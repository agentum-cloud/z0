// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

func branchCatalogue() *catalogue {
	fields := []model.Field{{Name: "amount", Type: model.Int, Filter: true, Optional: true}, {Name: "status", Type: model.String, Optional: true}, {Name: "due", Type: model.Time, Optional: true},
		{Name: "rate", Type: model.Decimal, Precision: 12, Scale: 4, Optional: true}}
	return newCatalogue([]model.Resource{{Name: "order", Plural: "orders", Fields: fields}, {Name: "note", Plural: "notes", Fields: fields}}, nil)
}

// saysOfSkipped are the faults (code and pointer) of a definition of the steps, and the pointers of its warnings where it has no fault.
func saysOfSkipped(t *testing.T, trigger, steps string) (faults, warned []string) {
	t.Helper()
	root, _, errs := validate([]byte(`{"trigger":`+trigger+`,"steps":[`+steps+`]}`), branchCatalogue(), time.Now(), none)
	for _, e := range errs {
		faults = append(faults, e.Code+" "+strings.TrimPrefix(e.Field, base+"/steps/"))
	}
	if len(errs) > 0 {
		return faults, nil
	}
	for _, x := range maySkip(root) {
		w := x.(map[string]any)
		if w["code"] != WarnStepMayBeSkipped || w["detail"] == "" {
			t.Errorf("a warning %v", w)
		}
		warned = append(warned, strings.TrimPrefix(w["field"].(string), base+"/steps/"))
	}
	return faults, warned
}

// A reference to a step that surely did not run whenever the step that reads it runs is refused where it stands, and one to a step that may have been
// skipped is a warning there; a step that has every condition of the one it reads is told nothing. A reference that names no step before it, or what the
// trigger does not give, is refused as it was.
func TestAReferenceToAStepThatMayNotHaveRun(t *testing.T) {
	t.Parallel()
	const (
		event = `{"type":"order.create"}`
		big   = `{"field":"$input.amount","gt":100}`
		low   = `{"not":` + big + `}`
		web   = `{"field":"$input.status","eq":"web"}`
		both  = `{"all":[` + big + `,` + web + `]}`
		late  = `{"field":"$input.due","lt":{"now":"0s"}}`
		read  = `"requestBody":{"amount":"$steps.a.x"}`
		ran   = `{"field":"$steps.a.x","gt":1}`
	)
	step := func(id, when, rest string) string {
		if when != "" {
			when = `"when":` + when + `,`
		}
		return `{"stepId":"` + id + `",` + when + `"operationId":"create_note",` + rest + `}`
	}
	a := func(when string) string { return step("a", when, `"outputs":{"x":"$response.body#/amount"}`) + "," }
	b := func(when string) string { return step("b", when, read) }
	each := func(when, body string) string {
		return `{"stepId":"e","when":` + when + `,"each":{"operationId":"list_orders"},"steps":[` + body + `]}`
	}
	all := func(cs ...string) string { return `{"all":[` + strings.Join(cs, ",") + `]}` }
	const never, at = FaultStepNeverRan + " ", "1/requestBody/amount"
	for name, c := range map[string]struct{ trigger, steps, fault, warn string }{
		"the other branch":                 {event, a(big) + b(low), never + at, ""},
		"the other branch, the other way":  {event, a(low) + b(big), never + at, ""},
		"a third branch":                   {event, a(big) + b(all(low, `{"not":`+web+`}`)), never + at, ""},
		"a case of two conditions":         {event, a(both) + b(`{"not":`+both+`}`), never + at, ""},
		"a later step of such a case":      {event, a(all(both, late)) + b(`{"not":`+both+`}`), never + at, ""},
		"a number in another spelling":     {event, a(`{"field":"$input.rate","gt":1.50}`) + b(`{"not":{"gt":1.5,"field":"$input.rate"}}`), never + at, ""},
		"in a term":                        {event, a(big) + step("b", low, `"requestBody":{"amount":{"*":[2,{"ref":"$steps.a.x"}]}}`), never + "1/requestBody/amount/*/1/ref", ""},
		"in what undoes the step":          {event, a(big) + step("b", low, `"compensate":{"operationId":"create_note",`+read+`}`), never + "1/compensate/requestBody/amount", ""},
		"in a list step":                   {event, a(big) + `{"stepId":"b","when":` + low + `,"operationId":"list_notes","parameters":{"amount_gt":"$steps.a.x"}}`, never + "1/parameters/amount_gt", ""},
		"in the list of an each":           {event, a(big) + `{"stepId":"e","when":` + low + `,"each":{"operationId":"list_notes","parameters":{"amount":"$steps.a.x"}},"steps":[{"stepId":"p","operationId":"create_note"}]}`, never + "1/each/parameters/amount", ""},
		"in the body of an each":           {event, a(big) + each(web, step("b", low, read)), never + "1/steps/0/requestBody/amount", ""},
		"in the body, by the each":         {event, a(big) + each(low, step("b", "", read)), never + "1/steps/0/requestBody/amount", ""},
		"between two steps of a body":      {event, each(web, a(big)+step("b", low, read)), never + "0/steps/1/requestBody/amount", ""},
		"the whole of a when":              {event, a(big) + b(all(low, ran)), never + "1/when/all/1/field " + never + at, ""},
		"the right side in a when":         {event, a(big) + step("b", all(low, `{"field":"$input.amount","lte":{"ref":"$steps.a.x"}}`), `"requestBody":{}`), never + "1/when/all/1/lte/ref", ""},
		"a wait's record and its deadline": {event, step("a", big, `"outputs":{"id":"$response.body#/id","due":"$response.body#/due"}`) + `,{"stepId":"w","when":` + low + `,"wait":{"record":{"resource":"note","id":"$steps.a.id"},"until":{"field":"status","eq":"x"},"deadline":"$steps.a.due"}}`, never + "1/wait/record/id " + never + "1/wait/deadline", ""},

		"the opposite written by ne":          {event, a(web) + b(`{"field":"$input.status","ne":"web"}`), "", at}, // the same answer, written in another way: a warning
		"a condition that reads now":          {event, a(late) + b(`{"not":`+late+`}`), "", at},                    // the instant of b is another
		"the same condition, that reads now":  {event, a(late) + b(late), "", at},
		"any of two":                          {event, a(big) + b(`{"any":[`+low+`,`+web+`]}`), "", at},
		"under an any":                        {event, a(big) + step("b", all(low, `{"any":[`+web+`,`+ran+`]}`), `"requestBody":{}`), "", "1/when/all/1/any/1/field"},
		"under a not":                         {event, a(big) + step("b", all(low, `{"not":`+ran+`}`), `"requestBody":{}`), "", "1/when/all/1/not/field"},
		"a list that another value may match": {event, a(big) + step("b", all(low, `{"field":"$input.amount","in":[5,{"ref":"$steps.a.x"}]}`), `"requestBody":{}`), "", "1/when/all/1/in/1/ref"},
		"an end":                              {event, a(big) + step("b", low, `"end":`+ran), "", "1/end/field"},
		"no condition":                        {event, a(big) + b(""), "", at},
		"another condition":                   {event, a(big) + b(web), "", at},
		"less than the condition":             {event, a(both) + b(big), "", at},
		"an each that may be skipped":         {event, each(big, step("p", "", `"requestBody":{}`)) + `,` + step("b", "", `"requestBody":{"amount":"$steps.e.count"}`), "", at},
		"in the body, of the each's":          {event, a(big) + each(web, step("b", "", read)), "", "1/steps/0/requestBody/amount"},

		"the same condition":               {event, a(big) + b(big), "", ""},
		"the same and more":                {event, a(big) + b(both), "", ""},
		"a later step of a case of two":    {event, a(both) + b(all(both, `{"field":"$input.due","ne":null}`)), "", ""},
		"the same, of the each":            {event, a(big) + each(big, step("b", web, read)), "", ""},
		"a step with no condition":         {event, a("") + b(big), "", ""},
		"its own output":                   {event, step("a", late, `"outputs":{"x":"$response.body#/amount"},"end":`+ran+`,"compensate":{"operationId":"create_note",`+read+`}`), "", ""},
		"a reference written as a literal": {event, a(big) + step("b", low, `"requestBody":{"status":{"literal":"$steps.a.x"}}`), "", ""},

		"a later step":                     {event, step("b", "", read) + "," + strings.TrimSuffix(a(""), ","), "unknown_path 0/requestBody/amount", ""},
		"a later step, in a when":          {event, step("b", ran, `"requestBody":{}`) + "," + strings.TrimSuffix(a(""), ","), "unknown_path 0/when/field", ""},
		"no such step":                     {event, b(""), "unknown_path 0/requestBody/amount", ""},
		"no such step, in an end":          {event, step("b", "", `"end":`+ran), "unknown_path 0/end/field", ""},
		"an input, of a schedule":          {`{"schedule":{"every":"24h"}}`, step("b", "", `"requestBody":{"amount":"$input.amount"}`), "unknown_path 0/requestBody/amount", ""},
		"an input in a when of a schedule": {`{"schedule":{"every":"24h"}}`, step("b", big, `"requestBody":{}`), "unknown_path 0/when/field", ""},
		"what the trigger gives alone":     {event, step("b", `{"field":"$new.amount","gt":1}`, `"requestBody":{}`), "unknown_path 0/when/field", ""},
	} {
		faults, warned := saysOfSkipped(t, c.trigger, c.steps)
		if f, w := strings.Join(faults, " "), strings.Join(warned, " "); f != c.fault || w != c.warn {
			t.Errorf("%s: refused %q and warned %q, want %q and %q", name, f, w, c.fault, c.warn)
		}
	}
	many := step("a", big, `"outputs":{"x":"$response.body#/amount"}`)
	for i := range 99 { // 101 references: the last two in one step
		when := ran
		if i >= 97 {
			when = all(ran, ran)
		}
		many += "," + step(fmt.Sprintf("b%d", i), when, `"requestBody":{}`)
	}
	if faults, warned := saysOfSkipped(t, event, many); len(faults) != 0 || len(warned) != 100 {
		t.Errorf("%d warnings and the faults %v, want the first 100 of 101 and none", len(warned), faults)
	}
}

// A definition that is refused for its shape is read for skipped steps within the limits of one that is not: 100 steps, 16 of a body and no each in a body. What
// stands there is told beside the fault of the shape.
func TestSkippedStepsAreSoughtWithinTheLimits(t *testing.T) {
	t.Parallel()
	const (
		big    = `{"field":"$input.amount","gt":100}`
		source = `{"stepId":"a","when":` + big + `,"operationId":"create_note","outputs":{"x":"$response.body#/amount"}},`
	)
	reader := func(id string) string {
		return `{"stepId":"` + id + `","when":{"not":` + big + `},"operationId":"create_note","requestBody":{"amount":"$steps.a.x"}}`
	}
	readers := func(prefix string, n int) string {
		out := make([]string, n)
		for i := range out {
			out[i] = reader(fmt.Sprint(prefix, i))
		}
		return strings.Join(out, ",")
	}
	each := func(id, body string) string {
		return `{"stepId":"` + id + `","each":{"operationId":"list_orders"},"steps":[` + body + `]}`
	}
	for name, c := range map[string]struct {
		steps string
		want  int
		code  string
	}{
		"too many steps":        {source + readers("b", 1900), 99, faultTooLarge},
		"too many in a body":    {source + each("e", readers("b", 1900)), 16, faultTooLarge},
		"an each in a body":     {source + each("e", each("f", readers("b", 1900))+","+reader("c")), 1, faultUnknownKey},
		"eaches in one another": {source + strings.Repeat(`{"stepId":"e","each":{"operationId":"list_orders"},"steps":[`, 28) + readers("b", 1900) + strings.Repeat(`]}`, 28), 0, faultUnknownKey},
	} {
		def := []byte(`{"trigger":{"type":"order.create"},"steps":[` + c.steps + `]}`)
		if len(def) > maxBytes || len(def) < maxBytes*9/10 {
			t.Fatalf("%s: %d bytes, want just under %d", name, len(def), maxBytes)
		}
		root, _, errs := validate(def, branchCatalogue(), time.Now(), none)
		told := 0
		for _, e := range errs {
			told += btoi(e.Code == FaultStepNeverRan)
		}
		visited := 0
		skipped(root, func(string, string, bool) { visited++ })
		if visited != c.want || told != c.want || !slices.ContainsFunc(errs, func(e model.FieldError) bool { return e.Code == c.code }) {
			t.Errorf("%s: %d references visited and %d told, want %d beside %s", name, visited, told, c.want, c.code)
		}
	}
}

// The flows of the ERP read no step that may have been skipped: the save refuses none of them for it and warns of none.
func TestTheFlowsOfTheERPReadNoSkippedStep(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../../examples/erp/internal/erptest/rules/*.json")
	if err != nil {
		t.Fatal(err)
	}
	flows := 0
	var find func(file string, x any)
	find = func(file string, x any) {
		switch node := x.(type) {
		case []any:
			for _, y := range node {
				find(file, y)
			}
		case map[string]any:
			if steps, err := StepsOf(node); err == nil && len(steps) > 0 {
				flows++
				skipped(node, func(at, step string, never bool) {
					t.Errorf("%s: %s reads %s, which may be skipped (never ran: %v)", file, at, step, never)
				})
				return
			}
			for _, y := range node {
				find(file, y)
			}
		}
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var x any
		if err := json.Unmarshal(b, &x); err != nil {
			t.Fatal(err)
		}
		find(filepath.Base(file), x)
	}
	if flows < 25 {
		t.Errorf("%d flows: the test reads too few", flows)
	}
}

// Whatever the save refuses as a step that never ran would have stopped the run in every state in which the step that reads it runs, and a reference of which it
// says nothing is read in every such state: pairs of conditions made by chance, judged by the code that a run uses, an hour between two steps.
func TestWhatIsRefusedNeverRuns(t *testing.T) {
	t.Parallel()
	const seed = 7
	r := rand.New(rand.NewPCG(seed, seed))
	pick := func(of ...string) string { return of[r.IntN(len(of))] }
	atoms := []string{`{"field":"$input.amount","gt":3}`, `{"field":"$input.amount","eq":5}`, `{"field":"$input.rate","eq":5.0}`, `{"field":"$input.rate","eq":5}`, `{"field":"$input.amount","ne":5}`, `{"field":"$input.status","eq":"new"}`, `{"field":"$input.status","ne":"new"}`,
		`{"field":"$input.status","eq":null}`, `{"field":"$input.due","lt":{"now":"0s"}}`, `{"field":"$steps.p.x","gt":3}`}
	var cond func(depth int) string
	cond = func(depth int) string {
		if depth == 0 || r.IntN(2) == 0 {
			return pick(atoms...)
		}
		switch r.IntN(3) {
		case 0:
			return `{"not":` + cond(depth-1) + `}`
		case 1:
			return `{"all":[` + cond(depth-1) + `,` + cond(depth-1) + `]}`
		}
		return `{"any":[` + cond(depth-1) + `,` + cond(depth-1) + `]}`
	}
	within := func(c string) string { // c, or c beside others
		switch r.IntN(6) {
		case 0, 1:
			return c
		case 2:
			return `{"any":[` + c + `,` + cond(0) + `]}`
		case 3:
			return `{"all":[` + cond(0) + `,{"all":[` + c + `]}]}`
		}
		return `{"all":[` + c + `,` + cond(1) + `]}`
	}
	type source struct {
		step  string
		atoms []string // conditions that read it
		sends []string // and what is sent with a value of it
	}
	made := func(amount string) string {
		return `"operationId":"create_note","requestBody":{"amount":` + amount + `}`
	}
	sources := []source{
		{`"operationId":"get_note","parameters":{"id":"7c9e6679-7425-40de-944b-e07fc1f90ae7"},"outputs":{"y":"$response.body#/amount","z":"$response.body#/status"}`,
			[]string{`{"field":"$steps.s.y","eq":null}`, `{"field":"$steps.s.y","ne":null}`, `{"field":"$steps.s.y","gt":1}`, `{"field":"$input.amount","lte":{"ref":"$steps.s.y"}}`,
				`{"field":"$input.status","in":["new",{"ref":"$steps.s.z"}]}`, `{"field":"$input.status","not_in":["new",{"ref":"$steps.s.z"}]}`, `{"field":"$steps.s.z","in":["new","old"]}`, `{"field":"$steps.s.z","not_in":["x"]}`,
				`{"field":"$input.amount","lt":{"+":[{"ref":"$steps.s.y"},1]}}`, `{"field":"$input.status","intersects":{"set":[{"ref":"$steps.s.z"},"new"]}}`, `{"field":"$steps.s.z","subset":{"set":["new"]}}`},
			[]string{made(`"$steps.s.y"`), made(`{"ref":"$steps.s.y"}`), made(`{"+":[1,{"ref":"$steps.s.y"}]}`), made(`{"length":[{"ref":"$steps.s.z"}]}`)}},
		{`"operationId":"list_notes"`,
			[]string{`{"field":"$steps.s.first","eq":null}`, `{"field":"$steps.s.first","ne":null}`, `{"field":"$steps.s.first","in":["7c9e6679-7425-40de-944b-e07fc1f90ae7"]}`,
				`{"field":"$steps.s.ids","has":{"ref":"$input.id"}}`, `{"field":"$steps.s.ids","lacks":{"ref":"$input.id"}}`, `{"field":"$steps.l.ids","lacks":{"ref":"$steps.s.first"}}`,
				`{"field":"$steps.l.ids","eq":{"ref":"$steps.s.ids"}}`, `{"field":"$steps.s.ids","ne":{"ref":"$steps.l.ids"}}`},
			[]string{`"operationId":"get_note","parameters":{"id":"$steps.s.first"}`}},
	}
	o := Ops{branchCatalogue()}
	began := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	refused, silent, told := 0, 0, 0
	for range 6000 {
		c := cond(1)
		ws, wr := within(c), within(`{"not":`+c+`}`)
		if r.IntN(4) == 0 {
			wr = within(c)
		}
		if r.IntN(2) == 0 {
			ws, wr = wr, ws
		}
		src := sources[r.IntN(len(sources))]
		body := made("1")
		if r.IntN(2) == 0 {
			of := pick(src.atoms...)
			wr = `{"all":[` + wr + `,` + pick(of, of, `{"not":`+of+`}`, `{"any":[`+of+`,`+pick(atoms...)+`]}`) + `]}`
		} else {
			body = pick(src.sends...)
		}
		s := `{"stepId":"s","when":` + ws + `,` + src.step + `}`
		reader := `{"stepId":"r","when":` + wr + `,` + body + `}`
		if r.IntN(3) == 0 {
			reader = `{"stepId":"e","when":` + wr + `,"each":{"operationId":"list_orders"},"steps":[{"stepId":"r","when":` + pick(atoms...) + `,` + body + `}]}`
		}
		text := `{"trigger":{"type":"order.create"},"steps":[{"stepId":"p","when":{"field":"$input.amount","ne":null},"operationId":"get_note","parameters":{"id":"7c9e6679-7425-40de-944b-e07fc1f90ae7"},"outputs":{"x":"$response.body#/amount"}},` +
			`{"stepId":"l","operationId":"list_notes"},` + s + `,` + reader + `]}`
		root, _, errs := validate([]byte(text), o.c, began, none)
		never := slices.ContainsFunc(errs, func(e model.FieldError) bool { return e.Code == FaultStepNeverRan })
		if slices.ContainsFunc(errs, func(e model.FieldError) bool { return e.Code != FaultStepNeverRan }) {
			if errs[0].Code != "too_deep" {
				t.Fatalf("%+v: %s", errs, text)
			}
			continue
		}
		quiet := !never && strings.Contains(reader, "$steps.s.")
		for _, x := range maySkip(root) {
			quiet = quiet && !strings.HasPrefix(x.(map[string]any)["field"].(string), base+"/steps/3")
		}
		switch {
		case never:
			refused++
		case quiet:
			silent++
		default:
			told++
			continue
		}
		steps, err := StepsOf(root)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		for state := range 54 {
			in := map[string]any{"id": "7c9e6679-7425-40de-944b-e07fc1f90ae7"}
			ids := []any{}
			if n := state % 3; n > 0 {
				in["amount"] = json.Number(fmt.Sprint([]int{0, 2, 5}[n]))
				in["rate"] = in["amount"].(json.Number).String()
			}
			if n := state / 3 % 3; n > 0 {
				in["status"] = []string{"", "new", "old"}[n]
			}
			if n := state / 9 % 3; n > 0 { // between s and r, or before both
				in["due"] = began.Add(time.Duration(n*2-1) * 75 * time.Minute).Format(time.RFC3339)
			}
			var first any
			if state >= 27 {
				ids, first = []any{in["id"]}, in["id"]
			}
			out := map[string]map[string]any{"p": {"x": json.Number("5")}, "l": {"ids": []any{}, "first": nil}, "s": {"y": json.Number("5"), "z": "new", "ids": ids, "first": first}}
			if reads, ran := readerReads(t, o, root, steps, Reading{Input: in, Done: map[string]map[string]any{}}, out, began); ran && reads == never {
				t.Fatalf("seed %d: %s\nstate %v: refused %v, and where the step runs its values are there: %v", seed, text, in, never, reads)
			}
		}
	}
	if refused < 500 || silent < 100 || told < 500 {
		t.Errorf("%d refused, %d silent and %d warned: the pairs say little", refused, silent, told)
	}
}

// readerReads runs the steps as the driver decides them, the one at i an hour after the one before it, up to the step r: whether r ran, and whether each of its
// values was there.
func readerReads(t *testing.T, o Ops, def any, steps []Step, rd Reading, out map[string]map[string]any, at time.Time) (reads, ran bool) {
	t.Helper()
	runs := func(s Step, steps []Step) (bool, bool) {
		if s.When == nil {
			return true, true
		}
		is, err := Judge(s.When, at, o.FoldOf(def), o.Slots(def, steps, rd))
		return is == model.TriTrue, err == nil && is != model.TriUnknown
	}
	for _, s := range steps {
		at = at.Add(time.Hour)
		is, known := runs(s, steps)
		if !known {
			return false, false
		}
		if !is {
			continue
		}
		if s.Each != nil {
			rd.Item, rd.Each = map[string]any{"id": "x"}, s.ID
			s = s.Each.Body[0]
			at = at.Add(time.Hour)
			if is, _ = runs(s, steps); !is {
				return false, false
			}
		}
		if s.ID == "r" {
			env := o.Env(def, steps, rd, at)
			_, params := o.Values(s.Operation, s.Parameters, env)
			_, body := o.Values(s.Operation, s.Body, env)
			return params && body, true
		}
		rd.Done[s.ID] = out[s.ID]
	}
	return false, false
}
