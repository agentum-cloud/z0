// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/finance/banktest"
)

// The cases of agents (the hub's docs/epics/18.23-plan.md, G4; round tables 105 and 106): 18 an agent triages a ticket in its two modes, 20
// an agent drafts and sends outreach by its mode and cap, and the suspend of a standing agent. Every rule is seed/agents.json, but the row of
// tables/user.json (README).

func TestMain(m *testing.M) { erptest.Main(m) }

// The scopes of the agents' tokens: what each case calls, and the reads of the records their writes name.
const (
	triageScopes   = "agent_tasks:list agent_tasks:read agent_tasks:propose agent_tasks:accept tickets:read tickets:categorize"
	outreachScopes = "outbound_messages:create outbound_messages:read outbound_messages:send leads:read leads:list agent_profiles:read agent_profiles:patch agent_profiles:resume"
)

// admin lets the world's owner make the actions on a resource (a test actor's admin row, README "Rules of the tests").
func admin(w *erptest.World, resource string, actions ...string) {
	w.T.Helper()
	w.AddRows(resource, `{"key":"world-owner-`+resource+`","when":{"all":[{"field":"$actor.id","eq":"`+w.OwnerID()+`"},{"field":"$request.action","in":["`+strings.Join(actions, `","`)+`"]}]},"then":{"effect":"allow"}}`)
}

// extend puts in force the rows of tables/<resource>.json beside the table in force for the resource, as a version the owner activates: the
// workaround of gaps S1 and S2 (people's README, "Rows on identity's tables"), here for the flow agents-sponsor-gone's get of a user.
func extend(w *erptest.World, resource string) {
	w.T.Helper()
	b, err := os.ReadFile(filepath.Join("tables", resource+".json")) // #nosec G304 -- the module's own file
	if err != nil {
		w.T.Fatal(err)
	}
	var add struct{ Rows []any }
	if err := json.Unmarshal(b, &add); err != nil {
		w.T.Fatal(err)
	}
	ds := w.Items(w.Owner(), "/decisions?resource="+resource)
	if len(ds) != 1 {
		w.T.Fatalf("the table of %s: %v", resource, ds)
	}
	vid, _ := ds[0]["active_version_id"].(string)
	table, _ := w.Get(w.Owner(), "/decision_versions/"+vid)["table"].(map[string]any)
	rows, _ := table["rows"].([]any)
	table["rows"] = append(rows, add.Rows...)
	out, _ := json.Marshal(table)
	w.Put(resource, string(out))
}

// assist widens erp-assistant's allowed scopes by the case's, as the owner, through the API: a static client is first-install data, so a
// module added after it reaches the client as an admin's patch (README, "The assistant's scopes").
func assist(w *erptest.World, scopes string) {
	w.T.Helper()
	var id, had string
	if err := w.Pool.QueryRow(context.Background(), `SELECT id::text, allowed_scopes FROM oauth_clients WHERE client_id = $1`, erptest.AssistantClient).Scan(&id, &had); err != nil {
		w.T.Fatal(err)
	}
	admin(w, "oauth_client", "get", "patch")
	if c := w.Patch(w.Owner(), "/oauth_clients/"+id, `{"allowed_scopes":"`+had+" "+scopes+`"}`); c != 200 {
		w.T.Fatalf("the owner widens erp-assistant: %d", c)
	}
}

// standing is the token of the standing agent name and the id of its profile: a machine client of its own user (an agent, never a person:
// no password, no staff_member, so it reads only what an agent row grants), with a profile the owner makes: sponsor, mode and daily cap.
func standing(w *erptest.World, name, sponsor, mode string, dailyCap int, scopes string) (tok, profile string) {
	w.T.Helper()
	return w.Standing(name, scopes), makeProfile(w, name, sponsor, mode, dailyCap)
}

// makeProfile is the owner's create of the profile of name's agent (a test actor's admin row: the owner sets the caps, which no seed can name).
func makeProfile(w *erptest.World, name, sponsor, mode string, dailyCap int) string {
	w.T.Helper()
	ensure(w, "agent_profile", func() { admin(w, "agent_profile", "create", "get") })
	return w.Make(w.Owner(), "/agent_profiles", fmt.Sprintf(`{"user_id":%q,"sponsor_id":%q,"mode":%q,"daily_cap":%d}`, w.UserID(name), w.UserID(sponsor), mode, dailyCap))
}

var once sync.Map // world -> resource -> done: the admin rows a world puts in force once

func ensure(w *erptest.World, key string, f func()) {
	if _, loaded := once.LoadOrStore(fmt.Sprintf("%p/%s", w, key), true); !loaded {
		f()
	}
}

func etag(w *erptest.World, tok, path string) string {
	_, _, h := w.Do(tok, "GET", path, "")
	return h.Get("ETag")
}

// act posts the action of the record at path as tok, at the version reader sees (an actor who cannot read the record still sends one).
func act(w *erptest.World, tok, reader, path, action, body string) (int, map[string]any) {
	w.T.Helper()
	if body == "" {
		body = "{}"
	}
	c, out, _ := w.Do(tok, "POST", path+"/"+action, body, "If-Match", etag(w, reader, path))
	return c, out
}

