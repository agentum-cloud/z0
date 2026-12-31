// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Op is what a request does to a resource: the operation a Rule is asked about.
type Op string

const (
	OpGet     Op = "get"
	OpList    Op = "list"
	OpCreate  Op = "create"
	OpUpdate  Op = "update"
	OpPatch   Op = "patch"
	OpDelete  Op = "delete"
	OpRestore Op = "restore"
	// OpErase removes a deleted record for good: a Rule gets the stored record as Old and no New, as for a delete; no Hook is asked.
	OpErase Op = "erase"
)

// Ops lists every Op: a move may not take any of these names (ReservedActions), and TestEveryOpIsReservedForMoves fails when
// a constant above is added and not listed here.
var Ops = []Op{OpGet, OpList, OpCreate, OpUpdate, OpPatch, OpDelete, OpRestore, OpErase}

// Request is what a Rule is asked: who (Actor is "" when anonymous), what and on which resource. IncludeDeleted is set for
// a get or a list that asks for deleted records too. A write has the record before it (Old, as stored; nil for a create) and
// after it (New). A Rule gets no New for a delete and a restore, while the Match of a Handler gets the restored record as New on a
// restore (nil for a delete only); both are nil for a get and a list. Values are in the Record form. At is the
// time of the request, set once by the handler: the rules and hooks of one request, and of the probe that draws a document, see
// one instant. Writers is the stored set of the actors that wrote the record of Old, or a part of it (an edge with Part), for a resource
// that keeps one (a method Writers() bool that returns true); nil for a create, a get, a list and a resource that keeps none.
// Action is the name of the declared action the write is ("" for none): the one a route names, or else the edge the final Old and New
// make, whichever route the write came by. ID is the id of the request, set once by the caller of the engine ("" when none is set).
// Outer is nil for a client's write; for a write a Hook made through its Writer it is the request of the write that hook belongs to,
// as its Rule saw it (its own Outer goes up the chain), so a Rule can allow a write only through another one.
type Request struct {
	Resource, Actor string
	// RequireFields on a get question (Allowed or AllowedIn) requires a stored
	// record and a read mask that shows every named field.
	RequireFields []string
	// Anonymous is true for a visitor: a request with no Authorization header, let in by WithAnonymous and by the resource's Public.
	// Actor is "" then, and there is no Principal.
	Anonymous      bool
	Op             Op
	Action         string
	ID             string
	IncludeDeleted bool
	Old, New       map[string]any
	At             time.Time
	Writers        []Author
	Outer          *Request
	// Via is the agent behind the write (Actor.Via), "" when none.
	Via string
	// Kind is the kind of the principal that makes the request (Actor.Kind): unknown when there is none.
	Kind Kind
	// Handler is the Name of the handler that makes the request: for a call made through the api handed to a handler (z0.Handler; a /batch or
	// an MCP call made through that api too), the engine's own bookkeeping, and for a write a handler makes as itself (z0.Do with z0.AsHandler
	// of the handle z0.WithPlugin returned). It is "" for a request that reaches the app from the network, for a hook's Writer (its Outer
	// carries it) and for Allowed, and nothing a caller supplies sets it.
	Handler string
	// Approval is the id of the approval_request the request cites (the header Approval-Request): "" for none, and for every write a Hook makes
	// (only the outer request binds it), so a citation never widens what a Hook's inner write may do.
	// Law: ApprovalRequest.never_widens
	Approval    string
	approvalRec string          // the record Approval was verified for ("" for none): see Citation.Bind and Request.OfRecord
	step        bool            // set by MarkStep, read by IsStep
	plainOf     string          // set by PlainAsk, read by PlainOf
	named       map[string]bool // set by Named, read by NamedOf
}

// Named is req with the provenance of its write: each field the caller's mask hides on the stored record, true when the write changes it by
// provenance (the client's body names it, or its Hook changed it). Resource.Edits counts such a field changed by that alone, never by comparing
// its new value with the stored one, which the caller cannot read; nil: every field by its value. The engine sets it for a client's write.
// Law: MaskWrite.declassify_any_order
func Named(req Request, named map[string]bool) Request {
	req.named = named
	return req
}

// NamedOf is the provenance Named set on req, nil for none.
func NamedOf(req Request) map[string]bool { return req.named }

// PlainAsk is req as the plain ask of its action: the edits the write makes besides the action, asked as a patch with no action. PlainOf
// gives the action back, so the changed set a row that lists fields reads is Resource.Edits past that action's own field and Input.
func PlainAsk(req Request) Request {
	req.plainOf, req.Action = req.Action, ""
	return req
}

// PlainOf is the action req is the plain ask of (PlainAsk), "" for any other request.
func PlainOf(req Request) string { return req.plainOf }

// Cond is one condition of a scope, as a rule states it: a field and the value (or values) it must have, or a node of the
// tree (Any, All, Exists) with its own conditions. Its members are not exported, so it can be made only by the Cond functions;
// Resource.Scope turns it into a Where of the field's type.
type Cond struct {
	field string
	left  *Expr // of a CondExpr that tests no field
	op    Cmp
	vals  []any
	subs  []Cond // a node's conditions
	byID  bool   // [Where.ByID]
}

// CondEq is the condition field = v.
func CondEq(field string, v any) Cond { return Cond{field: field, op: Eq, vals: []any{v}} }

// CondIn is the condition that field is one of vs (one to MaxLimit values).
func CondIn(field string, vs ...any) Cond { return Cond{field: field, op: In, vals: slices.Clone(vs)} }

// CondCmp is the condition field op v, op being Gt, Gte, Lt or Lte; Scope refuses it on a field whose type has no order.
func CondCmp(field string, op Cmp, v any) Cond { return Cond{field: field, op: op, vals: []any{v}} }

// CondAny is the condition that at least one of cs holds: false for none.
func CondAny(cs ...Cond) Cond { return Cond{op: Any, subs: slices.Clone(cs)} }

// CondAll is the condition that every one of cs holds: true for none.
func CondAll(cs ...Cond) Cond { return Cond{op: All, subs: slices.Clone(cs)} }

// CondNot is the condition that c does not hold, as Kleene's logic says it: NULL stays NULL, so a row that waits on a NULL fact neither
// allows nor refuses. A constant c folds. Only the binder of a condition makes one: no rule written in Go has it.
func CondNot(c Cond) Cond {
	if t, ok := ConstOf(c); ok {
		return CondTri(TriTrue - t)
	}
	return Cond{op: Not, subs: []Cond{c}}
}

// CondNotIn is the condition that field is none of vs; with a NULL among them it is never TRUE.
func CondNotIn(field string, vs ...any) Cond {
	return Cond{field: field, op: NotIn, vals: slices.Clone(vs)}
}

