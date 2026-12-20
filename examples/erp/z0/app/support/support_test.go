// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package support_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
)

// The cases of support (the hub's docs/epics/18.23-plan.md, G4): 10 the SLA of a ticket, 11 the score and nurture of a lead, 15 the segment
// of a sign-up. Every rule is seed/support.json.

// TestMain pins P (z0.flow.wait_poll) to its floor, 10 s, as a deploy pins a setting: the scan of a date then comes within seconds, so a date
// a test sets a few seconds ahead runs its flow inside the test.
func TestMain(m *testing.M) {
	_ = os.Setenv("Z0_SETTINGS", `{"z0.flow.wait_poll":10000}`)
	erptest.Main(m)
}

// in is an instant d from now, as a body writes it.
func in(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339Nano) }

// act posts the action of the record at path as tok, at the version reader sees (an actor who cannot read the record still sends one).
func act(w *erptest.World, tok, reader, path, action, body string) (int, map[string]any) {
	w.T.Helper()
	if body == "" {
		body = "{}"
	}
	_, _, h := w.Do(reader, "GET", path, "")
	c, out, _ := w.Do(tok, "POST", path+"/"+action, body, "If-Match", h.Get("ETag"))
	return c, out
}

// done waits for the run of the flow on the record and fails unless it ends done.
func done(w *erptest.World, flow, record string) string {
	w.T.Helper()
	run := w.RunOn(w.FlowID(flow), record)
	if s := w.Ends(run); s != "done" {
		w.T.Fatalf("the %s run of %s is %s: %v", flow, record, s, w.Steps(run))
	}
	return run
}

// until is how far from now the instant v (RFC 3339) lies.
func until(v any) time.Duration {
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(v))
	if err != nil {
		return -1
	}
	return time.Until(at)
}

// TestCase10Escalation: the flow support-sla gives a ticket its priority and answer-by instant from its customer's tier (a gold one p1 in an
// hour, a standard one p3 in eight), and support-escalate escalates it at that instant when nobody answered. A ticket answered before is left
// as the person left it. The tier is the customer's, not the client's; staff bring an answer-by nearer, never further.
func TestCase10Escalation(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	sam, kim := w.Person("sam"), w.Person("kim")
	gold := w.Make(sam, "/customers", `{"code":"G","name":"Gold","tier":"gold"}`)
	std := w.Make(sam, "/customers", `{"code":"S","name":"Standard"}`)
	ticket := func(customer, tier string) string {
		return w.Make(sam, "/tickets", `{"subject":"help","customer_id":"`+customer+`","customer_tier":"`+tier+`"}`)
	}
	if c, out, _ := w.Do(sam, "POST", "/tickets", `{"subject":"help","customer_id":"`+std+`","customer_tier":"gold"}`); c != 403 || out["row"] != "tier-is-the-customers" {
		t.Errorf("a ticket claims a tier its customer has not: %d %v", c, out)
	}
	silent, answered, plain := ticket(gold, "gold"), ticket(gold, "gold"), ticket(std, "standard")
	for id, want := range map[string]struct {
		prio string
		in   time.Duration
	}{silent: {"p1", time.Hour}, answered: {"p1", time.Hour}, plain: {"p3", 8 * time.Hour}} {
		done(w, "support-sla", id)
		tk := w.Get(kim, "/tickets/"+id)
		if d := until(tk["respond_by"]); tk["priority"] != want.prio || d < want.in-time.Minute || d > want.in {
			t.Errorf("the SLA of %s: %v by %v, want %s in %v", id, tk["priority"], tk["respond_by"], want.prio, want.in)
		}
	}
	if c, out := act(w, kim, kim, "/tickets/"+plain, "prioritize", `{"priority":"p3","respond_by":"`+in(24*time.Hour)+`"}`); c != 403 || out["row"] != "sooner-only" {
		t.Errorf("staff push an answer-by later: %d %v", c, out)
	}
	if c, out, _ := w.Do(kim, "PATCH", "/tickets/"+plain, `{"priority":"p3","respond_by":"`+in(24*time.Hour)+`"}`); c == 200 {
		t.Errorf("staff patch the SLA: %d %v", c, out)
	}
	if c, _ := act(w, kim, kim, "/tickets/"+answered, "reply", ""); c != 200 {
		t.Fatalf("kim answers: %d", c)
	}
	// both answer-by instants come within seconds; the answered one first, so the scan that escalates the silent one has passed it
	for id, d := range map[string]time.Duration{answered: time.Second, silent: 3 * time.Second} {
		if c, out := act(w, kim, kim, "/tickets/"+id, "prioritize", `{"priority":"p1","respond_by":"`+in(d)+`"}`); c != 200 {
			t.Fatalf("staff bring the answer-by nearer: %d %v", c, out)
		}
	}
	done(w, "support-escalate", silent)
	if s := w.Get(kim, "/tickets/"+silent)["status"]; s != "escalated" {
		t.Errorf("the silent ticket is %v", s)
	}
	for _, r := range w.Runs(w.FlowID("support-escalate")) {
		if r["record_id"] != silent {
			t.Errorf("an escalation of a ticket that was answered or not due: %v", r)
		}
	}
	if s := w.Get(kim, "/tickets/"+answered)["status"]; s != "replied" {
		t.Errorf("the answered ticket is %v", s)
	}
}

