// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package people_test

import (
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- RFC 6238 TOTP, what an authenticator app computes for the person of a test
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
)

// The cases of people (the hub's docs/epics/18.23-plan.md, G3): 7 hire, 8 leave, 13 access that expires, 14 the trial of a sign-up, 16 the
// group that signs in with a second factor. Every rule is seed/people.json (its rows on identity's invitation and session are entries marked
// extend) or the app's seed/identity.json for user (README): the cases run as the shipped app does, with no row a test puts in force but the
// owner's admin row.

func TestMain(m *testing.M) { erptest.Main(m) }

// world is a world whose owner may add people to teams: a test actor's admin row, the first HR and IT people being the owner's to name. The
// module's rows on user (its flows' reads and the offboard's disable) are in the app's seed/identity.json.
func world(t *testing.T) *erptest.World {
	t.Helper()
	w := erptest.New(t)
	admin(w, "group_member", "create", "get")
	return w
}

// admin lets the world's owner make the actions on a resource (a test actor's admin row, README "Rules of the tests").
func admin(w *erptest.World, resource string, actions ...string) {
	w.T.Helper()
	w.AddRows(resource, `{"key":"world-owner-`+resource+`","when":{"all":[{"field":"$actor.id","eq":"`+w.OwnerID()+`"},{"field":"$request.action","in":["`+strings.Join(actions, `","`)+`"]}]},"then":{"effect":"allow"}}`)
}

// staffIn is the token of the staff member name (erptest.Person) whom the owner put in the teams.
func staffIn(w *erptest.World, name string, teams ...string) string {
	w.T.Helper()
	tok := w.Person(name)
	for _, team := range teams {
		w.Make(w.Owner(), "/group_members", `{"team":"`+team+`","user_id":"`+w.UserID(name)+`"}`)
	}
	return tok
}

// in is an instant d from now, as a body writes it.
func in(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339Nano) }

// status is the status of the record at path as tok reads it.
func status(w *erptest.World, tok, path string) any { return w.Get(tok, path)["status"] }

// code is the code of a refusal ("" for none).
func code(out map[string]any) string { c, _ := out["code"].(string); return c }