// CondTri is the constant condition t: an All of none (TRUE), an Any of none (FALSE) or the Null node.
func CondTri(t Tri) Cond {
	switch t {
	case TriTrue:
		return CondAll()
	case TriFalse:
		return CondAny()
	}
	return Cond{op: Null}
}

func ConstOf(c Cond) (Tri, bool) {
	switch {
	case c.op == Null:
		return TriUnknown, true
	case c.op == All && len(c.subs) == 0:
		return TriTrue, true
	case c.op == Any && len(c.subs) == 0:
		return TriFalse, true
	}
	return TriUnknown, false
}

// Fold is the All or the Any (op) of cs with its constants simplified as Kleene's logic does: the same value on every record.
func Fold(op Cmp, cs ...Cond) Cond {
	unit, zero := TriTrue, TriFalse
	if op == Any {
		unit, zero = TriFalse, TriTrue
	}
	var out []Cond
	open := false // one of out is not a constant
	for _, c := range cs {
		t, ok := ConstOf(c)
		switch {
		case ok && t == zero:
			return CondTri(zero)
		case ok && t == unit:
			continue
		}
		out, open = append(out, c), open || !ok
	}
	if len(out) > 0 && !open { // NULLs only
		return CondTri(TriUnknown)
	}
	return Cond{op: op, subs: out}
}

// holdsUnless says c is an Unless or holds one.
func (c Cond) holdsUnless() bool {
	return c.op == Unless || slices.ContainsFunc(c.subs, Cond.holdsUnless)
}

// CondUnless is the condition that allow holds and deny is definitely false: a record whose deny field is empty (NULL) is denied.
// The deny side holds no Exists and no Unless; Scope refuses one.
func CondUnless(allow, deny Cond) Cond { return Cond{op: Unless, subs: []Cond{allow, deny}} }

// Verdict is a rule's answer: a scope or a denial. The zero Verdict is a denial, so a rule that returns it by mistake
// refuses. A rule makes one with Allow, Deny and Refuse; the engine reads and sets the fields (no public type names its fields).
type Verdict struct {
	Allowed bool
	Conds   []Cond // the scope of an allow
	Why     *Why   // of a Refuse
	Told    Explainer
	Mask    map[string]Cond // by field: the records the field is shown on (draft §6); a field not in it is shown wherever the scope is
	// Undecided is a denial because no row decided (or no table is in force), not because a row refused: the refusal it makes matches
	// [ErrUndetermined] as well as [ErrForbidden]. It does not show on the wire.
	Undecided bool
	NoTable   bool    // the denial is because no table is in force for the resource, and no other reason ([Refusal.NoTable])
	NoOwner   bool    // and no owner is declared ([Refusal.NoOwner])
	Writes    *Writes // the fields a patch may change, when the rule was asked for them
	// Hides is the fields the table that allowed a write leaves out of some allow read row ([Resource.Hides]), sorted, when HidesKnown: the
	// engine keeps them for the audit row of that write instead of reading the table again. A rule that is no table leaves both unset.
	Hides      []string
	HidesKnown bool
}

// Writes is what the one evaluation of a patch says of the fields it may change, as conditions on the record: Gives are the fields a patch
// body may name ([Field.Patchable]) that the patch's allow rows give on some records only (a field not in any is given on every record
// the scope allows), and Free holds
// where a true allow row of the patch and a true allow row of a get both list no fields. It is a hint for a form; the write is judged anew.
type Writes struct {
	Gives []Gives
	Free  Cond
}

// Gives is a group of fields given by the same allow rows: on the records that meet When.
type Gives struct {
	Fields []string
	When   Cond
}

// Names are the fields of names (the fields a patch body may name, in order) a patch of one record may change, as a form is offered them:
// nil when a true allow row of the patch and one of the get list no fields and no entry of mask hides a field of names on this record
// (no member: nothing limits a field and the member never claims a hidden one), else those a true allow row of the patch gives and the
// get's mask shows, the empty list when none. holds says whether the record meets a condition; an error of it is returned.
func (w *Writes) Names(names []string, mask map[string]Cond, holds func(Cond) (bool, error)) ([]string, error) {
	free, err := holds(w.Free)
	if err != nil {
		return nil, err
	}
	if free {
		hides := false
		for _, f := range names {
			if c, masked := mask[f]; masked {
				shown, err := holds(c)
				if err != nil {
					return nil, err
				}
				hides = hides || !shown
			}
		}
		if !hides {
			return nil, nil
		}
	}
	limited := map[string]bool{}
	for _, g := range w.Gives {
		given, err := holds(g.When)
		if err != nil {
			return nil, err
		}
		for _, f := range g.Fields {
			limited[f] = !given
		}
	}
	out := []string{}
	for _, f := range names {
		if limited[f] {
			continue
		}
		if c, masked := mask[f]; masked {
			shown, err := holds(c)
			if err != nil {
				return nil, err
			}
			if !shown {
				continue
			}
		}
		out = append(out, f)
	}
	return out, nil
}

type writesKey struct{}

// WithWritesAsked is ctx asking the rule for the writes of the patch it judges: only the probe of a control asks.
func WithWritesAsked(ctx context.Context) context.Context {
	return context.WithValue(ctx, writesKey{}, true)
}

// WritesAsked says ctx asks the rule for the writes of a patch.
func WritesAsked(ctx context.Context) bool {
	v, _ := ctx.Value(writesKey{}).(bool)
	return v
}

// Why is what a refusal of a decision table says of itself: the table, the row that refused and the code, which the client sees, and
// the version of the table, which only the log does. StepUp says the same table allows the request with a stronger login (the re-ask):
// the answer is the 401 challenge of RFC 9470 that asks for AcrValues ("" for none) and MaxAge (negative for none).
// Law: StepUp.challenge_iff_lift
type Why struct {
	Table, Row, Code, Version string
	RowTitle                  string // the title of the row, for a person; "" for none
	StepUp                    bool
	AcrValues                 string
	MaxAge                    int
	Undecided                 bool // no row decided: the table is silent on the request, or a row could not be computed (not on the wire)
	Nearable                  bool // the allow rows refused, none a deny row: Near may be asked for (not on the wire)
	Near                      *Near
}

// RowKeyForm is the form of the key of a row of a table, and RowDefault the row a refusal names when no row of the table refused (a row may be
// keyed so too: the wire cannot tell it from the default).
const (
	RowKeyForm = `^[a-z][a-z0-9_-]{0,63}$`
	RowDefault = "default"
)

// MaxRowTitle is the most characters the title of a row has.
const MaxRowTitle = 120

