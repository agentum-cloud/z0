// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/agentum-cloud/z0"
)

// Invitation is the resource of an invitation to an address, the table invitations. The inviter creates it, and the module's handler sends it after that
// commit ([Identity.sendInvitation]): the action send, once, draws the token, keeps its digest and queues the mail that carries it. The seed flow
// identity_invitation waits until the status leaves pending, and marks an invitation nobody answered by the action expire. The token reaches no answer, no event, no audit row and no
// log: its one copy is the Secret member of the mail record, which the mail handler wipes at the delivery. POST {Prefix}/invitations/accept
// is the module's own accept ([Identity.acceptInvitation]); the action accept is its alone (z0.Handler.Only and Confirms), so core's route is 403.
// To invite again is to revoke and create: a new record, a new token. A delete does not revoke (the digest stays) and a restore is refused.
// The module's first table lets the owners create, read and revoke one; who else may is for the rows of the application.
//
// Law: Invite.invite_once
type Invitation struct {
	z0.Schema
	ttl *z0.Setting[time.Duration] // identity.invitation.ttl (Identity.Resources gives it the module's setting)
	// barred says that nobody can join at the moment, whoever is invited neither (Identity.Resources gives it nobodyJoins); nil: it is not asked
	barred func(context.Context) (bool, error)
}

// nobodyJoins says, in a Hook, that the link of an invitation would lead nobody in: each client that MailText was given is there, and its sign-up mode is neither
// invitation_only nor open. One that is not there yet is not judged: the seed of a first install may make it after the invitations.
func (m *Identity) nobodyJoins(ctx context.Context) (shut bool, err error) {
	m.invites.Range(func(client, _ any) bool {
		var found []map[string]any
		if found, err = z0.ReaderFrom(ctx).List("oauth_client", 1, z0.Eq("client_id", client)); err != nil {
			return false
		}
		shut = len(found) == 1 && found[0]["signup_mode"] != signupModeInvitationOnly && found[0]["signup_mode"] != signupModeOpen
		return shut
	})
	return shut && err == nil, err
}

// The status of an invitation, and its actions. The flow's seed reads them as text.
const (
	inviteStatusPending  = "pending"
	inviteStatusAccepted = "accepted"
	inviteStatusExpired  = "expired"
	inviteStatusRevoked  = "revoked"

	inviteActionSend   = "send"
	inviteActionRevoke = "revoke"
	inviteActionExpire = "expire"
	inviteActionAccept = "accept"
)

// identitySeed is the seed of the module: the table of session (session_ask.go), the table and flow of invitation, the table of login_identity
// (login_identity.go), the table of passkey (passkey.go) and the tables of the Private resources a parent's cascade reaches (private.go), one JSON
// array.
var identitySeed = []byte(sessionSeed[:len(sessionSeed)-1] + "," + inviteSeed + "," + linkSeed + "," + passkeySeed + "," + privateSeed() + "]")

// inviteOnly is the one write of an invitation the module alone makes; it is a fact the module checked (the token), so it needs no row.
var inviteOnly = []z0.Need{{Resource: "invitation", Op: inviteActionAccept}}

// newInviteTTL is the setting of the life of an invitation: it is the default of a declaration made with no module (z0 ddl).
func newInviteTTL() *z0.Setting[time.Duration] {
	return dur("identity.invitation.ttl", "How long the link of an invitation works; after that the person has to be invited again. Longer: a mail that was lost or passed on is useful for longer. An invitation that exists keeps the end it has.", 7*day, time.Hour, 90*day)
}

// Fields of an invitation. status moves only by the four actions (Strict); expires_at, sent_at and token_digest are the Hook's (HookSet).
func (Invitation) Fields() []z0.Field {
	return []z0.Field{
		z0.Email("email").MaxLen(maxEmail).Filter().Immutable().Comment("The address invited."),
		z0.Enum("status").Values(inviteStatusPending, inviteStatusAccepted, inviteStatusExpired, inviteStatusRevoked).Default(inviteStatusPending).Filter().Strict().Comment("pending until accepted, revoked or expired; each of those is final."),
		z0.Time("expires_at").HookSet().Comment("The create's instant plus identity.invitation.ttl; the accept refuses a token at or after it."),
		z0.Time("sent_at").Optional().HookSet().Comment("When the mail was queued: set by the action send, once."),
		z0.String("token_digest").Digest("").HookSet().Comment("The SHA-256 of the token, in hex: set by send, null once the invitation is no longer pending; the accept looks it up. Never in an answer."),
	}
}

