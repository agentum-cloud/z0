// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package mail delivers the messages an app writes as records of the resource Mail (docs/plugins.md): a module or a flow creates a row, the
// handler named mail hands it to the app's Transport, which gives it its words and sends it, and the row ends sent, dropped or failed with its code
// wiped. [SMTP] is a Transport over any SMTP server; the words are a function of the app or of the module that writes the messages.
package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Message is what the Transport is given. ID is the record's id, stable across redeliveries: a provider's idempotency key. Code is the
// Secret member (a code, a token): never log or store it. ExpiresIn is how long it is still good for at the delivery (what is left of the
// writer's expires_in, rounded up to a second; a message with none left is dropped, never sent), 0 when it has no end.
type Message struct {
	ID, To, Purpose, RecordID, Code, Locale string
	ExpiresIn                               time.Duration
}

// A Transport sends m ([SMTP], or a function of the app over the API of a provider). It runs outside any transaction, at least once: a crash between the send and the wipe
// of the code sends the message twice, so a provider that dedups does it by m.ID. An error is retried (20 attempts), then the row is failed;
// one that wraps [ErrPermanent] fails the row at once. Its text is stored in the outbox row or logged: it must not hold the code.
type Transport func(ctx context.Context, m Message) error

// ErrPermanent is what the error of a [Transport] wraps when no other attempt can succeed: the recipient does not exist, or the purpose has no text, as
// this app is set up. The row ends failed with its code wiped, and the error is logged. What an operator can repair while the app runs (a refused
// login, a quota, a server that is down) is an error without it, or every message of that hour is lost.
var ErrPermanent = errors.New("not to be tried again")

// Mail is one message to send. Only the handler named mail changes it after the create; its rows of the policy admit who creates one (a module
// writes it as itself, a flow as its principal) and who reads it, and with none the resource is closed. Code is a Secret: no answer, event,
// audit row or expression of a row holds it, and it is NULL once the row is sent, dropped or failed.
type Mail struct{ z0.Schema }

// The values of status.
const (
	statusQueued  = "queued"
	statusSent    = "sent"
	statusDropped = "dropped" // mail.send.enabled was off at the delivery, or the code had run out
	statusFailed  = "failed"  // the attempts are spent, or the Transport said ErrPermanent
)

const tagNew = "new" // the tag of an event the handler takes: a message was created

const (
	attempts = 20
	lease    = 90 * time.Second //mutant:equivalent const-swap how it stands to an exchange is what counts: TestAnExchangeFitsIntoTheLease
	// ending is what the end of a row may take, after a send that used up its lease too.
	ending  = 10 * time.Second //mutant:equivalent const-swap a second more changes nothing that a test could see: TestAnExchangeFitsIntoTheLease
	maxLife = 365 * 24 * 3600  // the most a code may be good for (a year): the seconds never overflow a Duration
)

// address is one address: no control, space, comma, semicolon, colon, bracket, quote or second @, so a header built from it holds no other,
// and it does not begin with a hyphen, so a Transport that hands it to a command line (sendmail) is never given an option.
const (
	notAddress = `\x00-\x20\x7f@,;:<>()\[\]\\"`
	address    = `^[^-` + notAddress + `][^` + notAddress + `]*@[^` + notAddress + `]+$`
)

// Fields lists the members of a row.
func (Mail) Fields() []z0.Field {
	return []z0.Field{
		z0.String("purpose").MaxLen(63).Filter().Comment("What the message is for: verify, reset, invite ... The Transport renders by it."),
		z0.String("record_id").MaxLen(36).Optional().NotEdge().Comment("The record the message is about (an invitation's id). Not an edge: the resource varies with the purpose, and the row outlives the record."),
		z0.String("to").MaxLen(320).Pattern(address).Comment("One address, nothing else (no name, no list, no line break)."),
		z0.String("locale").MaxLen(100).Optional().Comment("The Accept-Language the request carried."),
		z0.Int("expires_in").Optional().Max(maxLife).Comment("Seconds the code is good for, counted from the create; the Transport is told what is left. A writer with no end leaves it out: 0 or less is run out."),
		z0.String("code").MaxLen(512).Optional().Secret().Comment("A code or token for the Transport alone, wiped when the row ends."),
		z0.Enum("status").Values(statusQueued, statusSent, statusDropped, statusFailed).Default(statusQueued).Filter().Comment("Forced to queued at the create; the handler ends it."),
	}
}

// Hook makes every create start at queued, so a creator cannot forge a delivered row.
func (Mail) Hook() z0.Hook {
	return func(_ context.Context, r z0.Request, rec map[string]any) error {
		if r.Op == z0.OpCreate {
			rec["status"] = statusQueued
		}
		return nil
	}
}

var enabled = &z0.Setting[bool]{Key: "mail.send.enabled", Default: true, Live: true,
	Doc: "Careful: off, people get no mail from this app, codes and invitations included, and what would have been sent is thrown away and not sent later. On: the app sends its mail."}

