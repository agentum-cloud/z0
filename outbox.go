// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// Event is what a write did, handed to the handler of [WithPlugin]. It holds ids and metadata, never the record's data: the
// handler reads the record if it needs it. Delivery is at least once, so the handler does each step of its effect once per ID.
//
// Build an Event with keyed literals only, and do not compare Events with ==: the struct is not comparable on purpose, so a member
// that is (later) a slice or a map is no breaking change; compare ID. Its members: ID is the message's id, stable across
// redeliveries (key each step of an effect by it, ID:handler:step); Resource is the resource name; RecordID the id of the record the
// write touched; Op is OpCreate, OpUpdate, OpPatch, OpDelete or OpRestore; Version the record's version after the write; Actor who
// wrote, "" when no actor; At when the write was made; Action the name of the declared [Action] the write was, "" when it was
// none; RequestID the id of the request that made the write, the one the answer carried in X-Request-Id, "" for a
// write that came from no request; Kind the kind of the principal that wrote and Via the agent (or the chain of accounts)
// it acted through, "" for unknown and none; Attempt which delivery of this event to this handler it is, 1 for the first: a
// failure counts, a [RetryAt] does not.
//
// json.Marshal writes an Event in the JSON format of CloudEvents 1.0, and its method Type is the type attribute,
// <Resource>.<Action, else Op> (docs/outbox.md). z0 does not read it back: json.Unmarshal into an Event is an error.
type Event = model.Event

type appKey struct{}

// callHandler calls h; a panic is its error, so a handler that panics does not keep the next ones from running.
func callHandler(ctx context.Context, h Handler, api http.Handler, e Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the handler panicked (%T)", p) // the type, never the value, which may hold the app's data: the error is logged and stored in last_error
		}
		if err != nil {
			err = fmt.Errorf("handler %s: %w", h.Name, err)
		}
	}()
	// the handler's code: its plugin's (core's own handlers carry their own name, which no resource lists as its owner)
	ctx = model.WithCode(ctx, h.Name)
	if e.RequestID != "" { // the delivery's Do and api writes are of the request that made the event; an event of no request mints one each
		ctx = model.WithRequestID(ctx, e.RequestID)
	}
	return h.Func(ctx, api, e)
}