// Indexes: the lookup of the accept is by the digest.
func (Invitation) Indexes() []z0.Index { return []z0.Index{z0.Fields("token_digest")} }

// Actions: send is the module's one write of the token; revoke is the inviter's; expire is the flow's; accept is the module's alone.
// Law: Invite.final_stays
func (Invitation) Actions() []z0.Action {
	return []z0.Action{
		z0.Act(inviteActionSend).Comment("Mail the token to the address, once: the module does it when an invitation is made."),
		z0.Act(inviteActionRevoke).Sets("status", inviteStatusRevoked).From(inviteStatusPending).HighImpact().Comment("The link in the mail stops working. Whoever is to come after all needs a new invitation."),
		z0.Act(inviteActionExpire).Sets("status", inviteStatusExpired).From(inviteStatusPending).Comment("Mark an invitation nobody answered: the seed flow calls it at the deadline."),
		z0.Act(inviteActionAccept).Sets("status", inviteStatusAccepted).From(inviteStatusPending).Comment("The module's own: POST {Prefix}/invitations/accept makes it."),
	}
}

// inviteDigest is the digest of a token, as stored: lower case hex of SHA-256 over a label and the token.
func inviteDigest(token string) string {
	d := sha256.Sum256([]byte("z0.invite\x00" + token))
	return hex.EncodeToString(d[:])
}

// instantOf is a stored or an incoming time member as a time.
func instantOf(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		x, err := time.Parse(time.RFC3339Nano, t)
		return x, err == nil
	}
	return time.Time{}, false
}

// NoRestore: an invitation that was deleted is not restored (invite again): the digest of a deleted invitation stays.
func (Invitation) NoRestore() bool { return true }

// Hook is the one place with logic. A create checks the address (no read of any user, so its answer cannot depend on who exists), refuses
// when no mail plugin is listed (an invitation that can never be mailed) or nobody can join at the moment (one that nobody could accept), and sets the end of the life. send draws the token and queues the
// mail in the same commit as the digest; a final status clears the digest.
func (i Invitation) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch {
		case req.Op == z0.OpCreate:
			if _, err := EmailKey(asString(rec["email"])); err != nil {
				return z0.FieldError{Field: "/email", Code: "invalid_email", Detail: "the email is not accepted"}
			}
			if _, listed := z0.LookupSetting(ctx, "mail.send.enabled"); !listed {
				return errors.New("no mail plugin is listed in this app: an invitation could never be mailed")
			}
			if i.barred != nil && req.Handler != handlerName { // what the module writes itself is the seed of the deploy, which is made and waits
				if shut, err := i.barred(ctx); err != nil {
					return err
				} else if shut {
					if req.Handler == "" { // (another handler is code of the application, which may know)
						if err := rowsAllowCreate(ctx, req, rec); err != nil {
							return err
						}
					}
					return z0.FieldError{Field: "/email", Code: "nobody_may_join", Detail: "Nobody can join at the moment, not even by invitation: “Who may join” is closed. An owner chooses “Invitation only” there first. Nothing was sent."}
				}
			}
			ttl := i.ttl
			if ttl == nil {
				ttl = newInviteTTL()
			}
			//z0vet:clock an invitation's expires_at is compared with the request's instant (inviteSQL's $2), never now(): the name is another table's
			rec["expires_at"] = z0.At(ctx).Add(ttl.Get(ctx)).UTC().Format(time.RFC3339Nano)
		case req.Action == inviteActionSend:
			return i.send(ctx, req, rec)
		case req.Action == inviteActionRevoke || req.Action == inviteActionExpire || req.Action == inviteActionAccept:
			// Law: Invite.final_no_hash
			rec["token_digest"] = nil
		}
		return nil
	}
}

