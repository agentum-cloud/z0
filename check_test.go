// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/agentum-cloud/z0/internal/platform"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

// `<app> check` (docs/deploy.md). What it says is held against what the new build then does on that very database: it is started, and what check named is
// closed or stops, or the start is refused; what it did not name is open.

// Umbrella is a resource of two builds: lost is what the new one has not any more of the old.
type Umbrella struct {
	Schema
	lost string
}

func (b Umbrella) Fields() []Field {
	states := []string{"open", "approved", "void"}
	if b.lost == "void" {
		states = states[:2]
	}
	fs := []Field{String("n").MaxLen(20), Enum("status").Values(states...).Default("open").Filter()}
	if b.lost != "note" {
		fs = append(fs, String("note").MaxLen(20).Optional().Filter())
	}
	return fs
}

func (b Umbrella) Actions() []Action {
	name := "approve"
	if b.lost == name {
		name = "accept"
	}
	return []Action{Act(name).Sets("status", "approved").From("open")}
}

// Cloakroom is a resource that the new build may have dropped whole.
type Cloakroom struct{ Schema }

func (Cloakroom) Fields() []Field {
	return []Field{String("n").MaxLen(20), String("owner").MaxLen(40).Optional().Filter()}
}

// umbrellaRow is a row of the table of umbrella, beside the one that lets everybody do everything.
func umbrellaRow(key, when, then string) string {
	return firstTableOf("umbrella", allowRow, `{"key":"`+key+`","when":`+when+`,"then":`+then+`}`)
}

// firstTableOf is the seed entry of the table of resource with rows.
func firstTableOf(resource string, rows ...string) string {
	t := tableOf("[" + strings.Join(rows, ",") + "]")
	if strings.Contains(strings.Join(rows, ""), `"fields"`) {
		t["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
	}
	b, _ := json.Marshal(t)
	return fmt.Sprintf(`{"name":"%ss","resource":%q,"table":%s}`, resource, resource, b)
}

const deny = `{"effect":"deny"}`

// look runs check as the program of schemas and opts and gives its exit code and the lines of its findings. It must leave every row as it was.
func look(t *testing.T, u, owners string, schemas []Interface, opts ...Option) (code int, found []string, errs string) {
	t.Helper()
	instances := func() int { return countOf(t, u, `SELECT count(*) FROM z0_outbox_instances`) }
	before, were := ledger(t, u), instances()
	code, out, errs := lookOnly(t, u, owners, schemas, opts...)
	if now := ledger(t, u); now != before || instances() != were {
		t.Errorf("check wrote something:\n%s\nwas\n%s", now, before)
	}
	for l := range strings.Lines(out) {
		if !strings.HasPrefix(l, "z0: check: ") {
			found = append(found, strings.TrimSuffix(l, "\n"))
		}
	}
	if (code == 1) != (len(found) > 0) || code == 0 && errs != "" {
		t.Errorf("exit %d with the findings %q: %q", code, found, errs)
	}
	return code, found, errs
}

// lookOnly is look with what check wrote as it is, but for the notes of who wrote what is in force, which stand behind the rest ([notes]).
func lookOnly(t *testing.T, u, owners string, schemas []Interface, opts ...Option) (code int, out, errs string) {
	t.Helper()
	code, out, _, errs = lookAll(t, u, owners, schemas, opts...)
	return code, out, errs
}

// The two lines that the notes stand under.
const (
	unwrittenHead = "z0: check: in force and written by no person, as far as the rows say: "
	replacedHead  = "tables that come with this program in the place of these: "
)

// notes runs check, which must be code, and gives what is under each of the two lines.
func notes(t *testing.T, u, owners string, code int, schemas []Interface, opts ...Option) (unwritten, replaced []string, next bool) {
	t.Helper()
	before := ledger(t, u)
	got, _, notes, errs := lookAll(t, u, owners, schemas, opts...)
	if got != code || ledger(t, u) != before {
		t.Errorf("exit %d, want %d, and nothing written: %s", got, code, errs)
	}
	var to *[]string
	for l := range strings.Lines(notes) {
		switch l = strings.TrimSuffix(l, "\n"); {
		case strings.HasPrefix(l, unwrittenHead):
			to = &unwritten
		case strings.Contains(l, replacedHead):
			to, next = &replaced, strings.HasPrefix(l, "z0: check: the next start declares owners that are new here")
		case to != nil && strings.HasPrefix(l, "z0: check:   "):
			*to = append(*to, strings.TrimPrefix(l, "z0: check:   "))
		default:
			t.Errorf("a line that is no note: %q", l)
		}
	}
	return unwritten, replaced, next
}

func lookAll(t *testing.T, u, owners string, schemas []Interface, opts ...Option) (code int, out, notes, errs string) {
	t.Helper()
	var o, e syncBuffer
	code = run(t.Context(), []string{"check"}, envOf("DATABASE_URL", u, "Z0_OWNER", owners), nil, &o, &e, schemas, opts...)
	for _, secret := range []string{"postgres://", ":z0@", "s3cret"} { // the password and the URL
		if strings.Contains(o.String()+e.String(), secret) {
			t.Errorf("the output holds %q of the address: %s%s", secret, o.String(), e.String())
		}
	}
	out = o.String()
	// The mode is a separate line. Check it before comparing the findings as before.
	if code != 2 {
		const mode = "z0: check: single database login. Application SQL can change rules and flows. See docs/deploy.md for two logins.\n"
		if strings.Count(out, mode) != 1 {
			t.Errorf("expected one single-login warning in %q", out)
		}
		out = strings.Replace(out, mode, "", 1)
	}
	at := len(out)
	for _, head := range []string{unwrittenHead, replacedHead} {
		if i := strings.Index(out, head); i >= 0 {
			at = min(at, strings.LastIndex(out[:i], "\n")+1)
		}
	}
	return code, out[:at], out[at:], e.String()
}

// tells asks that there is a finding for each of wants, which holds every part of it (between bars), and no other.
func tells(t *testing.T, found []string, wants ...string) {
	t.Helper()
	if len(found) != len(wants) {
		t.Errorf("%d findings, want %d:\n%s", len(found), len(wants), strings.Join(found, "\n"))
	}
	for _, want := range wants {
		if !slices.ContainsFunc(found, func(f string) bool {
			return !slices.ContainsFunc(strings.Split(want, "|"), func(part string) bool { return !strings.Contains(f, part) })
		}) {
			t.Errorf("no finding says %q:\n%s", want, strings.Join(found, "\n"))
		}
	}
}

// opens says whether ann may make a record of resource in a.
func opens(t *testing.T, a *App, resource string) bool {
	t.Helper()
	err := ownerAs(t, a, "ann", func(tx Tx) error { _, err := tx.Create(resource, map[string]any{"n": "x"}); return err })
	if err != nil && !errors.Is(err, ErrForbidden) {
		t.Errorf("a create of %s: %v", resource, err)
	}
	return err == nil
}

// oldBuild installs the program of umbrella, cloakroom and harbour with the seed entries given and leaves it stopped: what a deploy finds.
func oldBuild(t *testing.T, entries ...string) (u string, a *App) {
	t.Helper()
	pgtest.Own(t)
	var o, e syncBuffer
	schemas := []Interface{Umbrella{}, Cloakroom{}, Harbour{}}
	if code := run(t.Context(), []string{"ddl"}, envOf(), nil, &o, &e, schemas); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	u = fromDDL(t, o.String())
	a, err := port(t, u, "ann", schemas, seedOf(append(entries, harbourTable)...), withTuning(tuneOf(t)))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"umbrella", "cloakroom", "harbour"} {
		if !opens(t, a, r) {
			t.Errorf("%s is closed in the build that runs", r)
		}
	}
	return u, a
}

