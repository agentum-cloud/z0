// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// Setting is a fixture of the resource of contrib/settings (a module of contrib/ may not import another, tests included): the same fields, the
// confirm and reject moves, and the part of its Hook that keeps the proposal and who proposed it. The policy under test is the engine's.
type Setting struct{ z0.Schema }

// governedProbe, when set, is told what Governed answers to the fixture's Hook, as the Hook of the module asks it.
var governedProbe func(bool)

// askHighImpact, when set, makes the fixture's Hook ask z0.HighImpactIn, as the Hook of the module does: a key the document in force does not list is
// applied at once instead of proposed. Unset, every new value is a proposal (what the tests of the moves rely on).
var askHighImpact bool

func (Setting) Fields() []z0.Field {
	return []z0.Field{
		z0.String("key").MaxLen(165).Unique().Immutable().Filter(),
		z0.String("value").MaxLen(4096).Optional(),
		z0.Enum("status").Values("active", "inactive").Default("inactive").Filter(),
		z0.Enum("proposal").Values("none", "set", "reset", "rejected").Default("none"),
		z0.String("proposed_value").MaxLen(4096).Optional(),
		z0.String("proposed_by").MaxLen(255).Optional(),
		z0.String("proposed_via").MaxLen(255).Optional(),
		z0.String("proposers").MaxLen(4096).Optional(),
		z0.String("base").MaxLen(165).Optional().Filter(),
		z0.Bool("redacted").Default(true),
	}
}

func (Setting) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("confirm", "proposal", "none").From("set", "reset").HighImpact(),
		z0.MoveTo("reject", "proposal", "rejected").From("set", "reset"),
	}
}

