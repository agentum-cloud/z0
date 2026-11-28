// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "github.com/agentum-cloud/z0/internal/model"

// A Rule decides what an actor may do with a resource. A schema type declares one with func (T) Policy() z0.Rule. The rule is
// asked in the transaction of the request, for a get, a list and every write; it reads through the [Reader] and answers with a
// [Decision]. It must be a pure function of its arguments and its reads: a serialization failure runs the transaction again,
// and the rule with it. An error the rule returns refuses the request (403, logged, never shown to the client); an error of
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
// a get and a list have neither. The maps are copies, with the values of a record as a client sees them: an Int is a
// json.Number, a Time a string. The rule is not asked about an id that has no record. A write to an id that the rule refuses,
// and whose record the actor cannot get, answers 404, as an absent id does.
type Request = model.Request

// Op is what a request does to a resource.
type Op = model.Action

// The operations a [Rule] is asked about.
const (
	OpGet     = model.ActionGet
	OpList    = model.ActionList
	OpCreate  = model.ActionCreate
	OpReplace = model.ActionReplace
	OpPatch   = model.ActionPatch
	OpDelete  = model.ActionDelete
	OpRestore = model.ActionRestore
)

// Decision is a rule's answer: [Allow] with a scope, or [Deny]. The zero Decision denies.
type Decision = model.Decision

// Allow allows what satisfies every filter (they are ANDed; none allows every record). For a get, a list and a delete the
// scope says which records the actor can see or change; for a create, a replace and a patch the new record must satisfy it.
func Allow(filters ...Filter) Decision { return model.Allow(filters...) }

// Deny refuses the request.
func Deny() Decision { return model.Deny() }

// Filter is a condition of a scope, made by [Eq], [In], [Lt], [Lte], [Gt] or [Gte].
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

// Reader reads, in the transaction of the request, the live records of any resource as they are: no policy applies to it, so a
// rule can read memberships and grants as resources of their own. List returns up to limit (1 to 200) records that satisfy every
// filter, oldest first.
type Reader = model.Reader