func TestCheckNamesATableTheNewBuildCannotRead(t *testing.T) {
	t.Parallel()
	cloakrooms := firstTableOf("cloakroom", allowRow)
	for name, c := range map[string]struct {
		umbrella, cloakroom string // the entries of the tables of the build that runs
		schemas             []Interface
		wants               []string
		closed              []string
	}{
		"a dropped field in a condition": {umbrellaRow("noted", `{"all":[{"field":"$request.action","eq":"delete"},{"field":"note","eq":"secret-word"}]}`, deny), cloakrooms,
			[]Interface{Umbrella{lost: "note"}, Cloakroom{}, Harbour{}}, []string{`the table "umbrellas" of "umbrella", version |/rows/1/when|"note"`}, []string{"umbrella"}},
		"a dropped field in a mask": {firstTableOf("umbrella", `{"key":"part","when":{"field":"$request.action","ne":null},"then":{"effect":"allow","fields":["n","note"]}}`), cloakrooms,
			[]Interface{Umbrella{lost: "note"}, Cloakroom{}, Harbour{}}, []string{`"umbrella"|/rows/0/then/fields/1|"note"`}, []string{"umbrella"}},
		"a dropped field in a transition": {umbrellaRow("noting", `{"all":[{"field":"$old.note","eq":null},{"field":"$new.note","ne":null}]}`, deny), cloakrooms,
			[]Interface{Umbrella{lost: "note"}, Cloakroom{}, Harbour{}}, []string{`"umbrella"|/rows/1/when|"note"|/all/0`, `"umbrella"|/rows/1/when|"note"|/all/1`}, []string{"umbrella"}},
		"a renamed action": {umbrellaRow("nobody", `{"field":"$request.action","eq":"approve"}`, deny), cloakrooms,
			[]Interface{Umbrella{lost: "approve"}, Cloakroom{}, Harbour{}}, []string{`"umbrella"|/rows/1/when|"approve"`}, []string{"umbrella"}},
		"a dropped resource": {umbrellaRow("none", `{"field":"n","eq":"zz"}`, deny), cloakrooms,
			[]Interface{Umbrella{}, Harbour{}}, []string{`the table "cloakrooms" of "cloakroom"|no resource "cloakroom"`}, []string{"cloakroom"}},
		"a dropped resource that another table counts": {strings.Replace(umbrellaRow("none", `{"field":"$input.many","gt":100}`, deny), `"rows"`,
			`"inputs":[{"name":"many","value":{"count":{"resource":"cloakroom","where":{"field":"owner","eq":{"ref":"$actor.id"}}}}}],"rows"`, 1), cloakrooms,
			[]Interface{Umbrella{}, Harbour{}}, []string{`"cloakrooms"|no resource "cloakroom"`, `"umbrella"|/inputs|no resource "cloakroom" to read`, `"umbrella"|/inputs|"owner"`}, []string{"cloakroom", "umbrella"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u, a := oldBuild(t, c.umbrella, c.cloakroom)
			// a draft that does not fit is nobody's trouble yet
			if err := ownerAs(t, a, "ann", func(tx Tx) error {
				_, err := tx.Create("decision_version", map[string]any{"decision_id": oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'cloakroom'`),
					"table": tableOf(`[` + allowRow + `,{"key":"d","when":{"field":"owner","eq":"x"},"then":{"effect":"deny"}}]`)})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			a.Close()
			opts := []Option{seedOf(harbourTable)}
			if code, found, _ := look(t, u, "ann", []Interface{Umbrella{}, Cloakroom{}, Harbour{}}, opts...); code != 0 {
				t.Errorf("the build that ran: exit %d, %q", code, found)
			}
			code, found, _ := look(t, u, "ann", c.schemas, opts...)
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			tells(t, found, c.wants...)

			next, err := port(t, u, "ann", c.schemas, opts...)
			if err != nil {
				t.Fatalf("the new build: %v", err)
			}
			if name == "a dropped resource" { // what docs/deploy.md gives whoever runs the database, for no owner can take the table away
				defer func() {
					const page = "docs/operating.md"
					exec(t, u, docBlock(t, page, "right before the switch, for it closes the resource", "sql", "receipt", "cloakroom"))
					if code, found, _ := look(t, u, "ann", c.schemas, opts...); code != 0 {
						t.Errorf("after the table is taken away: exit %d, %q", code, found)
					}
					exec(t, u, docBlock(t, page, "take that back **before** you start it", "sql", "receipt", "cloakroom"))
					before := []Interface{Umbrella{}, Cloakroom{}, Harbour{}}
					if code, found, _ := look(t, u, "ann", before, opts...); code != 0 {
						t.Errorf("the way back: exit %d, %q", code, found)
					}
					if back, err := port(t, u, "ann", before, opts...); err != nil || !opens(t, back, "cloakroom") || !opens(t, back, "umbrella") {
						t.Errorf("the version before the drop shuts somebody out: %v", err)
					}
				}()
			}
			for _, r := range []string{"umbrella", "cloakroom", "harbour"} {
				if _, there := next.peers[r]; there && opens(t, next, r) == slices.Contains(c.closed, r) {
					t.Errorf("%s in the new build: open %t, and check closed %q", r, opens(t, next, r), c.closed)
				} else if !there {
					w := httptest.NewRecorder()
					next.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/"+r+"s", nil))
					if w.Code != 404 || !slices.Contains(c.closed, r) {
						t.Errorf("%s, which is gone: %d", r, w.Code)
					}
				}
			}
		})
	}
}

// On the way back from a version that brought a resource, the old one is told that it has no such resource, in the line of that resource's table alone, and
// serves all it had: what docs/deploy.md says of that line.
func TestCheckOfTheVersionBeforeAResourceCame(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	runs(t, u, crew(crewNeeds, sailorTable, lookoutTable)).Close()
	code, found, _ := lookCrew(t, u, "ann")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	tells(t, found, `the table "sailors" of "sailor"|: the app has no resource "sailor"`, `the table "lookouts" of "lookout"|: the app has no resource "lookout"`)
	if !opens(t, runs(t, u), "harbour") {
		t.Error("the version before shuts somebody out")
	}
	b, err := os.ReadFile("docs/deploy.md")
	if err != nil || !strings.Contains(string(b), "`the app has no resource`, in the line of the table of that resource,") {
		t.Errorf("the page does not say what the line means: %v", err)
	}
}

// What serve refuses of its environment and of a plugin's SQL before it opens a port is a 2.
func TestCheckRefusesWhatServeRefuses(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	_, sql := WithPlugin(Plugin{Name: "bad", SQL: func([]Interface) (string, error) { return "", errors.New("no file") }})
	for name, c := range map[string]struct {
		env  []string
		opts []Option
	}{
		"Z0_SCHEMA_CHECK":       {[]string{"Z0_SCHEMA_CHECK", "no"}, nil},
		"Z0_ALLOWED_HOSTS":      {[]string{"Z0_ALLOWED_HOSTS", "*.example.com"}, nil},
		"Z0_TRUSTED_ORIGINS":    {[]string{"Z0_TRUSTED_ORIGINS", "example.com"}, nil},
		"Z0_LISTEN":             {[]string{"Z0_LISTEN", "bad"}, nil},
		"PORT":                  {[]string{"PORT", "x"}, nil},
		"Z0_ALLOW_NO_SIGN_IN":   {[]string{"Z0_ALLOW_NO_SIGN_IN", "yes"}, nil},
		"Z0_SETTINGS":           {[]string{"Z0_SETTINGS", `{"no.such":1}`}, nil},
		"the SQL of the plugin": {nil, []Option{sql}},
	} {
		for _, command := range []string{"serve", "check"} {
			var o, e syncBuffer
			code := run(t.Context(), []string{command}, envOf(append([]string{"DATABASE_URL", u, "Z0_OWNER", "ann"}, c.env...)...), nil, &o, &e,
				[]Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, c.opts...)...)
			if code == 0 || command == "check" && code != 2 || o.String() != "" || !strings.Contains(e.String(), name) {
				t.Errorf("%s of %s: exit %d %q %q", command, name, code, o.String(), e.String())
			}
		}
	}
}

// A draft that this program does not fit is no finding: nothing judges by it.
func TestCheckLeavesDraftsAlone(t *testing.T) {
	t.Parallel()
	u, a := oldBuild(t, firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow))
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		_, err := tx.Create("decision_version", map[string]any{"decision_id": oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'umbrella'`),
			"table": tableOf(`[{"key":"d","when":{"field":"note","eq":"x"},"then":{"effect":"deny"}}]`)})
		if err != nil {
			return err
		}
		f, err := tx.Create("flow", map[string]any{"name": "later"})
		if err != nil {
			return err
		}
		_, err = tx.Create("flow_version", map[string]any{"flow_id": f["id"], "definition": defOfJSON(t, approves)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	for _, lost := range []string{"note", "approve"} {
		schemas := []Interface{Umbrella{lost: lost}, Cloakroom{}, Harbour{}}
		if code, found, errs := look(t, u, "ann", schemas, seedOf(harbourTable)); code != 0 {
			t.Errorf("without %s: exit %d, %q %s", lost, code, found, errs)
		}
		if next, err := port(t, u, "ann", schemas, seedOf(harbourTable)); err != nil || !opens(t, next, "umbrella") {
			t.Errorf("the build without %s: %v", lost, err)
		}
	}
}

const (
	approves = `{"trigger":{"type":"umbrella.create"},"steps":[{"stepId":"a","operationId":"approve_umbrella","parameters":{"id":"$input.id"}}]}`
	waits    = `{"trigger":{"type":"umbrella.create"},"steps":[{"stepId":"w","wait":{"record":{"resource":"umbrella","id":"$input.id"},"until":{"field":"note","eq":"done"},"timeout":"24h"}}]}`
	judges   = `{"trigger":{"type":"umbrella.create","criteria":{"field":"$input.note","eq":"go"}},"steps":[{"stepId":"a","operationId":"get_umbrella","parameters":{"id":"$input.id"}}]}`
	reads    = `{"trigger":{"type":"cloakroom.create"},"steps":[{"stepId":"a","operationId":"get_cloakroom","parameters":{"id":"$input.id"}}]}`
)

func defOfJSON(t *testing.T, s string) (def map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), &def); err != nil {
		t.Fatal(err)
	}
	return def
}

func flowSeed(name, def string) string { return `{"name":"` + name + `","definition":` + def + `}` }

// incident waits for the incident of a run of the flow.
func incident(t *testing.T, u, flow, want string) {
	t.Helper()
	eventually(t, "a run of "+flow+" stops with "+want, func() bool {
		return countOf(t, u, `SELECT count(*) FROM flow_runs r JOIN flows f ON f.id = r.flow_id WHERE f.name = $1 AND r.status = 'incident' AND r.incident_code = $2`, flow, want) == 1
	})
}

func TestCheckNamesAFlowThatCallsWhatIsGone(t *testing.T) {
	t.Parallel()
	u, a := oldBuild(t, firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow), flowSeed("late", approves))
	eventually(t, "the run of the old build ends", func() bool { return countOf(t, u, `SELECT count(*) FROM flow_runs WHERE status = 'completed'`) == 1 })
	a.Close()
	schemas := []Interface{Umbrella{lost: "approve"}, Cloakroom{}, Harbour{}}
	_, found, _ := look(t, u, "ann", schemas, seedOf(harbourTable))
	tells(t, found, `the flow "late", version `+oneText(t, u, `SELECT active_version_id::text FROM flows`)+` in force|/steps/0/operationId: unknown_operation: "approve_umbrella"`)

	next, err := port(t, u, "ann", schemas, seedOf(harbourTable), withTuning(tuneOf(t)))
	if err != nil {
		t.Fatal(err)
	}
	opens(t, next, "umbrella")
	incident(t, u, "late", "operation_gone")
}

// The criteria of a trigger are judged in every write they watch, so one that names what is gone refuses each.
func TestCheckNamesATriggerThatRefusesEveryWrite(t *testing.T) {
	t.Parallel()
	u, a := oldBuild(t, firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow), flowSeed("go", judges))
	a.Close()
	schemas := []Interface{Umbrella{lost: "note"}, Cloakroom{}, Harbour{}}
	_, found, _ := look(t, u, "ann", schemas, seedOf(harbourTable))
	tells(t, found, `the flow "go"|/trigger/criteria/field|"note"`)
	next, err := port(t, u, "ann", schemas, seedOf(harbourTable))
	if err != nil {
		t.Fatal(err)
	}
	if err := ownerAs(t, next, "ann", func(tx Tx) error { _, err := tx.Create("umbrella", map[string]any{"n": "x"}); return err }); err == nil {
		t.Error("the new build takes a umbrella")
	}
}

// A version that is not in force any more is still followed by the runs that began on it.
func TestCheckNamesAnOldVersionThatARunFollows(t *testing.T) {
	t.Parallel()
	tuneOf(t).FlowWaitPoll.Set(100 * time.Millisecond)
	u, a := oldBuild(t, firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow), flowSeed("wait", waits))
	old := oneText(t, u, `SELECT active_version_id::text FROM flows`)
	eventually(t, "the run waits", func() bool { return countOf(t, u, `SELECT count(*) FROM flow_waits WHERE status = 'waiting'`) == 1 })
	flow := oneText(t, u, `SELECT id::text FROM flows`)
	for range 2 { // two versions after it, that name nothing of umbrella
		var v map[string]any
		if err := ownerAs(t, a, "ann", func(tx Tx) (err error) {
			v, err = tx.Create("flow_version", map[string]any{"flow_id": flow, "definition": defOfJSON(t, reads)})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := ownerAs(t, a, "ann", func(tx Tx) error {
			_, err := tx.Action("flow", flow, "activate", map[string]any{"active_version_id": v["id"]})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	schemas := []Interface{Umbrella{lost: "note"}, Cloakroom{}, Harbour{}}
	_, found, _ := look(t, u, "ann", schemas, seedOf(harbourTable))
	tells(t, found, `the flow "wait", version `+old+` (unfinished runs: 1)|/steps/0/wait/until/field|"note"`)
	if _, err := port(t, u, "ann", schemas, seedOf(harbourTable), withTuning(tuneOf(t))); err != nil {
		t.Fatal(err)
	}
	incident(t, u, "wait", "driver")
	// ended by a person, the run follows nothing
	exec(t, u, `UPDATE flow_runs SET status = 'terminated'`)
	if code, found, _ := look(t, u, "ann", schemas, seedOf(harbourTable)); code != 0 {
		t.Errorf("after the run has ended: exit %d, %q", code, found)
	}
}

// A value table is judged as well: a step or a client that computes it is answered that it cannot be.
func TestCheckNamesAValueTable(t *testing.T) {
	t.Parallel()
	u, a := oldBuild(t, firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow))
	var id string
	for _, name := range []string{"rebate", "discount"} { // of one text: each is named
		if err := ownerAs(t, a, "ann", func(tx Tx) error {
			d, err := tx.Create("decision", map[string]any{"name": name})
			if err != nil {
				return err
			}
			id, _ = d["id"].(string)
			_, err = tx.Create("decision_version", map[string]any{"decision_id": id, "table": map[string]any{"hit": "FIRST",
				"inputs":  []any{map[string]any{"name": "many", "value": map[string]any{"count": map[string]any{"resource": "umbrella", "where": map[string]any{"field": "note", "eq": "x"}}}}},
				"outputs": []any{map[string]any{"name": "percent", "type": "int"}}, "default": map[string]any{"percent": 0},
				"rows": []any{map[string]any{"key": "r", "when": map[string]any{"field": "$input.many", "gt": 3}, "then": map[string]any{"percent": 5}}}}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		activateBy(t, a, id, oneText(t, u, `SELECT id::text FROM decision_versions WHERE decision_id = '`+id+`'`))
	}
	// a flow in force that computes it holds its id, and fits: what it computes is named by itself
	var flow, version string
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		f, err := tx.Create("flow", map[string]any{"name": "computes"})
		if err != nil {
			return err
		}
		flow, _ = f["id"].(string)
		v, err := tx.Create("flow_version", map[string]any{"flow_id": flow, "definition": defOfJSON(t,
			`{"steps":[{"stepId":"e","operationId":"evaluate_decision","parameters":{"id":"discount"},"requestBody":{"inputs":{}}}]}`)})
		version, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		_, err := tx.Action("flow", flow, "activate", map[string]any{"active_version_id": version})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	schemas := []Interface{Umbrella{lost: "note"}, Cloakroom{}, Harbour{}}
	_, found, _ := look(t, u, "ann", schemas, seedOf(harbourTable))
	tells(t, found, `the table "discount", version |/inputs|"note"`, `the table "rebate", version |/inputs|"note"`)
	next, err := port(t, u, "ann", schemas, seedOf(harbourTable))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "http://localhost/decisions/"+id+"/evaluate", strings.NewReader(`{"inputs":{}}`))
	r.Header.Set("Content-Type", "application/json")
	next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), "ann")))
	if w.Code != 422 || !strings.Contains(w.Body.String(), "undetermined") {
		t.Errorf("the new build computes it: %d %s", w.Code, w.Body)
	}
}

// lookCrew is look as the application of harbour with opts, for owners, as runs and turnedAway start it.
func lookCrew(t *testing.T, u, owners string, opts ...Option) (int, []string, string) {
	t.Helper()
	return look(t, u, owners, []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, opts...)...)
}

// The Needs are asked of the tables that will be in force after the first start, and that start does what check said: it goes on, or is refused.
func TestCheckAsksTheNeedsOfTheTablesThatWillBeInForce(t *testing.T) {
	t.Parallel()
	const sailor, none = `the handler "crew" has no row|sailor|create|the start is refused`, "no table of sailor is in force"
	people := firstTable("sailor", "people", `{"field":"$request.kind","eq":"person"}`)
	installed := func(t *testing.T) string { u := fromDDL(t, crewDDL(t)); runs(t, u).Close(); return u }
	older := func(name string) func(*testing.T) string {
		return func(t *testing.T) string { return oldDB(t, name) }
	}
	for name, c := range map[string]struct {
		db     func(t *testing.T) string
		owners string
		opts   []Option
		wants  []string
	}{
		"met by the first table of a new module":         {installed, "ann", []Option{crew(crewNeeds, sailorTable, lookoutTable)}, nil},
		"met by the application's table of a new module": {installed, "ann", []Option{seedOf(firstTable("sailor", "app", "")), crew(crewNeeds, people)}, nil},
		"a new module with no table":                     {installed, "ann", []Option{crew(crewNeeds, lookoutTable)}, []string{sailor + "|" + none}},
		"a new module whose table lacks the row":         {installed, "ann", []Option{crew(crewNeeds, people)}, []string{sailor + "|no row of the table of sailor"}},
		"a new module whose table names nothing":         {installed, "ann", []Option{crew(nil, firstTable("sailor", "k", `{"field":"rank","eq":"x"}`))}, []string{`the first table of "sailor", the entry "sailors"|"rank"`}},
		"a new module's table for a flow of the seed":    {installed, "ann", []Option{crew(crewNeeds, firstTable("sailor", "f", `{"any":[{"field":"$request.handler","eq":"crew"},{"field":"$actor.id","eq":{"flow":"reads"}}]}`)), seedOf(flowSeed("reads", strings.ReplaceAll(reads, "cloakroom", "harbour")))}, nil},
		"a module that ran, and needs what is closed":    {func(t *testing.T) string { u := installed(t); runs(t, u, crew(nil, lookoutTable)).Close(); return u }, "ann", []Option{crew(crewNeeds, sailorTable, lookoutTable)}, []string{sailor + "|" + none}},
		"a module that ran, and whose row is not there":  {func(t *testing.T) string { u := installed(t); runs(t, u, crew(nil, people)).Close(); return u }, "ann", []Option{crew(crewNeeds, sailorTable)}, []string{sailor + "|no row of the table of sailor"}},
		"a module new on a database of v0.7.0":           {older("alone"), "ann", []Option{crew(crewNeeds, sailorTable, lookoutTable)}, []string{sailor + "|" + none}},
		"the module of a database of v0.7.0":             {older("listed"), "ann", []Option{crew(crewNeeds, sailorTable, lookoutTable)}, nil},
		"a module that v0.7.0 refused":                   {older("tried"), "ann", []Option{crew(crewNeeds, sailorTable, lookoutTable)}, []string{sailor + "|" + none}},
		"a first install":                                {func(t *testing.T) string { return fromDDL(t, crewDDL(t)) }, "ann", []Option{crew(crewNeeds, sailorTable)}, nil},
		"a first install that lacks the table":           {func(t *testing.T) string { return fromDDL(t, crewDDL(t)) }, "ann", []Option{crew(crewNeeds, lookoutTable)}, []string{sailor + "|" + none}},
		"core's table with the owners":                   {func(t *testing.T) string { return fromDDL(t, crewDDL(t)) }, "ann", []Option{crew([]Need{{"flow", OpGet}}), seedOf(firstTable("flow", "crew", ""))}, nil},
		"core's table with no owner":                     {func(t *testing.T) string { return fromDDL(t, crewDDL(t)) }, "", []Option{crew([]Need{{"flow", OpGet}})}, []string{`"crew"|no table of flow is in force`}},
		"core's table, which only a hand-over changes":   {installed, "ann", []Option{crew([]Need{{"flow", OpGet}}), seedOf(firstTable("flow", "crew", ""))}, []string{`"crew"|no row of the table of flow`}},
		"core's table, which a hand-over puts back":      {installed, "bob", []Option{crew([]Need{{"flow", OpGet}}), seedOf(firstTable("flow", "crew", ""))}, nil},
		"a database whose decisions were all removed": {func(t *testing.T) string {
			u := installed(t)
			exec(t, u, `SET session_replication_role = replica; DELETE FROM decision_versions; DELETE FROM decisions`)
			return u
		}, "ann", []Option{crew(crewNeeds, sailorTable)}, []string{sailor + "|" + none}},
		"the same, for owners who were never there": {func(t *testing.T) string {
			u := installed(t)
			exec(t, u, `SET session_replication_role = replica; DELETE FROM decision_versions; DELETE FROM decisions`)
			return u
		}, "bob", []Option{crew(crewNeeds, sailorTable)}, nil},
		"a new resource of the application needed at once": {installed, "ann", []Option{module("fleet", nil, []Need{{"sailor", OpCreate}}), seedOf(sailorTable), func(c *config) { c.pluginSchemas = append(c.pluginSchemas, Sailor{}) }}, []string{`"fleet"|` + none}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := c.db(t)
			code, found, errs := lookCrew(t, u, c.owners, c.opts...)
			if want := min(len(c.wants), 1); code != want {
				t.Errorf("exit %d, want %d: %s", code, want, errs)
			}
			tells(t, found, c.wants...)
			if i := slices.IndexFunc(found, func(line string) bool { return strings.HasSuffix(line, ": ") }); i >= 0 {
				t.Errorf("a cure is promised and none is given: %q", found[i])
			}
			_, err := port(t, u, c.owners, []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, c.opts...)...)
			if (err == nil) != (code == 0) {
				t.Errorf("check says %d, and the start: %v", code, err)
			}
			if name == "a new resource of the application needed at once" {
				b, _ := os.ReadFile("docs/deploy.md")
				if err == nil || !strings.Contains(err.Error(), `sailor is a resource of no module: deploy it before the handler`) ||
					!strings.Contains(err.Error(), `(docs/deploy.md, "A handler needs a row")`) || !strings.Contains(string(b), "\n### A handler needs a row\n") {
					t.Errorf("the refusal leads nobody to the page: %v", err)
				}
			}
		})
	}
}

// A database of v0.7.0 has no z0_known before the migration of this release: check reads it as it is, and says the same as after.
func TestCheckReadsADatabaseOfAnOlderRelease(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"alone", "listed", "ownerless"} {
		var parts []string
		for _, f := range []string{"ddl", name} {
			b, err := os.ReadFile("testdata/v0.7.0/" + f + ".sql")
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, string(b))
		}
		before, after := fromDDL(t, parts...), oldDB(t, name)
		for what, opts := range map[string][]Option{"what ran": {crew(nil, sailorTable)}, "a new Need": {crew([]Need{{"lookout", OpCreate}}, sailorTable, lookoutTable)}} {
			c1, f1, _ := lookCrew(t, before, "ann", opts...)
			c2, f2, _ := lookCrew(t, after, "ann", opts...)
			if want := map[string]int{"what ran": 0, "a new Need": 1}[what]; c1 != want || c2 != want || !slices.Equal(f1, f2) {
				t.Errorf("%s, %s: exit %d before the migration and %d after it, want %d: %q, %q", name, what, c1, c2, want, f1, f2)
			}
		}
	}
}

