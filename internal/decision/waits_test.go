// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// Where the word may not be given, the record is asked no question whose answer the caller may not know: the number of them, and with it the time
// of the refusal, is the same whatever a hidden field holds.
// Law: Controls.word_tells_nothing_new
func TestAWordThatMayNotBeGivenAsksTheSameWhateverAHiddenFieldHolds(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "hold", Type: model.Bool}}}
	j := New([]model.Resource{res}, nil, Options{})
	table := func(shown string) json.RawMessage {
		return json.RawMessage(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"reads","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow","fields":` + shown + `}},` +
			`{"key":"writes","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"allow"}},` +
			`{"key":"needs-a-vote","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}},` +
			`{"key":"held","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"hold","eq":true}]},"then":{"effect":"deny"}}]}`)
	}
	asked := func(shown string, hold bool) (word bool, questions int) {
		t.Helper()
		rd := inForceReads{map[string]map[string]any{"d": {"id": "d-id", "name": "d", "resource": "w", "active_version_id": "v1"}}, map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": table(shown)}}}
		rec := model.Record{"id": "1", "version": int64(1), "title": "a", "hold": hold}
		req := model.Request{Resource: "w", Op: model.OpPatch, Actor: "ana", Kind: "person", At: time.Now(), Old: rec, New: rec}
		on := model.HoldsOn(res, nil, rec)
		word, err := j.Waits("w")(t.Context(), rd, req, rec, "needs-a-vote", func(c model.Cond) (bool, error) { questions++; return on(c) })
		if err != nil {
			t.Fatal(err)
		}
		return word, questions
	}
	heldWord, held := asked(`["title"]`, true)
	freeWord, free := asked(`["title"]`, false)
	if heldWord || freeWord || held != free {
		t.Errorf("a hidden hold: the word %v after %d questions when it is set, %v after %d when it is not; want no word and as many", heldWord, held, freeWord, free)
	}
	if word, _ := asked(`["title","hold"]`, false); !word {
		t.Error("the hold is shown and not set: want the word")
	}
	if word, _ := asked(`["title","hold"]`, true); word {
		t.Error("the hold is shown and set: want no word")
	}
}