// taskOf waits for the task the flow agents-task opened for the ticket and answers its id.
func taskOf(w *erptest.World, reader, ticket string) string {
	w.T.Helper()
	var id string
	w.Eventually("the task of "+ticket, func() bool {
		ts := w.Items(reader, "/agent_tasks?ticket_id="+ticket)
		if len(ts) == 1 {
			id, _ = ts[0]["id"].(string)
		}
		return id != ""
	})
	return id
}

// tickets opens a standard and a VIP customer's ticket as tok: the customers' tiers decide the ticket's.
func tickets(w *erptest.World, tok string) (plain, vip string) {
	w.T.Helper()
	std := w.Make(tok, "/customers", `{"code":"S","name":"Standard"}`)
	v := w.Make(tok, "/customers", `{"code":"V","name":"Vip","tier":"vip"}`)
	plain = w.Make(tok, "/tickets", `{"subject":"invoice twice","customer_id":"`+std+`","customer_tier":"standard"}`)
	vip = w.Make(tok, "/tickets", `{"subject":"refund","customer_id":"`+v+`","customer_tier":"vip"}`)
	return plain, vip
}

// triage proposes the category for the ticket's task as the agent, a person (kim) accepts, and it answers the run of agents-triage.
func triage(t *testing.T, w *erptest.World, agent, kim, ticket, category string) string {
	t.Helper()
	task := taskOf(w, kim, ticket)
	if c, out := act(w, agent, kim, "/agent_tasks/"+task, "propose", `{"proposal_category":"`+category+`","confidence":70}`); c != 200 {
		t.Fatalf("the agent proposes: %d %v", c, out)
	}
	run := w.RunOn(w.FlowID("agents-triage"), task)
	w.Eventually("the triage waits for a person", func() bool { return w.WaitStatus(run) == "waiting" })
	if c, out := act(w, agent, kim, "/agent_tasks/"+task, "accept", ""); c != 403 {
		t.Errorf("the agent accepts its own proposal: %d %v", c, out)
	}
	if c, out := act(w, kim, kim, "/agent_tasks/"+task, "accept", ""); c != 200 {
		t.Fatalf("kim accepts: %d %v", c, out)
	}
	return run
}

// vipHolds checks that the triage run of the VIP ticket stopped at its write (row vip-in-person: no categorize through an agent's run) and that
// the ticket is as it was, then that a person categorizes it in person.
func vipHolds(t *testing.T, w *erptest.World, run, kim, vip string) {
	t.Helper()
	if s := w.Ends(run); s != "incident" || w.Get(w.Owner(), "/flow_runs/"+run)["node"] != "apply" {
		t.Errorf("the VIP triage run is %s: %v", s, w.Steps(run))
	}
	if c := w.Get(kim, "/tickets/"+vip)["category"]; c != nil {
		t.Errorf("an agent's run categorized a VIP ticket: %v", c)
	}
	if c, out := act(w, kim, kim, "/tickets/"+vip, "categorize", `{"category":"refund"}`); c != 200 {
		t.Errorf("a person categorizes the VIP ticket in person: %d %v", c, out)
	}
}

// TestCase18AssistantMode: an agent acting on ann's consent (erp-assistant, Via the client) reads the open tasks and proposes a category; a
// person who wrote none of the task accepts, and the flow agents-triage writes the category, acting for the agent. ann herself cannot accept
// her agent's proposal, nor can sam, whose ticket opened the task (the task's writers). The VIP row holds through the flow: the run's write
// of a VIP customer's ticket is refused, and a person categorizes it in person.
func TestCase18AssistantMode(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	assist(w, triageScopes)
	sam, kim, ann := w.Person("sam"), w.Person("kim"), w.Person("ann")
	agent := w.Consent("ann", triageScopes)
	plain, vip := tickets(w, sam)
	task := taskOf(w, kim, plain)
	taskOf(w, kim, vip)
	if ts := w.Items(agent, "/agent_tasks?status=open"); len(ts) != 2 {
		t.Errorf("the open tasks the assistant reads: %v", ts)
	}
	if c, out := act(w, agent, kim, "/tickets/"+plain, "categorize", `{"category":"billing"}`); c != 403 {
		t.Errorf("the assistant categorizes a ticket itself: %d %v", c, out)
	}
	if c, out := act(w, agent, kim, "/agent_tasks/"+task, "propose", `{"proposal_category":"billing","confidence":70}`); c != 200 {
		t.Fatalf("the assistant proposes: %d %v", c, out)
	}
	run := w.RunOn(w.FlowID("agents-triage"), task)
	w.Eventually("the triage waits for a person", func() bool { return w.WaitStatus(run) == "waiting" })
	for who, tok := range map[string]string{"the assistant": agent, "ann, whose agent proposed": ann} {
		if c, out := act(w, tok, kim, "/agent_tasks/"+task, "accept", ""); c != 403 || out["row"] != "four-eyes" {
			t.Errorf("%s accepts: %d %v", who, c, out)
		}
	}
	if c, out := act(w, sam, kim, "/agent_tasks/"+task, "accept", ""); c != 403 || out["row"] != "four-eyes" {
		t.Fatalf("sam, whose ticket opened the task (the flow wrote it for him), accepts: %d %v", c, out)
	}
	if c, out := act(w, kim, kim, "/agent_tasks/"+task, "accept", ""); c != 200 {
		t.Fatalf("kim accepts: %d %v", c, out)
	}
	if s := w.Ends(run); s != "done" {
		t.Fatalf("the triage run is %s: %v", s, w.Steps(run))
	}
	if tk := w.Get(kim, "/tickets/"+plain); tk["category"] != "billing" || tk["updated_by"] != w.FlowID("agents-triage") {
		t.Errorf("the ticket after the accept: %v", tk)
	}
	vipHolds(t, w, triage(t, w, agent, kim, vip, "legal"), kim, vip)
}