// RowName is how a row of a table is named: by its key, which a program reads, and by its title, "" for none, which a person reads.
type RowName struct{ Key, Title string }

// Near is the allow row a refusal came nearest to: its key and its title, the id of the version of the table, and the top-level conjuncts of its condition
// that were not true, in the table's order. It names where the request fell short and sends no value.
type Near struct {
	Row, RowTitle, Version string
	Failed                 []Failed
}

// Members is the near of an answer: the row, its version and the pointers into that version (no value).
func (n *Near) Members() map[string]any {
	failed := make([]string, len(n.Failed))
	for i, f := range n.Failed {
		failed[i] = f.Pointer
	}
	m := map[string]any{"row": n.Row, "failed": failed}
	if n.Version != "" { // (a table that is not saved has none)
		m["version_id"] = n.Version
	}
	if n.RowTitle != "" {
		m["row_title"] = n.RowTitle
	}
	return m
}

// Failed is one conjunct the caller may be told of that was not true: its JSON Pointer into the table of the version.
type Failed struct {
	Pointer string
}

// Explainer is asked when core refuses a record the scope of a decision leaves out: holds says whether that record meets a condition,
// and the answer is a Refuse.
type Explainer = func(holds func(Cond) (bool, error)) (Verdict, error)

// Allow is the decision to allow what satisfies every cond; none allows every record.
func Allow(conds ...Cond) Verdict { return Verdict{Allowed: true, Conds: slices.Clone(conds)} }

// Deny is the decision to refuse.
func Deny() Verdict { return Verdict{} }

// Refuse is a Deny that says why.
func Refuse(decision, row, code, version string) Verdict {
	return Verdict{Why: &Why{Table: decision, Row: row, Code: code, Version: version}}
}

// Reader reads the transaction of the request, as it is: no rule applies to it. Get returns a live record; List returns up
// to limit (1 to MaxLimit) live records of resource that satisfy every cond, oldest first. An error that is the
// database's is returned as it is, so that the Store can run the transaction again.
type Reader interface {
	Get(resource, id string) (map[string]any, bool, error)
	List(resource string, limit int, conds ...Cond) ([]map[string]any, error)
}

// EachPage reads every live record of resource that satisfies conds, a page of MaxLimit at a time, oldest first, and calls fn with the
// records of each page not seen before; fn says it is done by returning true, or refuses with an error, which EachPage returns with the
// database's own. The next page starts AT the last created_at (an id has no order), and the ids seen end the loop when a page brings none.
// ponytail: a whole page of records made in the same microsecond ends the paging; records saved one by one cannot do it.
func EachPage(r Reader, resource string, conds []Cond, fn func(fresh []map[string]any) (done bool, err error)) error {
	seen := map[string]bool{}
	cur := conds
	for {
		page, err := r.List(resource, MaxLimit, cur...)
		if err != nil {
			return err
		}
		var fresh []map[string]any
		for _, rec := range page {
			if id, _ := rec["id"].(string); !seen[id] {
				seen[id] = true
				fresh = append(fresh, rec)
			}
		}
		if done, err := fn(fresh); done || err != nil {
			return err
		}
		if len(page) < MaxLimit || len(fresh) == 0 {
			return nil
		}
		cur = append(slices.Clone(conds), CondCmp("created_at", Gte, page[len(page)-1]["created_at"]))
	}
}

// Closed is the rule of a resource nothing rules: it refuses every request. z0 gives it to every resource that has no Judge and no source.
func Closed(context.Context, Reader, Request) (Verdict, error) { return Deny(), nil }

// A JudgeFunc decides what an actor may do with a resource. It must be a pure function of its arguments and its reads:
// the transaction may run again, and so the rule.
type JudgeFunc func(ctx context.Context, r Reader, req Request) (Verdict, error)

// A WaitsFunc says of the request req, which the rule has just refused, whether it only waits for the approval of others: whether the same rule
// allows it, on the record rec that holds judges, to one run that cites a request everybody else approved, and whether saying so tells the caller nothing
// they could not know. row is the row the refusal names, "" when it was named for another question of the same write too. It grants nothing.
// Law: Controls.word_waits
type WaitsFunc func(ctx context.Context, r Reader, req Request, rec Record, row string, holds func(Cond) (bool, error)) (bool, error)

// A TellsFunc says what the facts told to the caller of req make of it on the record rec that holds judges: the row that refuses it, with no key when they allow it, and told
// false when they do not settle it. It is asked of the told facts alone and never of a refusal, so its answer, and that there is none, tells the caller nothing.
// Law: Controls.refused_tells_nothing_new
type TellsFunc func(ctx context.Context, r Reader, req Request, rec Record, holds func(Cond) (bool, error)) (row RowName, told bool, err error)

// A Hook completes or refuses the record of a create, an update and a patch, before the rule is asked about it: req has the
// Resource, the Actor, the Op and Old (the stored record; nil for a create), and rec is a copy of the new record, with its system
// fields, in the Record form. The hook changes rec (the engine takes it back when the hook returns nil); an error refuses the write.
// It reads through ReaderFrom(ctx) and has no side effect: the transaction may run again, and the hook with it.
type Hook func(ctx context.Context, req Request, rec map[string]any) error

// ErrForbidden matches the error of a request a policy refused; the error itself is a *Refusal.
var ErrForbidden = errors.New("z0: forbidden")

// ErrUndetermined matches the refusal of a request that no row of the table in force decided, or whose resource has no table in force;
// such a refusal matches [ErrForbidden] too. A refusal by a deny row matches only [ErrForbidden].
var ErrUndetermined = errors.New("z0: undetermined")

// Refusal is a refusal by policy. Cause is the error the rule returned or the fault of its answer, nil when it said no.
// Resource is the name of the resource whose rule refused.
type Refusal struct {
	Cause     error
	Resource  string
	Scopes    []string // the scopes a rule asked for with z0.InsufficientScope (valid ones only): the 403 is a step-up challenge
	Why       *Why     // of a denial made by z0.Refuse: the 403 shows it
	Undecided bool     // no row decided and none refused (no table in force): Why holds the same fact for a refusal of a table
	// NoTable says no table is in force for Resource, so every request to it is refused: the 403 of who is signed in says so. A table in force that
	// this release cannot read is none of it.
	NoTable bool
	// NoOwner says besides that no set of owners was ever declared, whom core's first tables let write a rule: the same 403 says who declares one.
	NoOwner bool
	// Top marks the refusal of a request's own top-level judgement, made by the engine alone: the rows of a request that has no Outer (a client's,
	// a Do's write, a question). A write a Hook queued, a cascade, a rule's question inside it and a Hook's own refusal never carry it.
	Top bool
	// Approvable says the write only waits for the approval of others ([Resource.Waits]): the 403 says so, and nothing that judges reads it.
	Approvable bool
	// Asker is who asked for a write that only a request from outside makes ([OnlyRequests]), "" for every other refusal: no row was asked.
	Asker string
}