// TestCase11ScoreAndNurture: a lead's score is the database's sum of what the form declares. A hot lead (60 or more) is qualified for sales at
// once; a cold one gets a follow-up in 24 hours, at which the flow support-nurture drafts and sends the day-1 mail, unless a person took the
// lead first.
func TestCase11ScoreAndNurture(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	sam := w.Person("sam")
	lead := func(email string, size, budget int) string {
		return w.Make(sam, "/leads", fmt.Sprintf(`{"name":"L","email":%q,"company_size":%d,"budget_k":%d}`, email, size, budget))
	}
	if c, out, _ := w.Do(sam, "POST", "/leads", `{"name":"L","email":"a@b.com","company_size":1,"score":100}`); c == 201 {
		t.Errorf("a client sets the score: %d %v", c, out)
	}
	if c, out, _ := w.Do(sam, "POST", "/leads", `{"name":"L","email":"a@b.com","company_size":-1}`); c == 201 {
		t.Errorf("a negative company size: %d %v", c, out)
	}
	hot, cold, taken := lead("cto@bigco.com", 200, 40), lead("ann@smallco.com", 10, 5), lead("bob@smallco.com", 20, 0)
	for id, want := range map[string]struct {
		score  float64
		status string
	}{hot: {90, "qualified"}, cold: {15, "new"}, taken: {20, "new"}} {
		done(w, "support-lead-intake", id)
		l := w.Get(sam, "/leads/"+id)
		if l["score"] != want.score || l["status"] != want.status {
			t.Errorf("the lead %s: score %v status %v, want %v %s", id, l["score"], l["status"], want.score, want.status)
		}
		if d := until(l["follow_up_at"]); (want.status == "new") != (d > 23*time.Hour && d <= 24*time.Hour) {
			t.Errorf("the follow-up of %s: %v", id, l["follow_up_at"])
		}
	}
	// staff bring the follow-ups within seconds; a person takes one lead before its due, and its run never comes
	for id, d := range map[string]time.Duration{taken: 2 * time.Second, cold: 4 * time.Second} {
		if c, out := act(w, sam, sam, "/leads/"+id, "schedule", `{"follow_up_at":"`+in(d)+`"}`); c != 200 {
			t.Fatalf("staff move the follow-up: %d %v", c, out)
		}
	}
	if c, _ := act(w, sam, sam, "/leads/"+taken, "contact", ""); c != 200 {
		t.Fatalf("sam takes the lead: %d", c)
	}
	if c, out := act(w, sam, sam, "/leads/"+taken, "schedule", `{"follow_up_at":"`+in(time.Second)+`"}`); c != 403 {
		t.Errorf("staff move the follow-up of a lead a person took: %d %v", c, out)
	}
	done(w, "support-nurture", cold)
	if m := w.Items(sam, "/outbound_messages?lead_id="+cold); len(m) != 1 || m[0]["template"] != "day1" || m[0]["status"] != "sent" {
		t.Errorf("the nurture mail of the cold lead: %v", m)
	}
	for _, id := range []string{hot, taken} {
		if m := w.Items(sam, "/outbound_messages?lead_id="+id); len(m) != 0 {
			t.Errorf("a mail to a lead that was hot or taken: %v", m)
		}
	}
}