// TestCase18StandingMode: a standing agent (its own user, client_credentials; no staff_member and no password: never a person) reads and
// proposes while its profile is active; suspended, it reads no task and proposes nothing (agent-suspended), and its sponsor resumes it. A
// machine user with no profile reads no task and proposes nothing. The VIP row holds through its run as it does through an assistant's.
func TestCase18StandingMode(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	sam, kim := w.Person("sam"), w.Person("kim")
	bot, profile := standing(w, "bot", "sam", "ask", 0, triageScopes)
	rogue := w.Standing("rogue", triageScopes) // a machine user with no profile
	for _, name := range []string{"bot", "rogue"} {
		if n := w.Count(`SELECT (SELECT count(*) FROM staff_members WHERE user_id = $1) + (SELECT count(*) FROM password WHERE user_id = $1)`, w.UserID(name)); n != 0 {
			t.Errorf("the standing agent %s is staff or has a password: %d", name, n)
		}
	}
	plain, vip := tickets(w, sam)
	task := taskOf(w, kim, plain)
	if c, out := lists(w, rogue, "/agent_tasks"); c != 200 || len(out) != 0 {
		t.Errorf("a machine user with no profile reads the tasks: %d %v", c, out)
	}
	if c, out := act(w, rogue, kim, "/agent_tasks/"+task, "propose", `{"proposal_category":"other","confidence":1}`); c != 404 {
		t.Errorf("a standing agent with no profile proposes: %d %v", c, out)
	}
	run := triage(t, w, bot, kim, plain, "technical")
	if s := w.Ends(run); s != "done" || w.Get(kim, "/tickets/"+plain)["category"] != "technical" {
		t.Errorf("the standing triage run is %s: %v", s, w.Steps(run))
	}
	vipTask := taskOf(w, kim, vip)
	if c, out := lists(w, bot, "/agent_tasks"); c != 200 || len(out) != 2 {
		t.Errorf("the active agent reads the tasks: %d %v", c, out)
	}
	if c, out := act(w, sam, sam, "/agent_profiles/"+profile, "suspend", ""); c != 200 {
		t.Fatalf("the sponsor suspends: %d %v", c, out)
	}
	if c, out := lists(w, bot, "/agent_tasks"); c != 200 || len(out) != 0 {
		t.Errorf("a suspended agent reads the tasks: %d %v", c, out)
	}
	if c, out := act(w, bot, kim, "/agent_tasks/"+vipTask, "propose", `{"proposal_category":"refund","confidence":70}`); c != 404 {
		t.Errorf("a suspended agent proposes: %d %v", c, out)
	}
	if c, out := act(w, sam, sam, "/agent_profiles/"+profile, "resume", ""); c != 200 {
		t.Fatalf("the sponsor resumes: %d %v", c, out)
	}
	vipHolds(t, w, triage(t, w, bot, kim, vip, "refund"), kim, vip)
}

// lists is tok's list at path: the status and the items. A row that refuses an actor filters a list (docs/policy.md, "Reads: the rows
// filter"): what it refuses is an empty list, and the row is named on a write.
func lists(w *erptest.World, tok, path string) (int, []any) {
	w.T.Helper()
	c, out, _ := w.Do(tok, "GET", path, "")
	items, _ := out["items"].([]any)
	return c, items
}

// outreach is a world with a lead, the sponsor sam's standing agent bot in mode with the daily cap, and a draft maker of bot's.
func outreach(t *testing.T, mode string, dailyCap int) (w *erptest.World, bot, profile, lead string, draft func() string) {
	t.Helper()
	w = erptest.New(t)
	sam := w.Person("sam")
	bot, profile = standing(w, "bot", "sam", mode, dailyCap, outreachScopes)
	lead = w.Make(sam, "/leads", `{"name":"L","email":"buyer@bigco.com","company_size":10}`)
	return w, bot, profile, lead, func() string {
		return w.Make(bot, "/outbound_messages", `{"lead_id":"`+lead+`","template":"intro","agent_profile_id":"`+profile+`"}`)
	}
}