// Hook: a new value is always a proposal (the key is high impact); a move out of the proposal applies it or drops it.
func (Setting) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if governedProbe != nil {
			governedProbe(z0.Governed(ctx, req.Resource))
		}
		old, p := req.Old, z0.Principal{}
		if got, ok := z0.PrincipalFrom(ctx); ok {
			p = got
		}
		pending := str(old, "proposal") == "set"
		clear := func(proposal string) {
			rec["proposal"], rec["proposed_value"], rec["proposed_by"], rec["proposed_via"], rec["proposers"] = proposal, nil, nil, nil, nil
		}
		if req.Op != z0.OpDelete {
			rec["redacted"] = str(rec, "key") == "shop.net.hosts" // what the module stamps from the declaration of the key
		}
		switch want := str(rec, "proposal"); {
		case pending && want == "none":
			rec["value"], rec["status"] = old["proposed_value"], "active"
			clear("none")
		case pending && want == "rejected":
			rec["value"] = old["value"]
			clear("rejected")
		case old == nil || str(rec, "value") != str(old, "value"):
			if high, governed, err := z0.HighImpactIn(ctx, req.Resource, str(rec, "key")); askHighImpact && err == nil && governed && !high {
				rec["status"], rec["proposal"] = "active", "none"
				return nil
			}
			ids := []string{}
			if json.Unmarshal([]byte(str(old, "proposers")), &ids) != nil {
				ids = nil
			}
			for _, id := range []string{p.Actor, p.Via} {
				if id != "" && !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			b, _ := json.Marshal(ids)
			rec["status"] = cmpOr(str(old, "status"), "inactive")
			rec["value"], rec["proposal"], rec["proposed_value"], rec["proposed_by"], rec["proposed_via"], rec["proposers"] = old["value"], "set", str(rec, "value"), orNil(p.Actor), orNil(p.Via), string(b)
		}
		return nil
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// The meta rows the tests of the settings moves use: the one-person default (anyone decides, the proposer included) and four eyes on an
// change of a high-impact setting, which is judged as a change that widens (a person other than the proposers, a person only); metaSettingsTwo
// asks two confirmers; metaNoSettings names no move of settings.
const (
	allMoves        = `"policy.approve","policy.activate","policy.acknowledge","settings.confirm","settings.reject"`
	metaSettingsOne = `{"classes":{
 "ordinary":{"need":1,"apart":false,"moves":[` + allMoves + `]},
 "narrows":{"need":1,"apart":false,"moves":[` + allMoves + `]},
 "widens":{"need":1,"apart":false,"moves":[` + allMoves + `]},
 "meta":{"need":1,"apart":false,"moves":[` + allMoves + `]}}}`
	metaSettingsFour = `{"classes":{
 "ordinary":{"need":1,"apart":false,"moves":[` + allMoves + `]},
 "narrows":{"need":1,"apart":false,"moves":[` + allMoves + `]},
 "widens":{"need":1,"apart":true,"moves":[` + allMoves + `]},
 "meta":{"need":1,"apart":false,"moves":[` + allMoves + `]}},"person_only":[` + allMoves + `]}`
	metaSettingsTwo = `{"classes":{
 "ordinary":{"need":1,"apart":false,"moves":[` + allMoves + `]},
 "narrows":{"need":1,"apart":false,"moves":[` + allMoves + `]},
 "widens":{"need":2,"apart":true,"moves":[` + allMoves + `]},
 "meta":{"need":2,"apart":true,"moves":[` + allMoves + `]}},"person_only":[` + allMoves + `]}`
	metaNoSettings = metaOne
	setCols        = `[{"key":"action","title":"Action","source":"$request","field":"action"},{"key":"kind","title":"Kind","source":"$request","field":"kind"}]`
	rwRow          = `{"key":"rw","title":"Read, propose and write","when":{"action":{"in":["read","create","update","patch"]}},"effect":"allow"}`
)

// settingsDoc is a document whose one table names the settings resource: every caller reads, proposes and writes (a decision move is the
// meta rows'), and extra rows follow.
func settingsDoc(meta string, extra ...string) string {
	return settingsRows(meta, append([]string{rwRow}, extra...)...)
}

// settingsRows is a document whose one table names the settings resource with exactly these rows.
func settingsRows(meta string, rows ...string) string {
	r := strings.Join(rows, ",")
	return `{"schema":1,"tables":[{"key":"settings","title":"Settings","resource":"setting","columns":` + setCols + `,"rows":[` + r + `]}],"meta":` + meta + `}`
}

// verifySettings: ann, bob and cat are persons, bot an agent, viaann and viabob are ann and bob acting through the same bot, unk has no kind and sys is the system.
func verifySettings(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Scopes: append([]string{"settings:read", "settings:update"}, lcScopes[:10]...), Audience: []string{aud, aud + "/mcp"}} // lcScopes[:10]: the policy ones
	switch tok {
	case "ann", "bob", "cat":
	case "rev": // a person who may read what is redacted
		p.Scopes = append(p.Scopes, "settings:reveal")
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "viabob":
		p.Actor, p.Via = "bob", "bot"
	case "bot":
		p.Kind = z0.KindAgent
	case "unk":
		p.Kind = z0.KindUnknown
	case "sys":
		p.Kind = z0.KindSystem
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

type setApp struct {
	t   *testing.T
	url string
	db  *pgx.Conn
}

// newSettingsApp starts an app over PostgreSQL that holds the settings module and the engine, with the seed in force ("" for none).
func newSettingsApp(t *testing.T, seed string) *setApp {
	t.Helper()
	return newSettingsAppWith(t, seed, true)
}

// newSettingsAppWith is newSettingsApp with the catalogue options of the app, and allow false for an app that is not let past the start check of
// the settings resource (the version in force must carry the reveal row); a start that is refused fails the test unless the caller wants it: see
// startSettings.
func newSettingsAppWith(t *testing.T, seed string, allow bool, copts ...CatalogueOption) *setApp {
	t.Helper()
	a, err := startSettings(t, seed, allow, copts...)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// startSettings starts the app of newSettingsApp and answers the error of a start that was refused.
func startSettings(t *testing.T, seed string, allow bool, copts ...CatalogueOption) (*setApp, error) {
	t.Helper()
	db := newPG(t)
	ddl, err := os.ReadFile("testdata/schema_settings.sql") // what `ddl` prints for the Setting fixture
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(context.Background(), string(ddl)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_SCHEMA_CHECK", "warn")
	resetCatalogue()
	if allow {
		allowSettings(t)
	}
	theEngine = newEngine(WithPopulation(func(context.Context) ([]lifecycle.Present, error) { return people() }))
	schemas, err := Schemas([]z0.Interface{Setting{}}, copts...)
	if err != nil {
		t.Fatal(err)
	}
	if seed != "" {
		ctx := context.Background()
		tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		if err := Seed(seedCtx(ctx), tx, []byte(seed), "the first policy"); err != nil {
			t.Fatalf("seed: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a, err := z0.New(schemas, append(theEngine.options(), z0.WithAuth(aud, verifySettings, "https://idp.test"))...)
	if err != nil {
		return nil, err
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	return &setApp{t: t, url: ts.URL, db: db}, nil
}

// call is one request as tok; a write to a record sends the ETag the record has.
func (a *setApp) call(tok, method, path, body string) (int, map[string]any) {
	a.t.Helper()
	etag := ""
	if method == "PATCH" {
		_, _, h := send(a.t, tok, "GET", a.url+path, "")
		etag = h.Get("ETag")
	}
	var hdr []string
	if etag != "" {
		hdr = []string{"If-Match", etag}
	}
	code, out, _ := send(a.t, tok, method, a.url+path, body, hdr...)
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	return code, m
}

// propose has tok propose 5 for the high-impact key and answers the path of the row.
func (a *setApp) propose(tok string) string {
	a.t.Helper()
	code, m := a.call(tok, "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`)
	if code != 201 || m["proposal"] != "set" {
		a.t.Fatalf("%s proposes: %d %v", tok, code, m)
	}
	return "/settings/" + m["id"].(string)
}

func (a *setApp) confirm(tok, path string) int {
	a.t.Helper()
	code, _ := a.call(tok, "PATCH", path, `{"proposal":"none","proposed_value":"5"}`)
	return code
}

func (a *setApp) reject(tok, path string) int {
	a.t.Helper()
	code, _ := a.call(tok, "PATCH", path, `{"proposal":"rejected"}`)
	return code
}

// repropose has tok propose 5 again on the row of a proposal that was rejected (a key has one row).
func (a *setApp) repropose(tok, path string) {
	a.t.Helper()
	if code, m := a.call(tok, "PATCH", path, `{"value":"5"}`); code != 200 || m["proposal"] != "set" {
		a.t.Fatalf("%s proposes again: %d %v", tok, code, m)
	}
}

func (a *setApp) state(path string) (proposal, status string) {
	a.t.Helper()
	_, m := a.call("ann", "GET", path, "")
	p, _ := m["proposal"].(string)
	s, _ := m["status"].(string)
	return p, s
}

// A company of one: under the one-person default the person who proposed confirms their own change, and an engine row, not Go, decided it.
func TestEngineSettingsCompanyOfOneConfirmsItsOwnChange(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsOne))
	p := a.propose("ann")
	if c := a.confirm("ann", p); c != 200 {
		t.Fatalf("the proposer confirms under the one-person default: %d", c)
	}
	if prop, st := a.state(p); prop != "none" || st != "active" {
		t.Fatalf("the change did not apply: %s %s", prop, st)
	}
}

// Under four eyes the proposer cannot confirm, a second person can; the settings switch of the module (an override that says separate_person
// is off, or on) is not read: the meta rows decide.
func TestEngineSettingsFourEyesTheProposerCannotConfirmASecondPersonCan(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsFour))
	p := a.propose("ann")
	if c := a.confirm("ann", p); c != 403 {
		t.Fatalf("the proposer confirms under four eyes: %d", c)
	}
	if c := a.confirm("viaann", p); c != 403 {
		t.Fatalf("the proposer through her agent confirms: %d", c)
	}
	if c := a.confirm("bob", p); c != 200 {
		t.Fatalf("a second person confirms: %d", c)
	}
	if prop, st := a.state(p); prop != "none" || st != "active" {
		t.Fatalf("the change did not apply: %s %s", prop, st)
	}
}

// The separation setting of the module is superseded by the `apart` row, never silently dropped: a stored ON value still asks the confirmer to
// be apart from the proposers though the meta rows ask nothing, and a stored OFF leaves it to the rows.
func TestEngineSettingsAStoredSeparationSettingIsStillHonoured(t *testing.T) {
	for _, value := range []string{"true", "false", "garbage"} {
		a := newSettingsApp(t, settingsDoc(metaSettingsOne))
		if _, err := a.db.Exec(context.Background(), `INSERT INTO settings (id, version, created_at, updated_at, key, value, status, proposal, base)
			VALUES (gen_random_uuid(), 1, now(), now(), 'settings.confirm.separate_person', $1, 'active', 'none', 'settings.confirm.separate_person')`, value); err != nil {
			t.Fatal(err)
		}
		p := a.propose("ann")
		if value == "false" {
			if c := a.confirm("ann", p); c != 200 {
				t.Fatalf("separate_person off: the rows let the proposer confirm: %d", c)
			}
			continue
		}
		// ON, and a value that cannot be read, which reads as on
		if c := a.confirm("ann", p); c != 403 {
			t.Fatalf("separate_person %s: the proposer confirms alone: %d", value, c)
		}
		if prop, _ := a.state(p); prop != "set" {
			t.Fatalf("separate_person %s: a refused confirm changed the proposal: %s", value, prop)
		}
		if c := a.confirm("bob", p); c != 200 {
			t.Fatalf("separate_person %s: a second person confirms: %d", value, c)
		}
	}
}

// A person who shares an agent with the proposer is not the proposer: the withdrawal is the proposer's own actor, never an agent or a via.
func TestEngineSettingsASharedAgentIsNoWithdrawal(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsFour))
	code, m := a.call("viaann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`)
	if code != 201 {
		t.Fatalf("ann proposes through bot: %d %v", code, m)
	}
	p := "/settings/" + m["id"].(string)
	if c := a.reject("viabob", p); c != 403 { // a decision under person_only: bob acts through an agent
		t.Fatalf("bob through the same agent withdraws ann's proposal: %d", c)
	}
	if c := a.reject("bot", p); c != 403 {
		t.Fatalf("the agent alone withdraws the proposal it carried: %d", c)
	}
	if prop, _ := a.state(p); prop != "set" {
		t.Fatalf("a refused reject changed the proposal: %s", prop)
	}
	if c := a.reject("viaann", p); c != 200 { // ann withdraws her own proposal, through the agent too
		t.Fatalf("the proposer withdraws through her agent: %d", c)
	}
}

// A pending change stores one confirmation: where the rows ask two the confirm is refused (fail closed) and nothing changes, until the record
// can carry several. The reject, a decision of one, is not affected.
func TestEngineSettingsAConfirmThatNeedsTwoIsRefused(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsTwo))
	p := a.propose("ann")
	for _, tok := range []string{"bob", "cat"} {
		if c := a.confirm(tok, p); c != 403 { // the reason, confirmations_unsupported, is in the log: a rule's refusal is a plain 403
			t.Fatalf("%s confirms where two are asked: %d", tok, c)
		}
	}
	if prop, st := a.state(p); prop != "set" || st != "inactive" {
		t.Fatalf("a refused confirm changed the record: %s %s", prop, st)
	}
	if c := a.reject("bob", p); c != 200 {
		t.Fatalf("a second person rejects: %d", c)
	}
}

// An agent proposes. It confirms only where the meta rows let a kind of agent decide: under person_only it cannot, nor a person acting through
// an agent; with no person_only row the engine lets it, so the Go person check is not asked.
func TestEngineSettingsAnAgentProposesAndPersonOnlyKeepsItFromConfirming(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsFour))
	p := a.propose("bot")
	for _, tok := range []string{"bot", "viaann"} {
		if c := a.confirm(tok, p); c != 403 {
			t.Fatalf("%s confirms where person_only lists the move: %d", tok, c)
		}
	}
	if c := a.confirm("bob", p); c != 200 {
		t.Fatalf("a person confirms what an agent proposed: %d", c)
	}
	b := newSettingsApp(t, settingsDoc(metaSettingsOne))
	q := b.propose("ann")
	if c := b.confirm("bot", q); c != 200 {
		t.Fatalf("an agent confirms where no row keeps the move to persons: %d", c)
	}
}