// TestCase15Segment: the segment of a lead is the intake flow's: a free-mail address is b2c, a company of more than 50 people enterprise, the
// rest b2b. The domain is the database's (split_part of the address). A customer signs up their own lead, with their own verified address
// only, and sets no segment.
func TestCase15Segment(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	sam, cat := w.Person("sam"), w.Customer("cat")
	w.Make(sam, "/free_mail_domains", `{"domain":"example.com"}`) // the world's addresses are at example.com: free mail here
	if c, out, _ := w.Do(cat, "POST", "/free_mail_domains", `{"domain":"bigco.com"}`); c != 403 {
		t.Errorf("a customer lists a free mail domain: %d %v", c, out)
	}
	if c, out, _ := w.Do(cat, "POST", "/leads", `{"name":"Cat","email":"boss@bigco.com","company_size":500}`); c != 403 || out["row"] != "own-address" {
		t.Errorf("a customer signs up another address: %d %v", c, out)
	}
	if c, out, _ := w.Do(cat, "POST", "/leads", `{"name":"Cat","email":"`+erptest.Mail("cat")+`","company_size":500,"segment":"enterprise"}`); c == 201 {
		t.Errorf("a customer sets the segment: %d %v", c, out)
	}
	mine := w.Make(cat, "/leads", `{"name":"Cat","email":"`+erptest.Mail("cat")+`","company_size":500}`)
	ent := w.Make(sam, "/leads", `{"name":"Big","email":"x@bigco.com","company_size":80}`)
	smb := w.Make(sam, "/leads", `{"name":"Small","email":"y@smallco.com","company_size":10}`)
	for id, want := range map[string]string{mine: "b2c", ent: "enterprise", smb: "b2b"} {
		done(w, "support-lead-intake", id)
		if l := w.Get(sam, "/leads/"+id); l["segment"] != want {
			t.Errorf("the segment of %v: %v, want %s", l["email"], l["segment"], want)
		}
	}
	if l := w.Get(cat, "/leads/"+mine); l["email_domain"] != "example.com" {
		t.Errorf("the domain the database computes: %v", l["email_domain"])
	}
	if c, out := act(w, cat, cat, "/leads/"+mine, "classify", `{"segment":"enterprise"}`); c != 403 {
		t.Errorf("a customer classifies their lead: %d %v", c, out)
	}
	if c, out := act(w, sam, sam, "/leads/"+smb, "classify", `{"segment":"enterprise"}`); c != 403 {
		t.Errorf("staff reclassify a lead: %d %v", c, out)
	}
	if c, _, _ := w.Do(cat, "GET", "/leads/"+ent, ""); c == 200 {
		t.Errorf("a customer reads another lead: %d", c)
	}
}

// TestCase15RoundRobinSkew measures the skew of 20 concurrent sign-ups over 3 sales reps.
func TestCase15RoundRobinSkew(t *testing.T) {
	t.Parallel()
	t.Skip("P3: a step calls no list; a flow cannot take the first of a list sorted by a stored counter (README, case 15)")
}