// The run that everybody else approved has a vote by somebody who is no author of the request: a count of such votes is met by it, and a count of the votes of
// authors is not.
// Law: Controls.votes_of_non_writers_wait
func TestTheVoteThatIsWaitedForIsOfNoAuthor(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}}}
	votes := model.Resource{Name: "approval", Plural: "approvals", Fields: []model.Field{{Name: "approval_request_id", Type: model.Ref, Target: "approval"}, {Name: "verdict", Type: model.String, Enum: []string{"approve", "reject"}}, {Name: "by_author", Type: model.Bool}}}
	linked := model.Link([]model.Resource{res, votes})
	j := New(linked, nil, Options{})
	word := func(byAuthor string) bool {
		t.Helper()
		table := json.RawMessage(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},` +
			`"inputs":[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":` + byAuthor + `}]}}}}],"rows":[` +
			`{"key":"everyone","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}},` +
			`{"key":"needs-a-vote","when":{"all":[{"field":"$request.action","eq":"patch"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}]}`)
		rd := inForceReads{map[string]map[string]any{"d": {"id": "d-id", "name": "d", "resource": "w", "active_version_id": "v1"}}, map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": table}}}
		if p := PlanOf(j.App(), "w", table); p.Closed != "" {
			t.Fatal(p.Closed)
		}
		rec := model.Record{"id": "1", "version": int64(1), "title": "a"}
		got, err := j.Waits("w")(t.Context(), rd, model.Request{Resource: "w", Op: model.OpPatch, Actor: "ana", Kind: "person", At: time.Now(), Old: rec, New: rec}, rec, "needs-a-vote", model.HoldsOn(linked[0], nil, rec))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if !word("false") {
		t.Error("a rule that wants the vote of somebody who is no author: want the word")
	}
	if word("true") {
		t.Error("a rule that wants the vote of an author: want no word")
	}
}

// callerFacts is a Reader that answers every fact of the caller alone with one answer.
type callerFacts struct {
	noRecords
	holds bool
}

func (c callerFacts) Holds(string, model.Cond) (bool, error) { return c.holds, nil }

// A list whose rows ask one thing of the caller (that they are a clerk) and nothing of the records listed is all of it for whoever that holds of, when
// it is asked once; and none of it is taken for all otherwise.
// Law: Controls.word_tells_nothing_new
func TestAListIsWholeByAFactOfTheCaller(t *testing.T) {
	t.Parallel()
	cat := AppOf(model.Link([]model.Resource{{Name: "clerk", Plural: "clerks", Fields: []model.Field{{Name: "who", Type: model.String}, {Name: "lead", Type: model.Bool}}}}))
	plan := func(row string) *Plan {
		t.Helper()
		p := PlanOf(cat, "clerk", []byte(`{"hit":"PRIORITY","inputs":[{"name":"mine","value":{"count":{"resource":"clerk","where":{"field":"who","eq":{"ref":"$actor.id"}}}}}],"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[`+row+`]}`))
		if p.Closed != "" {
			t.Fatal(p.Closed)
		}
		return p
	}
	const clerks = `{"key":"clerks","when":{"field":"$input.mine","gte":1},"then":{"effect":"allow"}}`
	req := model.Request{Resource: "clerk", Op: model.OpList, Actor: "ana", Kind: "person", At: time.Now()}
	for name, c := range map[string]struct {
		row         string
		holds, once bool
		want        bool
	}{
		"it holds of them":                      {clerks, true, true, true},
		"it does not":                           {clerks, false, true, false},
		"it holds, and is not asked once":       {clerks, true, false, false},
		"a row that asks nothing":               {`{"key":"all","then":{"effect":"allow"}}`, false, false, true},
		"a deny row reads a field of the clerk": {clerks + `,{"key":"no-lead","when":{"field":"lead","eq":true},"then":{"effect":"deny"}}`, true, true, false},
	} {
		if got, err := plan(c.row).shows(t.Context(), callerFacts{holds: c.holds}, req, nil, nil, nil, c.once); err != nil || got != c.want {
			t.Errorf("%s: the list is whole: %v %v, want %v", name, got, err, c.want)
		}
	}
	secret := plan(`{"key":"all","then":{"effect":"allow"}}`)
	secret.res.Fields = []model.Field{{Name: "who", Type: model.String}, {Name: "pin", Type: model.String, Secret: true}}
	for field, want := range map[string]bool{"who": true, "pin": false, model.WritersName: false} {
		if got, err := secret.shows(t.Context(), noRecords{}, req, nil, nil, []string{field}, true); err != nil || got != want {
			t.Errorf("a read of %s, in a list open to everybody: told %v %v, want %v", field, got, err, want)
		}
	}
	if got, err := plan(clerks).shows(t.Context(), noRecords{}, req, nil, nil, nil, true); err != nil || got {
		t.Errorf("a Reader that judges no fact of the caller: the list is whole: %v %v, want false", got, err)
	}
}

// The list that is asked for whoever sends a write is the one they could ask by themselves: it comes through no handler and cites no request, though the write does.
func TestTheListIsAskedAsTheirOwn(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}}}
	j := New([]model.Resource{res}, func(context.Context, model.Request) error { return nil }, Options{})
	for when, want := range map[string]bool{
		`{"field":"$request.approval_request","ne":null}`: false,
		`{"field":"$request.handler","eq":"mailer"}`:      false,
		`{"field":"$request.handler","eq":""}`:            true,
	} {
		table := json.RawMessage(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"reads","when":` + when + `,"then":{"effect":"allow"}}]}`)
		rd := inForceReads{map[string]map[string]any{"d": {"id": "d-id", "name": "d", "resource": "w", "active_version_id": "v1"}}, map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": table}}}
		s := &sight{j: j, ctx: t.Context(), rd: rd, p: j.compiled("w", table), req: model.Request{Resource: "w", Op: model.OpPatch, Actor: "ana", Kind: "person", At: time.Now(), Handler: "mailer", Approval: model.NewID()}}
		if got, err := s.whole("w"); err != nil || got != want {
			t.Errorf("a list open by %s: it is whole: %v %v, want %v", when, got, err, want)
		}
	}
}

// A path is told by the list of the resource it walks, whole or not: whoever lists every live record of it may list the deleted ones too.
func TestAPathIsToldByTheListItWalks(t *testing.T) {
	t.Parallel()
	v := condition.Value{Kind: condition.Path, Fn: "path", Resource: "folder", Field: "parent_id", Args: []condition.Value{{Kind: condition.Literal, Str: true, Text: model.NewID()}}}
	for _, whole := range []bool{true, false} {
		if got, err := (&word{sight: sight{masked: true, listed: map[string]bool{"folder": whole}}}).value(v); err != nil || got != whole {
			t.Errorf("a path over a list that is whole %t is told: %v %v", whole, got, err)
		}
	}
}

// What the caller may see: a Secret is hidden whatever the mask says, and a list that the rules refuse them is not whole, which is no error; any other error of
// the question is.
func TestASecretIsHiddenAndARefusedListIsNotWhole(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "pin", Type: model.String, Secret: true}}}
	boom := errors.New("the database is gone")
	for _, c := range []struct{ answer, want error }{{&model.Refusal{Resource: "w"}, nil}, {boom, boom}} {
		j := New([]model.Resource{res}, func(context.Context, model.Request) error { return c.answer }, Options{})
		s := &sight{j: j, ctx: t.Context(), rd: noRecords{}, p: &Plan{res: res}, masked: true, shown: map[string]bool{}, listed: map[string]bool{}}
		for field, want := range map[string]bool{"title": false, "pin": true} {
			if got, err := s.hidden(field); err != nil || got != want {
				t.Errorf("%s is hidden: %v %v, want %v", field, got, err, want)
			}
		}
		if whole, err := s.whole("w"); whole || !errors.Is(err, c.want) {
			t.Errorf("a list answered with %v is whole: %v %v, want false and %v", c.answer, whole, err, c.want)
		}
	}
}

// What refuses a step is said to somebody who asks, by the table in force, and by it alone: not to a visitor or to nobody, not while a table is put in force, not by
// a table that is closed, and not when it cannot be read.
func TestWhoAndWhatIsToldTheRowThatRefusesAStep(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}}}
	j := New([]model.Resource{res}, nil, Options{})
	table := func(field string) json.RawMessage {
		return json.RawMessage(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}},{"key":"frozen","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"` + field + `","eq":"a"}]},"then":{"effect":"deny"}}]}`)
	}
	reads := func(field string) inForceReads {
		return inForceReads{map[string]map[string]any{"d": {"id": "d-id", "name": "d", "resource": "w", "active_version_id": "v1"}}, map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": table(field)}}}
	}
	rec := model.Record{"id": "1", "version": int64(1), "title": "a"}
	ana := model.Request{Resource: "w", Op: model.OpPatch, Actor: "ana", Kind: "person", At: time.Now(), Old: rec, New: rec}
	visitor, nobody := ana, ana
	visitor.Anonymous = true
	nobody.Actor = ""
	gone := errors.New("the connection is gone")
	for name, c := range map[string]struct {
		ctx  context.Context
		rd   model.Reader
		req  model.Request
		row  string
		told bool
		err  error
	}{
		"somebody":                      {t.Context(), reads("title"), ana, "frozen", true, nil},
		"a visitor":                     {t.Context(), reads("title"), visitor, "", false, nil},
		"nobody":                        {t.Context(), reads("title"), nobody, "", false, nil},
		"while a table is put in force": {context.WithValue(t.Context(), activatingKey{}, shipped{}), reads("title"), ana, "", false, nil},
		"a table that is closed":        {t.Context(), reads("gone"), ana, "", false, nil},
		"no table":                      {t.Context(), inForceReads{}, ana, "", false, nil},
		"a database that is gone":       {t.Context(), goneReader{gone}, ana, "", false, gone},
	} {
		row, told, err := j.Tells("w")(c.ctx, c.rd, c.req, rec, model.HoldsOn(res, nil, rec))
		if row.Key != c.row || told != c.told || !errors.Is(err, c.err) {
			t.Errorf("%s: %q, told %t, %v; want %q, %t, %v", name, row.Key, told, err, c.row, c.told, c.err)
		}
	}
}

// goneReader is a Reader of a database that answers no read any more.
type goneReader struct{ err error }

func (g goneReader) Get(string, string) (map[string]any, bool, error) { return nil, false, g.err }
func (g goneReader) List(string, int, ...model.Cond) ([]map[string]any, error) {
	return nil, g.err
}