// TestCase20Modes: what a standing agent may send is its mode, which its sponsor sets in person: plan drafts only, ask leaves the send to a
// person, auto sends its own drafts up to its daily cap. The agent changes neither its mode nor its cap, the sponsor changes the mode alone,
// another staff member nothing; the sponsor is told of each draft.
func TestCase20Modes(t *testing.T) {
	t.Parallel()
	w, bot, profile, lead, draft := outreach(t, "plan", 2)
	sam, kim := w.Person("sam"), w.Person("kim")
	if c, out, _ := w.Do(sam, "POST", "/agent_profiles", `{"user_id":"`+w.UserID("kim")+`","sponsor_id":"`+w.UserID("sam")+`","mode":"auto","daily_cap":99}`); c != 403 {
		t.Errorf("a staff member makes an agent profile: %d %v", c, out)
	}
	w.Customer("cat")
	if c, out, _ := w.Do(w.Owner(), "POST", "/agent_profiles", `{"user_id":"`+w.UserID("kim")+`","sponsor_id":"`+w.UserID("cat")+`"}`); c != 403 || out["row"] != "sponsor-is-staff" {
		t.Errorf("a customer sponsors an agent: %d %v", c, out)
	}
	if c, out, _ := w.Do(bot, "POST", "/outbound_messages", `{"lead_id":"`+lead+`","template":"intro"}`); c != 403 {
		t.Errorf("a standing draft names no profile: %d %v", c, out)
	}
	_, other := standing(w, "bot2", "sam", "auto", 9, outreachScopes)
	if c, out, _ := w.Do(bot, "POST", "/outbound_messages", `{"lead_id":"`+lead+`","template":"intro","agent_profile_id":"`+other+`"}`); c == 201 {
		t.Errorf("a draft names another agent's profile: %d %v", c, out)
	}
	// no one but the agent names its profile (profile-is-own): a person's draft, or their assistant's, in bot's name is refused, and sam is
	// told of nothing
	assist(w, "outbound_messages:create leads:read")
	for who, tok := range map[string]string{"kim": kim, "kim's assistant": w.Consent("kim", "outbound_messages:create leads:read")} {
		if c, out, _ := w.Do(tok, "POST", "/outbound_messages", `{"lead_id":"`+lead+`","template":"intro","agent_profile_id":"`+profile+`"}`); c != 403 || out["row"] != "profile-is-own" {
			t.Errorf("%s drafts in the agent's name: %d %v", who, c, out)
		}
	}
	d1 := draft()
	send := func(tok, id string) (int, map[string]any) {
		return act(w, tok, sam, "/outbound_messages/"+id, "send", "")
	}
	if c, out := send(bot, d1); c != 403 || out["row"] != "not-in-auto" {
		t.Errorf("plan: the agent sends: %d %v", c, out)
	}
	for who, tok := range map[string]string{"the agent": bot, "kim, not the sponsor": kim} {
		if c := w.Patch(tok, "/agent_profiles/"+profile, `{"mode":"auto"}`); c != 403 {
			t.Errorf("%s sets the mode: %d", who, c)
		}
	}
	if c := w.Patch(sam, "/agent_profiles/"+profile, `{"daily_cap":100}`); c != 403 {
		t.Errorf("the sponsor raises the cap: %d", c)
	}
	mode := func(m string) {
		if c := w.Patch(sam, "/agent_profiles/"+profile, `{"mode":"`+m+`"}`); c != 200 {
			t.Fatalf("the sponsor sets %s: %d", m, c)
		}
	}
	mode("ask")
	if c, out := send(bot, d1); c != 403 || out["row"] != "not-in-auto" {
		t.Errorf("ask: the agent sends: %d %v", c, out)
	}
	if c, out := send(kim, d1); c != 200 {
		t.Errorf("ask: a person sends: %d %v", c, out)
	}
	mode("auto")
	for i, want := range []int{200, 200, 403} {
		if c, out := send(bot, draft()); c != want || (c == 403 && out["row"] != "over-daily-cap") {
			t.Errorf("auto: send %d: %d %v, want %d", i+1, c, out, want)
		}
	}
	w.Make(kim, "/outbound_messages", `{"lead_id":"`+lead+`","template":"intro"}`) // a person's draft tells nobody
	w.Eventually("the sponsor is told of each of the agent's four drafts", func() bool { return len(w.Items(sam, "/agent_notices")) == 4 })
	if n := w.Items(kim, "/agent_notices"); len(n) != 0 {
		t.Errorf("another staff member reads the sponsor's notices: %v", n)
	}
}

// TestCase20CapConcurrent: ten drafts sent at once by an agent in mode auto with a daily cap of 3 make exactly 3 sends. The anomaly ruled out
// is write skew: each send reads the count of the agent's sends of the last 24 hours (the input sent of over-daily-cap) and writes a row
// that count reads; the judge reads it in the write's SERIALIZABLE transaction, so of two sends that read the same count one is aborted
// (40001), run again and refused.
func TestCase20CapConcurrent(t *testing.T) {
	t.Parallel()
	w, bot, _, _, draft := outreach(t, "auto", 3)
	sam := w.Person("sam")
	ids := make([]string, 10)
	tags := make([]string, 10)
	for i := range ids {
		ids[i] = draft()
		tags[i] = etag(w, sam, "/outbound_messages/"+ids[i])
	}
	codes := make([]int, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], _, _ = w.Do(bot, "POST", "/outbound_messages/"+ids[i]+"/send", "{}", "If-Match", tags[i])
		}(i)
	}
	wg.Wait()
	sent := 0
	for _, c := range codes {
		if c == 200 {
			sent++
		} else if c != 403 {
			t.Errorf("a concurrent send answered %d (codes %v)", c, codes)
		}
	}
	if n := w.Count(`SELECT count(*) FROM outbound_messages WHERE status = 'sent'`); sent != 3 || n != 3 {
		t.Errorf("%d sends answered 200 and %d are sent, want 3 under a cap of 3 (codes %v)", sent, n, codes)
	}
}

