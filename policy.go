// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// A Rule decides what an actor may do with a resource. A schema type declares one with func (T) Policy() z0.Rule. The rule is
// asked in the transaction of the request, for a get, a list, every write and each control of a hypermedia document (read-only, with New equal to Old for an update and a patch, nil for a create); it reads through the [Reader] and answers with a
// [Decision]. It must be a pure function of its arguments and its reads: a serialization failure runs the transaction again,
// and the rule with it. An error the rule returns refuses the request (403, logged, never shown to the client; [InsufficientScope] is the one error whose scopes are shown, see docs/auth.md); an error of
// the Reader is the database's and is not a refusal.
//
// The rule runs inside the transaction and the [Reader] takes no context: a rule that blocks (a network call, a lock) holds
// the transaction, and the timeout of the request does not reach it, so a rule waits on nothing but the Reader. A rule that
// panics is recovered and refuses the request as an error of the rule does; the panic is logged at error level with the
// resource and never shown.
//
// A get of a deleted record asks the rule twice: first as for a live one, then with IncludeDeleted set; a refusal of the
// second is a 404.
//
// Once any resource declares a policy, a resource with none refuses everything.
type Rule = model.Rule

// Request is what a [Rule] is asked: Actor is the id given to [WithActor] ("" when anonymous), Op what is done to Resource,
// and IncludeDeleted is set for a get or a list that asks for deleted records too. A write to an id has Old, the record as
// stored (a restore: deleted or not), and New, the record it leaves (nil for a delete and a restore); a create has only New;
// a get and a list have neither. Writers is the stored set of the [Author]s of the record of Old, or of a part of it (an edge
// with Part: a line of an order), in the order of their first write; it is there for a resource whose schema has a method
// Writers() bool that returns true, and is nil for a create, a get, a list and any other resource. The maps are copies, with the values of a record as a client sees them: an Int is a
// json.Number, a Time a string. The rule is not asked about an id that has no record. Internal is true only for a request made through the api a [Handler] is given (a /batch or an MCP call made through it too), the
// engine's own bookkeeping, and Handler is then that handler's Name: a Rule of a resource a module keeps for itself may allow it (Experimental). A write to an id that the rule refuses,
// and whose record the actor cannot get, answers 404, as an absent id does.
type Request = model.Request

// Author is one writer of a record, as [Request.Writers] lists them: Actor is who the write was made for (what created_by holds), and
// Via the agent that made it for them, "" when Actor made it themselves. A person and an agent acting for that person are two writers.
type Author = model.Author

// Op is what a request does to a resource.
type Op = model.Op

// The operations a [Rule] is asked about.
const (
	OpGet     = model.OpGet
	OpList    = model.OpList
	OpCreate  = model.OpCreate
	OpUpdate  = model.OpUpdate
	OpPatch   = model.OpPatch
	OpDelete  = model.OpDelete
	OpRestore = model.OpRestore
)

// Decision is a rule's answer: [Allow] with a scope, or [Deny]. The zero Decision denies.
type Decision = model.Decision

// Allow allows what satisfies every filter (they are ANDed; none allows every record). For a get, a list and a delete the
// scope says which records the actor can see or change; for a create, an update and a patch the new record must satisfy it.
func Allow(filters ...Filter) Decision { return model.Allow(filters...) }

// Deny refuses the request.
func Deny() Decision { return model.Deny() }

// Refuse is [Deny] with the reason of a decision table (Experimental): the 403, over REST, /batch and /mcp, has the members code,
// decision (the name of the table) and row (the key of the row that refused, or "default"), and one line of the log names them,
// with version_id, the version of the table that refused (empty: none), which the client never sees.
// code is "forbidden" or "undetermined" (the table could not be computed); any other is answered as "forbidden". The client sees
// decision and row as they are: they are names of the app, never a value of a record or of an input. A write to a record the actor
// cannot get still answers 404, a visitor 401, and [Allowed] says only no.
func Refuse(decision, row, code, versionID string) Decision {
	return model.Refuse(decision, row, code, versionID)
}