// TestCase07HireInvitesAndLinks: HR makes an employee and hires them; the flow people-hire invites the address, opens the laptop ticket for IT
// and the first-week checklist due in 72 hours, leaves a note, and waits; the person accepts through erp-web, and the same run links their user
// to the employee and makes them staff. A checklist still open at its due is marked late by the flow people-onboarding-late. Only HR writes an
// employee, only the hire flow links its user, and a late task's due stays where it was.
func TestCase07HireInvitesAndLinks(t *testing.T) {
	t.Parallel()
	w := world(t)
	hr, it, sam, eve := staffIn(w, "hana", "hr"), staffIn(w, "ivan", "it"), w.Person("sam"), w.Customer("eve")
	const email = "nora@example.com"
	emp := w.Make(hr, "/employees", `{"name":"Nora","email":"`+email+`"}`)
	seen := w.Mail.Seen(email, "invite")
	if c := w.Move(hr, "/employees/"+emp, "hire", ""); c != 200 {
		t.Fatalf("HR hires: %d", c)
	}
	run := w.RunOn(w.FlowID("people-hire"), emp)
	w.Eventually("the hire run waits for the accept", func() bool { return w.WaitStatus(run) == "waiting" })
	if c, out, _ := w.Do("", "POST", "/auth/invitations/accept", `{"token":"`+w.Mail.Code(t, email, "invite", seen)+`","client_id":"`+erptest.WebClient+`"}`); c != 204 {
		t.Fatalf("Nora accepts: %d %v", c, out)
	}
	if w.Ends(run) != "completed" {
		t.Fatalf("the hire run: %v", w.Steps(run))
	}
	nora := w.Count(`SELECT count(*) FROM employees e JOIN users u ON u.id = e.user_id WHERE e.id = $1 AND u.email = $2`, emp, email)
	if staff := w.Count(`SELECT count(*) FROM staff_members s JOIN users u ON u.id = s.user_id WHERE u.email = $1`, email); nora != 1 || staff != 1 {
		t.Errorf("the hire is linked to Nora's user: %d, and staff: %d", nora, staff)
	}
	if tk := w.Items(it, "/it_tickets?employee_id="+emp); len(tk) != 1 || tk[0]["item"] != "laptop" || tk[0]["status"] != "open" {
		t.Errorf("IT's tickets of the hire: %v", tk)
	}
	tasks := w.Items(hr, "/onboarding_tasks?employee_id="+emp)
	if len(tasks) != 1 || tasks[0]["status"] != "open" {
		t.Fatalf("the checklist: %v", tasks)
	}
	if due, err := time.Parse(time.RFC3339Nano, fmt.Sprint(tasks[0]["due_at"])); err != nil || time.Until(due) < 71*time.Hour || time.Until(due) > 72*time.Hour {
		t.Errorf("the checklist is due at %v, want in 72h", tasks[0]["due_at"])
	}
	if n := w.Count(`SELECT count(*) FROM notifications WHERE employee_id = $1`, emp); n != 1 {
		t.Errorf("the notes of the hire: %d", n)
	}

	// who may write an employee: HR alone, and nobody's write but the action link names the user
	if c, out, _ := w.Do(sam, "POST", "/employees", `{"name":"X","email":"x@example.com"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("a staff member not in HR makes an employee: %d %v", c, out)
	}
	if c, out, _ := w.Do(eve, "POST", "/employees", `{"name":"X","email":"x@example.com"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("a customer makes an employee: %d %v", c, out)
	}
	if c, out := act(w, sam, hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(time.Hour)+`"}`); c != 404 {
		t.Errorf("a staff member not in HR gives notice: %d %v", c, out)
	}
	if c, out, _ := w.Do(hr, "POST", "/employees", `{"name":"X","email":"x@example.com","user_id":"`+w.UserID("sam")+`"}`); c != 400 {
		t.Errorf("HR names the user of a new employee: %d %v", c, out)
	}
	if c, out := w.PatchOut(hr, "/employees/"+emp, `{"user_id":"`+w.UserID("sam")+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("HR points the employee at another user: %d %v", c, out)
	}
	if c, out := w.MoveOut(hr, "/employees/"+emp, "link", `{"user_id":"`+w.UserID("sam")+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("HR links the employee: %d %v", c, out)
	}
	kept, _ := w.Get(hr, "/employees/"+emp)["invitation_id"].(string)
	if kept == "" {
		t.Errorf("the hire flow kept no invitation on the employee (hire-flow-keeps-the-invitation)")
	}
	if c, out := w.MoveOut(hr, "/employees/"+emp, "record_invitation", `{"invitation_id":"`+kept+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("HR sets the invitation the offboard revokes: %d %v", c, out)
	}

	// staff get a user's disabled_at alone, what the check of a record's edge needs (row people-staff-edge-check), and list no user
	if c, out, _ := w.Do(sam, "GET", "/users", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("a staff member lists the users: %d %v", c, out)
	}
	if c, out, _ := w.Do(sam, "GET", "/users/"+w.UserID("eve"), ""); c != 200 || out["email"] != nil {
		t.Errorf("a staff member gets a customer's user: %d %v, want 200 with no email", c, out)
	}

	// the checklist is late: HR moves its due a few seconds ahead, and the date flow marks it late
	task, _ := tasks[0]["id"].(string)
	if c := w.Patch(hr, "/onboarding_tasks/"+task, `{"due_at":"`+in(2*time.Second)+`"}`); c != 200 {
		t.Fatalf("HR moves the due: %d", c)
	}
	w.Eventually("the checklist is marked late", func() bool { return status(w, hr, "/onboarding_tasks/"+task) == "late" })
	if c, out := w.PatchOut(hr, "/onboarding_tasks/"+task, `{"due_at":"`+in(240*time.Hour)+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("HR moves the due of a late task: %d %v", c, out)
	}

	t.Run("payroll", func(t *testing.T) {
		t.Skip("the hire's create_payroll_profile step is not built: an employee holds no gross and no tax rate for the profile (README, Known gap, payroll)")
	})
}

// hireWaiting makes the employee name with the address email, HR hires them, and the hire run waits for the accept: it answers the employee, the
// run and the token the invitation mailed. The address is core's Email, kept in lower case (the mail goes to that form).
func hireWaiting(w *erptest.World, hr, name, email string) (emp, run, token string) {
	w.T.Helper()
	emp = w.Make(hr, "/employees", `{"name":"`+name+`","email":"`+email+`"}`)
	email = strings.ToLower(email)
	seen := w.Mail.Seen(email, "invite")
	if c := w.Move(hr, "/employees/"+emp, "hire", ""); c != 200 {
		w.T.Fatalf("HR hires %s: %d", name, c)
	}
	run = w.RunOn(w.FlowID("people-hire"), emp)
	w.Eventually("the hire run waits for the accept", func() bool { return w.WaitStatus(run) == "waiting" })
	return emp, run, w.Mail.Code(w.T, email, "invite", seen)
}

// accept is the answer of the accept of an invitation token through erp-web.
func accept(w *erptest.World, token string) (int, map[string]any) {
	c, out, _ := w.Do("", "POST", "/auth/invitations/accept", `{"token":"`+token+`","client_id":"`+erptest.WebClient+`"}`)
	return c, out
}

// TestCase07AddressInAnotherCase: HR types the address of a person who has a user in another case, and that user existed before the invitation.
// Both addresses are core's Email (identity's since 19.13e), kept in lower case, so the case is no difference and the join by email finds the user
// (before 19.13e it found nobody); but the user was made before the invitation, which the link's guard (`$item.created_at` against the
// invitation's) refuses. The accept goes through, nobody is linked and the step unmatched leaves HR a note on the employee (row
// hr-reads-employee-notes), so the hire that is not linked is not silent.
func TestCase07AddressInAnotherCase(t *testing.T) {
	t.Parallel()
	w := world(t)
	hr := staffIn(w, "hana", "hr")
	w.Customer("leo")
	emp, run, token := hireWaiting(w, hr, "Leo", "Leo@example.com")
	if c, out := accept(w, token); c != 204 {
		t.Fatalf("Leo accepts: %d %v", c, out)
	}
	if got := w.Ends(run); got != "completed" {
		t.Fatalf("the hire run is %s: %v", got, w.Steps(run))
	}
	if n := w.Count(`SELECT count(*) FROM employees WHERE id = $1 AND user_id IS NOT NULL`, emp); n != 0 {
		t.Errorf("the hire is linked: %d", n)
	}
	notes := w.Items(hr, "/notifications?employee_id="+emp)
	unmatched := false
	for _, n := range notes {
		unmatched = unmatched || strings.HasPrefix(fmt.Sprint(n["text"]), "No user has this address")
	}
	if !unmatched {
		t.Errorf("HR's notes on the hire: %v, want the unmatched one", notes)
	}
}

// TestCase08NoticeBeforeAccept: HR gives notice on two hires whose runs still wait for the accept. Nora accepts before her leaves_at: the hire
// flow's link asks $old.status eq hired (row hire-flow-links-a-hired), so it is refused, the run stops at the link, and Nora is neither linked
// nor staff; at her leaves_at the offboard flow disables the user her accept made (step stray, row people-offboard of user). Olga's leaves_at
// passes first: the offboard flow revokes the invitation the hire flow kept on her employee (row hire-flow-keeps-the-invitation) and no other
// invitation to her address, her accept is refused, and her hire run ends at once (step answer), not at its timeout.
func TestCase08NoticeBeforeAccept(t *testing.T) {
	t.Parallel()
	w := world(t)
	hr := staffIn(w, "hana", "hr")
	nora, noraRun, noraToken := hireWaiting(w, hr, "Nora", erptest.Mail("nora"))
	olga, olgaRun, olgaToken := hireWaiting(w, hr, "Olga", erptest.Mail("olga"))
	other := w.Make(w.Owner(), "/invitations", `{"email":"`+erptest.Mail("olga")+`"}`) // another invitation to Olga's address, not the hire's
	for emp, end := range map[string]time.Duration{nora: 5 * time.Second, olga: 2 * time.Second} {
		if c, out := act(w, hr, hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(end)+`"}`); c != 200 {
			t.Fatalf("HR gives notice: %d %v", c, out)
		}
	}

	if c, out := accept(w, noraToken); c != 204 {
		t.Fatalf("Nora accepts while leaving: %d %v", c, out)
	}
	if got := w.Ends(noraRun); got == "completed" || w.Steps(noraRun)["join:0:staff"] != nil {
		t.Errorf("the hire run of a leaving employee is %s: %v, want it stopped at the link (hire-flow-links-a-hired)", got, w.Steps(noraRun))
	}
	if n := w.Count(`SELECT count(*) FROM employees WHERE id = $1 AND user_id IS NOT NULL`, nora); n != 0 {
		t.Errorf("the leaving employee is linked: %d", n)
	}
	if n := w.Count(`SELECT count(*) FROM staff_members s JOIN users u ON u.id = s.user_id WHERE u.email = $1 AND s.deleted_at IS NULL`, erptest.Mail("nora")); n != 0 {
		t.Errorf("the leaving employee is staff: %d", n)
	}

	if run := w.RunOn(w.FlowID("people-offboard"), olga); w.Ends(run) != "completed" {
		t.Fatalf("Olga's offboard run: %v", w.Steps(run))
	}
	kept, _ := w.Get(hr, "/employees/"+olga)["invitation_id"].(string)
	if n := w.Count(`SELECT count(*) FROM invitations WHERE id = $1 AND status = 'revoked'`, kept); kept == "" || n != 1 {
		t.Errorf("the invitation kept on Olga's employee (%q, hire-flow-keeps-the-invitation) revoked: %d", kept, n)
	}
	if n := w.Count(`SELECT count(*) FROM invitations WHERE id = $1 AND status = 'pending'`, other); n != 1 {
		t.Errorf("the offboard revoked another invitation to Olga's address: pending %d, want 1", n)
	}
	if c, out := accept(w, olgaToken); c != 401 {
		t.Errorf("Olga accepts after her leaves_at: %d %v, want 401 (people-offboard-uninvites revoked it)", c, out)
	}
	if n := w.Count(`SELECT count(*) FROM users WHERE email = $1`, erptest.Mail("olga")); n != 0 {
		t.Errorf("Olga's accept made a user: %d", n)
	}
	if got := w.Ends(olgaRun); got != "completed" || w.Steps(olgaRun)["answer"]["status"] != "completed" || w.Steps(olgaRun)["join"] != nil {
		t.Errorf("Olga's hire run after the revoke is %s: %v, want done at the step answer", got, w.Steps(olgaRun))
	}

	// Nora's leaves_at passes: the user her accept made is disabled, though no employee links it
	if run := w.RunOn(w.FlowID("people-offboard"), nora); w.Ends(run) != "completed" || w.Steps(run)["stray:0:shut"]["status"] != "completed" {
		t.Fatalf("Nora's offboard run: %v", w.Steps(run))
	}
	if n := w.Count(`SELECT count(*) FROM users WHERE email = $1 AND disabled_at IS NULL`, erptest.Mail("nora")); n != 0 {
		t.Errorf("Nora keeps an enabled user after her leaves_at: %d", n)
	}
}

// TestCase08NoticeOnLastDay: HR hires a person and gives them notice with the instant their access ends; at that instant the flow people-offboard
// disables the user, ends their staff_member (so nothing of the master stays theirs, even after an enable) and marks the employee left. From
// then the person's login, their API key and the token of the agent they consented to are all refused. Only HR gives notice, leaves_at moves by
// give_notice alone, and a left employee is not edited.
func TestCase08NoticeOnLastDay(t *testing.T) {
	t.Parallel()
	w := world(t)
	hr, it, sam := staffIn(w, "hana", "hr"), staffIn(w, "ivan", "it"), w.Person("sam")
	// Leo is hired for real: the accept of the hire's invitation makes his user, the one the run links and makes staff and the one the offboard
	// may disable (row people-offboard of user). Person then gives him a password (his accept of the owner's invitation leaves his user as it is).
	emp, run, token := hireWaiting(w, hr, "Leo", erptest.Mail("leo"))
	if c, out := accept(w, token); c != 204 {
		t.Fatalf("Leo accepts: %d %v", c, out)
	}
	if w.Ends(run) != "completed" {
		t.Fatalf("the hire run: %v", w.Steps(run))
	}
	leo := staffIn(w, "leo", "it")
	if got := w.Get(hr, "/employees/"+emp)["user_id"]; got != w.UserID("leo") {
		t.Fatalf("the hire links %v, want the user its invitation made, %s", got, w.UserID("leo"))
	}
	consent := w.Consent("leo", "customers:list customers:read")
	// Leo is in IT and has access to ops: the offboard ends both, so an enable later gives back no power of a group
	ask := w.Make(leo, "/access_requests", `{"team":"ops","ends_at":"`+in(time.Hour)+`","user_id":"`+w.UserID("leo")+`"}`)
	if c := w.Move(it, "/access_requests/"+ask, "approve", ""); c != 200 {
		t.Fatalf("IT approves Leo's access: %d", c)
	}
	w.Eventually("Leo's access", func() bool { return len(w.Items(leo, "/memberships?status=active")) == 1 })
	c, out, _ := w.Do(leo, "POST", "/api_keys", `{"name":"k","kind":"agent","scopes":"customers:list","audience":"`+erptest.Resource+`"}`)
	key, _ := out["digest"].(string)
	if c != 201 || key == "" {
		t.Fatalf("Leo's key: %d %v", c, out)
	}
	creds := map[string]string{"login": leo, "consent": consent, "key": key}
	for name, tok := range creds {
		if c, _, _ := w.Do(tok, "GET", "/customers", ""); c != 200 {
			t.Fatalf("Leo's %s before the end: %d", name, c)
		}
	}
	if c, out := act(w, sam, hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(time.Hour)+`"}`); c != 404 {
		t.Errorf("a staff member not in HR gives notice: %d %v", c, out)
	}
	if c, out := w.PatchOut(hr, "/employees/"+emp, `{"leaves_at":"`+in(time.Second)+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("HR writes leaves_at by a patch: %d %v", c, out)
	}
	// Leo's address changes (identity's request_email_change, here by SQL): no invitation names his user's address now, so the offboard reaches him
	// through the link alone (people_hired)
	if _, err := w.Pool.Exec(t.Context(), `UPDATE users SET email = 'leo.moved@example.com', email_key = 'leo.moved@example.com' WHERE id = $1`, w.UserID("leo")); err != nil {
		t.Fatalf("Leo's new address: %v", err)
	}
	if c, out := act(w, hr, hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(3*time.Second)+`"}`); c != 200 {
		t.Fatalf("HR gives notice: %d %v", c, out)
	}
	if run := w.RunOn(w.FlowID("people-offboard"), emp); w.Ends(run) != "completed" {
		t.Fatalf("the offboard run: %v", w.Steps(run))
	}
	for name, tok := range creds {
		if c, _, _ := w.Do(tok, "GET", "/customers", ""); c != 401 {
			t.Errorf("Leo's %s after the end: %d, want 401", name, c)
		}
	}
	if n := w.Count(`SELECT count(*) FROM staff_members WHERE user_id = $1 AND deleted_at IS NULL`, w.UserID("leo")); n != 0 {
		t.Errorf("Leo is still staff: %d", n)
	}
	if n := w.Count(`SELECT count(*) FROM group_members WHERE user_id = $1 AND deleted_at IS NULL`, w.UserID("leo")); n != 0 {
		t.Errorf("Leo is still in a group: %d", n)
	}
	if n := w.Count(`SELECT count(*) FROM memberships WHERE user_id = $1 AND status = 'active'`, w.UserID("leo")); n != 0 {
		t.Errorf("Leo still has access: %d", n)
	}
	if s := status(w, hr, "/employees/"+emp); s != "left" {
		t.Errorf("the employee is %v, want left", s)
	}
	if c, out := w.PatchOut(hr, "/employees/"+emp, `{"name":"Someone else"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("HR edits a left employee: %d %v", c, out)
	}
	if c, out := w.MoveOut(hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(time.Hour)+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("HR gives a left employee notice again: %d %v", c, out)
	}
}

// TestCase08OwnerInvitedIsNotOffboarded (round table 107, adversary H1): HR makes an employee with the owner's address and hires it, the hire
// flow invites the address, and the owner accepts. The owner's user existed before the invitation, so the hire's join (users made after it)
// links nobody and leaves HR the unmatched note. HR gives notice: at leaves_at the offboard's step stray finds the owner's user by the address,
// and its shut skips a user made before this employee's own invitation (19.12 L1; the row people-offboard of user would refuse it too, since
// no employee links that user and no invitation of people-hire predates it). The run marks the employee left, and the owner is enabled and
// still signs in.
func TestCase08OwnerInvitedIsNotOffboarded(t *testing.T) {
	t.Parallel()
	w := world(t)
	hr := staffIn(w, "hana", "hr")
	emp, run, token := hireWaiting(w, hr, "Owner", erptest.OwnerMail)
	if c, out := accept(w, token); c != 204 {
		t.Fatalf("the owner accepts: %d %v", c, out)
	}
	if got := w.Ends(run); got != "completed" || w.Steps(run)["unmatched"]["status"] != "completed" {
		t.Fatalf("the hire run of the owner's address is %s: %v, want done at the step unmatched", got, w.Steps(run))
	}
	if n := w.Count(`SELECT count(*) FROM employees WHERE id = $1 AND user_id IS NOT NULL`, emp); n != 0 {
		t.Errorf("the hire linked the owner's user: %d", n)
	}
	if c, out := act(w, hr, hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(2*time.Second)+`"}`); c != 200 {
		t.Fatalf("HR gives notice: %d %v", c, out)
	}
	off := w.RunOn(w.FlowID("people-offboard"), emp)
	if got, steps := w.Ends(off), w.Steps(off); got != "completed" || steps["stray:0:shut"]["status"] != "skipped" || steps["left"]["status"] != "completed" {
		t.Errorf("the offboard run is %s: %v, want done with stray:0:shut skipped", got, steps)
	}
	if n := w.Count(`SELECT count(*) FROM users WHERE id = $1 AND disabled_at IS NULL`, w.OwnerID()); n != 1 {
		t.Errorf("the owner is disabled: enabled %d, want 1", n)
	}
	if c, out, _ := w.Do(w.Owner(), "GET", "/users/"+w.OwnerID(), ""); c != 200 {
		t.Errorf("the owner's login after the offboard: %d %v, want 200", c, out)
	}
}

// TestCase08OwnerLinksAnOlderAccount (19.12 M1): Leo was staff before HR used the hire flow (the owner's way, erptest.Person), so the hire's
// join would never link him: his user is older than the invitation. HR cannot link him (the action link has no HR row); the owner can, by a
// row of their own on employee, which no seed may name (README), and its control is high impact (1153). At leaves_at the offboard disables
// him by that link (people_hired), ends his staff and his groups, and revokes the invitation still pending, which ends the hire run.
func TestCase08OwnerLinksAnOlderAccount(t *testing.T) {
	t.Parallel()
	w := world(t)
	admin(w, "employee", "get", "link")
	hr, leo := staffIn(w, "hana", "hr"), staffIn(w, "leo", "it")
	emp, run, _ := hireWaiting(w, hr, "Leo", erptest.Mail("leo"))
	link := `{"user_id":"` + w.UserID("leo") + `"}`
	if c, out := w.MoveOut(hr, "/employees/"+emp, "link", link); !erptest.Refused(c, out, "default") {
		t.Errorf("HR links an older account: %d %v", c, out)
	}
	// A link chooses whose account the offboard disables: its control is high impact, as give_notice's is, so an AI host asks first.
	_, doc, _ := w.Do(w.Owner(), "GET", "/employees/"+emp, "", "Accept", "application/vnd.z0+json")
	ctl, _ := doc["_controls"].(map[string]any)
	if l, _ := ctl["link"].(map[string]any); l["high_impact"] != true {
		t.Errorf("the owner's link control is not high impact: %v", ctl["link"])
	}
	if c, out := w.MoveOut(w.Owner(), "/employees/"+emp, "link", link); c != 200 {
		t.Fatalf("the owner links Leo's account: %d %v", c, out)
	}
	if c, out := act(w, hr, hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(2*time.Second)+`"}`); c != 200 {
		t.Fatalf("HR gives notice: %d %v", c, out)
	}
	off := w.RunOn(w.FlowID("people-offboard"), emp)
	if got, steps := w.Ends(off), w.Steps(off); got != "completed" || steps["off"]["status"] != "completed" || steps["uninvite"]["status"] != "completed" {
		t.Fatalf("the offboard run is %s: %v", got, steps)
	}
	if c, _, _ := w.Do(leo, "GET", "/customers", ""); c != 401 {
		t.Errorf("Leo's login after the end: %d, want 401", c)
	}
	if n := w.Count(`SELECT count(*) FROM staff_members WHERE user_id = $1 AND deleted_at IS NULL`, w.UserID("leo")) +
		w.Count(`SELECT count(*) FROM group_members WHERE user_id = $1 AND deleted_at IS NULL`, w.UserID("leo")); n != 0 {
		t.Errorf("Leo is still staff or in a group: %d", n)
	}
	if got := w.Ends(run); got != "completed" || w.Steps(run)["answer"]["status"] != "completed" {
		t.Errorf("the hire run after the revoke is %s: %v", got, w.Steps(run))
	}
}

// TestCase08HireKeepsTheOwnersLink (19.12 M1): HR hires Leo at a new address while Leo is staff the owner made. While the hire run waits, the
// owner links Leo's older account by the README's row owner-links. Leo accepts at the new address, which makes a new user, and the hire's link
// is refused (row hire-flow-links-a-hired, $old.user_id eq null): the run stops at the link, the owner's link stays and the new user is not
// staff. At leaves_at the offboard disables the account the owner linked.
func TestCase08HireKeepsTheOwnersLink(t *testing.T) {
	t.Parallel()
	w := world(t)
	admin(w, "employee", "get")
	w.AddRows("employee", `{"key":"owner-links","when":{"all":[{"field":"$actor.id","eq":"`+w.OwnerID()+`"},{"field":"$request.action","eq":"link"},{"field":"$request.kind","eq":"person"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}}`)
	hr := staffIn(w, "hana", "hr")
	staffIn(w, "leo", "it")
	const second = "leo.second@example.com"
	emp, run, token := hireWaiting(w, hr, "Leo", second)
	if c, out := w.MoveOut(w.Owner(), "/employees/"+emp, "link", `{"user_id":"`+w.UserID("leo")+`"}`); c != 200 {
		t.Fatalf("the owner links Leo's account: %d %v", c, out)
	}
	if c, out := accept(w, token); c != 204 {
		t.Fatalf("Leo accepts at the new address: %d %v", c, out)
	}
	if got := w.Ends(run); got == "completed" || w.Steps(run)["join:0:staff"] != nil {
		t.Errorf("the hire run of an employee the owner linked is %s: %v, want it stopped at the link (hire-flow-links-a-hired)", got, w.Steps(run))
	}
	if got := w.Get(hr, "/employees/"+emp)["user_id"]; got != w.UserID("leo") {
		t.Errorf("the employee links %v after the accept, want the owner's link %s", got, w.UserID("leo"))
	}
	if n := w.Count(`SELECT count(*) FROM staff_members s JOIN users u ON u.id = s.user_id WHERE u.email = $1 AND s.deleted_at IS NULL`, second); n != 0 {
		t.Errorf("the user of the new address is staff: %d", n)
	}
	if c, out := act(w, hr, hr, "/employees/"+emp, "give_notice", `{"leaves_at":"`+in(2*time.Second)+`"}`); c != 200 {
		t.Fatalf("HR gives notice: %d %v", c, out)
	}
	if off := w.RunOn(w.FlowID("people-offboard"), emp); w.Ends(off) != "completed" || w.Steps(off)["off"]["status"] != "completed" {
		t.Fatalf("the offboard run: %v", w.Steps(off))
	}
	if n := w.Count(`SELECT count(*) FROM users WHERE id = $1 AND disabled_at IS NULL`, w.UserID("leo")); n != 0 {
		t.Errorf("the account the owner linked stays enabled after the offboard: %d", n)
	}
}

// TestCase08LinkedStaffNotStray (19.12 L2): Leo is hired and linked. HR makes a second employee with Leo's address and hires it, Leo accepts
// that invitation too, and HR gives the second employee notice. Its offboard's step stray finds Leo by the address, and the row people-offboard
// of user admits him (people_hired counts any employee), so the shut's when alone (a user made after this employee's own invitation) keeps
// him enabled.
func TestCase08LinkedStaffNotStray(t *testing.T) {
	t.Parallel()
	w := world(t)
	hr := staffIn(w, "hana", "hr")
	_, run1, tok1 := hireWaiting(w, hr, "Leo", erptest.Mail("leo"))
	if c, out := accept(w, tok1); c != 204 {
		t.Fatalf("Leo accepts: %d %v", c, out)
	}
	if w.Ends(run1) != "completed" {
		t.Fatalf("the first hire: %v", w.Steps(run1))
	}
	emp2, run2, tok2 := hireWaiting(w, hr, "Leo again", erptest.Mail("leo"))
	if c, out := accept(w, tok2); c != 204 {
		t.Fatalf("Leo accepts the second invitation: %d %v", c, out)
	}
	if got := w.Ends(run2); got != "completed" {
		t.Fatalf("the second hire is %s: %v", got, w.Steps(run2))
	}
	if c, out := act(w, hr, hr, "/employees/"+emp2, "give_notice", `{"leaves_at":"`+in(2*time.Second)+`"}`); c != 200 {
		t.Fatalf("HR gives notice on the second: %d %v", c, out)
	}
	off := w.RunOn(w.FlowID("people-offboard"), emp2)
	if got, steps := w.Ends(off), w.Steps(off); got != "completed" || steps["stray:0:shut"]["status"] != "skipped" {
		t.Errorf("the second offboard is %s: %v, want done with stray:0:shut skipped", got, steps)
	}
	if n := w.Count(`SELECT count(*) FROM users WHERE email = $1 AND disabled_at IS NULL`, erptest.Mail("leo")); n != 1 {
		t.Errorf("HR disabled linked staff Leo through a second employee: enabled %d, want 1", n)
	}
}

// TestCase13AccessExpires (the port of examples/refund's scenario 13): IT approves a staff member's access request, the flow people-access
// gives the membership and revokes it at ends_at; a membership IT revoked by hand meanwhile ends the wait, so the flow revokes nothing. Only IT
// approves, never their own request, the request is at most 90 days and stays as it was approved, and nobody makes a membership by hand.
func TestCase13AccessExpires(t *testing.T) {
	t.Parallel()
	w := world(t)
	it, sam, bob := staffIn(w, "ivan", "it"), w.Person("sam"), w.Person("bob")
	fid := w.FlowID("people-access")
	ask := func(name string, until time.Duration) string {
		return `{"team":"ops","ends_at":"` + in(until) + `","user_id":"` + w.UserID(name) + `"}`
	}
	if c, out, _ := w.Do(sam, "POST", "/access_requests", ask("sam", 2200*time.Hour)); !erptest.Refused(c, out, "at-most-90-days") {
		t.Errorf("a request longer than 90 days: %d %v", c, out)
	}
	if c, out, _ := w.Do(sam, "POST", "/access_requests", ask("bob", time.Hour)); !erptest.Refused(c, out, "default") {
		t.Errorf("a request for another person: %d %v", c, out)
	}
	if c, out, _ := w.Do(sam, "POST", "/memberships", `{"team":"ops","user_id":"`+w.UserID("sam")+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("a staff member makes their own membership: %d %v", c, out)
	}
	own := w.Make(it, "/access_requests", ask("ivan", time.Hour))
	if c, out := w.MoveOut(it, "/access_requests/"+own, "approve", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("IT approves its own request: %d %v", c, out)
	}
	one := w.Make(sam, "/access_requests", ask("sam", 4*time.Second))
	if c, out := act(w, bob, it, "/access_requests/"+one, "approve", ""); c != 404 {
		t.Errorf("a staff member not in IT approves: %d %v", c, out)
	}
	if c, out := act(w, it, it, "/access_requests/"+one, "approve", ""); c != 200 {
		t.Fatalf("IT approves: %d %v", c, out)
	}
	if c, out := w.PatchOut(sam, "/access_requests/"+one, `{"ends_at":"`+in(1000*time.Hour)+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("the requester moves ends_at after the approval: %d %v", c, out)
	}
	run1 := w.RunOn(fid, one)
	if got := w.Ends(run1); got != "completed" || w.Steps(run1)["revoke"]["status"] != "completed" {
		t.Fatalf("the first run is %s: %v", got, w.Steps(run1))
	}
	if ms := w.Items(sam, "/memberships"); len(ms) != 1 || ms[0]["status"] != "revoked" || ms[0]["team"] != "ops" {
		t.Fatalf("Sam's membership after ends_at: %v", ms)
	}
	two := w.Make(sam, "/access_requests", ask("sam", time.Hour))
	if c := w.Move(it, "/access_requests/"+two, "approve", ""); c != 200 {
		t.Fatalf("IT approves the second: %d", c)
	}
	run2 := w.RunOn(fid, two)
	w.Eventually("the second run waits", func() bool { return w.WaitStatus(run2) == "waiting" })
	var mid string
	for _, m := range w.Items(it, "/memberships?status=active") {
		mid, _ = m["id"].(string)
	}
	if c := w.Move(it, "/memberships/"+mid, "revoke", ""); c != 200 {
		t.Fatalf("IT revokes by hand: %d", c)
	}
	if got := w.Ends(run2); got != "completed" || w.Steps(run2)["revoke"]["status"] != "skipped" {
		t.Errorf("the second run is %s: %v", got, w.Steps(run2))
	}
}

// TestCase14OnboardingAfterVerify: each sign-up whose address is proved gets one trial workspace of 14 days and a welcome (the flow
// people-welcome on user.verify_email); a later proof of the same address (a password reset) makes none, and neither does the proof of the owner or of
// an invited person. Eleven days before the end the flow
// people-trial-nudge reminds the person, and at the end people-trial-end expires the trial. The person renames their workspace and nothing
// else; staff move the end of a trial, never of one that ended.
func TestCase14OnboardingAfterVerify(t *testing.T) {
	t.Parallel()
	w := world(t)
	staff, cat, dan := w.Person("sam"), w.Customer("cat"), w.Customer("dan")
	welcome := w.FlowID("people-welcome")
	ws := map[string]string{}
	for name, tok := range map[string]string{"cat": cat, "dan": dan} {
		if run := w.RunOn(welcome, w.UserID(name)); w.Ends(run) != "completed" {
			t.Fatalf("%s's welcome run: %v", name, w.Steps(run))
		}
		own := w.Items(tok, "/workspaces")
		if len(own) != 1 || own[0]["status"] != "trial" {
			t.Fatalf("%s's workspaces: %v", name, own)
		}
		if end, err := time.Parse(time.RFC3339Nano, fmt.Sprint(own[0]["trial_ends_at"])); err != nil || time.Until(end) < 335*time.Hour || time.Until(end) > 336*time.Hour {
			t.Errorf("%s's trial ends at %v, want in 14 days", name, own[0]["trial_ends_at"])
		}
		ws[name], _ = own[0]["id"].(string)
	}
	// Cat resets her password: a proof of an address that was proved already
	seen := w.Mail.Seen("cat@example.com", "reset")
	c, out, _ := w.Do("", "POST", "/auth/otp", `{"email":"cat@example.com","purpose":"reset"}`)
	if c != 202 {
		t.Fatalf("Cat asks a reset: %d %v", c, out)
	}
	body := fmt.Sprintf(`{"challenge":%q,"email":"cat@example.com","purpose":"reset","code":%q,"password":"another horse battery staple"}`, out["challenge"], w.Mail.Code(t, "cat@example.com", "reset", seen))
	c, out, _ = w.Do("", "POST", "/auth/otp/verify", body)
	if c != 200 {
		t.Fatalf("Cat's reset: %d %v", c, out)
	}
	cat, _ = out["access_token"].(string) // the reset ended her sessions and logged her in again
	w.Eventually("the outbox delivered Cat's reset", func() bool {
		return w.Count(`SELECT count(*) FROM z0_outbox WHERE status IN ('pending', 'claimed') AND record_id = $1`, w.UserID("cat")) == 0
	})
	// the delivery makes the run row, so the count of runs is settled once the outbox is (a workspace a second run made might not be yet)
	runs := 0
	for _, r := range w.Runs(welcome) {
		if r["record_id"] == w.UserID("cat") {
			runs++
		}
	}
	if runs != 1 {
		t.Errorf("Cat's welcome runs after the reset: %d, want 1", runs)
	}
	if n := w.Count(`SELECT count(*) FROM workspaces WHERE user_id = $1`, w.UserID("cat")); n != 1 {
		t.Errorf("Cat's workspaces after the reset: %d", n)
	}

	// the welcome is a sign-up's: its own proof cuts no credential. The owner's first proof at start, and the accept of an invitation by Pat, who
	// signed up and had not proved the address yet, prove it with a cut (credentials_changed_at), so neither starts a run; Sam, invited with no
	// account before, is made verified and proves nothing
	if c, out, _ := w.Do("", "POST", "/auth/signup", `{"email":"pat@example.com","password":"`+erptest.Password+`","client_id":"`+erptest.ShopClient+`"}`); c != 202 {
		t.Fatalf("Pat signs up: %d %v", c, out)
	}
	seen = w.Mail.Seen("pat@example.com", "invite")
	w.Make(w.Owner(), "/invitations", `{"email":"pat@example.com"}`)
	if c, out := accept(w, w.Mail.Code(t, "pat@example.com", "invite", seen)); c != 204 {
		t.Fatalf("Pat accepts: %d %v", c, out)
	}
	var pat string
	if err := w.Pool.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email = 'pat@example.com' AND email_verified_at IS NOT NULL`).Scan(&pat); err != nil {
		t.Fatalf("Pat's proved user: %v", err)
	}
	for who, uid := range map[string]string{"the owner": w.OwnerID(), "Sam": w.UserID("sam"), "Pat": pat} {
		w.Eventually("the outbox delivered the writes of "+who, func() bool {
			return w.Count(`SELECT count(*) FROM z0_outbox WHERE status IN ('pending', 'claimed') AND record_id = $1`, uid) == 0
		})
		for _, r := range w.Runs(welcome) {
			if r["record_id"] == uid {
				t.Errorf("%s has a welcome run: %v", who, r)
			}
		}
		if n := w.Count(`SELECT count(*) FROM workspaces WHERE user_id = $1`, uid); n != 0 {
			t.Errorf("%s's trial workspaces: %d, want none", who, n)
		}
	}

	if c, out := w.PatchOut(cat, "/workspaces/"+ws["cat"], `{"trial_ends_at":"`+in(1000*time.Hour)+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("Cat moves her own trial end: %d %v", c, out)
	}
	if c, out := w.MoveOut(cat, "/workspaces/"+ws["cat"], "expire", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("Cat expires her trial: %d %v", c, out)
	}
	if c, _, _ := w.Do(cat, "GET", "/workspaces/"+ws["dan"], ""); c != 404 {
		t.Errorf("Cat reads Dan's workspace: %d", c)
	}
	if c := w.Patch(cat, "/workspaces/"+ws["cat"], `{"name":"Cat's"}`); c != 200 {
		t.Errorf("Cat renames her workspace: %d", c)
	}

	// staff bring Dan's reminder and Cat's end a few seconds ahead
	if c, out, _ := w.Do(staff, "PATCH", "/workspaces/"+ws["dan"], `{"trial_ends_at":"`+in(264*time.Hour+2*time.Second)+`"}`, "If-Match", etag(w, staff, "/workspaces/"+ws["dan"])); c != 200 {
		t.Fatalf("staff move Dan's trial end: %d %v", c, out)
	}
	if c := w.Patch(staff, "/workspaces/"+ws["cat"], `{"trial_ends_at":"`+in(2*time.Second)+`"}`); c != 200 {
		t.Fatalf("staff move Cat's trial end: %d", c)
	}
	w.Eventually("Cat's trial expires", func() bool { return status(w, cat, "/workspaces/"+ws["cat"]) == "expired" })
	w.Eventually("Dan is reminded", func() bool {
		return w.Count(`SELECT count(*) FROM notifications WHERE user_id = $1`, w.UserID("dan")) == 2
	})
	if s := status(w, dan, "/workspaces/"+ws["dan"]); s != "trial" {
		t.Errorf("Dan's trial is %v, want trial", s)
	}
	if n := w.Count(`SELECT count(*) FROM notifications WHERE user_id = $1`, w.UserID("cat")); n != 1 {
		t.Errorf("Cat's notes: %d, want the welcome alone", n)
	}
	if c, out := w.PatchOut(staff, "/workspaces/"+ws["cat"], `{"trial_ends_at":"`+in(1000*time.Hour)+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("staff move the end of an expired trial: %d %v", c, out)
	}
}

// TestCase16MfaGroup (the port of examples/refund's scenario 16): the group mfa-required is data, a deny row of the table of session counting
// the person's group_member; a member with no second factor is sent to enrol one at the login (401 mfa_enrolment_required), a member with one
// gets the second step, anyone else signs in, and a member IT removes signs in again. The flow people-mfa-nudge tells a member who has no
// factor and reminds them once at enrol_due_at if they still have none: never one who enrolled. Only IT adds and removes members.
func TestCase16MfaGroup(t *testing.T) {
	t.Parallel()
	w := world(t)
	it, ann, bob := staffIn(w, "ivan", "it"), w.Person("ann"), w.Person("bob")
	w.Person("cid")
	enrol(w, ann, w.UserID("ann"))
	login := func(name string) (int, string) {
		c, out, _ := w.Do("", "POST", "/auth/login", `{"email":"`+erptest.Mail(name)+`","password":"`+erptest.Password+`"}`)
		return c, code(out)
	}
	if c, out, _ := w.Do(bob, "POST", "/group_members", `{"team":"it","user_id":"`+w.UserID("bob")+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("a staff member not in IT puts himself in IT: %d %v", c, out)
	}
	gm := map[string]string{}
	for _, name := range []string{"ann", "bob"} {
		gm[name] = w.Make(it, "/group_members", `{"team":"mfa-required","user_id":"`+w.UserID(name)+`","enrol_due_at":"`+in(3*time.Second)+`"}`)
	}
	for name, want := range map[string][2]any{"ann": {401, "mfa_required"}, "bob": {401, "mfa_enrolment_required"}, "cid": {200, ""}} {
		if c, cd := login(name); c != want[0] || cd != want[1] {
			t.Errorf("%s logs in by password: %d %s, want %v", name, c, cd, want)
		}
	}
	fid := w.FlowID("people-mfa-nudge")
	for name, notes := range map[string]int{"ann": 0, "bob": 2} {
		if run := w.RunOn(fid, gm[name]); w.Ends(run) != "completed" {
			t.Fatalf("%s's nudge run: %v", name, w.Steps(run))
		}
		if n := w.Count(`SELECT count(*) FROM notifications WHERE user_id = $1`, w.UserID(name)); n != notes {
			t.Errorf("%s's notes: %d, want %d", name, n, notes)
		}
	}
	if c, out, _ := w.Do(bob, "DELETE", "/group_members/"+gm["bob"], "", "If-Match", etag(w, bob, "/group_members/"+gm["bob"])); !erptest.Refused(c, out, "default") {
		t.Errorf("Bob leaves the group himself: %d %v", c, out)
	}
	if c, _, _ := w.Do(it, "DELETE", "/group_members/"+gm["bob"], "", "If-Match", etag(w, it, "/group_members/"+gm["bob"])); c != 204 {
		t.Fatalf("IT removes Bob: %d", c)
	}
	if c, cd := login("bob"); c != 200 {
		t.Errorf("Bob out of the group logs in: %d %s", c, cd)
	}

	// IT changes the groups of others, never its own (row it-adds-and-removes: user_id ne $actor.id)
	if c, out, _ := w.Do(it, "POST", "/group_members", `{"team":"hr","user_id":"`+w.UserID("ivan")+`"}`); !erptest.Refused(c, out, "default") {
		t.Errorf("IT puts himself in HR: %d %v", c, out)
	}
	own := w.Make(w.Owner(), "/group_members", `{"team":"mfa-required","user_id":"`+w.UserID("ivan")+`"}`)
	if c, out, _ := w.Do(it, "DELETE", "/group_members/"+own, "", "If-Match", etag(w, it, "/group_members/"+own)); !erptest.Refused(c, out, "default") {
		t.Errorf("IT leaves mfa-required himself: %d %v", c, out)
	}

	// hr and it are the owner's alone, and IT changes the groups of staff only (row it-adds-and-removes: team not_in hr, it, and
	// $input.target_staff gte 1): an account IT controls, such as an open erp-shop sign-up, gets no group from IT
	w.Customer("cat")
	for who, teams := range map[string][]string{"cat": {"hr", "it", "mfa-required"}, "cid": {"hr", "it"}} {
		for _, team := range teams {
			if c, out, _ := w.Do(it, "POST", "/group_members", `{"team":"`+team+`","user_id":"`+w.UserID(who)+`"}`); !erptest.Refused(c, out, "default") {
				t.Errorf("IT puts %s in %s: %d %v", who, team, c, out)
			}
		}
	}
}

// etag is the version of the record at path as tok reads it.
func etag(w *erptest.World, tok, path string) string {
	_, _, h := w.Do(tok, "GET", path, "")
	return h.Get("ETag")
}

// act posts the action of the record at path as tok, at the version reader sees: an actor who cannot read the record still sends a
// version, so the answer is the table's, not a 428.
func act(w *erptest.World, tok, reader, path, action, body string) (int, map[string]any) {
	w.T.Helper()
	if body == "" {
		body = "{}"
	}
	c, out, _ := w.Do(tok, "POST", path+"/"+action, body, "If-Match", etag(w, reader, path))
	return c, out
}

// enrol turns on a TOTP second factor for the person of tok, as an authenticator app would.
func enrol(w *erptest.World, tok, uid string) {
	w.T.Helper()
	c, out, _ := w.Do(tok, "POST", "/users/"+uid+"/enrol_authenticator", `{}`)
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(fmt.Sprint(out["secret"]))
	if c != 201 || err != nil {
		w.T.Fatalf("enrol: %d %v %v", c, out, err)
	}
	if c, out, _ := w.Do(tok, "POST", "/users/"+uid+"/confirm_authenticator", `{"code":"`+totp(secret, time.Now())+`"}`); c != 200 {
		w.T.Fatalf("confirm: %d %v", c, out)
	}
}

// totp is the RFC 6238 code of the secret at the instant: SHA-1, 6 digits, a step of 30 seconds.
func totp(secret []byte, at time.Time) string {
	h := hmac.New(sha1.New, secret)
	_, _ = h.Write(binary.BigEndian.AppendUint64(nil, uint64(at.Unix()/30))) // #nosec G115 -- an instant after 1970
	s := h.Sum(nil)
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(s[s[len(s)-1]&0x0f:])&0x7fffffff)%1000000)
}