// The reject is decided by the same evaluation: a person other than the proposer rejects under four eyes, an agent does not, and the proposer
// always withdraws.
func TestEngineSettingsRejectIsDecidedLikeConfirmAndTheProposerWithdraws(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsFour))
	p := a.propose("ann")
	if c := a.reject("bot", p); c != 403 {
		t.Fatalf("an agent rejects where person_only lists the move: %d", c)
	}
	if c := a.reject("bob", p); c != 200 {
		t.Fatalf("a second person rejects: %d", c)
	}
	a.repropose("ann", p)
	if c := a.reject("ann", p); c != 200 {
		t.Fatalf("the proposer withdraws: %d", c)
	}
	if prop, _ := a.state(p); prop != "rejected" {
		t.Fatalf("the withdrawal did not apply: %s", prop)
	}
}

// Unknown and system decide nothing, by any move, and not even a withdrawal; a decision of another module is no decision here: meta rows that
// list only the moves of policy let nobody confirm or reject a settings change, but its proposer still withdraws.
func TestEngineSettingsTheFloorAndTheModule(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsOne))
	p := a.propose("ann")
	for _, tok := range []string{"unk", "sys"} {
		if c := a.confirm(tok, p); c != 403 {
			t.Fatalf("%s confirms: %d", tok, c)
		}
		if c := a.reject(tok, p); c != 403 {
			t.Fatalf("%s rejects: %d", tok, c)
		}
	}
	if code, m := a.call("unk", "POST", "/settings", `{"key":"shop.api.rate","value":"6"}`); code == 201 { // a proposal by an unknown kind, then its own withdrawal
		if c := a.reject("unk", "/settings/"+m["id"].(string)); c != 403 {
			t.Fatalf("an unknown kind withdraws its own proposal: %d", c)
		}
	}
	b := newSettingsApp(t, settingsDoc(metaNoSettings))
	q := b.propose("ann")
	if c := b.confirm("ann", q); c != 403 {
		t.Fatalf("a policy approval stands for a settings confirm: %d", c)
	}
	if c := b.confirm("bob", q); c != 403 {
		t.Fatalf("a second person confirms though no meta row lists settings.confirm: %d", c)
	}
	if c := b.reject("ann", q); c != 200 {
		t.Fatalf("the proposer's withdrawal depends on the meta rows: %d", c)
	}
}

