// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// Request is what a permission table is asked: Actor is the id given to [WithActor] ("" when anonymous), Op what is done to Resource,
// and IncludeDeleted is set for a get or a list that asks for deleted records too. A write to an id has Old, the record as
// stored (a restore: deleted or not), and New, the record it leaves (nil for a delete and a restore); a create has only New;
// a get and a list have neither. Writers is the stored set of the [Author]s of the record of Old, or of a part of it (an edge
// with Part: a line of an order), in the order of their first write; it is there for a resource whose schema has a method
// Writers() bool that returns true, and is nil for a create, a get, a list and any other resource. The maps are copies, with the values of a record as a client sees them: an Int is a
// json.Number, a Time a string. The table is not asked about an id that has no record. Internal is true only for a request made through the api a [Handler] is given (a /batch or an MCP call made through it too), the
// engine's own bookkeeping, and Handler is then that handler's Name: a row of the table of a resource a module keeps for itself may allow it. A write to an id that the table refuses,
// and whose record the actor cannot get, answers 404, as an absent id does.
type Request = model.Request

// Author is one writer of a record, as [Request.Writers] lists them: Actor is who the write was made for (what created_by holds), and
// Via the agent that made it for them, "" when Actor made it themselves. A person and an agent acting for that person are two writers.
type Author = model.Author

// Op is what a request does to a resource.
type Op = model.Op

// The operations a permission table is asked about.
const (
	OpGet     = model.OpGet
	OpList    = model.OpList
	OpCreate  = model.OpCreate
	OpUpdate  = model.OpUpdate
	OpPatch   = model.OpPatch
	OpDelete  = model.OpDelete
	OpRestore = model.OpRestore
	OpErase   = model.OpErase
)

// Filter is a condition of the read of a [Reader], made by [NotNull], [Eq], [Gt], [Gte], [Any] or [All].
type Filter = model.Cond

// NotNull selects records that have a value for field.
func NotNull(field string) Filter { return model.CondExpr(field, nil, model.NotNull) }

// Eq is the filter field = v.
func Eq(field string, v any) Filter { return model.CondEq(field, v) }

// Gt is the filter field > v; Gte is field >= v. The field must have an order: an Int, a Time (also created_at and updated_at), a Date
// or a Decimal; a scope that asks it of another type is an error. A record that has no value for the field is outside the scope. On a
// list, a range on a field without an index scans.
func Gt(field string, v any) Filter { return model.CondCmp(field, model.Gt, v) }

// Gte is the filter field >= v; see [Gt].
func Gte(field string, v any) Filter { return model.CondCmp(field, model.Gte, v) }

// Any is the filter that at least one of fs holds (an OR); with none it holds for no record. It nests with [All]:
// the tree of a scope has at most 4 levels, 327 conditions and 16 aggregates and lists that name the record judged (one read in several
// places is counted once; docs/policy-reference.md, "The ceiling of the core"), and a read with a larger one is refused. There is no Not.
func Any(fs ...Filter) Filter { return model.CondAny(fs...) }

// All is the filter that every one of fs holds (an AND); with none it holds for every record. It is the AND inside an [Any]: a
// scope's own filters are already ANDed.
func All(fs ...Filter) Filter { return model.CondAll(fs...) }

// Reader reads, in the transaction of the request, the live records of any resource as they are: no policy applies to it, so a
// rule can read memberships and grants as resources of their own. List returns up to limit (1 to 200) records that satisfy every
// filter, oldest first.
// Count and Sum cover all live matches, even those hidden from the actor.
// Sum returns the exact text of a non-secret number at its field's scale.
type Reader = model.CodeReader

// A Hook completes or refuses the record of a create, an update and a patch. A schema type declares one with func (T) Hook()
// z0.Hook. It runs in the transaction of the write, after the record is stamped (a create) or merged (an update, a patch) and
// before the rule is asked about it, so the rule and the scope see the record the hook leaves.
//
// req holds the Resource, the Actor, the Op and Old, the record as stored (nil for a create); its New is nil, since rec is the new
// record: a copy of it, with its system fields, in the Record form of a [Request]. The hook changes rec, and the engine takes it
// back when the hook returns nil; the hook changes nothing else but through its [Writer]. It may read: [ReaderFrom] gives it the [Reader] of the write, in the
// transaction of the write. It is not a pure function of its arguments: a serialization failure runs the transaction again, and the hook
// with it, so its only effects are the writes it asks of [WriterFrom], which run after its write is stored. The engine undoes a change of id, version and the other system fields,
// removes the members the hook set to nil and holds the record to the declared fields again, as a client's record is.
//
// An error the hook returns refuses the write with a 422 (code hook_refused) and its text, which is sent to the client: keep
// the data of records out of it. [InsufficientScope] is the exception: it refuses as it does for a rule (403 insufficient_scope). A refusal of a record the actor cannot get is a 404, as any refusal is, and the text is
// then not sent. A hook that panics refuses as an error does, with the text "the hook failed"; the panic is logged at error
// level. A delete and a restore run the hook to refuse only; an idempotent replay runs none.
//
// A field the hook fills must be optional, have a default or be [FieldBuilder.HookSet]: the body of a create or an update is checked before the engine.
type Hook = model.Hook