// The tables that are not migrated yet are a note beside the rules, in the words of the start that is refused for them, and no part of the exit code: a release
// asks before its migration too. What the start only warns of is not said.
func TestCheckNotesAMissingMigration(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	u := fromDDL(t, crewDDL(t))
	runs(t, u, crew(crewNeeds, sailorTable, lookoutTable)).Close()
	_, sql := WithPlugin(Plugin{Name: "rules", SQL: func([]Interface) (string, error) { return harbourRule, nil }})
	fits, misses := []Option{crew(crewNeeds, sailorTable, lookoutTable)}, []Option{module("crew", []Interface{Sailor{}}, nil)} // the second lacks lookout, which has a table in force
	check := func(opts ...Option) (int, string) {
		t.Helper()
		code, out, _ := lookOnly(t, u, "ann", []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, opts...)...)
		return code, out
	}
	const plain, note = "z0: check: this program fits the tables, and every rule and flow in force\n", "the tables are not those of this program, and the start is refused until they are: "
	if code, out := check(fits...); code != 0 || out != plain {
		t.Errorf("a database that is migrated: exit %d %q", code, out)
	}
	exec(t, u, `ALTER TABLE harbours ADD COLUMN extra text`) // which the start warns of
	if code, out := check(fits...); code != 0 || out != plain {
		t.Errorf("a column that is not declared: exit %d %q", code, out)
	}
	exec(t, u, `ALTER TABLE harbours DROP COLUMN n`, `DROP TABLE flow_tasks`)
	three := []string{`column "n" of table "harbours" is missing`, `table "flow_tasks" is missing`, `the function harbour_rule of the plugin rules is missing`}
	code, out := check(append(fits, sql)...)
	if code != 0 || strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, "z0: check: every rule and flow in force fits, but "+note) || strings.Contains(out, "extra") {
		t.Errorf("before the migration: exit %d %q", code, out)
	}
	_, err := port(t, u, "ann", []Interface{Harbour{}}, append(fits, seedOf(harbourTable), sql)...)
	for _, what := range three {
		if !strings.Contains(out, what) || err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%q is not in the note %q, or not in the refusal of the start: %v", what, out, err)
		}
	}
	// a rule that does not fit any more beside it: both are said, and the rule alone is the exit code
	code, out = check(append(misses, sql)...)
	if lines := strings.SplitAfter(out, "\n"); code != 1 || len(lines) != 3 || !strings.Contains(lines[0], `the table "lookouts" of "lookout"`) || !strings.HasPrefix(lines[1], "z0: check: beside that, "+note) {
		t.Errorf("a rule and a migration: exit %d %q", code, out)
	}
	exec(t, u, `DROP TABLE flow_scans, flow_waits CASCADE`)
	if code, out = check(append(fits, sql)...); code != 0 || strings.Count(out, " is missing") != 5 { // each is named, for what is to be done hangs on it
		t.Errorf("five things: exit %d %q", code, out)
	}
	// (Z0_SCHEMA_CHECK=warn starts on all but the function)
	var o, e syncBuffer
	if code := run(t.Context(), []string{"check"}, envOf("DATABASE_URL", u, "Z0_OWNER", "ann", "Z0_SCHEMA_CHECK", "warn"), nil, &o, &e, []Interface{Harbour{}}, append(fits, seedOf(harbourTable), sql)...); code != 0 || strings.Count(o.String(), " is missing") != 1 || !strings.Contains(o.String(), "harbour_rule") {
		t.Errorf("with Z0_SCHEMA_CHECK=warn: exit %d %q %q", code, o.String(), e.String())
	}
}