// The who of the meta rows bounds the decision, and the proposer's withdrawal passes it.
func TestEngineSettingsWhoOfTheMetaRowsBoundsTheDecision(t *testing.T) {
	meta := strings.Replace(metaSettingsOne, `{"classes"`, `{"who":["ann","bob"],"classes"`, 1)
	a := newSettingsApp(t, settingsDoc(meta))
	p := a.propose("cat")
	if c := a.confirm("cat", p); c != 403 {
		t.Fatalf("an actor the meta rows do not name confirms: %d", c)
	}
	if c := a.reject("cat", p); c != 200 {
		t.Fatalf("the proposer withdraws past who: %d", c)
	}
	a.repropose("cat", p)
	if c := a.confirm("bob", p); c != 200 {
		t.Fatalf("an actor the meta rows name confirms: %d", c)
	}
}

// A deny row of a table that fires on a move the meta rows list refuses it (a deny row only narrows, so a table never allows what the meta rows
// do not): one on the move's action for agents refuses the confirm and the reject of an agent the meta rows let decide, a person still decides,
// and the proposer still withdraws. (A deny row that refused every person present would be a lock-out, which the seed refuses.)
func TestEngineSettingsADenyRowOnAListedMoveRefusesIt(t *testing.T) {
	deny := `{"key":"no-agent-confirm","title":"No agent confirms","when":{"action":{"in":["confirm","reject"]},"kind":{"eq":"agent"}},"effect":"deny"}`
	a := newSettingsApp(t, settingsDoc(metaSettingsOne, deny))
	p := a.propose("ann")
	if c := a.confirm("bot", p); c != 403 {
		t.Fatalf("a deny row on the move let an agent confirm: %d", c)
	}
	if c := a.reject("bot", p); c != 403 {
		t.Fatalf("a deny row on the move let an agent reject: %d", c)
	}
	if prop, _ := a.state(p); prop != "set" {
		t.Fatalf("the refused move changed the proposal: %s", prop)
	}
	if c := a.confirm("bob", p); c != 200 {
		t.Fatalf("a person is not what the deny row names: %d", c)
	}
	code, m := a.call("bot", "POST", "/settings", `{"key":"shop.api.rate2","value":"5"}`)
	if code != 201 {
		t.Fatalf("an agent proposes: %d %v", code, m)
	}
	if c := a.reject("bot", "/settings/"+m["id"].(string)); c != 200 {
		t.Fatalf("the proposer withdraws past a deny row: %d", c)
	}
}