// Explain is d, saying why core refuses a record the scope of d leaves out (Experimental): the record of a create, the record a write
// leaves, and the record of a restore, none of which a rule can test itself. why is asked only then, with the rule asked again for it:
// holds says whether that record meets a filter, and why answers the [Refuse] of the 403. A record the actor cannot get still answers 404.
func Explain(d Decision, why func(holds func(Filter) (bool, error)) (Decision, error)) Decision {
	return model.Explain(d, why)
}

// Filter is a condition of a scope, made by [Eq], [In], [Lt], [Lte], [Gt], [Gte], [Any] or [All].
type Filter = model.Cond

// Eq is the filter field = v.
func Eq(field string, v any) Filter { return model.CondEq(field, v) }

// In is the filter that field (id, a Ref or an Enum) is one of vs (1 to 200 values).
func In(field string, vs ...any) Filter { return model.CondIn(field, vs...) }

// Lt is the filter field < v; Lte, Gt and Gte are field <= v, > v and >= v. The field must have an order: an Int, a Time (also
// created_at and updated_at), a Date or a Decimal; a scope that asks it of another type is an error, and refuses the request.
// A record that has no value for the field is outside the scope. On a list, a range on a field without an index scans.
func Lt(field string, v any) Filter { return model.CondCmp(field, model.Lt, v) }

// Lte is the filter field <= v; see [Lt].
func Lte(field string, v any) Filter { return model.CondCmp(field, model.Lte, v) }

// Gt is the filter field > v; see [Lt].
func Gt(field string, v any) Filter { return model.CondCmp(field, model.Gt, v) }

// Gte is the filter field >= v; see [Lt].
func Gte(field string, v any) Filter { return model.CondCmp(field, model.Gte, v) }

// Any is the filter that at least one of fs holds (an OR); with none it holds for no record. It nests with [All]:
// the tree of a scope has at most 4 levels, 327 conditions and 16 aggregates and lists that name the record judged (one read in several
// places is counted once; docs/policy.md, "The ceiling of the core"), and a rule that returns a larger one is refused (403, logged once). There is no Not: a scope says what is allowed, never what is not.
func Any(fs ...Filter) Filter { return model.CondAny(fs...) }

// All is the filter that every one of fs holds (an AND); with none it holds for every record. It is the AND inside an [Any]: a
// scope's own filters are already ANDed.
func All(fs ...Filter) Filter { return model.CondAll(fs...) }

// Unless is the filter of the records that satisfy allow and are definitely not denied by deny: "the orders I may see, unless I
// created them" is Unless(allow, Eq("created_by", me)). A record whose deny field is empty (NULL) is denied, so a deny can never
// let a record through for want of a value. The deny side may hold [Any], [All] and conditions on the fields, never another Unless; the allow side is any filter. Both sides count in the bounds of the tree. It may stand wherever a filter may.
func Unless(allow, deny Filter) Filter { return model.CondUnless(allow, deny) }

// Reader reads, in the transaction of the request, the live records of any resource as they are: no policy applies to it, so a
// rule can read memberships and grants as resources of their own. List returns up to limit (1 to 200) records that satisfy every
// filter, oldest first.
type Reader = model.Reader

// A Hook completes or refuses the record of a create, an update and a patch. A schema type declares one with func (T) Hook()
// z0.Hook. It runs in the transaction of the write, after the record is stamped (a create) or merged (an update, a patch) and
// before the rule is asked about it, so the rule and the scope see the record the hook leaves.
//
// req holds the Resource, the Actor, the Op and Old, the record as stored (nil for a create); its New is nil, since rec is the new
// record: a copy of it, with its system fields, in the Record form of a [Request]. The hook changes rec, and the engine takes it
// back when the hook returns nil; the hook changes nothing else but through its [Writer]. It may read: [ReaderFrom] gives it the [Reader] a Rule gets, in the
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
// retried.
func ReaderFrom(ctx context.Context) Reader { return model.ReaderFrom(ctx) }

// Writer is what a [Hook] of a create, an update or a patch writes other records through, as the actor of its own write:
// [Writer.Create], Update, Patch, Delete and Restore take the resource by name, as the [Reader] does. A call checks what it can at
// once (the resource, the body, the caps) and queues the write; the queue runs, in order, after the write of the hook is stored and
// in its transaction, each through the operation a client's write goes through, with its own Hook, [Rule] (which sees the outer write
// as [Request].Outer), scopes, moves, outbox message and writers. The first fault of any of them fails the whole write, whatever the
// hook did with the error, and nothing is committed.
type Writer = model.Writer