// OnlyRequests is what a refusal with an Asker says.
const OnlyRequests = "only a request of a person, or of an agent they let in, writes rules and flows, and what approves them"

// Judged is where core's own caller of one API request or one question (the flow driver) is handed the refusal that answered it, as the engine
// made it: its resource, its row and its Top mark, which neither the problem on the wire nor the error of z0.Allowed carries. Only core puts one
// on a context (the keys are this package's).
type Judged struct {
	Refusal *Refusal
	Waits   bool // asked for: whether the question waits for the approval of others too (Refusal.Approvable)
	entered bool
}

type (
	answeredKey struct{}
	askedKey    struct{}
)

// WithAnswered is ctx whose API request puts in j the refusal it answers 403 with ([Answering], rest's forbidden).
func WithAnswered(ctx context.Context, j *Judged) context.Context {
	return context.WithValue(ctx, answeredKey{}, j)
}

// Answering is ctx as the API serves a request of it: the first request to enter keeps the Judged its caller put, and a request made below it
// (in process, under its context) finds none.
func Answering(ctx context.Context) context.Context {
	j, _ := ctx.Value(answeredKey{}).(*Judged)
	if j == nil {
		return ctx
	}
	if j.entered {
		return context.WithValue(ctx, answeredKey{}, (*Judged)(nil))
	}
	j.entered = true
	return ctx
}

// AnsweredFrom is the Judged of the API request ctx serves, nil when its caller put none.
func AnsweredFrom(ctx context.Context) *Judged {
	j, _ := ctx.Value(answeredKey{}).(*Judged)
	return j
}

// WithAsked is ctx whose question (the judgement z0.Allowed asks with it) puts in j its refusal ([Asked]).
func WithAsked(ctx context.Context, j *Judged) context.Context {
	return context.WithValue(ctx, askedKey{}, j)
}

// Asked is the Judged of the question asked with ctx, emptied (a run of the transaction again judges again: nothing of an earlier run stays),
// and ctx without it: a question asked inside that one finds none.
func Asked(ctx context.Context) (context.Context, *Judged) {
	j, _ := ctx.Value(askedKey{}).(*Judged)
	if j != nil {
		j.Refusal = nil
	}
	return context.WithValue(ctx, askedKey{}, (*Judged)(nil)), j
}

func (e *Refusal) Error() string {
	if e.Cause != nil {
		return "z0: forbidden: " + e.Cause.Error()
	}
	if e.Asker != "" {
		return "z0: forbidden: " + e.Asker + " asked for a write of " + e.Resource + ": " + OnlyRequests
	}
	return "z0: forbidden"
}
func (e *Refusal) Is(target error) bool {
	return target == ErrForbidden || target == ErrUndetermined && e.undecided()
}
func (e *Refusal) Unwrap() error { return e.Cause }

// undecided says no row decided: a table that was silent, a row that could not be computed, or no table in force.
func (e *Refusal) undecided() bool { return e.Undecided || e.Why != nil && e.Why.Undecided }

// ScopeError is the error z0.InsufficientScope returns: the token lacks Scopes. It refuses like a denial; only the shape of the
// 403 of a record the actor can get differs.
type ScopeError struct{ Scopes []string }

func (e *ScopeError) Error() string {
	return "the token lacks the scopes " + strings.Join(e.Scopes, " ")
}

// StepUpError is the error z0.StepUp returns: the request needs a login at most MaxAge seconds old (negative for any age). The engine holds
// it until the rows have allowed the request (see Why.StepUp), so it refuses with a *Refusal whose Why has StepUp set.
type StepUpError struct{ MaxAge int }

func (e *StepUpError) Error() string {
	return "the request needs a login at most " + strconv.Itoa(e.MaxAge) + " seconds old"
}

// ScopeChars is the one place the scope-token of RFC 6749 section 3.3 is written: the characters of a scope as a regular expression class
// (%x21 / %x23-5B / %x5D-7E: printable ASCII, no space, quote or backslash; a name that carried a quote could break out of the quoted
// string of the WWW-Authenticate challenge of RFC 6750 section 3). [ValidScope] and every pattern of a list of scopes are made from it.
const ScopeChars = `[\x21\x23-\x5B\x5D-\x7E]`

var scopeToken = regexp.MustCompile("^" + ScopeChars + "{1,255}$")

// ValidScope says s is a scope-token (see [ScopeChars]) of 1 to 255 bytes.
func ValidScope(s string) bool { return scopeToken.MatchString(s) }

// ScopesOf returns the scopes of the *ScopeError inside err (found through wrapping), nil when there is none or when its
// scopes cannot be sent in a challenge: none at all, or one that is no [ValidScope] (empty, or with a space, a quote, a backslash, a
// control character or a byte outside ASCII, or over 255 bytes), one that is offline_access or openid (never in a
// challenge: neither is a requirement of a resource), or more than [MaxScopes] of them once repeated ones are dropped (the first of
// each stays, in the author's order). Such a refusal is a plain denial.
func ScopesOf(err error) []string {
	se, ok := errors.AsType[*ScopeError](err)
	if !ok || len(se.Scopes) == 0 {
		return nil
	}
	for _, s := range se.Scopes {
		if !ValidScope(s) || s == "offline_access" || s == "openid" {
			return nil
		}
	}
	var out []string // the author's order, each scope once
	for _, s := range se.Scopes {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) > MaxScopes {
		return nil
	}
	return out
}

// MaxScopes is the most scopes one challenge names; a refusal that names more is a plain denial.
const MaxScopes = 32

// Scope turns the conds of a rule into the filters of a Store, in the Record form of the fields they name. A cond that
// names no field of r (or id, created_at, updated_at), takes a value of another type, or asks In of a field that is neither
// a Ref nor an Enum nor id or a stamp (IsStamp), is an error: a scope is never guessed.
func (r Resource) Scope(conds []Cond) ([]Where, error) {
	return r.scope(conds, 0, &scopeSize{root: &r})
}

// ScopeCount is what the scope of conds uses of the bounds of a tree, as Scope counts it: its conditions and its reads that name the
// record judged; err is Scope's.
func (r Resource) ScopeCount(conds []Cond) (nodes, aggs int, err error) {
	size := &scopeSize{root: &r}
	_, err = r.scope(conds, 0, size)
	return size.nodes, size.aggs, err
}