// A version finds the tables of a newer one: the note names what tells one that lost something from one that lost nothing, and what docs/operating.md gives for the
// second makes the older version start.
func TestTheTablesOfANewerVersionAreMadeToFit(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	u := fromDDL(t, crewDDL(t))
	_, sql := WithPlugin(Plugin{Name: "rules", SQL: func([]Interface) (string, error) { return harbourRule, nil }})
	exec(t, u, harbourRule)
	opts := []Option{seedOf(harbourTable), sql}
	a, err := port(t, u, "ann", []Interface{Harbour{}}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	exec(t, u, `ALTER TABLE harbours ADD COLUMN depth int NOT NULL`, strings.Replace(harbourRule, "RETURN NEW", "RETURN NULL", 1))
	code, out, _ := lookOnly(t, u, "ann", []Interface{Harbour{}}, opts...)
	added, other := `column "depth" of table "harbours" is not declared and is NOT NULL without a default`, `the function harbour_rule is not the one the plugin rules declares`
	if code != 0 || !strings.Contains(out, added) || !strings.Contains(out, other) || strings.Contains(out, "is missing") {
		t.Errorf("the tables of a newer version: exit %d %q", code, out)
	}
	const page, section = "docs/operating.md", "\n### The tables of a newer version\n"
	exec(t, u, docBlock(t, page, section, "sql", "invoices", "harbours", "due", "depth"))
	// what the shell of the page cuts out of `ddl`: from the first mark on
	if cut := docBlock(t, page, section, "sh"); !strings.Contains(cut, "shop:1 ddl | sed -n '/^-- Z0:sql /,$p' |") {
		t.Errorf("the page prints the SQL of the plugins by\n%s", cut)
	}
	var o, e syncBuffer
	if code := run(t.Context(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Harbour{}}, opts...); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	_, rest, found := strings.Cut(o.String(), "\n-- Z0:sql ")
	if !found || strings.Contains(rest, "CREATE TABLE") {
		t.Fatalf("ddl has no part of the plugins behind the tables")
	}
	exec(t, u, "-- Z0:sql "+rest)
	if code, out, _ := lookOnly(t, u, "ann", []Interface{Harbour{}}, opts...); code != 0 || strings.Contains(out, "but") {
		t.Errorf("after the two: exit %d %q", code, out)
	}
	if _, err := port(t, u, "ann", []Interface{Harbour{}}, opts...); err != nil {
		t.Errorf("the start: %v", err)
	}
}

// vaultRule is the SQL of a plugin that has a schema of its own.
const vaultRule = `CREATE SCHEMA IF NOT EXISTS vault;
CREATE OR REPLACE FUNCTION vault.harbour_rule() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
CREATE OR REPLACE TRIGGER harbours_rule BEFORE INSERT ON harbours FOR EACH ROW EXECUTE FUNCTION vault.harbour_rule();
`

// harbourRule is the SQL of a plugin of the tests of check.
const harbourRule = "CREATE OR REPLACE FUNCTION harbour_rule() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;\n"

func TestCheckOfANewDatabase(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, `CREATE TABLE of_somebody_else (id int)`)
	code, out, errs := lookOnly(t, u, "ann", []Interface{Harbour{}}, crew(crewNeeds))
	if code != 0 || !strings.Contains(out, "a new database") || errs != "" {
		t.Errorf("exit %d %q %q", code, out, errs)
	}
}