// A deny row on another action, and an audit row on the move, leave the confirm to the meta rows.
func TestEngineSettingsADenyRowOnAnotherActionOrInAuditLeavesAListedMove(t *testing.T) {
	for name, deny := range map[string]string{
		"another action": `{"key":"no-delete","title":"No delete","when":{"action":{"eq":"delete"}},"effect":"deny"}`,
		"audit":          `{"key":"watch","title":"Watch","when":{"action":{"in":["confirm","reject"]}},"effect":"deny","mode":"audit"}`,
	} {
		a := newSettingsApp(t, settingsDoc(metaSettingsOne, deny))
		if c := a.confirm("bob", a.propose("ann")); c != 200 {
			t.Errorf("%s: a confirm: %d", name, c)
		}
	}
}

// The proposers of a pending change that cannot be read leave nobody apart from them: where the class asks apart nobody confirms, and the
// one-person default does not ask.
func TestEngineSettingsUnreadableProposersRefuseWhereApartIsAsked(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsFour))
	p := a.propose("ann")
	if _, err := a.db.Exec(context.Background(), `UPDATE settings SET proposers = 'garbage'`); err != nil {
		t.Fatal(err)
	}
	if c := a.confirm("bob", p); c != 403 {
		t.Fatalf("a confirm with unreadable proposers under apart: %d", c)
	}
	b := newSettingsApp(t, settingsDoc(metaSettingsOne))
	q := b.propose("ann")
	if _, err := b.db.Exec(context.Background(), `UPDATE settings SET proposers = 'garbage'`); err != nil {
		t.Fatal(err)
	}
	if c := b.confirm("bob", q); c != 200 {
		t.Fatalf("a confirm with unreadable proposers where nothing is asked apart: %d", c)
	}
}