// firstTable is the first permission table of the resource: a module of the program makes a mail and the plugin ends it, and nobody else touches or reads one.
//   - module-creates-mail: the modules are the program's own code, and each says itself to whom it writes. A request of a person or an agent has no
//     $request.handler, nor has a step of a flow, so the first condition, that it is known, holds for none of them, and none makes this application send a
//     message; the second leaves out the engine of the flows, whose own writes carry its name: none of them is a mail today, and
//     none becomes one by a step that is sent the wrong way. A flow needs a row of the application that names it.
//   - mail-ends-mail: the status and the wiped code, after a delivery.
const firstTable = `[{"name":"mail","resource":"mail","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[
	{"key":"module-creates-mail","when":{"all":[{"field":"$request.handler","eq":{"ref":"$request.handler"}},{"field":"$request.handler","ne":"z0_flow"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},
	{"key":"mail-ends-mail","when":{"all":[{"field":"$request.handler","eq":"mail"},{"field":"$request.action","in":["patch","update"]}]},"then":{"effect":"allow"}}]}}]`

// New makes the mail plugin of one app: the resource [Mail], the setting mail.send.enabled (the plugin listed is on; an administrator turns
// it off) and the handler named mail, which delivers each create to send. Its Only claims the patch and the delete of a Mail, so no request
// but the handler's own changes or erases a row. Its first table (firstTable) lets every module of the program create one; an application that gives
// a table of its own keeps the patch of $request.handler = mail in it (the start refuses without it). The handle is the handler's: z0.Do(..., z0.AsHandler(h), fn) acts as it.
func New(send Transport) (z0.Handler, z0.Option) {
	var h z0.Handler
	h, opt := z0.WithPlugin(z0.Plugin{Name: "mail", Schemas: []z0.Interface{Mail{}}, Rules: platform.Of([]byte(firstTable)), Settings: []z0.AnySetting{enabled}, Handler: z0.Handler{
		Resources: []string{"mail"}, Attempts: attempts, Lease: lease, // (no Runners: one at a time, or an older code may come after a newer one)
		Match: func(_ context.Context, r z0.Request) []string { // a create only: the handler's own patch is no new message
			if r.Op == z0.OpCreate {
				return []string{tagNew}
			}
			return nil
		},
		Only:  []z0.Need{{Resource: "mail", Op: z0.OpPatch}, {Resource: "mail", Op: z0.OpDelete}},
		Needs: []z0.Need{{Resource: "mail", Op: z0.OpPatch}},
		Func:  func(ctx context.Context, _ http.Handler, e z0.Event) error { return deliver(ctx, h, send, e) },
	}})
	return h, opt
}

// deliver reads the row, sends between two Dos (a Do runs again: it must not send) and ends the row, the code wiped in the patch that sets the status.
func deliver(ctx context.Context, h z0.Handler, send Transport, e z0.Event) error {
	as := z0.AsHandler(h)
	ended := false
	finish := func(tx z0.Tx, status string) error { // the one patch that ends a row: the status, the code wiped
		_, err := tx.Patch("mail", e.RecordID, map[string]any{"status": status, "code": nil})
		return err
	}
	end := func(status string) error { // on a ctx of its own: the lease may be over, and a dead row must still lose its code
		ended = true
		ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ending)
		defer cancel()
		return z0.Do(ectx, as, func(tx z0.Tx) error {
			if rec, ok, err := tx.Get("mail", e.RecordID); err != nil || !ok || rec["status"] != statusQueued { // the end of the last attempt may follow a read that failed: a row ended already is left as it is
				return err
			}
			return finish(tx, status)
		}, z0.RetryFor(ending)) // the budget of ectx: a dead row must lose its code, not lose a race
	}
	last := e.Attempt >= attempts
	if last { // the last try: a dead row keeps no code, whatever happens from here (a read that fails, a Transport that panics)
		defer func() {
			if !ended {
				_ = end(statusFailed)
			}
		}()
	}
	var m Message
	var due bool
	err := z0.Do(ctx, as, func(tx z0.Tx) error {
		m, due = Message{}, false
		rec, ok, err := tx.Get("mail", e.RecordID)
		if err != nil || !ok || rec["status"] != statusQueued { // gone, or a redelivery after the end: nothing to send
			return err
		}
		if !enabled.Get(tx.Context()) {
			return finish(tx, statusDropped)
		}
		m = Message{ID: e.RecordID, To: text(rec["to"]), Purpose: text(rec["purpose"]), RecordID: text(rec["record_id"]), Code: text(rec["code"]), Locale: text(rec["locale"])}
		if n, ok := rec["expires_in"].(json.Number); ok { // the number of a record is a json.Number; a writer with no end leaves the member out
			s, _ := n.Int64()
			life := time.Duration(s) * time.Second
			left := min(life, life-z0.At(tx.Context()).Sub(e.At)) // e.At is the create's instant: a late retry is not told the code is good for its whole life, nor a skewed clock for more than the writer gave
			if s <= 0 || left <= 0 {                              // 0 or less is a code run out (an invitation sent at its end), never "no end"
				return finish(tx, statusDropped)
			}
			m.ExpiresIn = (left + time.Second - 1).Truncate(time.Second) // never 0, which means no end
		}
		due = true
		if last { // the code is gone before the send: a crash in it, or an end that fails, leaves no code in a queued row
			_, err = tx.Patch("mail", e.RecordID, map[string]any{"code": nil})
		}
		return err
	})
	if err != nil || !due {
		return err
	}
	switch err := send(ctx, m); {
	case errors.Is(err, ErrPermanent):
		slog.ErrorContext(ctx, "mail: a message is not sent, and not tried again", "id", m.ID, "purpose", m.Purpose, "err", err)
		return end(statusFailed)
	case err != nil:
		return fmt.Errorf("send %s: %w", m.ID, err)
	}
	return end(statusSent)
}

func text(v any) string { s, _ := v.(string); return s }