// WriterFrom returns the [Writer] of the hook whose context ctx is. It is valid only inside the hook call of a create, an update or a
// patch: the Writer of the hook of a delete or a restore, of a Rule, of any other context and one kept after the hook returned answers
// [ErrNoWriter] on every call.
func WriterFrom(ctx context.Context) Writer { return model.WriterFrom(ctx) }

// ErrNoWriter is what a [Writer] answers outside the hook call it is valid in.
var ErrNoWriter = model.ErrNoWriter

// ErrStale is what a Hook returns, wrapped with its own text or not, when a request names the version of another record (an approval of
// a record_version) and that record is at another: the answer is 409 stale_record with the text of the error. Experimental.
var ErrStale = model.ErrStale

// ErrAsRule is what a Hook of a create returns, wrapped or not, to refuse as the rule does: the rule is asked about the record as the
// hook got it and its refusal is the answer; where it would allow, a plain 403. A Hook that reads other records asks [Allowed] about
// the create first and returns it for an [ErrForbidden], so that a caller with no right learns nothing from what it reads. On any other
// operation it is a refusal of the hook like any error. Experimental.
var ErrAsRule = model.ErrAsRule

// InsufficientScope is the error a [Rule] or a [Hook] returns when the token lacks the scopes named: with WithAuth, the client can then ask
// the authorization server for them (the step-up of the MCP authorization). It refuses like [Deny] everywhere: nothing is
// written and nothing changes. Only the answer differs, and only for a record the actor can get, for a create, a get and a list:
// 403 with the code insufficient_scope, a scope member (the scopes, separated by spaces) and the header WWW-Authenticate: Bearer
// error="insufficient_scope", scope="...", resource_metadata="..." (the body only without WithAuth). Name every scope the
// operation needs: one challenge carries them all. The rule may wrap the error with %w. A hook that returns it (wrapped or not) refuses
// its write the same way, with the same visibility; the hook still runs before the rule, and its other errors stay the 422 hook_refused.
//
// A write to a record the actor cannot get answers 404 as an absent id does, whatever the rule said, so a token that lacks the read
// scope too sees the reason only on a create. A get or a list that asks for scopes answers the same 403 for every id, absent ones
// included. An item of a batch refused for scopes rolls the batch back, and the batch answers that item's 403 with its challenge.
// A target of an expand whose rule asks for scopes is left out, with no header.
//
// A scope named twice counts once (the first stays, in your order); more than 32 scopes is not a scope refusal. With no scope, with offline_access or openid (neither is a requirement of a resource), or a scope that is empty or holds a space, a quote, a backslash, a control character or a non-ASCII byte, it
// refuses as an error of the rule does (403 forbidden, logged): the challenge is never invalid. A rule must deny when there is no
// [Principal] ([PrincipalFrom] says so; the mcp command on stdio has none): it never allows because it found no scope to check.
func InsufficientScope(scopes ...string) error {
	return &model.ScopeError{Scopes: slices.Clone(scopes)}
}

// Scopes lists the scope names the schemas derive, in the order of the schemas: for each resource "<plural>:read", ":create",
// ":update", ":delete", ":restore" and ":<name>" of every move it declares. They are the only names the scope check ([Principal].CheckScopes) checks, and a
// module that mints tokens (a login, a key) takes its allowed scopes from this list instead of typing them twice. It errors as [New]
// does for a schema that is refused (Experimental).
func Scopes(schemas []Interface) ([]string, error) {
	rs, err := resources(schemas)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rs {
		out = append(out, r.ScopeNames()...)
	}
	return out, nil
}

// HoldsScope says the scopes held give want: want itself or, when want is "<plural>:read", any other scope of that resource but its
// create (a create reads only the records its actor created). It is the check of ONE token against ONE required scope, as z0 does
// for a token with CheckScopes. It does not compare two sets of scopes (a key with its minter): the implied read would let a key
// read what its minter cannot (Experimental).
func HoldsScope(held []string, want string) bool { return model.HoldsScope(held, want) }