// scopeSize is what a tree has used of its bounds.
type scopeSize struct {
	nodes, aggs int
	root        *Resource               // the record judged, which an ExprOuter reads at any depth
	deny        bool                    // inside the deny side of an Unless, which reads no data and does not nest
	inWhere     bool                    // inside the where of an aggregate or of values, whose ExprRow reads the row of that read
	seen        map[string]bool         // the Canon of every aggregate and list counted
	read        map[readKey]checkedRead // by the read as the rule states it, and whether it is met inside a where
	span        map[*Expr]int           // by a checked read: its nodes with the reads inside it written out
}

// add counts nodes conditions and aggs aggregates of the tree against its bounds.
func (size *scopeSize) add(nodes, aggs int) error {
	size.nodes, size.aggs = size.nodes+nodes, size.aggs+aggs
	switch {
	case size.nodes > MaxScopeNodes:
		return fmt.Errorf("the scope of %s has a tree of more than %d conditions", size.root.Name, MaxScopeNodes)
	case size.aggs > MaxScopeAggregates:
		return fmt.Errorf("the scope of %s has more than %d aggregates", size.root.Name, MaxScopeAggregates)
	}
	return nil
}

// once is an aggregate or a list checked by build with a count of its own, which the tree's takes only the first time its Canon is met.
// Its aggregates are the reads of its tree that name the record judged.
// A read is checked once, by the pointer of e: a read shared by pointer (an input used in two places) is a DAG, and checking it by use would
// build a tree of 2^k copies. A checked read whose copies written out (Canon, the hoisting, a judgement all write them out) are more than the
// bound of the tree is refused, before its Canon is taken.
func (size *scopeSize) once(e *Expr, build func(*scopeSize) (*Expr, error)) (*Expr, error) {
	if size.seen == nil {
		size.seen, size.read, size.span = map[string]bool{}, map[readKey]checkedRead{}, map[*Expr]int{}
	}
	rk := readKey{e, size.inWhere} // a read shared by pointer is checked once in each place: ExprRow is allowed in a where only
	if c, ok := size.read[rk]; ok {
		if c.shared {
			return c.out, nil
		}
		return c.out, size.add(c.nodes, c.aggs) // no encoding tells it from another: it counts at each use
	}
	own := &scopeSize{root: size.root, deny: size.deny, inWhere: size.inWhere, seen: size.seen, read: size.read, span: size.span}
	out, err := build(own)
	if err != nil {
		return nil, err
	}
	n := 0
	WalkExprs([]Where{{Left: out}}, func(x *Expr) bool {
		if n++; x != out && x.Read() {
			n += size.span[x] - 1
			return false
		}
		return n <= MaxScopeNodes
	})
	if n > MaxScopeNodes {
		return nil, fmt.Errorf("a read of the scope of %s has more than %d nodes when its copies are written out", size.root.Name, MaxScopeNodes)
	}
	size.span[out] = n
	key := out.Canon()
	if key != "" && size.seen[key] {
		size.read[rk] = checkedRead{out: out, shared: true}
		return out, nil
	}
	if key != "" {
		size.seen[key] = true
	}
	if out.Correlated() { // a read of nothing but the actor and the request is one InitPlan a statement: its nodes count, it is not one of the 16
		own.aggs++
	}
	size.read[rk] = checkedRead{out: out, nodes: own.nodes, aggs: own.aggs, shared: key != ""}
	return out, size.add(own.nodes, own.aggs)
}

// readKey is a read by its pointer and by whether it is met inside a where.
type readKey struct {
	e       *Expr
	inWhere bool
}

// checkedRead is what the first check of a read gave: the checked read, what it added to the count, and whether its Canon is shared.
type checkedRead struct {
	out         *Expr
	nodes, aggs int
	shared      bool
}

func (r Resource) scope(conds []Cond, depth int, size *scopeSize) ([]Where, error) {
	var fs []Where
	for _, c := range conds {
		node := c.op == Any || c.op == All || c.op == Unless || c.op == Not
		if node || depth > 0 { // the conditions of a tree are counted; the filters of a flat AND, as before, are not
			if err := size.add(1, 0); err != nil {
				return nil, err
			}
		}
		if c.left != nil || slices.ContainsFunc(c.vals, HasExpr) {
			f, err := r.exprAtom(c, size)
			if err != nil {
				return nil, err
			}
			fs = append(fs, f)
			continue
		}
		if c.op == Null {
			fs = append(fs, Where{Cmp: Null})
			continue
		}
		if node {
			if size.deny && c.op == Unless {
				return nil, fmt.Errorf("the scope of %s has an Unless on the deny side of an Unless: a deny reads no other record and does not nest", r.Name)
			}
			f, err := r.node(c, depth, size)
			if err != nil {
				return nil, err
			}
			fs = append(fs, f)
			continue
		}
		t, err := r.fieldCmp(c.field, c.op)
		if err != nil {
			return nil, err
		}
		if c.op == IsNull || c.op == NotNull {
			fs = append(fs, Where{Field: c.field, Type: t, Cmp: c.op})
			continue
		}
		base, _ := c.op.Base()
		list := Cmps[base].List
		if list && (len(c.vals) == 0 && depth == 0 || len(c.vals) > MaxIn) { // inside a tree an empty In is FALSE; at the top it is a mistake of the caller
			return nil, fmt.Errorf("the scope asks %s.%s to be in a list of %d values: one to %d", r.Name, c.field, len(c.vals), MaxIn)
		}
		vals := make([]any, len(c.vals))
		for i, v := range c.vals {
			x, ok := recordValue(t, v)
			if !ok && (v != nil || !list) { // a nil in a list is SQL's NULL
				return nil, fmt.Errorf("the scope gives %s.%s the value %v (%T), which is not %s", r.Name, c.field, v, v, Types[t].Form)
			}
			vals[i] = x
		}
		f := Where{Field: c.field, Type: t, Cmp: c.op}
		if list {
			f.Value = vals
		} else {
			f.Value = vals[0]
		}
		fs = append(fs, f)
	}
	return fs, nil
}

// ErrTooNested is in the error of a scope that nests deeper than [MaxScopeDepth], for whoever knows how its author writes one.
var ErrTooNested = errors.New("nests Any, All, Not and Unless deeper than")

// node is Scope of an Any, an All, a Not or an Unless.
func (r Resource) node(c Cond, depth int, size *scopeSize) (Where, error) {
	if depth++; depth > MaxScopeDepth {
		return Where{}, fmt.Errorf("the scope of %s %w %d", r.Name, ErrTooNested, MaxScopeDepth)
	}
	w := Where{Cmp: c.op}
	if c.op == Unless {
		return r.unless(c, w, depth, size)
	}
	if c.op == Not && slices.ContainsFunc(c.subs, Cond.holdsUnless) {
		// an Unless is two-valued (kept or not; the scope Rule has no NOT), so a Not over one would admit what the three-valued
		// answer drops (NOT FALSE is TRUE, NOT NULL was NULL). No row makes one (the grammar has no Unless); a rule in Go cannot (CondNot is the binder's).
		return Where{}, fmt.Errorf("the scope of %s has a Not over an Unless: a Not holds the conditions of a row, never the Unless of a scope", r.Name)
	}
	sub, err := r.scope(c.subs, depth, size)
	w.Sub = sub
	return w, err
}