// Handler is one reaction to the writes of an app, or a handler's own authority, given to [WithPlugin]. Fields may be added:
// build it with field names. A Handler with no Func reacts to nothing: it is only a name the app gives rows to, for [AsHandler].
type Handler struct {
	// Name identifies the handler: required, unique among the handlers of the app, and of the form [a-z][a-z0-9_]* with at most 40
	// characters, never z0 and never beginning with z0_ (core's). It is in the log line of a failing delivery, and it is the <Name> of a step key, Event.ID:<Name>:<step>.
	Name string
	// Func is called once per [Event] of Resources, at least once: see [Plugin].Handler. A nil Func makes the handler a name only: it then has no Resources, Match, Runners, Lease or Attempts, or it is refused.
	Func func(ctx context.Context, api http.Handler, e Event) error
	// Resources are the resources whose writes this handler is for; every resource when empty.
	Resources []string
	// Match, when set, chooses the writes this handler gets. It is called when a write is made, inside its transaction,
	// with the [Request] of the write: Resource, Op, Action, Actor, At, ID, Writers, Outer and Handler, and Old (the record before, nil for a
	// create) and New (the record after, nil for a delete; on a restore the restored record, where a Rule gets no New), both without
	// their Secret fields. A write the start makes carries core's own declaration as Outer: that mark is how core's Hooks know the
	// write, not a request of a client. It returns the tags this write carries for the handler, in [Event.Tags]; no tag, and the
	// write leaves no row for this handler. A nil Match gives the handler every
	// write of its Resources, with no tags. Match must be a pure function of its argument and of what it reads through
	// [ReaderFrom](ctx), the read-only raw reader of the write's own transaction (docs/outbox.md); it is cheap (it runs on every retry of the
	// write) and does no other I/O: no other database, no cache, no clock. A panic in it fails the write. Tags are stored as
	// plain text: never put a Secret in one.
	Match func(ctx context.Context, r Request) []string
	// Runners is how many deliveries of this handler may run at once on an instance: 0 means 1, at most 1024. The handler has
	// one claim loop, which claims as many rows as deliveries are free, in one statement, and runs each in a goroutine of its own; it claims
	// only this handler's rows, so a slow handler never delays another. A delivery holds no database connection while Func runs, so a Func
	// that waits on the network can be given hundreds: the pool bounds the database, not this number.
	Runners int
	// Lease is how long the handler may take for one delivery, its context's deadline: 0 means 60 seconds, at least a second and at
	// most an hour. After it another runner may deliver the same row again.
	Lease time.Duration
	// Attempts is how many times a message is handed to this handler before it is dead: 0 means 10, from 1 to 100. A
	// handler that calls a payment provider may want 3, one that sends a mail 20. The back-off (attempts⁴ seconds) has no cap, so 20 keeps a
	// failing row about 6.5 days and 100 about 62 years. A [RetryAt] wait is not an attempt, and a dead row
	// stays dead until it is run again by hand (docs/outbox.md).
	Attempts int
	// Needs are the writes this handler makes as itself with [AsHandler], each of which needs a row admitting Op for this handler.
	// Without one the start, check and activation warn. For z0’s own modules they refuse. The write itself is always judged.
	// An entry {Resource, OpGet} is the read of a record of that resource as the handler: the check A of a write that names an edge reads the
	// edge's target under the writer's get, so a handler that writes such a record needs the row. They need PostgreSQL: the check runs a [Do].
	Needs []Need
	// Only are the writes this handler alone makes: a request for one that does not carry this handler's mark ([AsHandler], [AsHandlerFor], a
	// Hook's write inside their Do, the handler's write-back) is refused with [ErrForbidden] before any row is asked, so no row and no
	// activation can open it. An entry names a resource of the app and a write operation or an action of it; one entry has
	// one owner. A PUT and a PATCH both modify the record, so {Resource, OpPatch} and {Resource, OpUpdate} are one claim that covers both.
	// Every action and every read-only operation is a patch to the engine, so that claim takes each action and each read-only operation of
	// the resource too, and it may not be claimed by one handler while another claims one of them. Two writes of the engine's own pass by
	// no claim, since no request makes them: the purge of the pending records of a Digest resource that were never activated, and
	// StampSettings. List the entry in Needs as well, for the start check of its row, unless it is in Confirms.
	//
	// Only guards the effect of an Only action, not only its name. For a request without this handler's mark, the action's Enum field acts
	// as Strict (a create starts at the Default; a change goes only by an edge, which is the action and is refused; a value no longer in the
	// Enum does not go back to the Default when the Default is the action's To) and its Input fields as Immutable: a create leaves them empty
	// or at their Default, and a PUT or a PATCH that changes one (null to 0 included) is refused. Empty is absent or null, never the zero
	// value of the type. Under a {Resource, OpPatch} claim every action of the resource is such an Only action, so a create by another
	// request starts at the Default of each Enum field an action sets and leaves each Input empty or at its Default. The record is judged
	// after the Hook, so a Hook's write is held to it too. A handler that claims one action is such
	// a request for another handler's actions. New refuses a declaration in which the effect of an Only action can be made by an action of
	// another handler or of none: the same To on its field, any action on the field of an Only action with no To (and any action with no To
	// on the field of an Only one), or the same Input field; and an Only action whose To is its field's Default, unless {Resource, OpCreate}
	// is Only with the same handler.
	Only []Need
	// Confirms are the actions of Only that confirm a fact this handler checked itself (a code it sent, a one-time password it verified).
	// Each entry names an action of the resource, never a write operation, and is in Only too. The handler's own write of
	// such an action ([AsHandler], or its write-back) needs no row: the permission tables are not asked, and no row, allow or deny, decides it.
	// It is admitted only for the handler's own mark with nobody behind it (no actor, no agent, the kind unknown, no visitor), as an outer
	// write that is a PATCH of the action (an action route, or a Tx.Action), and with no effect of another handler's action: a write made by
	// [AsHandlerFor] with a person, a PUT, a Hook's write, or one that also makes another owned action's effect goes to the rows. The
	// checks of the write (the key check, the 404, the version, the effect check, the check of the token) still run. An action of
	// Only that is not in Confirms (an admin's disable, an invite) is judged by the rows, so list it in Needs for the start check of its row.
	Confirms []Need

	mark *handlerMark // the registration, set in the Handler [WithPlugin] returns: what AsHandler accepts
}