// With no version in force the engine is closed: nobody confirms. A seed puts the meta rows in force; the settings module does not decide for itself.
func TestEngineSettingsNoVersionInForceIsClosed(t *testing.T) {
	a := newSettingsApp(t, "")
	if code, _ := a.call("ann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`); code != 403 {
		t.Fatalf("a proposal with no version in force: %d", code)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO settings (id, version, created_at, updated_at, key, value, status, proposal, proposed_value, proposed_by, proposers, base)
		VALUES (gen_random_uuid(), 1, now(), now(), 'shop.api.rate', NULL, 'inactive', 'set', '5', 'bob', '["bob"]', 'shop.api.rate')`); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := a.db.QueryRow(context.Background(), `SELECT id::text FROM settings`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := send(t, "ann", "PATCH", a.url+"/settings/"+id, `{"proposal":"none","proposed_value":"5"}`, "If-Match", `"1"`); c != 403 && c != 404 { // closed: refused, or hidden as a record the rule does not show
		t.Fatalf("a confirm with no version in force: %d", c)
	}
}

// allowSettings lets a test of the moves skip the start check of the settings resource (the version in force carries the reveal row); the tests
// of that row (engine_high_impact_test.go) do not call it.
func allowSettings(t *testing.T) {
	t.Helper()
	testAllowFirstParty = map[string]bool{"setting": true}
	t.Cleanup(func() { testAllowFirstParty = nil })
}

// The shipped meta templates let a settings change be decided: their meta rows list settings.confirm and settings.reject, so a person other
// than the proposer confirms under four eyes, and an agent (or an agent's person) never does where the move is kept to a person.
func TestEngineSettingsTheShippedMetaTemplatesJudgeASettingsConfirm(t *testing.T) {
	for _, name := range []string{"person-only", "four-eyes", "policy-admin"} {
		raw, err := os.ReadFile("testdata/examples/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Meta struct {
				Classes map[string]struct {
					Need  int
					Apart bool
					Moves []string
				}
				PersonOnly []string `json:"person_only"`
			}
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		m := lifecycle.Meta{Classes: map[lifecycle.Class]lifecycle.ClassRule{}, PersonOnly: doc.Meta.PersonOnly}
		for c, r := range doc.Meta.Classes {
			m.Classes[lifecycle.Class(c)] = lifecycle.ClassRule{Need: r.Need, Apart: r.Apart, Moves: r.Moves}
		}
		proposer := []z0.Author{{Actor: "ann"}}
		for _, move := range []string{"settings.confirm", "settings.reject"} {
			if err := lifecycle.Judge(m, lifecycle.ClassWidens, move, "settings", lifecycle.Principal{Actor: "bob", Kind: z0.KindPerson}, proposer); err != nil {
				t.Errorf("z0/%s: a second person cannot %s: %v", name, move, err)
			}
		}
		agent := lifecycle.Principal{Actor: "bot", Kind: z0.KindAgent}
		if kept := slices.Contains(doc.Meta.PersonOnly, "settings.confirm"); kept != (lifecycle.Judge(m, lifecycle.ClassWidens, "settings.confirm", "settings", agent, proposer) != nil) {
			t.Errorf("z0/%s: an agent's confirm and the person_only list disagree", name)
		}
	}
}

// Only the principal of the CURRENT proposal withdraws it: not an earlier proposer the current one replaced, and not an agent that was only the
// via of an earlier proposal (a reject of theirs is a decision, which person_only keeps to persons); an agent that proposed itself withdraws its
// own, though the rows keep the moves to persons.
func TestEngineSettingsOnlyTheCurrentProposerWithdraws(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsFour))
	p := a.propose("bot")
	if code, m := a.call("bob", "PATCH", p, `{"value":"6"}`); code != 200 || m["proposed_by"] != "bob" {
		t.Fatalf("bob replaces the proposal: %d %v", code, m)
	}
	if c := a.reject("bot", p); c != 403 {
		t.Fatalf("an earlier proposer, replaced, withdraws: %d", c)
	}
	if c := a.reject("bob", p); c != 200 {
		t.Fatalf("the current proposer withdraws: %d", c)
	}

	code, m := a.call("viaann", "POST", "/settings", `{"key":"shop.api.rate2","value":"5"}`)
	if code != 201 {
		t.Fatalf("ann proposes through bot: %d %v", code, m)
	}
	q := "/settings/" + m["id"].(string)
	if code, m := a.call("bob", "PATCH", q, `{"value":"6"}`); code != 200 || m["proposed_by"] != "bob" {
		t.Fatalf("bob replaces the proposal: %d %v", code, m)
	}
	if c := a.reject("bot", q); c != 403 {
		t.Fatalf("an agent that was only the via of an earlier proposal withdraws: %d", c)
	}

	b := newSettingsApp(t, settingsDoc(metaSettingsFour))
	if c := b.reject("bot", b.propose("bot")); c != 200 {
		t.Fatalf("an agent withdraws the proposal it made: %d", c)
	}
}

// rowOf is the proposal and the value of the row at path, read from the database.
func (a *setApp) rowOf(path string) (proposal string, value *string) {
	a.t.Helper()
	if err := a.db.QueryRow(context.Background(), `SELECT proposal, value FROM settings WHERE id::text = $1`, strings.TrimPrefix(path, "/settings/")).Scan(&proposal, &value); err != nil {
		a.t.Fatal(err)
	}
	return proposal, value
}

// row is the id, proposal and value of the only row of settings, read from the database.
func (a *setApp) row() (id, proposal string, value *string) {
	a.t.Helper()
	if err := a.db.QueryRow(context.Background(), `SELECT id::text, proposal, value FROM settings`).Scan(&id, &proposal, &value); err != nil {
		a.t.Fatal(err)
	}
	return id, proposal, value
}

// A table gates neither the move nor the edits the hook makes with it (the value, the status, who proposed) by what it says of other actions: a
// deny row on patch and update, and a table with no patch row, leave a confirm and a reject the caller may read and the meta rows allow.
func TestEngineSettingsATableNeverGatesAMoveItsOwnEditsOrItsName(t *testing.T) {
	denyPatch := `{"key":"no-patch","title":"No patch","when":{"action":{"in":["update","patch"]}},"effect":"deny"}`
	readCreate := `{"key":"rc","title":"Read and propose","when":{"action":{"in":["read","create"]}},"effect":"allow"}`
	for name, doc := range map[string]string{
		"a deny row on patch": settingsDoc(metaSettingsOne, denyPatch),
		"no patch row":        settingsRows(metaSettingsOne, readCreate),
	} {
		a := newSettingsApp(t, doc)
		p := a.propose("ann")
		if c := a.confirm("bob", p); c != 200 {
			t.Errorf("%s: a confirm: %d", name, c)
		}
		if prop, v := a.rowOf(p); prop != "none" || v == nil || *v != "5" {
			t.Errorf("%s: the change did not apply: %s %v", name, prop, v)
		}
		code, m := a.call("ann", "POST", "/settings", `{"key":"shop.api.rate2","value":"5"}`)
		if code != 201 {
			t.Fatalf("%s: a second proposal: %d %v", name, code, m)
		}
		if c := a.reject("bob", "/settings/"+m["id"].(string)); c != 200 {
			t.Errorf("%s: a reject: %d", name, c)
		}
	}
}

// ...but a plain edit that makes no move is the table's: a deny row on patch refuses it.
func TestEngineSettingsAPlainPatchIsStillTheTables(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsOne, `{"key":"no-patch","title":"No patch","when":{"action":{"in":["update","patch"]}},"effect":"deny"}`))
	p := a.propose("ann")
	if c, _ := a.call("bob", "PATCH", p, `{"value":"6"}`); c == 200 {
		t.Fatalf("a deny row on patch let a plain edit through: %d", c)
	}
}

// The meta rows' verdict is intersected with what the table lets the caller READ: a record it does not show is the 404 of an absent id, and
// nothing changes, however the meta rows judge.
func TestEngineSettingsAConfirmOfARecordTheCallerCannotReadIsNotFound(t *testing.T) {
	agents := `{"key":"agents","title":"Agents only","when":{"kind":{"eq":"agent"},"action":{"in":["read","create","update","patch"]}},"effect":"allow"}`
	a := newSettingsApp(t, settingsRows(metaSettingsOne, agents))
	if code, m := a.call("bot", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`); code != 201 {
		t.Fatalf("the agent proposes: %d %v", code, m)
	}
	id, _, _ := a.row()
	for _, body := range []string{`{"proposal":"none","proposed_value":"5"}`, `{"proposal":"rejected"}`} {
		if c, _, _ := send(t, "ann", "PATCH", a.url+"/settings/"+id, body, "If-Match", `"1"`); c != 404 {
			t.Errorf("%s by a person who cannot read the record: %d", body, c)
		}
	}
	if _, prop, v := a.row(); prop != "set" || v != nil {
		t.Fatalf("the record changed: %s %v", prop, v)
	}
}