// unless is node for an Unless: Sub holds the allow side, then the deny side, whose tree may not hold an Exists or an Unless.
func (r Resource) unless(c Cond, w Where, depth int, size *scopeSize) (Where, error) {
	allow, err := r.scope(c.subs[:1], depth, size)
	if err != nil {
		return Where{}, err
	}
	was := size.deny
	size.deny = true
	deny, err := r.scope(c.subs[1:], depth, size)
	size.deny = was
	w.Sub = append(allow, deny...)
	return w, err
}

// fieldCmp is the type of the field name of r when a Where may ask it op; else the reason it may not.
// It is the one place that says what a Where accepts: Scope reads it, and so does [Resource.Vocabulary].
func (r Resource) fieldCmp(name string, op Cmp) (Type, error) {
	t, enum, ok := r.fieldType(name)
	if !ok {
		return 0, fmt.Errorf("the scope names %q, which is not a field of %s", name, r.Name)
	}
	if f, _ := r.Field(name); f.Secret { // its value would be bound into the cursor's digest, and the list would be an oracle of it
		return 0, fmt.Errorf("the scope names %s.%s, which is Secret", r.Name, name)
	}
	if t == JSON {
		return 0, fmt.Errorf("the scope names %s.%s, a JSON field: no comparison reads one", r.Name, name)
	}
	op, _ = op.Base()
	if !Cmps[op].AllowsInRule(t, enum, IsStamp(name)) {
		return 0, fmt.Errorf("the scope asks %s.%s to be in a list: only id, a Ref, an Enum, a String, an Email, created_by, updated_by, created_kind and created_via can be", r.Name, name) //mutant:equivalent const-swap the Type is unread when the error is set
	}
	if slices.Contains(rangeOps, op) && !ordered(t) {
		return 0, fmt.Errorf("the scope asks %s.%s to be %s a value: only an Int, a Time, a Date and a Decimal have an order", r.Name, name, Cmps[op].Words)
	}
	return t, nil
}

// fieldType is the type of a field of r, and whether it has an Enum.
func (r Resource) fieldType(name string) (t Type, enum, ok bool) {
	switch name {
	case "id":
		return Ref, false, true
	case "created_at", "updated_at", "deleted_at": // deleted_at: the retention pass reads the records deleted before an instant
		return Time, false, true
	case "version": // an approval is bound to the content its approver saw: a count asks the version of the record approved
		return Int, false, true
	}
	if IsStamp(name) { // stamped from the principal, never from the client
		return String, false, true
	}
	for _, f := range r.Fields {
		if f.Name == name {
			return f.Type, f.Enum != nil, true
		}
	}
	return 0, false, false
}

// recordValue is the Record form of the Go value v for type t; ok is false when v is not a value of t. A string stands for
// every type but Int and Bool; an integer for Int, a bool for Bool and a time.Time for Time.
func recordValue(t Type, v any) (any, bool) {
	var s string
	switch x := v.(type) {
	case json.Number: // the Record form of an Int, as a rule finds it in Old and New
		s = x.String()
		if t != Int {
			return nil, false
		}
	case string:
		s = x
		if t == Int || t == Bool {
			return nil, false
		}
	case bool:
		s = strconv.FormatBool(x)
		if t != Bool {
			return nil, false
		}
	case int, int64:
		s = fmt.Sprint(x)
		if t != Int {
			return nil, false
		}
	case time.Time:
		s = TimeText(x)
		if t != Time {
			return nil, false
		}
	default:
		return nil, false
	}
	return ParamValue(t, s)
}

// Matches says whether every filter is TRUE on rec. It is the one place a filter is tested in memory: a Store keeps its own list, and
// the engine uses this for the record it has in hand. An Exists asks tx, so tx may be nil only for filters that have none; the answer is
// that of a List with the same filters, deleted records out.
func Matches(tx Tx, fs []Where, rec Record) (bool, error) {
	tx = AskOnce(tx) // one judgement of one record asks each read once
	for _, f := range fs {
		if t, err := Eval(tx, f, rec); err != nil || t != TriTrue {
			return false, err
		}
	}
	return true, nil
}

// NotAsked is a condition that core does not ask of a record: one that nests too deep, or a value that is none of its field. The store has no part in it.
type NotAsked struct{ Err error }

func (e *NotAsked) Error() string { return e.Err.Error() }
func (e *NotAsked) Unwrap() error { return e.Err }

// StoreFault is err where it is a fault of the store, and nil for a condition that was not asked.
func StoreFault(err error) error {
	if _, no := errors.AsType[*NotAsked](err); no {
		return nil
	}
	return err
}

// HoldsOn is the test of a condition on the record rec in hand: whether rec meets c, scoped as r scopes a rule's condition. An aggregate or a
// list in c reads tx (nil when c has none). The one closure the engine's naming, the probe and the explainers share.
func HoldsOn(r Resource, tx Tx, rec Record) func(Cond) (bool, error) {
	return func(c Cond) (bool, error) {
		fs, err := r.Scope([]Cond{c})
		if err != nil {
			return false, &NotAsked{err}
		}
		return Matches(tx, fs, rec)
	}
}

// AskOnce is tx that answers an aggregate or a list asked again, by the same Canon, from the first time: for one judgement of one record,
// or of the records of a read whose filters bind no field of them. nil stays nil.
func AskOnce(tx Tx) Tx {
	switch tx.(type) {
	case nil, *askOnce:
		return tx
	}
	return &askOnce{Tx: tx, aggs: map[string]aggAnswer{}, lists: map[string]listAnswer{}}
}

// askOnce is the Tx of one judgement: an aggregate or a list asked again, by the same Canon once the record is bound in it, is answered
// from the first time.
type askOnce struct {
	Tx
	aggs  map[string]aggAnswer
	lists map[string]listAnswer
}

type aggAnswer struct {
	v  string
	ok bool
}

type listAnswer struct {
	v  []any
	ok bool
}