// ReaderFrom returns the [Reader] of the hook whose context ctx is: the live records of any resource, raw (no policy applies),
// in the transaction of the write, so a record the write or an earlier item of a /batch changed is read as changed. It is valid
// only inside the hook call: a Reader the hook keeps answers an error once the hook has returned, and the Reader of any other
// context answers an error. An error of the Reader is the database's: return it as it is, so that a serialization failure is
// retried. A Secret field holds its value only for the code that owns the resource: the Hook of a resource the same plugin declares
// (Plugin.Schemas), the Match of that plugin's handler, and for a resource of the app's own the Hook of another of the app's; for any other
// the field is left out, as a get leaves it out. The request a Hook is given holds the Secrets of its own record, and of the writes it is made
// for ([Request].Outer) only as the same rule allows.
func ReaderFrom(ctx context.Context) Reader { return model.CodeReaderFrom(ctx) }

// NowFrom is the database's clock in the transaction of the write whose hook ctx is the context of: now(), the instant that transaction
// began (a retry's own). An end a hook stamps that the database compares with now() is stamped on this clock, so a skew of the host's
// clock moves no end. Outside a hook call it answers an error, never the host's clock. An error of the database is the database's:
// return it as it is, as an error of [ReaderFrom].
func NowFrom(ctx context.Context) (time.Time, error) { return model.NowFrom(ctx) }

// Writer is what a [Hook] of a create, an update, a patch or a delete writes other records through, as the actor of its own write:
// [Writer.Create], Update, Patch, Delete and Restore take the resource by name, as the [Reader] does. A call checks what it can at
// once (the resource, the body, the caps) and queues the write; the queue runs, in order, after the write of the hook is stored and
// in its transaction, each through the operation a client's write goes through, with its own Hook, table (which sees the outer write
// as [Request].Outer: no row can tell that the write was asked for by another, so the actor of the outer write needs a row that
// lets them make each inner one), scopes, actions, outbox message and writers. The first fault of any of them fails the whole write,
// whatever the hook did with the error, and nothing is committed.
type Writer = model.Writer

// WriterFrom returns the [Writer] of the hook whose context ctx is. It is valid only inside the hook call of a create, an update, a
// patch or a delete: the Writer of the hook of a restore, of a Rule, of any other context and one kept after the hook returned answers
// [ErrNoWriter] on every call.
func WriterFrom(ctx context.Context) Writer { return model.WriterFrom(ctx) }

// ErrNoWriter is what a [Writer] answers outside the hook call it is valid in.
var ErrNoWriter = model.ErrNoWriter

// ErrAsRule is what a Hook of a create, an update or a patch returns, wrapped or not, to refuse as the rule does: the rule is asked about the
// record as the hook got it and its refusal is the answer; where it would allow, a plain 403. A Hook that reads other records asks [Allowed]
// about the write first and returns it for an [ErrForbidden], so that a caller with no right learns nothing from what it reads; a Hook that
// refuses a write returns it, never nil, when a question it rebuilt says no (a field the question lacks could turn the no into a yes). On any
// other operation it is a refusal of the hook like any error.
var ErrAsRule = model.ErrAsRule

// ErrLastOwner is the error of a write that would leave the owner set in force (the newest the deploy declared, Z0_OWNER, as its keys
// resolved, the column z0_owner.ids) with no live member: a rule of the database raised the SQLSTATE Z0O01 in the write's statement, which
// runs after the rows allowed the write (a refusal of the rows, and the 404 of a record the actor cannot get, come first). The API answers 409
// last_owner. The identity module's trigger raises it for the disable, the delete and the erase of the last live person owner, whatever the
// route and the app's Hook.
var ErrLastOwner = model.ErrLastOwner