// maxRunners and the bounds of a Handler's Lease and Attempts. A delivery in flight costs a goroutine and what its Func holds (a few KB, about
// 40 KB for an HTTPS post), never a database connection.
const (
	maxRunners  = 1024
	minLease    = time.Second
	maxLease    = time.Hour
	maxAttempts = 100
)

// RetryAt is the error a [Handler] returns, wrapped or not, to be called again for the same event at or after t. It
// gives the attempt back: nothing is logged at error and the event never gets nearer to dead by waiting, so a handler that
// answers RetryAt for ever is never dead and counts its own waits. A t in the past means the next poll. Returned by a call whose lease has
// ended it changes nothing.
func RetryAt(t time.Time) error { return &outbox.WaitError{At: t} }

var handlerName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// reservedName is the names of core's own handlers (z0_flow, ...): an app's rows of an older release must not pass to a handler of the app
// that takes the same name. Only core's own registration (newConfig) may take one; a plugin of that Name is refused.
var reservedName = regexp.MustCompile(`^z0_`)

// isWrite says op is a write operation.
func isWrite(op Op) bool {
	return slices.Contains([]Op{OpCreate, OpUpdate, OpPatch, OpDelete, OpRestore, OpErase}, op)
}

// namedWrite is the fault of an entry n of a handler's Only or Needs (member), nil when it is none: it names no resource of the app, or neither a
// write operation nor an action of the resource, nor, for a Need (reads), a get: the read check A of the handler's write of an edge makes of its target.
func namedWrite(rs []model.Resource, h, member string, n Need, reads bool) error {
	i := slices.IndexFunc(rs, func(r model.Resource) bool { return r.Name == n.Resource })
	if i < 0 {
		return fmt.Errorf("Plugin.Handler %q: the %s names %q, which is no resource of the app", h, member, n.Resource)
	}
	if reads && n.Op != OpGet && model.IsDefinition(n.Resource) { // no row could ever let it
		return fmt.Errorf("Plugin.Handler %q: the %s of %q names %q: %s", h, member, n.Resource, n.Op, model.OnlyRequests)
	}
	if isWrite(n.Op) || reads && n.Op == OpGet {
		return nil
	}
	if _, ok := rs[i].ActionByName(string(n.Op)); !ok {
		return fmt.Errorf("Plugin.Handler %q: the %s of %q names %q, which is neither a write operation nor an action of the resource", h, member, n.Resource, n.Op)
	}
	return nil
}