// blind asks that check could not look: 2, nothing on stdout, and why.
func blind(t *testing.T, what, u, why string, opts ...Option) {
	t.Helper()
	code, out, errs := lookOnly(t, u, "ann", []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, opts...)...)
	if code != 2 || out != "" || !strings.Contains(errs, "it could not look") || !strings.Contains(errs, why) || strings.Count(errs, "\n") != 1 {
		t.Errorf("%s: exit %d %q %q, want 2 and one line that says %q", what, code, out, errs, why)
	}
}

// Whatever keeps check from looking is a 2: half a database, a column or a table that is not there, no answer, a wrong setup.
func TestCheckNeverSaysYesWhenItCouldNotLook(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	for lost, why := range map[string]string{
		`DROP TABLE decisions CASCADE`:                                `no table public.decisions`,
		`CREATE SCHEMA away; ALTER TABLE decisions SET SCHEMA away`:   `no table public.decisions`,
		`DROP TABLE decision_versions CASCADE`:                        `"public.decision_versions" does not exist`,
		`ALTER TABLE decisions DROP COLUMN active_version_id CASCADE`: `active_version_id`,
		`ALTER TABLE flow_runs RENAME COLUMN status TO state`:         `status`,
		`DROP TABLE flow_versions CASCADE`:                            `flow_versions`,
		`ALTER TABLE z0_known RENAME COLUMN resource TO name`:         `resource`,
		`DROP TABLE z0_owner`:                                         `z0_owner`,
		`DO $$ DECLARE r text; BEGIN FOR r IN SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'harbours' LOOP EXECUTE format('DROP TABLE %I CASCADE', r); END LOOP; END $$`: `public.harbours`,
	} {
		u := fromDDL(t, crewDDL(t))
		runs(t, u).Close()
		exec(t, u, lost)
		blind(t, lost, u, why)
	}
	u := fromDDL(t, crewDDL(t))
	blind(t, "no answer", "postgres://z0:s3cret@127.0.0.1:1/none?connect_timeout=1", "does not answer")
	for _, bad := range []string{"%zz/none", "127.0.0.1:1/none?pool_max_conns=abc", "127.0.0.1:1/none?sslmode=verify-full&sslrootcert=/missing/ca.pem"} {
		blind(t, bad, "postgres://z0:s3cret@"+bad, "DATABASE_URL cannot be used: its form, a parameter of it, or a certificate file")
	}
	blind(t, "no variable", "", "set DATABASE_URL")
	blind(t, "a wrong seed", u, "seeded twice", seedOf(harbourTable, harbourTable))
	blind(t, "a panic of the judge", u, "panicked", module("p", nil, nil), func(c *config) { c.marks = append(c.marks, nil) })
	if code, out, errs := lookOnly(t, u, "ann", []Interface{nilField{}}); code != 2 || out != "" {
		t.Errorf("a declaration error: exit %d %q %s", code, out, errs)
	}
}