// TestCase19Suspend: a suspended agent reads, drafts and sends nothing (row agent-suspended: it cannot get its own draft, so its send is
// 404); it cannot resume itself, nor can a staff member who is not its sponsor; its sponsor resumes it in person. With the owner's version of
// identity's user table (tables/user.json, gap S2), disabling the sponsor's user makes the flow agents-sponsor-gone suspend every active agent
// the sponsor sponsors; the shipped app has no such version and the flow cannot run, but agent-unsponsored refuses the agent all the same
// (TestCase20SponsorDisabled).
func TestCase19Suspend(t *testing.T) {
	t.Parallel()
	w, bot, profile, lead, draft := outreach(t, "auto", 5)
	sam, kim := w.Person("sam"), w.Person("kim")
	d := draft()
	path := "/agent_profiles/" + profile
	if c, out := lists(w, bot, "/leads"); c != 200 || len(out) != 1 {
		t.Errorf("the active agent lists the leads: %d %v", c, out)
	}
	if c, out := act(w, sam, sam, path, "suspend", ""); c != 200 {
		t.Fatalf("the sponsor suspends: %d %v", c, out)
	}
	if c, out := act(w, bot, sam, "/outbound_messages/"+d, "send", ""); c != 404 {
		t.Errorf("a suspended agent sends: %d %v", c, out)
	}
	if c, out, _ := w.Do(bot, "POST", "/outbound_messages", `{"lead_id":"`+lead+`","template":"x","agent_profile_id":"`+profile+`"}`); c != 403 || out["row"] != "agent-suspended" {
		t.Errorf("a suspended agent drafts: %d %v", c, out)
	}
	if c, out := lists(w, bot, "/leads"); c != 200 || len(out) != 0 {
		t.Errorf("a suspended agent lists the leads: %d %v", c, out)
	}
	for who, tok := range map[string]string{"the agent": bot, "kim, not the sponsor": kim} {
		if c, out := act(w, tok, sam, path, "resume", ""); c == 200 {
			t.Errorf("%s resumes the agent: %v", who, out)
		}
	}
	if c, out := act(w, sam, sam, path, "resume", ""); c != 200 {
		t.Fatalf("the sponsor resumes: %d %v", c, out)
	}
	if c, out := act(w, bot, sam, "/outbound_messages/"+d, "send", ""); c != 200 {
		t.Errorf("the resumed agent sends: %d %v", c, out)
	}

	d2 := draft()
	extend(w, "user")
	admin(w, "user", "disable")
	if c, out := act(w, w.Owner(), w.Owner(), "/users/"+w.UserID("sam"), "disable", ""); c != 200 {
		t.Fatalf("the owner disables the sponsor: %d %v", c, out)
	}
	w.Eventually("the sponsor's agent is suspended", func() bool {
		return w.Count(`SELECT count(*) FROM agent_profiles WHERE id = $1 AND status = 'suspended'`, profile) == 1
	})
	if c, out := act(w, bot, kim, "/outbound_messages/"+d2, "send", ""); c != 404 {
		t.Errorf("the agent of a disabled sponsor sends: %d %v", c, out)
	}
}

// TestCase20SponsorDisabled: the sponsor is checked when the agent acts, not only when its profile is written. In the shipped app (no owner's
// version of the user table, gap S2) disabling the sponsor's user starts no suspend, and the profile stays active; the agent is refused all the
// same (agent-unsponsored): it drafts, sends and reads nothing.
func TestCase20SponsorDisabled(t *testing.T) {
	t.Parallel()
	w, bot, profile, lead, draft := outreach(t, "auto", 5)
	kim, d := w.Person("kim"), draft()
	if c, out := lists(w, bot, "/leads"); c != 200 || len(out) != 1 {
		t.Errorf("the agent of an enabled sponsor lists the leads: %d %v", c, out)
	}
	admin(w, "user", "disable")
	if c, out := act(w, w.Owner(), w.Owner(), "/users/"+w.UserID("sam"), "disable", ""); c != 200 {
		t.Fatalf("the owner disables the sponsor: %d %v", c, out)
	}
	if c, out, _ := w.Do(bot, "POST", "/outbound_messages", `{"lead_id":"`+lead+`","template":"x","agent_profile_id":"`+profile+`"}`); c != 403 || out["row"] != "agent-unsponsored" {
		t.Errorf("the agent of a disabled sponsor drafts: %d %v", c, out)
	}
	if c, out := act(w, bot, kim, "/outbound_messages/"+d, "send", ""); c != 404 {
		t.Errorf("the agent of a disabled sponsor sends: %d %v", c, out)
	}
	if c, out := lists(w, bot, "/leads"); c != 200 || len(out) != 0 {
		t.Errorf("the agent of a disabled sponsor lists the leads: %d %v", c, out)
	}
	if s := w.Get(w.Owner(), "/agent_profiles/"+profile)["status"]; s != "active" {
		t.Errorf("the profile without the owner's version: %v", s)
	}
}

// payScopes are the standing payer's: read and release a payment run, ask an approval and vote (a vote it is refused), and the patch of
// its profile it is refused.
const payScopes = "payment_runs:read payment_runs:list payment_runs:approve approval_requests:create approval_requests:read approvals:create agent_profiles:read agent_profiles:patch"

// ledger is a world of case 19: staff sam and kim, the test's bank, and the standing agent payer, sponsored by sam, whose profile the owner
// makes with its envelope (one release alone) and its budget (24 hours). A release is finance's approve of a payment_run (README, case 19).
type ledger struct {
	*erptest.World
	sam, kim, payer, profile string
	bank                     *banktest.Bank
	seen                     map[string]bool // the payment runs handed out
}