// InsufficientScope is the error a [Hook] returns when the token lacks the scopes named: with WithAuth, the client can then ask
// the authorization server for them (the step-up of the MCP authorization). It refuses like a deny row everywhere: nothing is
// written and nothing changes. Only the answer differs, and only for a record the actor can get, for a create, a get and a list:
// 403 with the code insufficient_scope, a scope member (the scopes, separated by spaces) and the header WWW-Authenticate: Bearer
// error="insufficient_scope", scope="...", resource_metadata="..." (the body only without WithAuth). Name every scope the
// operation needs: one challenge carries them all. The rule may wrap the error with %w. A hook that returns it (wrapped or not) refuses
// its write the same way, with the same visibility; the hook still runs before the rule, and its other errors stay the 422 hook_refused.
//
// A write to a record the actor cannot get answers 404 as an absent id does, whatever the rule said, so a token that lacks the scopes
// a rule asks of a get too sees the reason only on a create (the automatic check of the token never hides a record: the read of a write is
// covered by the scope of the write). A get or a list that asks for scopes answers the same 403 for every id, absent ones
// included. An item of a batch refused for scopes rolls the batch back, and the batch answers that item's 403 with its challenge.
// A target of an expand whose rule asks for scopes is left out, with no header.
//
// A scope named twice counts once (the first stays, in your order); more than 32 scopes is not a scope refusal. With no scope, with offline_access or openid (neither is a requirement of a resource), or a scope that is empty or holds a space, a quote, a backslash, a control character or a non-ASCII byte, it
// refuses as an error of the rule does (403 forbidden, logged): the challenge is never invalid. A rule must deny when there is no
// [Principal] ([PrincipalFrom] says so; the mcp command on stdio has none): it never allows because it found no scope to check.
func InsufficientScope(scopes ...string) error {
	return &model.ScopeError{Scopes: slices.Clone(scopes)}
}

// ValidScope says s is a scope-token of RFC 6749 section 3.3: 1 to 255 bytes of printable ASCII with no space, quote or backslash. It is
// the one check of z0 for a scope name (a schema's Scopes, WithResourceScopes, InsufficientScope, a module's own list), and a module that
// takes scopes from its caller calls it instead of writing the rule again.
func ValidScope(s string) bool { return model.ValidScope(s) }

// ScopeListPattern is the Pattern of a String field that holds scopes separated by single spaces, made from the same characters as
// [ValidScope] (a member of the list may be longer than 255 bytes there: bound the field with MaxLen).
const ScopeListPattern = model.ScopeChars + `+(?: ` + model.ScopeChars + `+)*`

// StepUp is the error a [Hook] returns when the request needs a login at most maxAge seconds old (negative: any age): the answer is the
// 401 insufficient_user_authentication of RFC 9470 with max_age, and the client signs in again and repeats the request. It refuses
// like a deny row everywhere (nothing is written), but the rows come first: a record the actor cannot get stays 404, a request a row
// refuses is 403, and only a request the rows allow is answered with the 401 (the order is 404, 403, 401). Freshness is the Hook's to
// read, from [PrincipalFrom].
func StepUp(maxAge int) error { return &model.StepUpError{MaxAge: maxAge} }

// Scopes lists the scope names the schemas derive, in the order of the schemas: for each resource the Scope column of its Operations (one
// name for each operation), then the names its schema declares with a Scopes() method that no operation names (never openid, profile, email or offline_access: they are an identity provider's own and the start refuses them).
// They are the only names the scope check ([Principal].CheckScopes) checks, and a
// module that mints tokens (a login, a key) takes its allowed scopes from this list instead of typing them twice. The list holds core's own
// resources' too, the four names of outbox_message (outbox_messages:read, :list, :retry, :discard) among them, as every served app has them. It errors as [New]
// does for a schema that is refused. The options are those of the app, [WithPlugin] chiefly: they add the scope of each route
// behind the token that overrides no action, "routes:<ID>", after the resources' names.
func Scopes(schemas []Interface, opts ...Option) ([]string, error) {
	c := newConfig(opts) // as the app has it: core's handler of the flow engine is there, so core's outbox_message is a resource, and its four scopes are listed
	rs, err := c.resources(schemas)
	if err != nil {
		return nil, err
	}
	var out []string
	hooked := c.judged(rs) // Include the same read operations as the running app and its catalogue.
	if err := c.validateScopeDescriptions(hooked); err != nil {
		return nil, wrongSetup(err)
	}
	for _, r := range hooked {
		out = append(out, r.ScopeNames()...)
	}
	return append(out, scopesOf(c.routeOperations(hooked))...), nil
}