// role makes a role with a login of its own and gives the URL of u as that role. It is dropped when the test ends, after the databases.
func role(t *testing.T) (name string, as func(u string) string) {
	t.Helper()
	name = strings.ToLower(regexp.MustCompile(`\W`).ReplaceAllString(t.Name(), "_")) + fmt.Sprint(time.Now().UnixNano()%1e6)
	exec(t, pgtest.DSN(), `CREATE ROLE `+name+` LOGIN PASSWORD 'pw'`)
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), pgtest.DSN())
		if err == nil {
			_, err = c.Exec(context.Background(), `DROP ROLE `+name)
			_ = c.Close(context.Background())
		}
		if err != nil {
			t.Errorf("DROP ROLE: %v", err)
		}
	})
	return name, func(u string) string {
		parsed, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		parsed.User = url.UserPassword(name, "pw")
		return parsed.String()
	}
}

// A role that may only read is enough. One that may not is a 2: never an empty list, nor a database that is taken for a new one, nor the rows a policy leaves.
func TestCheckAsARoleThatMayOnlyRead(t *testing.T) {
	t.Parallel()
	reader, as := role(t)
	pgtest.Own(t)
	u := fromDDL(t, crewDDL(t))
	runs(t, u, crew(crewNeeds, sailorTable, lookoutTable)).Close()
	lookAs := func(opts ...Option) (int, string, string) {
		return lookOnly(t, as(u), "ann", []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, opts...)...)
	}
	blind(t, "no right at all", as(u), "permission denied")
	exec(t, u, `REVOKE USAGE ON SCHEMA public FROM PUBLIC`)
	blind(t, "no right on the schema", as(u), "permission denied")
	exec(t, u, `GRANT USAGE ON SCHEMA public TO `+reader, `GRANT SELECT ON ALL TABLES IN SCHEMA public TO `+reader)
	if code, out, errs := lookAs(crew(crewNeeds, sailorTable, lookoutTable)); code != 0 {
		t.Errorf("a role that may read: exit %d %q %q", code, out, errs)
	}
	if code, out, _ := lookAs(module("crew", []Interface{Sailor{}}, nil)); code != 1 || !strings.Contains(out, `no resource "lookout"`) {
		t.Errorf("a role that may read, and a finding: exit %d %q", code, out)
	}
	// whether the tables are migrated needs a temporary table: a role that may make none is told that nobody looked, and the exit code stays that of the rules
	exec(t, u, `DO $$ BEGIN EXECUTE format('REVOKE TEMPORARY ON DATABASE %I FROM PUBLIC', current_database()); END $$`, harbourRule)
	_, sql := WithPlugin(Plugin{Name: "rules", SQL: func([]Interface) (string, error) { return harbourRule, nil }})
	const unseen = "nobody looked whether the tables fit: for that the role needs TEMPORARY on the database"
	if code, out, errs := lookAs(crew(crewNeeds, sailorTable, lookoutTable), sql); code != 0 || !strings.HasPrefix(out, "z0: check: every rule and flow in force fits, but "+unseen) || strings.Count(out, "\n") != 1 || errs != "" {
		t.Errorf("a role with no TEMPORARY: exit %d %q %q", code, out, errs)
	}
	if code, out, _ := lookAs(module("crew", []Interface{Sailor{}}, nil), sql); code != 1 || !strings.Contains(out, `no resource "lookout"`) || !strings.Contains(out, unseen) {
		t.Errorf("a role with no TEMPORARY, and a finding: exit %d %q", code, out)
	}
	exec(t, u, `DO $$ BEGIN EXECUTE format('GRANT TEMPORARY ON DATABASE %I TO PUBLIC', current_database()); END $$`, `ALTER ROLE `+reader+` SET default_transaction_read_only = on`)
	if code, out, _ := lookAs(crew(crewNeeds, sailorTable, lookoutTable), sql); code != 0 || !strings.Contains(out, "nobody looked whether the tables fit: ") || !strings.Contains(out, "read-only transaction") || strings.Contains(out, "needs") {
		t.Errorf("a role whose sessions only read: exit %d %q", code, out)
	}
	exec(t, u, `ALTER ROLE `+reader+` RESET default_transaction_read_only`)
	if code, out, _ := lookAs(crew(crewNeeds, sailorTable, lookoutTable), sql); code != 0 || strings.Contains(out, "but") {
		t.Errorf("a role that may only read, on tables that are migrated: exit %d %q", code, out)
	}
	// a plugin with a schema of its own, which the role may not use: tables that are migrated are never said to be others
	exec(t, u, vaultRule)
	_, vault := WithPlugin(Plugin{Name: "vault", SQL: func([]Interface) (string, error) { return vaultRule, nil }})
	const needs = "for that the role needs TEMPORARY on the database, and USAGE on the schemas of the plugins (vault)"
	if code, out, _ := lookAs(crew(crewNeeds, sailorTable, lookoutTable), vault); code != 0 || !strings.Contains(out, "but nobody looked whether the tables fit: "+needs) || strings.Contains(out, "those of this program") {
		t.Errorf("a role that may not use the schema of a plugin: exit %d %q", code, out)
	}
	exec(t, u, `ALTER TABLE harbours RENAME COLUMN n TO m`)
	if code, out, _ := lookAs(crew(crewNeeds, sailorTable, lookoutTable), vault); code != 0 || !strings.Contains(out, `column "n" of table "harbours" is missing; and nobody looked at all of them: `+needs) {
		t.Errorf("the same, and a column that is missing: exit %d %q", code, out)
	}
	exec(t, u, `ALTER TABLE harbours RENAME COLUMN m TO n`, `GRANT USAGE ON SCHEMA vault TO `+reader)
	if code, out, _ := lookAs(crew(crewNeeds, sailorTable, lookoutTable), vault); code != 0 || strings.Contains(out, "but") {
		t.Errorf("a role that may use it: exit %d %q", code, out)
	}
	exec(t, u, `REVOKE USAGE ON SCHEMA vault FROM `+reader)
	for _, table := range []string{"decisions", "decision_versions", "flows", "flow_versions", "flow_runs", "z0_known", "z0_owner"} {
		exec(t, u, `REVOKE SELECT ON `+table+` FROM `+reader)
		blind(t, "no right on "+table, as(u), "permission denied for table "+table)
		exec(t, u, `GRANT SELECT ON `+table+` TO `+reader, `ALTER TABLE `+table+` ENABLE ROW LEVEL SECURITY`)
		blind(t, "row level security on "+table, as(u), "row-level security")
		exec(t, u, `ALTER TABLE `+table+` DISABLE ROW LEVEL SECURITY`)
	}
}