// With no table naming the resource the engine is closed to it, a decision move too: refused (hidden as a record the rule does not show),
// the record unchanged, for the confirm and for the withdrawal of its proposer.
func TestEngineSettingsAConfirmWhereNoTableNamesTheResourceIsClosed(t *testing.T) {
	a := newSettingsApp(t, `{"schema":1,"tables":[],"meta":`+metaSettingsOne+`}`)
	if _, err := a.db.Exec(context.Background(), `INSERT INTO settings (id, version, created_at, updated_at, key, value, status, proposal, proposed_value, proposed_by, proposers, base)
		VALUES (gen_random_uuid(), 1, now(), now(), 'shop.api.rate', NULL, 'inactive', 'set', '5', 'bob', '["bob"]', 'shop.api.rate')`); err != nil {
		t.Fatal(err)
	}
	id, _, _ := a.row()
	for tok, body := range map[string]string{"ann": `{"proposal":"none","proposed_value":"5"}`, "bob": `{"proposal":"rejected"}`} {
		if c, _, _ := send(t, tok, "PATCH", a.url+"/settings/"+id, body, "If-Match", `"1"`); c != 403 && c != 404 {
			t.Errorf("%s: a move on a closed resource: %d", tok, c)
		}
	}
	if _, prop, v := a.row(); prop != "set" || v != nil {
		t.Fatalf("the record changed: %s %v", prop, v)
	}
}

// Every shipped meta template keeps the confirm of a setting from an agent, its own proposal's included: a high-impact change needs a person,
// and an agent still proposes and withdraws.
func TestEngineSettingsNoShippedMetaTemplateLetsAnAgentConfirm(t *testing.T) {
	for _, name := range []string{"person-only", "four-eyes", "policy-admin"} {
		raw, err := os.ReadFile("testdata/examples/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Meta struct {
				Classes map[string]struct {
					Need  int
					Apart bool
					Moves []string
				}
				PersonOnly []string `json:"person_only"`
			}
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(doc.Meta.PersonOnly, "settings.confirm") {
			t.Errorf("z0/%s: settings.confirm is not kept to a person", name)
		}
		m := lifecycle.Meta{Classes: map[lifecycle.Class]lifecycle.ClassRule{}, PersonOnly: doc.Meta.PersonOnly}
		for c, r := range doc.Meta.Classes {
			m.Classes[lifecycle.Class(c)] = lifecycle.ClassRule{Need: r.Need, Apart: r.Apart, Moves: r.Moves}
		}
		agent := lifecycle.Principal{Actor: "bot", Kind: z0.KindAgent}
		for who, writers := range map[string][]z0.Author{"as the writer": {{Actor: "bot"}}, "as another's writer": {{Actor: "ann"}}} {
			if err := lifecycle.Judge(m, lifecycle.ClassWidens, "settings.confirm", "settings", agent, writers); err == nil {
				t.Errorf("z0/%s: an agent confirms %s", name, who)
			}
		}
		if err := lifecycle.Judge(m, lifecycle.ClassWidens, "settings.confirm", "settings", lifecycle.Principal{Actor: "bob", Kind: z0.KindPerson}, []z0.Author{{Actor: "ann"}}); err != nil {
			t.Errorf("z0/%s: a person cannot confirm: %v", name, err)
		}
	}
}

