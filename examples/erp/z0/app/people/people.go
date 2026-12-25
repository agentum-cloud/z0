// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package people is the HR and identity side of the ERP (cases 7, 8, 13, 14 and 16): the employees and
// their hire and leave, the onboarding checklist and the laptop ticket, the access a person asks for and loses after a while, the groups (who is
// HR, who is IT, who must sign in with a second factor), the trial workspace a sign-up gets, and the notifications the flows leave. Who may do
// what, and every flow, is seed/people.json; the rows the module needs on the resources of identity's own seed are entries there marked
// extend (README).
package people

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// Department is a unit of the company an employee works in.
type Department struct{ z0.Schema }

// Fields of a department.
func (Department) Fields() []z0.Field {
	return []z0.Field{z0.String("code").MaxLen(40).Unique().Filter(), z0.String("name").MaxLen(200).Title()}
}

// Employee is a person the company hires. HR makes the record (an offer) and hires it, which starts the hire flow: it invites the address and,
// once the person accepts, links the user (the action link, the flow's alone) and makes them staff. HR gives notice with the instant access
// ends, at which the offboard flow disables the user.
type Employee struct{ z0.Schema }

// Fields of an employee. leaves_at is set by give_notice alone (Strict), the date the offboard flow runs at.
func (Employee) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(200).Title(),
		// z0.Email, the kind contrib/identity gives its addresses: the hire flow copies it to invitation.email and finds the user by user.email,
		// and core's kind rule refuses an Email against a String.
		z0.Email("email").MaxLen(254).Filter().Immutable().Comment("The address the hire flow invites, and finds the user by."),
		z0.Date("starts_on").Optional(),
		z0.Enum("status").Values("offer", "hired", "leaving", "left").Default("offer").Strict().Filter(),
		z0.Time("leaves_at").Optional().Strict().Filter().Comment("When the person's access ends: set by give_notice, read by the offboard flow."),
	}
}

// Edges: the department, the user who is the employee (Strict: the action link alone sets it, so no HR write points the offboard flow at
// another person's account), and the invitation the hire flow made (Strict: the action record_invitation alone sets it, the one the offboard flow revokes).
func (Employee) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("department", Department{}).Optional(),
		z0.To("user", identity.User{}).Optional().Unique().Strict(),
		z0.To("invitation", identity.Invitation{}).Optional().Unique().Strict(),
	}
}

// Actions of an employee.
func (Employee) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("hire").Sets("status", "hired").From("offer").Comment("Hire: the flow people-hire invites the address and opens the onboarding."),
		z0.Act("record_invitation").Input("invitation_id").Comment("Keep the invitation the hire flow made, once: the offboard flow revokes that one and no other."),
		// HighImpact like give_notice: the link chooses whose account the offboard flow disables.
		z0.Act("link").Input("user_id").HighImpact().Comment("This account becomes the employee's. It is the one that is disabled on the day they leave."),
		z0.Act("give_notice").Sets("status", "leaving").From("hired").Input("leaves_at").HighImpact().Comment("Their employment ends on the day you give. On that day they are signed out everywhere and can no longer sign in."),
		z0.Act("leave").Sets("status", "left").From("leaving").Comment("The offboard flow's mark that the person is gone."),
	}
}

// OnboardingTask is a checklist item of a new employee, due by a date: the flow people-onboarding-late marks it late when the date passes.
type OnboardingTask struct{ z0.Schema }

// Fields of an onboarding task.
func (OnboardingTask) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(200).Title(),
		z0.Time("due_at").Filter(),
		z0.Enum("status").Values("open", "done", "late").Default("open").Strict().Filter(),
	}
}

// Edges: the employee.
func (OnboardingTask) Edges() []z0.Edge { return []z0.Edge{z0.To("employee", Employee{})} }

// Actions of an onboarding task.
func (OnboardingTask) Actions() []z0.Action {
	return []z0.Action{z0.Act("complete").Sets("status", "done").From("open", "late"), z0.Act("mark_late").Sets("status", "late").From("open")}
}

// ItTicket is a request to IT for a new employee (a laptop).
type ItTicket struct{ z0.Schema }