// A name out of the database makes no line of its own, and nothing of the values of a record is said.
func TestCheckWritesEachNameOnOneLine(t *testing.T) {
	t.Parallel()
	u, a := oldBuild(t, umbrellaRow("noted", `{"all":[{"field":"$request.action","eq":"delete"},{"field":"note","eq":"x"}]}`, deny), firstTableOf("cloakroom", allowRow), flowSeed("late", approves))
	a.Close()
	exec(t, u, `UPDATE decisions SET name = E'a\nz0: check: this program fits the tables, and every rule and flow in force\r\u202e' WHERE resource = 'umbrella'`,
		`UPDATE flow_versions SET definition = jsonb_set(definition, '{steps,0,operationId}', to_jsonb(E'x\nthe flow "none"'::text))`,
		`SET session_replication_role = replica; UPDATE decision_versions SET "table" = jsonb_set("table", '{rows,1,when}', E'{"field":"n","eq":"x","b\\nad":1}') WHERE decision_id = (SELECT id FROM decisions WHERE resource = 'umbrella')`,
		`UPDATE umbrellas SET note = 'of a record'`)
	code, out, _ := lookOnly(t, u, "ann", []Interface{Umbrella{lost: "note"}, Cloakroom{}, Harbour{}}, seedOf(harbourTable))
	if code != 1 || strings.Contains(out, "of a record") || strings.ContainsAny(out, "\r\u202e") {
		t.Errorf("exit %d %q", code, out)
	}
	for l := range strings.Lines(out) {
		if !strings.HasPrefix(l, `the table "a\nz0: check`) && !strings.HasPrefix(l, `the flow "late"`) {
			t.Errorf("a line that is no finding: %q", l)
		}
	}
}