// sendInvitation mails the invitation id, as the module itself, after the commit that made it (the outbox delivers the event at least once): the action send in
// one Do, which reads the record first, so a second delivery, an invitation that is over, and one the flow of an older release has sent, send nothing.
// A refusal of the rows is said and not tried again: it is the table of an application of before, whose flow sends, or one of the application's own that
// lacks the row identity-sends-invitations. Any other error is the outbox's to try again.
func (m *Identity) sendInvitation(ctx context.Context, id string) error {
	err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		rec, live, err := tx.Get("invitation", id)
		if err != nil || !live || rec["status"] != inviteStatusPending || rec["sent_at"] != nil {
			return err
		}
		_, err = tx.Action("invitation", id, inviteActionSend, nil)
		return err
	})
	if errors.Is(err, z0.ErrForbidden) || errors.Is(err, z0.ErrNotFound) { // the second is the same refusal, of a record the rows do not show either
		slog.WarnContext(ctx, "identity: the module does not mail this invitation: no row lets it send one ($request.handler = identity, send, on invitation) or write the mail. An application of v0.7.0 has a flow that sends it; its owner puts the newer version of the table of invitation in force first, then that of the flow identity_invitation", "invitation", id, "error", err)
		return nil
	}
	return err
}

// send makes the token, keeps its digest and queues the mail, the clear token living only in the map handed to the Writer.
// Law: Invite.token_ni
func (Invitation) send(ctx context.Context, req z0.Request, rec map[string]any) error {
	if req.Old["status"] != inviteStatusPending || req.Old["sent_at"] != nil {
		return errors.New("an invitation is sent once, while it is pending")
	}
	at := z0.At(ctx)
	end, ok := instantOf(rec["expires_at"])
	if !ok {
		return errors.New("the invitation has no end")
	}
	token := randomID(32) // per attempt: a retried Hook draws again and the digest and the mail are one commit
	rec["sent_at"], rec["token_digest"] = at.UTC().Format(time.RFC3339Nano), inviteDigest(token)
	_, err := z0.WriterFrom(ctx).Create("mail", map[string]any{
		"to": rec["email"], "purpose": PurposeInvite, "record_id": rec["id"], "code": token,
		"expires_in": json.Number(strconv.FormatInt(int64(end.Sub(at)/time.Second), 10)),
	})
	return err
}

// inviteSeed is what the module seeds beside the table of session: the table of invitation, with the module's row (it sends), the flow's (it reads one and
// marks it expired) and the owners' (they read, by a program of theirs too, and invite and take back in person: an invitation opens somebody's way in),
// and the flow identity_invitation. No flow writes a mail. The keys of the owners' rows are not those the applications of before gave their own
// ("owners-invite"), which extend this table: a key is given once. The flow waits
// for the status to leave pending until expires_at, then expires the invitation.
var inviteSeed = `{"name":"invitation","resource":"invitation","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
	allow("identity-sends-invitations", byModule, does("send")) + `,` +
	`{"key":"flow-expires","when":{"all":[{"field":"$actor.id","eq":{"flow":"identity_invitation"}},{"field":"$request.action","eq":"expire"}]},"then":{"effect":"allow"}},` +
	`{"key":"flow-reads","when":{"all":[{"field":"$actor.id","eq":{"flow":"identity_invitation"}},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow","fields":["status","expires_at"]}},` +
	allow("owner-reads-invitations", byOwner, does("get", "list")) + `,` + allow("owner-invites", does("create", "revoke"), inPerson) + `]}},` +
	`{"name":"identity_invitation","definition":{"trigger":{"type":"invitation.create"},"steps":[` +
	`{"stepId":"wait","wait":{"record":{"resource":"invitation","id":"$input.id"},"until":{"field":"status","ne":"pending"},"deadline":"$input.expires_at"},"expect":["wait_timeout"]},` +
	`{"stepId":"expire","when":{"field":"$steps.wait.code","ne":null},"operationId":"expire_invitation","parameters":{"id":"$input.id"}}]}}`