// Comment is what the list is called.
func (ItTicket) Comment() string { return "IT tickets" }

// Fields of a ticket.
func (ItTicket) Fields() []z0.Field {
	return []z0.Field{z0.String("item").MaxLen(100).Title(), z0.Enum("status").Values("open", "closed").Default("open").Strict().Filter()}
}

// Edges: the employee.
func (ItTicket) Edges() []z0.Edge { return []z0.Edge{z0.To("employee", Employee{})} }

// Actions of a ticket.
func (ItTicket) Actions() []z0.Action {
	return []z0.Action{z0.Act("close").Sets("status", "closed").From("open")}
}

// AccessRequest is a staff member's request for access to a team until an instant; IT approves it (not the requester), and the flow
// people-access gives the membership and takes it back at ends_at.
type AccessRequest struct{ z0.Schema }

// Fields of an access request.
func (AccessRequest) Fields() []z0.Field {
	return []z0.Field{
		z0.String("team").MaxLen(50).Filter(),
		z0.Time("ends_at").Comment("When the access ends; at most 90 days ahead (a row)."),
		z0.String("reason").MaxLen(500).Optional(),
		z0.Enum("status").Values("new", "approved", "rejected").Default("new").Strict().Filter(),
	}
}

// Edges: the user who gets the access, who is the requester (a row; a flow cannot copy created_by, a String, into a reference).
func (AccessRequest) Edges() []z0.Edge { return []z0.Edge{z0.To("user", identity.User{}).Immutable()} }

// Actions of an access request.
func (AccessRequest) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new"), z0.Act("reject").Sets("status", "rejected").From("new")}
}

// Membership is the access an approved request gave a user to a team; it is revoked at the end, or earlier by IT.
type Membership struct{ z0.Schema }

// Fields of a membership.
func (Membership) Fields() []z0.Field {
	return []z0.Field{
		z0.String("team").MaxLen(50).Filter(),
		z0.Enum("status").Values("active", "revoked").Default("active").Strict().Filter(),
	}
}

// Edges: the user, and the request that gave it.
func (Membership) Edges() []z0.Edge {
	return []z0.Edge{z0.To("user", identity.User{}), z0.To("access_request", AccessRequest{}).Optional()}
}

// Actions of a membership.
func (Membership) Actions() []z0.Action {
	return []z0.Action{z0.Act("revoke").Sets("status", "revoked").From("active")}
}

// GroupMember puts a user in a team that the rows read: hr and it give their powers, mfa-required asks a second factor at every login (a row
// of the table of session). IT adds and removes members.
type GroupMember struct{ z0.Schema }

// Fields of a group member.
func (GroupMember) Fields() []z0.Field {
	return []z0.Field{
		z0.String("team").MaxLen(50).Filter().Immutable(),
		z0.Time("enrol_due_at").Label("Reminder").Optional().Comment("For mfa-required: when the reminder goes to a member with no second factor yet."),
	}
}

// Edges: the user.
func (GroupMember) Edges() []z0.Edge { return []z0.Edge{z0.To("user", identity.User{}).Immutable()} }

// Workspace is the trial a sign-up gets once the address is proved (the flow people-welcome); its end is a date the flows read.
type Workspace struct{ z0.Schema }

// Fields of a workspace.
func (Workspace) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(200).Title(),
		z0.Time("trial_ends_at").Filter(),
		z0.Enum("status").Values("trial", "expired").Default("trial").Strict().Filter(),
	}
}

// Edges: the user whose workspace it is.
func (Workspace) Edges() []z0.Edge { return []z0.Edge{z0.To("user", identity.User{}).Immutable()} }

// Actions of a workspace.
func (Workspace) Actions() []z0.Action {
	return []z0.Action{z0.Act("expire").Sets("status", "expired").From("trial")}
}

// Notification is a message a flow leaves for a user, or about an employee.
type Notification struct{ z0.Schema }

// Fields of a notification.
func (Notification) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(500)} }

// Edges: the user it is for, or the employee it is about.
func (Notification) Edges() []z0.Edge {
	return []z0.Edge{z0.To("user", identity.User{}).Optional().Immutable(), z0.To("employee", Employee{}).Optional().Immutable()}
}