// While check holds its snapshot the version that runs writes, its rules too, and waits for nothing; check says what its snapshot held.
func TestTheRunningVersionWritesWhileCheckLooks(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	u := fromDDL(t, crewDDL(t))
	a := runs(t, u, crew(nil, sailorTable, lookoutTable))
	c, err := pgx.Connect(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	tx, err := c.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `LOCK TABLE z0_known IN ACCESS EXCLUSIVE MODE`); err != nil { // check has read the decisions and the flows when it comes here
		t.Fatal(err)
	}
	type said struct {
		code int
		out  string
	}
	done := make(chan said, 1)
	program := module("crew", []Interface{Sailor{}}, nil) // without lookout
	go func() {
		code, out, _ := lookOnly(t, u, "ann", []Interface{Harbour{}}, seedOf(harbourTable), program)
		done <- said{code, out}
	}()
	eventually(t, "check waits for the lock", func() bool {
		return countOf(t, u, `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE c.relname = 'z0_known' AND NOT l.granted AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())`) == 1
	})
	if !opens(t, a, "harbour") || !opens(t, a, "lookout") {
		t.Error("the version that runs writes nothing")
	}
	putBy(t, a, u, "harbour", noTable("harbour", "shut"))
	exec(t, u, `UPDATE decisions SET active_version_id = NULL WHERE resource = 'lookout'`)
	if n := countOf(t, u, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'idle in transaction' AND backend_xid IS NOT NULL AND query NOT LIKE 'LOCK%'`); n != 0 {
		t.Errorf("%d transactions that write are left open", n)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := <-done; s.code != 1 || !strings.Contains(s.out, `no resource "lookout"`) {
		t.Errorf("check: %d %q, want what its snapshot held", s.code, s.out)
	}
}

// Nothing of a plugin runs: it is not bound, not started, asked for no owner, given no event.
func TestCheckRunsNothingOfAPlugin(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u, crew(nil, sailorTable, lookoutTable)).Close()
	never := func(what string) error { t.Errorf("check called %s", what); return nil }
	_, p := WithPlugin(Plugin{Name: "crew", Schemas: []Interface{Sailor{}, Lookout{}}, Rules: platform.Of([]byte("[" + sailorTable + "," + lookoutTable + "]")),
		Handler:  Handler{Needs: crewNeeds, Func: func(context.Context, http.Handler, Event) error { return never("the handler") }},
		Bind:     func(Host) error { return never("Bind") },
		Start:    func(context.Context) error { return never("Start") },
		Prune:    func(context.Context) error { return never("Prune") },
		OwnerKey: func(o string) (string, error) { return o, nil }, OwnerResolve: func(Tx, string) (string, error) { return "", never("OwnerResolve") }})
	if code, found, errs := lookCrew(t, u, "bob", p); code != 0 {
		t.Errorf("exit %d %q %s", code, found, errs)
	}
}

// What is in force and bears nobody's name is a note, with what its row says of it, and the exit code is what it was: a rule and a flow of a seed, rows that a seed
// added to a table of core, what SQL wrote, and what a flow wrote. What a person wrote is none, nor what core and a module of z0 give in this release.
func TestCheckNamesWhatNoPersonWrote(t *testing.T) {
	t.Parallel()
	entries := []string{firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow), flowSeed("late", approves), flowSeed("hers", reads), coreWithRows(t, `{"resource":"flow_run","table":{"rows":[{"key":"more","when":{"field":"$request.action","eq":"restore"},"then":{"effect":"deny"}}]}}`)}
	u, a := oldBuild(t, entries...)
	a.Close() // its runs write
	exec(t, u, `UPDATE decision_versions SET reason = reason || '; rows added by the seed entry "more" (1 row)' WHERE id IN (SELECT active_version_id FROM decisions WHERE resource='flow_run')`)
	version := func(table, by, name string) string {
		return oneText(t, u, `SELECT active_version_id::text FROM `+table+` WHERE `+by+` = '`+name+`'`)
	}
	schemas := []Interface{Umbrella{}, Cloakroom{}, Harbour{}}
	see := func(what string, owners string, opts []Option, wants ...string) {
		t.Helper()
		got, _, _ := notes(t, u, owners, 0, schemas, opts...)
		t.Log(what)
		tells(t, got, wants...)
	}
	const start = "in force: its reason says: put in force by the start by the declaration of the owners"
	harbour, umbrella := `the table "harbours" of "harbour", version `, `the table "umbrellas" of "umbrella", version `
	runs := `the table "flow-runs-access" of "flow_run", version |` + start + `; rows added by the seed entry "more" (1 row)`
	late, hers := `the flow "late", version `+version("flows", "name", "late")+` in force: source unknown`, `the flow "hers", version |in force: source unknown`
	see("a seed", "ann", nil, harbour+"|"+start, umbrella+version("decisions", "resource", "umbrella")+" "+start, `the table "cloakrooms" of "cloakroom"|`+start, runs, late, hers)

	// what a module gives is left out when the module is one of z0, and by its text alone
	ofZ0 := func(entries ...string) []Option {
		return []Option{module("brolly", nil, nil), func(c *config) {
			c.pluginSchemas = append(c.pluginSchemas, Harbour{})
			c.declarers = map[string][]Handler{"harbour": {{Name: "brolly"}}}
			plugSeed("brolly", []byte("["+strings.Join(entries, ",")+"]"), true)(c)
		}}
	}
	see("of z0", "ann", ofZ0(harbourTable, flowSeed("late", approves)), umbrella, "cloakrooms", runs, hers)
	see("a text that is not", "ann", ofZ0(firstTable("harbour", "other", ""), flowSeed("late", reads)), harbour, umbrella, "cloakrooms", runs, late, hers)

	// an owner writes a version of a rule and of a flow
	a, err := port(t, u, "ann", schemas, seedOf(append(entries, harbourTable)...))
	if err != nil {
		t.Fatal(err)
	}
	putBy(t, a, u, "cloakroom", firstTable("cloakroom", "ann", ""))
	flow := oneText(t, u, `SELECT id::text FROM flows WHERE name = 'hers'`)
	var v map[string]any
	if err := ownerAs(t, a, "ann", func(tx Tx) (err error) {
		v, err = tx.Create("flow_version", map[string]any{"flow_id": flow, "definition": defOfJSON(t, strings.ReplaceAll(reads, "cloakroom", "umbrella"))})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		_, err := tx.Action("flow", flow, "activate", map[string]any{"active_version_id": v["id"]})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	see("an owner's own", "ann", nil, harbour, umbrella, runs, late)

	// SQL, a flow that writes a rule, and an agent that somebody let in; a name of two lines is one line
	exec(t, u, `SET session_replication_role = replica; UPDATE decision_versions SET reason = NULL WHERE decision_id = (SELECT id FROM decisions WHERE resource = 'harbour')`,
		`UPDATE decisions SET name = E'a\nz0: check: b' WHERE resource = 'harbour'`,
		`SET session_replication_role = replica; UPDATE decision_versions SET created_by = 'a-flow', created_kind = 'service' WHERE decision_id = (SELECT id FROM decisions WHERE resource = 'umbrella')`,
		`SET session_replication_role = replica; UPDATE flow_versions SET created_by = 'ann', created_kind = 'agent', created_via = 'helper' WHERE id::text = '`+version("flows", "name", "late")+`'`)
	see("others", "ann", nil, `the table "a\nz0: check: b" of "harbour", version |in force: source unknown`, umbrella+`|in force: written by the service "a-flow"`, runs)
}

// A database of an older release says the same before its migration and after it, and a rule that does not fit is the exit code beside the notes.
func TestCheckNamesWhatNoPersonWroteInAnOlderRelease(t *testing.T) {
	t.Parallel()
	var parts []string
	for _, f := range []string{"ddl", "alone"} {
		b, err := os.ReadFile("testdata/v0.7.0/" + f + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, string(b))
	}
	for what, u := range map[string]string{"before": fromDDL(t, parts...), "after": oldDB(t, "alone")} {
		got, replaced, _ := notes(t, u, "ann", 0, []Interface{Harbour{}}, crew(nil))
		const previous = `the table "flow-versions-access" of "flow_version", version c48bb7e8-2f80-40d4-a392-1f6f8ae8514f in force`
		if len(got) != 2 || !strings.HasPrefix(got[0], previous) || !strings.HasPrefix(got[1], `the table "harbours" of "harbour", version 3f948443-3fbb-4614-b4e5-5d51fefed939 in force: its reason says: put in force by the start by the declaration of the owners`) ||
			strings.Contains(got[1], "9709202e") || len(replaced) != 1 || replaced[0] != previous {
			t.Errorf("%s the migration: %q, %q", what, got, replaced)
		}
		if got, _, _ := notes(t, u, "ann", 1, []Interface{Sailor{}, Lookout{}}); len(got) != 2 || !strings.HasPrefix(got[0], previous) || !strings.Contains(got[1], "harbours") {
			t.Errorf("%s the migration, with a rule that does not fit: %q", what, got)
		}
	}
}

// A table of core that is not the one a new set of owners puts in force is named, whoever wrote it, and that is what then happens to it.
func TestCheckNamesWhatNewOwnersReplace(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	u := fromDDL(t, crewDDL(t))
	asks := seedOf(firstTable("approval_request", "asks", ""))
	a := runs(t, u, asks)
	schemas, program := []Interface{Harbour{}}, []Option{seedOf(harbourTable), asks}
	if _, got, _ := notes(t, u, "ann", 0, schemas, program...); got != nil { // the program puts its own back
		t.Errorf("the program that brought it: %q", got)
	}
	const requests = `the table "approval_requests" of "approval_request", version `
	was := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'approval_request'`)
	_, got, next := notes(t, u, "ann", 0, schemas, seedOf(harbourTable))
	tells(t, got, requests+was+" in force")
	if next {
		t.Error("the next start declares nobody new")
	}
	putBy(t, a, u, "approval", firstTable("approval", "ann", "")) // an owner's own is lost there too, and a table of the application is not
	putBy(t, a, u, "harbour", firstTable("harbour", "ann", ""))
	a.Close()
	unwritten, got, next := notes(t, u, "bob", 0, schemas, seedOf(harbourTable))
	tells(t, got, requests, `of "approval", version `)
	tells(t, unwritten, requests)
	if !next {
		t.Error("the next start declares bob")
	}
	b, err := port(t, u, "bob", schemas, seedOf(harbourTable))
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	for resource, key := range map[string]string{"approval_request": `["owners"]`, "harbour": `["ann"]`} {
		if keys, _ := tableOfIn(t, u, resource, "active"); keys != key {
			t.Errorf("after the start the rows of %s are %s, want %s", resource, keys, key)
		}
	}
	if unwritten, got, _ := notes(t, u, "bob", 0, schemas, seedOf(harbourTable)); got != nil || unwritten != nil {
		t.Errorf("after the start: %q, %q", unwritten, got)
	}
}

// Registration normally runs once at init. Keep this test out of the
// parallel checks, which use programs without database exceptions.
//
//testhygiene:serial registers database exceptions for this program
func TestCheckPrintsEveryDatabaseException(t *testing.T) {
	databaseMu.Lock()
	before := databaseNotes
	databaseMu.Unlock()
	t.Cleanup(func() { databaseMu.Lock(); databaseNotes = before; databaseMu.Unlock() })
	for _, s := range []string{"a.go:3: database/sql — host connection", "b.go:5: z0.WithPool — owns startup"} {
		RegisterDatabaseUse(s)
	}
	code, out, errs := lookOnly(t, scratch(t), "ann", []Interface{Harbour{}})
	if code != 0 || !strings.Contains(out, "a.go:3: database/sql — host connection") || !strings.Contains(out, "b.go:5: z0.WithPool — owns startup") {
		t.Error(code, out, errs)
	}
}