// handlerFault is why the handlers are refused, nil when none is: the one name space of the marks, so a Name that is empty, not allowed, the
// reserved (z0_, unless z0's own code registers it) or used twice, a member out of bounds, a Func-less handler with a member only the outbox reads, a Need that names no resource
// or no write operation, action or get, an Only entry (so a Confirms) of a Private resource.
func (c config) handlerFault(rs []model.Resource) error {
	seen := map[string]bool{}
	var errs []error
	for _, h := range c.marks {
		for _, n := range h.Only {
			errs = append(errs, namedWrite(rs, h.Name, "Only", n, false))
			if slices.ContainsFunc(rs, func(r model.Resource) bool { return r.Name == n.Resource && r.Private }) { // and so a Confirms, which is in Only
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only %s of %q: the resource is Private, so no request writes it and its parents' cascade judges its delete by the rows alone: no handler claims it", h.Name, n.Op, n.Resource))
			}
		}
		for _, n := range h.Confirms { // an action (Only's entry is checked above to name one), never a write operation, and an entry of this handler's own Only
			switch {
			case isWrite(n.Op):
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Confirms of %q names the write operation %q: name an action", h.Name, n.Resource, n.Op))
			case !slices.Contains(h.Only, n):
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Confirms %q of %q is not in its Only: a handler confirms only an action it owns", h.Name, n.Op, n.Resource))
			}
		}
	}
	errs = append(errs, c.coreOnlyFaults()...)
	claims := c.onlyClaims(rs)
	owner := map[Need]string{} // the owner of each Only entry; a PUT and a PATCH both modify the record, so update is keyed as patch: one claim
	for _, cl := range claims {
		if o, ok := owner[cl.Need]; ok && o != cl.owner {
			if o == model.CoreOwner { // core's entry is the resource's, not a handler's to take
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only %s of %q is core's: only the route of the activate of a key makes a key active, and no handler claims it", cl.owner, cl.Op, cl.Resource))
			} else {
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only %s of %q is %q's already: one entry has one owner", cl.owner, cl.Op, cl.Resource, o))
			}
		}
		owner[cl.Need] = cl.owner
	}
	for _, cl := range claims { // every action is a patch to the engine: the owner of {res, patch} would refuse any other owner of an action of res
		if o, ok := owner[Need{cl.Resource, OpPatch}]; ok && !isWrite(cl.Op) && o != cl.owner {
			if cl.owner == model.CoreOwner {
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only patch of %q covers every action of the resource, and its action %s is core's: only the route of the activate of a key makes a key active", o, cl.Resource, cl.Op))
			} else {
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only patch of %q covers every action of the resource, and its action %s is %q's", o, cl.Resource, cl.Op, cl.owner))
			}
		}
	}
	for _, r := range rs { // an Only action's effect is its handler's alone: no action of another handler, or of none, makes it
		draft := model.Resource{Name: r.Name, Only: map[string]string{}} // r's Only as the assembly will give it: the owner method reads it
		for k, o := range owner {
			if k.Resource == r.Name {
				draft.Only[string(k.Op)] = o
			}
		}
		for _, m := range r.Actions {
			o, ok := draft.ActionOwner(m.Name)
			if !ok {
				continue
			}
			for _, m2 := range r.Actions {
				o2, _ := draft.ActionOwner(m2.Name)
				switch {
				case m2.Name == m.Name || o2 == o || o2 == model.CoreOwner: // a pair with core's action is said once, from core's side
				case m.Field != "" && m2.Field == m.Field && (m.Any || m2.Any || m2.To == m.To):
					if o == model.CoreOwner {
						errs = append(errs, fmt.Errorf("resource %q: the action %s changes %s as the action %s does: only the route of the activate of a key makes a key active", r.Name, m2.Name, m.Field, m.Name))
					} else {
						errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only action %s of %q changes %s as the action %s, which is not its own, does: give both to one handler", o, m.Name, r.Name, m.Field, m2.Name))
					}
				case slices.ContainsFunc(m2.Input, func(f string) bool { return slices.Contains(m.Input, f) }):
					if o == model.CoreOwner {
						errs = append(errs, fmt.Errorf("resource %q: the action %s shares an Input with the action %s, which only the route of the activate of a key makes: give it other fields", r.Name, m2.Name, m.Name))
					} else {
						errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only action %s of %q shares an Input with the action %s, which is not its own: give both to one handler", o, m.Name, r.Name, m2.Name))
					}
				}
			}
			f, _ := r.Field(m.Field)
			if d, _ := model.DefaultValue(f).(string); m.Field != "" && !m.Any && m.To == d && owner[Need{r.Name, OpCreate}] != o {
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only action %s of %q leads %s to its Default %q, where a create starts: claim {%q, create} in Only too", o, m.Name, r.Name, m.Field, d, r.Name))
			}
		}
	}
	for i, h := range c.marks {
		switch {
		case h.Name == "":
			errs = append(errs, fmt.Errorf("Plugin.Name: the Name of plugin %d is required", i+1))
		case !handlerName.MatchString(h.Name):
			errs = append(errs, fmt.Errorf("Plugin.Name: %q of plugin %d must match [a-z][a-z0-9_]* and have at most 40 characters", h.Name, i+1))
		case h.Name == "application":
			errs = append(errs, errors.New("Plugin.Name: application is reserved for writes by the application"))
		case reservedName.MatchString(h.Name) && !h.ours: // z0_flow, the engine's, is made by newConfig
			errs = append(errs, fmt.Errorf("Plugin.Name: %q begins with z0_, which only core registers: take another", h.Name))
		case h.Name == "z0": // the name of core itself: a plugin may not be it
			errs = append(errs, fmt.Errorf("Plugin.Name: %q is core's: take another", h.Name))
		case seen[h.Name]:
			errs = append(errs, fmt.Errorf("Plugin.Name: %q is given to two plugins", h.Name))
		case h.Func == nil && (len(h.Resources) > 0 || h.Match != nil || h.Runners != 0 || h.Lease != 0 || h.Attempts != 0):
			errs = append(errs, fmt.Errorf("Plugin.Handler: handler %q has no Func, so no outbox to give it Resources, Match, Runners, Lease or Attempts", h.Name))
		case h.Runners < 0 || h.Runners > maxRunners:
			errs = append(errs, fmt.Errorf("Plugin.Handler: the Runners %d of handler %q must be from 0 (one) to %d", h.Runners, h.Name, maxRunners))
		case h.Lease != 0 && (h.Lease < minLease || h.Lease > maxLease):
			errs = append(errs, fmt.Errorf("Plugin.Handler: the Lease %s of handler %q must be 0 (60 seconds) or from %s to %s", h.Lease, h.Name, minLease, maxLease))
		case h.Attempts < 0 || h.Attempts > maxAttempts:
			errs = append(errs, fmt.Errorf("Plugin.Handler: Attempts %d of handler %q must be 1 to %d (0 means %d)", h.Attempts, h.Name, maxAttempts, outbox.MaxAttempts))
		}
		seen[h.Name] = true
		for _, n := range h.Needs {
			errs = append(errs, namedWrite(rs, h.Name, "Need", n, true))
		}
	}
	return errors.Join(errs...)
}