func newLedger(t *testing.T, envelope, budget string) *ledger {
	t.Helper()
	w := erptest.New(t)
	l := &ledger{World: w, sam: w.Person("sam"), kim: w.Person("kim"), bank: banktest.New(t), seen: map[string]bool{}}
	l.payer = w.Standing("payer", payScopes)
	ensure(w, "agent_profile", func() { admin(w, "agent_profile", "create", "get") })
	amount := func(v string) string { // "" is none
		if v == "" {
			return "null"
		}
		return strconv.Quote(v)
	}
	l.profile = w.Make(w.Owner(), "/agent_profiles", fmt.Sprintf(`{"user_id":%q,"sponsor_id":%q,"pay_envelope":%s,"pay_budget":%s}`, w.UserID("payer"), w.UserID("sam"), amount(envelope), amount(budget)))
	admin(w, "bank_connection", "create", "get", "list") // the bank's address is the owner's alone (finance's README)
	w.Make(w.Owner(), "/bank_connections", `{"name":"test bank","url":"`+l.bank.URL+`"}`)
	admin(w, "vendor_bill", "get") // the owner starts ap-due by hand
	// Core's approval tables take no seed (finance's README, N5): the owner's rows let the test's actors ask and vote. The vote rows admit
	// the payer and sam's assistant too, so what refuses their votes is core's approve-person-only, not a missing row.
	ids := `"` + strings.Join([]string{w.UserID("sam"), w.UserID("kim"), w.UserID("payer")}, `","`) + `"`
	w.AddRows("approval_request", `{"key":"world-ask","when":{"all":[{"field":"$actor.id","in":[`+ids+`]},{"field":"$request.action","in":["create","get","list"]}]},"then":{"effect":"allow"}}`)
	w.AddRows("approval", `{"key":"world-vote","when":{"all":[{"field":"$actor.id","in":[`+ids+`]},{"field":"$request.action","in":["create","get","list"]}]},"then":{"effect":"allow"}}`)
	return l
}

// run is a payment run of one bill of amount, waiting for its release: sam writes the vendor and the bill, kim approves both, the owner
// starts ap-due and the weekly run by hand (finance's tests do the same).
func (l *ledger) run(code, amount string) string {
	l.T.Helper()
	v := l.Make(l.sam, "/vendors", `{"code":"`+code+`","name":"Vendor `+code+`"}`)
	bill := l.Make(l.sam, "/vendor_bills", `{"vendor_id":"`+v+`","reference":"B-`+code+`","amount":"`+amount+`","due_at":"`+time.Now().Add(72*time.Hour).UTC().Format(time.RFC3339)+`"}`)
	l.Make(l.sam, "/vendor_bill_lines", `{"vendor_bill_id":"`+bill+`","description":"goods","qty":1,"unit_price":"`+amount+`"}`)
	for _, p := range []string{"/vendors/" + v, "/vendor_bills/" + bill} {
		if c := l.Move(l.kim, p, "approve", ""); c != 200 {
			l.T.Fatalf("kim approves %s: %d", p, c)
		}
	}
	if r := l.Start(l.FlowID("ap-due"), bill); l.Ends(r) != "done" {
		l.T.Fatalf("the bill %s does not fall due: %v", code, l.Steps(r))
	}
	week := l.Make(l.Owner(), "/flow_runs", `{"flow_id":"`+l.FlowID("ap-weekly-run")+`"}`)
	l.Eventually("the payment run waits for its release", func() bool { return l.WaitStatus(week) == "waiting" })
	for _, r := range l.Items(l.sam, "/payment_runs?status=submitted") {
		if id, _ := r["id"].(string); !l.seen[id] {
			l.seen[id] = true
			return id
		}
	}
	l.T.Fatalf("no new payment run for %s", code)
	return ""
}

// release is tok's release of the payment run, citing the approval request r ("" cites none), at the version kim reads (an actor who cannot
// read the run still sends one).
func (l *ledger) release(tok, run, r string) (int, map[string]any) {
	l.T.Helper()
	hdr := []string{"If-Match", etag(l.World, l.kim, "/payment_runs/"+run)}
	if r != "" {
		hdr = append(hdr, "Approval-Request", r)
	}
	c, out, _ := l.Do(tok, "POST", "/payment_runs/"+run+"/approve", "{}", hdr...)
	return c, out
}

// controls are the controls of the record at path in kim's hypermedia document (staff: the widest person's rows).
func (l *ledger) controls(path string) map[string]any {
	l.T.Helper()
	_, doc, _ := l.Do(l.kim, "GET", path, "", "Accept", "application/vnd.z0+json")
	ctl, _ := doc["_controls"].(map[string]any)
	return ctl
}