// A resource of an app that only has the NAME setting (no proposers) is no settings module's: its confirm and reject are ordinary moves of
// the tables, never decided by the meta rows alone.
func TestEngineSettingsAnAppsOwnSettingResourceIsNotTheModules(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Setting{}})
	if err != nil {
		t.Fatal(err)
	}
	if !holds(cat, "setting") {
		t.Fatal("the fields of the module are not taken for the module")
	}
	r := cat["setting"]
	r.Fields = maps.Clone(r.Fields)
	delete(r.Fields, "proposers")
	cat["setting"] = r
	if holds(cat, "setting") {
		t.Fatal("a resource with no proposers is taken for the module's")
	}
	runningMu.Lock()
	was := running
	running = cat
	runningMu.Unlock()
	t.Cleanup(func() { runningMu.Lock(); running = was; runningMu.Unlock() })
	if _, ok, err := (&engine{}).decide(context.Background(), nil, "setting", z0.Request{Move: "confirm"}); ok || err != nil {
		t.Fatalf("the decider took an app's own resource: %v %v", ok, err)
	}
}

// A DELETE of a pending proposal ends it, so it is the reject it is: judged by the meta rows (person_only, apart), never by the tables alone,
// even where a table lets everyone delete. The proposer withdraws their own proposal by it; a delete of a row with nothing pending is the tables'.
func TestEngineSettingsADeleteOfAPendingProposalIsARejectJudgedByTheMetaRows(t *testing.T) {
	del := `{"key":"del","title":"Delete","when":{"action":{"eq":"delete"}},"effect":"allow"}`
	a := newSettingsApp(t, settingsDoc(metaSettingsFour, del))
	remove := func(tok, path string) int {
		t.Helper()
		_, _, h := send(t, tok, "GET", a.url+path, "")
		code, _, _ := send(t, tok, "DELETE", a.url+path, "", "If-Match", h.Get("ETag"))
		return code
	}
	p := a.propose("ann")
	if c := remove("bot", p); c != 403 {
		t.Fatalf("an agent deletes a pending proposal of a person: %d (an ungated reject)", c)
	}
	if prop, _ := a.state(p); prop != "set" {
		t.Fatalf("the proposal went: %s", prop)
	}
	if c := remove("unk", p); c != 403 {
		t.Fatalf("a caller of no kind deletes a pending proposal: %d", c)
	}
	if c := remove("bob", p); c/100 != 2 {
		t.Fatalf("a second person ends the pending proposal by a delete, as a reject: %d", c)
	}
	p = a.propose("ann")
	if c := remove("ann", p); c/100 != 2 {
		t.Fatalf("the proposer withdraws their own proposal by a delete: %d", c)
	}
}

// ONE predicate: what the Hook of the module reads as Governed is whether the engine judges the move. An app that holds a resource called
// setting that is not the module's (no proposers) is not judged, so the Hook of such a resource keeps its own check.
func TestEngineSettingsGovernedAndTheDeciderAgree(t *testing.T) {
	a := newSettingsApp(t, settingsDoc(metaSettingsOne))
	var seen []bool
	governedProbe = func(g bool) { seen = append(seen, g) }
	t.Cleanup(func() { governedProbe = nil })
	a.propose("ann")
	if len(seen) == 0 || slices.Contains(seen, false) {
		t.Fatalf("the module's own resource is judged by the engine, so the Hook leaves it: %v", seen)
	}
	cat := maps.Clone(runningCatalogue())
	r := cat["setting"]
	r.Fields = maps.Clone(r.Fields)
	delete(r.Fields, "proposers")
	cat["setting"] = r
	runningMu.Lock()
	was := running
	running = cat
	runningMu.Unlock()
	t.Cleanup(func() { runningMu.Lock(); running = was; runningMu.Unlock() })
	seen = nil
	a.call("bob", "POST", "/settings", `{"key":"shop.api.other","value":"7"}`)
	if len(seen) == 0 || slices.Contains(seen, true) {
		t.Fatalf("the engine does not judge a resource of an app, so the Hook keeps its check: %v", seen)
	}
}

// An app that gives the engine's options and then rules of its own is refused at start: the second source would replace the engine's rules
// and leave its answer that it judges the moves, so a confirm that no row allowed would pass.
func TestEngineAndASecondRuleSourceAreRefusedAtStart(t *testing.T) {
	resetCatalogue()
	theEngine = newEngine(WithPopulation(func(context.Context) ([]lifecycle.Present, error) { return people() }))
	schemas, err := Schemas([]z0.Interface{Setting{}})
	if err != nil {
		t.Fatal(err)
	}
	allow := func(string) z0.Rule {
		return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
	}
	a, err := z0.New(schemas, append(theEngine.options(), z0.WithRules(allow), z0.InMemory())...)
	if err == nil {
		a.Close()
		t.Fatal("an engine and a second rule source start")
	}
	if !strings.Contains(err.Error(), "given twice") {
		t.Fatalf("the refusal: %v", err)
	}
}