// coreOnlyFaults are the Only entries of a handler on a resource of core's: core's own writes of it are no handler's, so no claim is
// admitted (the OnlyEffect law holds as it is).
func (c config) coreOnlyFaults() (errs []error) {
	for _, h := range c.marks {
		for _, n := range h.Only {
			if isCoreSchema(n.Resource) {
				errs = append(errs, fmt.Errorf("Plugin.Handler %q: the Only %s of %q: the resource %q is core's: no handler claims its actions", h.Name, n.Op, n.Resource, n.Resource))
			}
		}
	}
	return errs
}

// onlyClaim is one Only entry and its owner: a handler's Name, or model.CoreOwner.
type onlyClaim struct {
	owner string
	Need
}

// onlyClaims are the Only entries of the app, the one list handlerFault checks and the assembly gives the engine: core owns the activate
// of every Digest resource (only the write its route makes gives a key its value), then each handler's entries.
// A PUT and a PATCH both modify the record: an update entry is a patch entry here, so the one claim is one entry.
func (c config) onlyClaims(rs []model.Resource) []onlyClaim {
	var out []onlyClaim
	for _, r := range rs {
		if _, digest := r.DigestField(); digest {
			out = append(out, onlyClaim{model.CoreOwner, Need{r.Name, Op(model.ActionActivate)}})
		}
	}
	for _, h := range c.marks {
		for _, n := range h.Only {
			if n.Op == OpUpdate {
				n.Op = OpPatch
			}
			out = append(out, onlyClaim{h.Name, n})
		}
	}
	return out
}

// outboxHandlers are the handlers as the outbox knows them: the resource names of each (every resource when empty).
func (c config) outboxHandlers() []model.OutboxHandler {
	hs := make([]model.OutboxHandler, len(c.handlers))
	for i, h := range c.handlers {
		hs[i] = model.OutboxHandler{Name: h.Name, Resources: h.Resources, Match: h.Match, Engine: h.mark != nil && h.mark.ours}
	}
	return hs
}