// ask is the payer's approval request for the release of the run.
func (l *ledger) ask(run string) string {
	l.T.Helper()
	return l.Make(l.payer, "/approval_requests", fmt.Sprintf(`{"operation":"approve_payment_run","record_id":%q,"input":{},"expires_at":%q}`, run, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
}

// vote is tok's approving vote on the request r: the status and the answer.
func (l *ledger) vote(tok, r string) (int, map[string]any) {
	l.T.Helper()
	c, out, _ := l.Do(tok, "POST", "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	return c, out
}

// sent waits until the bank holds the payment of the run, of amount.
func (l *ledger) sent(run, amount string) {
	l.T.Helper()
	l.Eventually("the bank holds the payment of "+run, func() bool {
		ps := l.Items(l.sam, "/payments?payment_run_id="+run)
		if len(ps) != 1 || ps[0]["status"] != "sent" {
			return false
		}
		id, _ := ps[0]["id"].(string)
		return l.bank.Held()[id].Amount == amount
	})
}

// TestCase19EnvelopeAndApproval: a standing agent releases a payment run alone within its envelope (1,000.00). Over it, the release needs
// a person's vote on an approval_request the agent asked and cites: uncited, cited with no vote, and its own vote or its sponsor's
// assistant's (refused by core's approve-person-only) are 403 agents-over-envelope; kim's vote releases it. The budget (2,500.00 in 24
// hours) is the server's sum of what the agent released: one run over the whole of it is 403 agents-run-over-budget even with a vote, a
// run past what is left is 403 agents-over-budget, a vote lifts neither, and a person releases it in person. The agent cannot raise its envelope or budget, nor can its sponsor, nor its sponsor's assistant.
// A sentinel pins the budget's source: an approved run offers staff no write.
func TestCase19EnvelopeAndApproval(t *testing.T) {
	t.Parallel()
	l := newLedger(t, "1000.00", "2500.00")
	assist(l.World, "approvals:create agent_profiles:read agent_profiles:patch")
	helper := l.Consent("sam", "approvals:create agent_profiles:read agent_profiles:patch") // sam's assistant, Via erp-assistant

	huge := l.run("V0", "3000.00") // over the whole budget: a person's vote lifts the envelope, never the budget
	r := l.ask(huge)
	if c, out := l.vote(l.kim, r); c != 201 {
		t.Fatalf("kim votes: %d %v", c, out)
	}
	if c, out := l.release(l.payer, huge, r); c != 403 || out["row"] != "agents-run-over-budget" {
		t.Errorf("the agent releases one run over its budget, with a vote: %d %v", c, out)
	}

	small := l.run("V1", "800.00")
	if c, out := l.release(l.payer, small, ""); c != 200 {
		t.Fatalf("the agent releases within its envelope: %d %v", c, out)
	}
	l.sent(small, "800.00")
	// the budget's source is updated_by and updated_at of an approved run: it holds while nothing writes the run after its approve (finance's
	// README). A control of a write on an approved run, to staff, breaks it.
	if ctl := l.controls("/payment_runs/" + small); len(ctl) != 0 {
		t.Errorf("an approved run can still be written: %v", ctl)
	}

	big := l.run("V2", "1200.00")
	if _, ok := l.controls("/payment_runs/" + big)["approve"]; !ok {
		t.Errorf("kim's controls of a submitted run hold no approve: the sentinel above is blind")
	}
	if c, out := l.release(l.payer, big, ""); c != 403 || out["row"] != "agents-over-envelope" {
		t.Errorf("the agent releases over its envelope alone: %d %v", c, out)
	}
	r = l.ask(big)
	if c, out := l.release(l.payer, big, r); c != 403 || out["row"] != "agents-over-envelope" {
		t.Errorf("the agent cites a request nobody voted on: %d %v", c, out)
	}
	for who, tok := range map[string]string{"the agent": l.payer, "its sponsor's assistant": helper} {
		if c, out := l.vote(tok, r); c != 403 || out["row"] != "approve-person-only" {
			t.Errorf("%s votes: %d %v", who, c, out)
		}
	}
	if c, out := l.release(l.payer, big, r); c != 403 || out["row"] != "agents-over-envelope" {
		t.Errorf("the agent cites after the refused votes: %d %v", c, out)
	}
	if c, out := l.vote(l.kim, r); c != 201 {
		t.Fatalf("kim votes: %d %v", c, out)
	}
	if c, out := l.release(l.payer, big, r); c != 200 {
		t.Fatalf("the agent cites kim's vote: %d %v", c, out)
	}
	l.sent(big, "1200.00")

	// 800 + 1200 released: 600 more is over 2,500, a refusal decided (forbidden), not undetermined
	over := l.run("V3", "600.00")
	if c, out := l.release(l.payer, over, ""); c != 403 || out["row"] != "agents-over-budget" || out["code"] != "forbidden" {
		t.Errorf("the agent releases over its budget: %d %v", c, out)
	}
	r = l.ask(over)
	if c, out := l.vote(l.kim, r); c != 201 {
		t.Fatalf("kim votes: %d %v", c, out)
	}
	if c, out := l.release(l.payer, over, r); c != 403 || out["row"] != "agents-over-budget" {
		t.Errorf("a vote lifts the agent's budget: %d %v", c, out)
	}
	if c, out := l.release(l.kim, over, ""); c != 200 {
		t.Errorf("kim releases the run in person: %d %v", c, out)
	}

	// at the version the owner reads: the agent and its sponsor read the profile and the rows refuse the field (403), the assistant reads
	// no profile (404)
	path := "/agent_profiles/" + l.profile
	for who, want := range map[string]struct {
		tok  string
		code int
	}{"the agent": {l.payer, 403}, "its sponsor": {l.sam, 403}, "its sponsor's assistant": {helper, 404}} {
		for _, body := range []string{`{"pay_envelope":"99999.00"}`, `{"pay_budget":"99999.00"}`} {
			if c, out, _ := l.Do(want.tok, "PATCH", path, body, "If-Match", etag(l.World, l.Owner(), path)); c != want.code {
				t.Errorf("%s patches %s: %d %v, want %d", who, body, c, out, want.code)
			}
		}
	}
	if p := l.Get(l.Owner(), path); p["pay_envelope"] != "1000.00" || p["pay_budget"] != "2500.00" {
		t.Errorf("the profile after the patches: %v", p)
	}
}

// TestCase19BudgetConcurrent: three runs of 600.00 released at once by an agent whose budget is 1,500.00 (envelope 1,000.00) make exactly
// two releases. The anomaly ruled out is write skew: each release reads the agent's released runs of the window and sums their payments
// with its own (agents_after), then writes a run into that set; the judge reads it in the write's SERIALIZABLE transaction, so of two releases that read
// the same sum one is aborted (40001), run again and refused (agents-over-budget).
func TestCase19BudgetConcurrent(t *testing.T) {
	t.Parallel()
	l := newLedger(t, "1000.00", "1500.00")
	runs := []string{l.run("V1", "600.00"), l.run("V2", "600.00"), l.run("V3", "600.00")}
	tags := make([]string, len(runs))
	for i, r := range runs {
		tags[i] = etag(l.World, l.payer, "/payment_runs/"+r)
	}
	codes := make([]int, len(runs))
	rows := make([]any, len(runs))
	var wg sync.WaitGroup
	for i := range runs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var out map[string]any
			codes[i], out, _ = l.Do(l.payer, "POST", "/payment_runs/"+runs[i]+"/approve", "{}", "If-Match", tags[i])
			rows[i] = out["row"]
		}(i)
	}
	wg.Wait()
	released := 0
	for i, c := range codes {
		switch {
		case c == 200:
			released++
		case c != 403 || rows[i] != "agents-over-budget":
			t.Errorf("a concurrent release answered %d %v (codes %v)", c, rows[i], codes)
		}
	}
	if n := l.Count(`SELECT count(*) FROM payment_runs WHERE status = 'approved'`); released != 2 || n != 2 {
		t.Errorf("%d releases answered 200 and %d runs are approved, want 2 under a budget of 1,500.00 (codes %v)", released, n, codes)
	}
}

// TestCase19NoEnvelope: a profile with no envelope releases nothing, alone or with a person's vote (agents-limits-unset).
func TestCase19NoEnvelope(t *testing.T) {
	t.Parallel()
	l := newLedger(t, "", "2500.00")
	run := l.run("V1", "800.00")
	if c, out := l.release(l.payer, run, ""); c != 403 || out["row"] != "agents-limits-unset" {
		t.Errorf("an agent with no envelope releases alone: %d %v", c, out)
	}
	r := l.ask(run)
	if c, out := l.vote(l.kim, r); c != 201 {
		t.Fatalf("kim votes: %d %v", c, out)
	}
	if c, out := l.release(l.payer, run, r); c != 403 || out["row"] != "agents-limits-unset" {
		t.Errorf("an agent with no envelope releases with kim's vote: %d %v", c, out)
	}
}

// TestCase19SponsorAtUse: the payer's authority is read when it acts. Suspended, it reads no run (agents-suspended) and releases nothing (it
// cannot get the run: 404); resumed, it reads them again. When its sponsor's staff_member is deleted, it reads and releases nothing
// (agents-unsponsored), though its profile is active and was valid when written.
func TestCase19SponsorAtUse(t *testing.T) {
	t.Parallel()
	l := newLedger(t, "1000.00", "2500.00")
	run := l.run("V1", "800.00")
	path := "/agent_profiles/" + l.profile
	if c, out := act(l.World, l.sam, l.sam, path, "suspend", ""); c != 200 {
		t.Fatalf("the sponsor suspends: %d %v", c, out)
	}
	if c, out := l.release(l.payer, run, ""); c != 404 {
		t.Errorf("a suspended agent releases: %d %v", c, out)
	}
	if c, out := lists(l.World, l.payer, "/payment_runs"); c != 200 || len(out) != 0 {
		t.Errorf("a suspended agent lists the runs: %d %v", c, out)
	}
	if c, out := act(l.World, l.sam, l.sam, path, "resume", ""); c != 200 {
		t.Fatalf("the sponsor resumes: %d %v", c, out)
	}
	if rs := l.Items(l.payer, "/payment_runs"); len(rs) == 0 {
		t.Fatalf("the resumed agent reads no run")
	}

	var staff string
	if err := l.Pool.QueryRow(context.Background(), `SELECT id::text FROM staff_members WHERE user_id = $1 AND deleted_at IS NULL`, l.UserID("sam")).Scan(&staff); err != nil {
		t.Fatal(err)
	}
	admin(l.World, "staff_member", "delete")
	if c, out, _ := l.Do(l.Owner(), "DELETE", "/staff_members/"+staff, "", "If-Match", etag(l.World, l.Owner(), "/staff_members/"+staff)); c != 204 {
		t.Fatalf("the owner deletes the sponsor's staff_member: %d %v", c, out)
	}
	if c, out := l.release(l.payer, run, ""); c != 404 {
		t.Errorf("the agent of a sponsor who is no longer staff releases: %d %v", c, out)
	}
	if c, out := lists(l.World, l.payer, "/payment_runs"); c != 200 || len(out) != 0 {
		t.Errorf("the agent of a sponsor who is no longer staff lists the runs: %d %v", c, out)
	}
}