func (t *askOnce) Aggregate(resource string, g Agg, field string, filters []Where) (string, bool, error) {
	key := (&Expr{Op: ExprAgg, Resource: resource, Agg: g, Field: field, Where: filters}).Canon()
	if a, done := t.aggs[key]; done {
		return a.v, a.ok, nil
	}
	v, ok, err := t.Tx.Aggregate(resource, g, field, filters)
	if err == nil && key != "" {
		t.aggs[key] = aggAnswer{v, ok}
	}
	return v, ok, err
}

func (t *askOnce) Members(e *Expr) ([]any, bool, error) {
	key := e.Canon()
	if a, done := t.lists[key]; done {
		return a.v, a.ok, nil
	}
	v, ok, err := t.Tx.Members(e)
	if err == nil && key != "" && len(v) <= MaxIn { // a longer one is not held for the statement: a List cannot bind it
		t.lists[key] = listAnswer{v, ok}
	}
	return v, ok, err
}

// Tri is a three-valued answer, as SQL's, in the order Kleene's logic gives: an Any is the greatest of its parts, an All the least.
type Tri int

const (
	TriFalse Tri = iota
	TriUnknown
	TriTrue
)

func triOf(b bool) Tri {
	if b {
		return TriTrue
	}
	return TriFalse
}

// Eval is the value of f on rec, what SQL says of the same filter: a comparison with a NULL is unknown, an empty In false and an empty
// NotIn true, an Any of none false and an All of none true, an Exists never unknown, and an Unless its allow side when the deny side is
// definitely false, else false.
func Eval(tx Tx, f Where, rec Record) (Tri, error) {
	if f.Left != nil || HasExpr(f.Value) {
		return evalExpr(tx, f, rec)
	}
	switch f.Cmp {
	case Any, All:
		out, last := TriFalse, TriTrue // last is the value that decides the node alone
		if f.Cmp == All {
			out, last = TriTrue, TriFalse
		}
		for _, s := range f.Sub {
			t, err := Eval(tx, s, rec)
			switch {
			case err != nil:
				return TriFalse, err
			case t == last:
				return t, nil
			case t == TriUnknown:
				out = t
			}
		}
		return out, nil
	case Unless:
		if len(f.Sub) != 2 {
			return TriFalse, errors.New("an Unless needs an allow side and a deny side")
		}
		a, err := Eval(tx, f.Sub[0], rec)
		if err != nil || a != TriTrue { // two-valued: an Unless is kept or it is not, so a Not over it never sees NULL
			return TriFalse, err
		}
		if d, err := Eval(tx, f.Sub[1], rec); err != nil || d != TriFalse {
			return TriFalse, err
		}
		return TriTrue, nil
	case Not:
		if len(f.Sub) != 1 {
			return TriFalse, errors.New("a Not needs one condition")
		}
		t, err := Eval(tx, f.Sub[0], rec)
		if err != nil {
			return TriFalse, err
		}
		return TriTrue - t, nil
	case Null:
		return TriUnknown, nil
	case IsNull:
		return triOf(rec[f.Field] == nil), nil
	case NotNull:
		return triOf(rec[f.Field] != nil), nil
	case Contains:
		s, ok := rec[f.Field].(string)
		if !ok {
			return TriUnknown, nil
		}
		want, _ := f.Value.(string)
		return triOf(f.Fold != nil && want != "" && strings.Contains(f.Fold(s), want)), nil // Law: Contains.contains_bytes
	}
	base, neg := f.Cmp.Base()
	op, ok := Cmps[base]
	if !ok {
		return TriFalse, fmt.Errorf("cannot judge %q by %q", f.Field, f.Cmp)
	}
	want := []any{f.Value}
	if op.List {
		want, _ = f.Value.([]any)
	}
	v, out := rec[f.Field], TriFalse
	for _, x := range want {
		switch {
		case v == nil || x == nil:
			out = max(out, TriUnknown)
		case op.Holds(Compare(f.Type, v, x)):
			out = TriTrue
		}
	}
	if neg {
		out = TriTrue - out
	}
	return out, nil
}

type hookedKey struct{}

// Hooked is what the engine gives a hook call under one key: the Reader of the write in flight, the Writer of a hook that may write (nil
// for one that may not), its masked get and the way to queue a step. The key is of an unexported type and no value an app Hook holds
// returns a *Hooked, so only [ReaderFrom], [WriterFrom], [GetterFrom] and [QueueStep] reach it: no method of the Writer, and no type
// assertion on it, makes a step.
type Hooked struct {
	Reader Reader
	Writer Writer
	Get    Getter
	// GetDeleted is Get for a record live or deleted, as a get that includes deleted records shows its existence (the engine's restore and
	// erase judge a deleted record so): the record is returned as stored, unmasked, for core's own hooks (the approval of a restore or an erase).
	GetDeleted Getter
	Step       func(resource, id string, patch map[string]any) error // queues a patch marked as a step of the write whose Hook is called
	FlowAnswer func(id string, rec map[string]any) error             // replaces the step that a run settles
	StepCreate func(resource string, rec map[string]any) error       // queues a create marked as such a step
}

// WithHooked returns a context that carries h, the services of the hook being called; nil clears them (a question's context carries none).
func WithHooked(ctx context.Context, h *Hooked) context.Context {
	return context.WithValue(ctx, hookedKey{}, h)
}

func hookedOf(ctx context.Context) *Hooked {
	h, _ := ctx.Value(hookedKey{}).(*Hooked)
	return h
}

type questionKey struct{}

// WithQuestion marks ctx as the one a question of z0.Allowed hands to a rule: it carries a principal that no request made, so no entry that acts
// (the API of the app, a handler's api) takes it.
func WithQuestion(ctx context.Context) context.Context {
	return context.WithValue(ctx, questionKey{}, true)
}

// IsQuestion says ctx was made by WithQuestion, or is derived from such a context.
func IsQuestion(ctx context.Context) bool { v, _ := ctx.Value(questionKey{}).(bool); return v }

type probeKey struct{}

// WithProbe marks ctx as the probe of a control: its refusal hides the control and reaches no caller, so a rule names no row nearest (Why.Near).
func WithProbe(ctx context.Context) context.Context { return context.WithValue(ctx, probeKey{}, true) }

// IsProbe says ctx was made by WithProbe, or is derived from such a context.
func IsProbe(ctx context.Context) bool { v, _ := ctx.Value(probeKey{}).(bool); return v }

type askerKey struct{}

// An Asker answers whether the rules of the app allow req for the principal ctx carries: nil when they do, else the refusal. It only
// answers; it executes nothing.
type Asker func(ctx context.Context, req Request) error

// WithAsker returns a context that carries a, the Asker of the app (a hook's own reads through its transaction).
func WithAsker(ctx context.Context, a Asker) context.Context {
	return context.WithValue(ctx, askerKey{}, a)
}

// AskerFrom returns the Asker ctx carries, nil for a context that carries none.
func AskerFrom(ctx context.Context) Asker {
	a, _ := ctx.Value(askerKey{}).(Asker)
	return a
}

// A Getter reads a record as a client's get of the principal ctx carries shows it: the rule of the resource decides whether the record is
// there for that principal (false when it is not, or may not be read) and its `fields` mask it. It reads through the transaction of the hook it
// was given to and writes nothing.
type Getter func(ctx context.Context, resource, id string) (rec map[string]any, found bool, err error)

// GetterFrom returns the Getter ctx carries, nil for a context that carries none.
func GetterFrom(ctx context.Context) Getter {
	if h := hookedOf(ctx); h != nil {
		return h.Get
	}
	return nil
}

// DeletedGetterFrom returns the Hooked.GetDeleted ctx carries, nil for a context that carries none. Core's own hooks use it; an app's
// Hook has no route to it (it is not exported by the public package).
func DeletedGetterFrom(ctx context.Context) Getter {
	if h := hookedOf(ctx); h != nil {
		return h.GetDeleted
	}
	return nil
}

// InHook says ctx is the context of a hook call (or of a handler's Match): it carries a Reader of the write in flight. A question's context
// carries none, so IsQuestion tells that one.
func InHook(ctx context.Context) bool {
	h := hookedOf(ctx)
	return h != nil && h.Reader != nil
}

// ErrNoReader is what the Reader of a context that carries none answers: ReaderFrom was called outside a hook.
var ErrNoReader = errors.New("z0: ReaderFrom is valid only inside a hook call")

type noReader struct{}

func (noReader) Get(string, string) (map[string]any, bool, error) { return nil, false, ErrNoReader }
func (noReader) List(string, int, ...Cond) ([]map[string]any, error) {
	return nil, ErrNoReader
}

// ReaderFrom returns the Reader the context of a hook carries; the context of anything else gets a Reader that answers ErrNoReader.
func ReaderFrom(ctx context.Context) Reader {
	if h := hookedOf(ctx); h != nil && h.Reader != nil {
		return h.Reader
	}
	return noReader{}
}

// NowFrom is the database's clock as the transaction of the hook ctx is the context of reads it: now(), the instant that transaction began. It
// is the one clock of the flow engine's sends (FlowSettle): an instance's clock never decides a window or a landing. An error outside a hook.
func NowFrom(ctx context.Context) (time.Time, error) {
	if c, ok := ReaderFrom(ctx).(interface{ Now() (time.Time, error) }); ok {
		return c.Now()
	}
	return time.Time{}, ErrNoReader
}

// Writer is what a Hook writes through: the writes it asks for are queued and run after the write of the hook is stored, in the
// transaction of the write, as the actor of the write.
type Writer interface {
	Create(resource string, rec map[string]any) (id string, err error)
	Update(resource, id string, rec map[string]any) error
	Patch(resource, id string, patch map[string]any) error
	Delete(resource, id string) error
	Restore(resource, id string) error
}

// ErrNoWriter is what the Writer of a context that carries none answers: WriterFrom was called outside the hook of a create, an
// update, a patch or a delete, or after the hook returned.
var ErrNoWriter = errors.New("z0: WriterFrom is valid only inside the hook call of a create, an update, a patch or a delete")

type noWriter struct{}

func (noWriter) Create(string, map[string]any) (string, error) { return "", ErrNoWriter }
func (noWriter) Update(string, string, map[string]any) error   { return ErrNoWriter }
func (noWriter) Patch(string, string, map[string]any) error    { return ErrNoWriter }
func (noWriter) Delete(string, string) error                   { return ErrNoWriter }
func (noWriter) Restore(string, string) error                  { return ErrNoWriter }

// WriterFrom returns the Writer the context of a hook carries; the context of anything else gets a Writer that answers ErrNoWriter.
func WriterFrom(ctx context.Context) Writer {
	if h := hookedOf(ctx); h != nil && h.Writer != nil {
		return h.Writer
	}
	return noWriter{}
}

type stepKey struct{}

// QueueStep queues a patch of a record as a step of the write whose Hook calls it (the cancel of a wait of a stopped run): the engine marks the request of the step (IsStep), so the table and the hook of its resource tell it from any write an app
// Hook asks for. It is core's alone: z0.Writer has no such method, and no header, token or app code can make the mark.
func QueueStep(ctx context.Context, resource, id string, patch map[string]any) error {
	if h := hookedOf(ctx); h != nil && h.Step != nil {
		return h.Step(resource, id, patch)
	}
	return ErrNoWriter
}

// QueueFlowAnswer queues the complete step snapshot of a settlement. Only the
// hook of the run has this writer. An ordinary Writer cannot mark a step.
func QueueFlowAnswer(ctx context.Context, id string, rec map[string]any) error {
	if h := hookedOf(ctx); h != nil && h.FlowAnswer != nil {
		return h.FlowAnswer(id, rec)
	}
	return ErrNoWriter
}

// QueueCreateStep queues a create of a record as a step of the write whose Hook calls it, as QueueStep queues a patch (the task an ended schedule
// leaves, made by the activate that ends it). It is core's alone, as QueueStep is.
func QueueCreateStep(ctx context.Context, resource string, rec map[string]any) error {
	if h := hookedOf(ctx); h != nil && h.StepCreate != nil {
		return h.StepCreate(resource, rec)
	}
	return ErrNoWriter
}

// WithStep returns ctx that marks (or, when on is false, clears the mark of) the requests made under it as a step of the write that queued it.
func WithStep(ctx context.Context, on bool) context.Context {
	return context.WithValue(ctx, stepKey{}, on)
}

// MarkStep is req marked as a step when ctx is made by WithStep: the engine builds every request through it.
func MarkStep(ctx context.Context, req Request) Request {
	req.step, _ = ctx.Value(stepKey{}).(bool)
	return req
}

// IsStep says req is a write that core queued with QueueStep for the write of req.Outer: judged as the action it is a step of, which the table
// in force before it allowed.
func IsStep(req Request) bool { return req.step && req.Outer != nil }

// CodeReader is the raw reader of application code, including totals.
// The judge needs only Reader.
type CodeReader interface {
	Reader
	Count(resource string, conds ...Cond) (int, error)
	Sum(resource, field string, conds ...Cond) (string, error)
}

func (noReader) Count(string, ...Cond) (int, error)          { return 0, ErrNoReader }
func (noReader) Sum(string, string, ...Cond) (string, error) { return "", ErrNoReader }

func CodeReaderFrom(ctx context.Context) CodeReader {
	if r, ok := ReaderFrom(ctx).(CodeReader); ok {
		return r
	}
	return noReader{}
}
