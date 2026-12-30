// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Setting is a choice of the product that an administrator may change, declared once, in Go, by whoever owns it: its type, its
// bounds, its default and whether a change applies at once or at the next start. Who may change it is a row of the policy on the field
// base of the settings resource, not a member of the declaration. Fields may be added: build it with field names, keep it in a package
// variable and give its address to [WithPlugin].
//
// T is an integer, a time.Duration (an integer too), a bool or a string; there is no float (money is never a float). A number needs
// Min and Max, with Min < Max and Min <= Default <= Max; a time.Duration holds whole milliseconds. A string needs OneOf, the values
// it may take, with Default among them: free text is not a setting. A bool needs neither.
//
// A setting never holds a credential: a password, a token, a key or a database URL is a secret of the deployment, not a setting. Redacted
// is for a value that is no secret but is not for every reader.
// Redacted hides the default, the bounds and the allowed values from z0's own listings, errors and logs; it does not hide them from
// the Go program that declares them.
//
// Key is "module.area.name": three words of [a-z][a-z0-9_]*, at most 100 characters in all; the first word z0 is core's. Two
// settings with one key, a bound that does not hold or a bad key refuse the start ([New], and [Run] with exit 2).
//
// [Setting.Get] never answers a value outside the bounds declared now, and never fails: where nothing is stored, it answers Default.
type Setting[T ~int | ~int64 | ~bool | ~string] struct {
	Key      string
	Default  T
	Min, Max T   // numbers: both required
	OneOf    []T // strings: required
	Live     bool
	Redacted bool // an address, a host list or the like: no listing, error text or log line of z0 holds its value, default or allowed values; core keeps it from them, and the settings module hides the row from the readers a row of the policy on redacted names
	Doc      string
}

// listTimeout is the statement_timeout of every read of the PostgreSQL store, a setting of core: it joins the settings an app registers.
var listTimeout = &Setting[time.Duration]{
	Key: "z0.store.list_timeout", Default: postgres.DefaultListTimeout, Min: 100 * time.Millisecond, Max: time.Minute, Live: true,
	Doc: "How long one read may run in the database before it is cancelled; a slow read holds a connection the whole app shares.",
}

// pathDepth is K, the most steps a path of a condition walks. Not Live: a walk over the deepest chain of a table is read at
// the start, and a lower K makes a list that is computed today not computable.
// Law: Path.pathK_exact
var pathDepth = &Setting[int]{
	Key: "z0.policy.path_depth", Default: model.DefaultPathDepth, Min: 1, Max: 1024,
	Doc: "The most steps a path of a condition walks from its start. A chain longer than this makes the list not computable: a deny row refuses and an allow row grants nothing.",
}

// flowWaitTimeout is how long a wait step lasts when it declares no timeout (docs/flow.md, "Waiting"): at the end the run is an
// incident. Live: a wait registered later takes the new value, one that is waiting keeps its stored deadline.
var flowWaitTimeout = &Setting[time.Duration]{
	Key: "z0.flow.wait_timeout", Default: 7 * 24 * time.Hour, Min: time.Minute, Max: 90 * 24 * time.Hour, Live: true,
	Doc: "How long a wait step of a flow waits for its record when the step names no timeout; at the end the run is an incident. A wait never lasts more than 90 days.",
}

// flowWaitPoll is P: how often a run that waits looks at its record again when no write woke it, so a lost wake delays a run by at most P.
var flowWaitPoll = &Setting[time.Duration]{
	Key: "z0.flow.wait_poll", Default: 5 * time.Minute, Min: 10 * time.Second, Max: time.Hour, Live: true,
	Doc: "How often a flow run that waits for a record looks at it again when no write of the record woke the run: the longest a missed wake delays it.",
}

// flowEachMax is the most items an each step of a flow runs over (docs/flow.md, "The definition"). Live: an each reads it when its step starts and
// makes its snapshot; a snapshot that is stored keeps its list. The ceiling is fixed: a list over it is never one snapshot.
var flowEachMax = &Setting[int]{
	Key: "z0.flow.each_max", Default: 1000, Min: 1, Max: 10000, Live: true,
	Doc: "The most records an each step of a flow runs over. A list with more records makes the run an incident (each_too_many) and no item runs; the ceiling of the setting is 10000.",
}

// eraseAfter and keepFor are the two settings of retention (docs/audit.md, docs/schema.md "Erase"). Each is read only as <key>@<resource>, a stored
// resource of the app; the bare key is refused (CheckSetting), so no fallback names a resource that has no row. 0 is never, and the default:
// a record is kept for ever until its owner says otherwise. The pass z0_retention (retention.go) reads them.
//
// eraseAfter@r: a deleted record of r is erased once deleted_at is past the window (and past the outbox floor, retention.go). Along an edge the
// windows are monotone, a referrer's no longer than its target's (retentionRule).
var eraseAfter = &Setting[time.Duration]{
	Key: "z0.data.erase_after", Default: 0, Min: 0, Max: 36500 * 24 * time.Hour, Live: true,
	Doc: "How long a deleted record is kept before it is erased for good; read as z0.data.erase_after@<resource>. 0 keeps it for ever. A record that names another has a window no longer than the one it names. A change is as strong as an erase: hold it with an approval row.",
}

// keepFor@r: a live record of r is deleted (soft) once created_at is past the window; refused while any edge names r.
var keepFor = &Setting[time.Duration]{
	Key: "z0.data.keep_for", Default: 0, Min: 0, Max: 36500 * 24 * time.Hour, Live: true,
	Doc: "How long a record is kept before it is deleted; read as z0.data.keep_for@<resource>, a resource no other resource names. 0 keeps it for ever. A change is as strong as a delete: hold it with an approval row.",
}

// eraseSetMax is the most records one round of the erase pass takes in one transaction: the seeds, and the records that name them, to a fixpoint
// (Handle.EraseDue). A seed whose closure alone passes it is skipped with a line at Error that names it; one that fits alone waits for the next round.
var eraseSetMax = &Setting[int]{
	Key: "z0.data.erase_set_max", Default: 5000, Min: 1, Max: 50000, Live: true,
	Doc: "The most records one round of the erase pass deletes in one transaction: the due records and all that name them. A due record whose closure is larger than this is skipped, with a line at Error, until the setting is raised or its referrers are erased first.",
}

// withPathDepth is rs with K of the setting asked by every resource, for the check of a write that sets a self edge.
func withPathDepth(rs []model.Resource) []model.Resource {
	out := slices.Clone(rs)
	for i := range out {
		out[i].PathDepth = pathDepth.Get
	}
	return out
}

// MCPHTTPEnabled reports the live snapshot for connection guides. It can lag
// a saved change until the next settings poll. The route must also be mounted.
// Admission itself reads the committed value for every authenticated request.
func MCPHTTPEnabled(ctx context.Context) bool { return mcpHTTP.Get(ctx) }

var mcpHTTP = &Setting[bool]{
	Key: "z0.mcp.http_enabled", Default: true, Live: true,
	Doc: "Allow new HTTP requests to the mounted MCP server. Pausing lets existing calls finish. It leaves stdio, grants and other API requests alone. Every instance checks the committed value before dispatching a request. A failed check pauses that request.",
}
var mcpLog = &Setting[bool]{
	Key: "z0.mcp.log_enabled", Default: false, Live: true,
	Doc: "Keep the latest 512 HTTP tool calls and transport failures on this instance for up to 24 hours. Includes actor and client identifiers. Turning collection off clears the local history on the next poll.",
}

// coreSettings are the settings of core itself, which an app that registers any has listed and settable with its own.
var coreSettings = []AnySetting{listTimeout, pathDepth, flowWaitTimeout, flowWaitPoll, flowEachMax, eraseAfter, keepFor, eraseSetMax, mcpHTTP, mcpLog}

// AnySetting is a [Setting] of any type; only *Setting[T] implements it. [WithPlugin] takes it.
type AnySetting interface{ decl() settingDecl }

// settingDecl is what the registry keeps of a *Setting[T], without its type.
type settingDecl struct {
	key      string
	doc      string
	live     bool
	redacted bool
	id       any                                // the *Setting itself: a Get of another Setting with the same key is not registered
	fault    error                              // why the declaration is refused, nil when it holds
	check    func(json.RawMessage) error        // nil when a stored value decodes and is within the bounds declared now
	decode   func(json.RawMessage) (any, error) // the value as its T (boxed), once, when the snapshot is built
	entry    map[string]any                     // what x-z0-settings says of it
}

var (
	settingKey  = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){2}$`)
	settingQual = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
)

const maxSettingKey = 100

// maxMillis is the most milliseconds a time.Duration holds.
const maxMillis = math.MaxInt64 / int64(time.Millisecond)

func (s *Setting[T]) kind() reflect.Kind { return reflect.TypeFor[T]().Kind() }
func (s *Setting[T]) dur() bool          { return reflect.TypeFor[T]() == reflect.TypeFor[time.Duration]() }
func (s *Setting[T]) num(v T) int64      { return reflect.ValueOf(v).Int() }

// named is v, or "(redacted)" for a Redacted setting: no text of the start or of a refusal names a value that is not for every reader.
func (s *Setting[T]) named(v string) string {
	if s.Redacted {
		return "(redacted)"
	}
	return v
}

// show spells a number as a person reads it: a duration in milliseconds.
func (s *Setting[T]) show(v T) string {
	if s.dur() {
		return fmt.Sprintf("%d ms", s.num(v)/int64(time.Millisecond))
	}
	return fmt.Sprint(s.num(v))
}

func (s *Setting[T]) decl() settingDecl {
	return settingDecl{key: s.Key, doc: s.Doc, live: s.Live, redacted: s.Redacted, id: s, fault: s.declFault(),
		check:  func(raw json.RawMessage) error { _, err := s.parse(raw); return err },
		decode: func(raw json.RawMessage) (any, error) { return s.parse(raw) }, entry: s.entry()}
}

// entry is the member of x-z0-settings for s: the JSON Schema of its value (a duration is an integer of milliseconds) with its default
// and the rest of its declaration.
func (s *Setting[T]) entry() map[string]any {
	var schema map[string]any
	var def any
	switch s.kind() {
	case reflect.Bool:
		schema, def = map[string]any{"type": "boolean"}, any(s.Default)
	case reflect.String:
		one := make([]string, len(s.OneOf))
		for i, o := range s.OneOf {
			one[i] = fmt.Sprint(o)
		}
		schema, def = map[string]any{"type": "string", "enum": one}, fmt.Sprint(s.Default)
		if s.Redacted { // the allowed values would name the default
			schema = map[string]any{"type": "string"}
		}
	default:
		div := int64(1)
		schema = map[string]any{"type": "integer"}
		if s.dur() {
			div = int64(time.Millisecond)
			schema["x-z0-unit"] = "ms"
		}
		schema["minimum"], schema["maximum"], def = s.num(s.Min)/div, s.num(s.Max)/div, s.num(s.Default)/div
		if s.Redacted { // the bounds would name the allowed values, as the enum of a string would
			delete(schema, "minimum")
			delete(schema, "maximum")
		}
	}
	e := map[string]any{"schema": schema, "live": s.Live, "redacted": s.Redacted, "description": s.Doc}
	if !s.Redacted {
		e["default"] = def
	}
	return e
}

// settingsDocs is the OpenAPI member x-z0-settings: the registered settings, none when there are none. It holds declarations only (the
// schema, the default, the flags), never a stored value or a value of the environment of the process.
func (c config) settingsDocs() (rest.Docs, bool) {
	if len(c.settings) == 0 {
		return rest.Docs{}, false
	}
	m := map[string]any{}
	for _, s := range c.settings {
		if s != nil && !reflect.ValueOf(s).IsNil() {
			d := s.decl()
			if _, ok := c.pins[d.key]; ok { // the flag only, never the pinned value
				d.entry["pinned"] = true
			}
			m[d.key] = d.entry
		}
	}
	return rest.Docs{Extra: map[string]any{"x-z0-settings": m}}, true
}

// declFault is why s is refused at the start, nil when it holds.
func (s *Setting[T]) declFault() error {
	who := fmt.Sprintf("setting %q: ", s.Key)
	var zero T
	switch {
	case len(s.Key) > maxSettingKey || !settingKey.MatchString(s.Key):
		return fmt.Errorf("setting %q: the key must be module.area.name, three words of [a-z][a-z0-9_]*, at most %d characters", s.Key, maxSettingKey)
	case strings.HasPrefix(s.Key, "z0.") && !slices.Contains(coreSettings, AnySetting(s)):
		return errors.New(who + "the first word z0 is core's")
	}
	switch s.kind() {
	case reflect.Bool:
		if s.Min != zero || s.Max != zero || len(s.OneOf) > 0 {
			return errors.New(who + "a bool takes no Min, Max or OneOf")
		}
	case reflect.String:
		switch {
		case s.Min != zero || s.Max != zero:
			return errors.New(who + "a string takes OneOf, not Min and Max")
		case len(s.OneOf) == 0:
			return errors.New(who + "a string needs OneOf: free text is not a setting")
		case !slices.Contains(s.OneOf, s.Default):
			return fmt.Errorf("%sthe default %s is not in OneOf", who, s.named(fmt.Sprintf("%q", fmt.Sprint(s.Default))))
		}
	default:
		switch {
		case len(s.OneOf) > 0:
			return errors.New(who + "a number takes Min and Max, not OneOf")
		case s.num(s.Min) >= s.num(s.Max):
			return errors.New(who + "a number needs Min and Max, with Min below Max")
		case s.num(s.Default) < s.num(s.Min) || s.num(s.Default) > s.num(s.Max):
			return fmt.Errorf("%sthe default %s is outside %s to %s", who, s.named(s.show(s.Default)), s.named(s.show(s.Min)), s.named(s.show(s.Max)))
		case s.dur() && slices.ContainsFunc([]T{s.Min, s.Max, s.Default}, func(v T) bool { return s.num(v)%int64(time.Millisecond) != 0 }):
			return errors.New(who + "a duration is whole milliseconds")
		}
	}
	return nil
}

// within is why v is outside the bounds declared now, nil when it is inside.
// Law: Settings.effective_in_bounds
func (s *Setting[T]) within(v T) error {
	switch s.kind() {
	case reflect.Bool:
	case reflect.String:
		if !slices.Contains(s.OneOf, v) {
			return fmt.Errorf("must be one of %q", slices.Collect(func(yield func(string) bool) {
				for _, o := range s.OneOf {
					if !yield(fmt.Sprint(o)) {
						return
					}
				}
			}))
		}
	default:
		switch n := s.num(v); {
		case n < s.num(s.Min):
			return fmt.Errorf("must be at least %s", s.show(s.Min))
		case n > s.num(s.Max):
			return fmt.Errorf("must be at most %s", s.show(s.Max))
		}
	}
	return nil
}

// parse decodes a stored value and holds it to the bounds declared now. A duration is stored as an integer of milliseconds.
func (s *Setting[T]) parse(raw json.RawMessage) (v T, err error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) { // Unmarshal leaves the zero value for a null: a missing value, not a value
		return v, errors.New("must not be null")
	}
	if p, ok := any(&v).(*time.Duration); ok {
		var ms int64
		if err = json.Unmarshal(raw, &ms); err != nil || ms > maxMillis || ms < -maxMillis {
			return v, errors.New("must be an integer number of milliseconds")
		}
		*p = time.Duration(ms) * time.Millisecond
	} else if err = json.Unmarshal(raw, &v); err != nil {
		return v, errors.New("must be " + s.what())
	}
	if err = s.within(v); err != nil && s.Redacted { // the bound would name the value that is allowed
		err = errors.New("is not an allowed value")
	}
	return v, err
}

func (s *Setting[T]) what() string {
	switch s.kind() {
	case reflect.Bool:
		return "true or false"
	case reflect.String:
		return "a string"
	}
	return "an integer"
}

// Get is the value in force: the one the deploy pins with Z0_SETTINGS, else the stored one when the app has a settings store and it holds a value within the bounds declared now,
// else Default. A setting that is not Live answers the value read at the start for the life of the process. A stored value that is
// outside the bounds or does not decode is ignored, with one log line for each key and value. A context the app did not make, or
// an app with no settings store, answers Default; so does a valid Setting not given to [WithPlugin], with one log line. A Setting not given to [WithPlugin] whose declaration the start would refuse panics at its first Get.
func (s *Setting[T]) Get(ctx context.Context) T {
	snap := settingsFrom(ctx)
	if snap == nil {
		return s.Default
	}
	d, ok := snap.decls[s.Key]
	if !ok || d.id != any(s) {
		if err := snap.unregistered(ctx, s.Key, any(s), s.declFault); err != nil {
			panic(err) // the declaration the start would refuse: a programming error, as at Plugin.Settings
		}
		return s.Default
	}
	if v, ok := snap.value(s.Key, d.live); ok {
		return v.(T) // decoded by this Setting's own decl (the id check above), so it is a T
	}
	return s.Default
}

// Committed is, of a Live setting, the value stored now, decoded as [Setting.Get] does, read from the stored rows and not from the snapshot, which lags
// them by the poll (a second) and differs from one instance to another. A setting that is not Live, one that is pinned, one not registered, and an app with
// no store answer as Get does. A stored value that does not decode or is outside the bounds answers Default and no error; a read that
// fails answers Default and the error.
//
// Inside a Hook, with the settings resource ([WithPlugin]), it reads the one row of the key through the Hook's reader, in the
// SERIALIZABLE transaction of the write: the value of the transaction's snapshot. A transaction that changes the row after that snapshot
// may still commit alongside the write, which is then serialized before the change and commits with the value it read; PostgreSQL aborts
// one of them (40001, and z0 retries the request) only when the two form a cycle of read-write dependencies, as when the other one also
// reads what this write writes. Elsewhere it reads the one row of the key in a read-only transaction of its own (REPEATABLE READ):
// the value committed at that instant, which another transaction may change right after. A source that is not the settings resource is
// read whole, once.
func (s *Setting[T]) Committed(ctx context.Context) (T, error) { return s.committedAt(ctx, s.Key) }

// committedAt is Committed for the row of key, which is s.Key or s.Key with a qualifier ("module.area.name@q"): core reads the retention
// windows of a resource through it. The rest is Committed's, in the transaction it names.
func (s *Setting[T]) committedAt(ctx context.Context, key string) (T, error) {
	snap := settingsFrom(ctx)
	if snap == nil || snap.src == nil {
		return s.Get(ctx), nil
	}
	d, ok := snap.decls[s.Key]
	if _, pinned := snap.pin[s.Key]; !ok || d.id != any(s) || !d.live || pinned { // a pin is not stored: Get answers it
		return s.Get(ctx), nil
	}
	// raw is of the rows Get reads (storedStatus), held to the bounds of this release by decode below.
	var raw json.RawMessage
	rows, err := ReaderFrom(ctx).List(snap.res, 1, Eq("key", key), model.CondIn("status", settingStatusActive, settingStatusOutOfBounds)) //mutant:equivalent const-swap key is Unique: at most one live row matches
	switch {
	case snap.res != "" && err == nil:
		if len(rows) == 1 {
			raw = json.RawMessage(fmt.Sprint(rows[0]["value"]))
		}
	case snap.res != "" && errors.Is(err, model.ErrNoReader):
		if r, ok := snap.src.(resSource); ok {
			if raw, err = r.one(ctx, key); err != nil {
				return s.Default, err
			}
		}
	case snap.res == "":
		m, err := snap.src.load(ctx)
		if err != nil {
			return s.Default, err
		}
		raw = m[key]
	default:
		return s.Default, err
	}
	if raw != nil {
		if v, err := d.decode(raw); err == nil {
			return v.(T), nil // decoded by this Setting's own decl
		}
	}
	return s.Default, nil
}

// settingFault is a stored value a setting refuses, with the JSON Pointer of the member that holds it.
type settingFault struct{ path, detail string }

func (e *settingFault) Error() string { return e.path + ": " + e.detail }

// CheckSetting is for the module that stores settings, in its Hook: it says why raw is no value of the setting key, nil when it is
// one. An unknown key and a value outside the bounds are refused, with the pointer /value. A key may carry a qualifier,
// "module.area.name@q" (q of [a-z0-9_-], at most 64): it is checked against the declaration of the key without it. It needs the
// context of a request of the app (the Hook's).
func CheckSetting(ctx context.Context, key string, raw json.RawMessage) error {
	snap := settingsFrom(ctx)
	if snap == nil {
		return &settingFault{"/value", "the app has no settings registered"}
	}
	base, q, qualified := strings.Cut(key, "@")
	d, ok := snap.decls[base]
	switch {
	case !ok:
		return &settingFault{"/value", fmt.Sprintf("%q is no setting", key)}
	case qualified && !settingQual.MatchString(q):
		return &settingFault{"/value", fmt.Sprintf("the qualifier of %q must match [a-z0-9_-] and have at most 64 characters", key)}
	}
	if _, pinned := snap.pin[base]; pinned {
		return &settingFault{"/value", fmt.Sprintf("%q is pinned by the deploy (Z0_SETTINGS) and cannot be changed", key)}
	}
	if raw != nil { // nil is a reset: the value goes, so only the rules between settings apply
		if err := d.check(raw); err != nil {
			return &settingFault{"/value", err.Error()}
		}
	}
	return retentionRule(ctx, snap, base, q, qualified, raw)
}

// settingInBounds says raw is a value the declaration of key takes now: the key is declared (its qualifier of the right form) and raw passes
// its check. Unlike CheckSetting it asks nothing of a pin or of the rules between settings: whether a stored override can be in force is its
// bounds alone (stampSettings).
func settingInBounds(snap *settingSnap, key string, raw json.RawMessage) bool {
	if snap == nil { // the app declares no setting
		return false
	}
	base, q, qualified := strings.Cut(key, "@")
	d, ok := snap.decls[base]
	return ok && (!qualified || settingQual.MatchString(q)) && d.check(raw) == nil
}

// retentionRule is the rules of the two retention settings (eraseAfter, keepFor) for a write of base@q whose value is raw (nil: the reset), inside
// the Hook's transaction: each key names a stored resource of the app, and 0 counts as never. A record is erased only when no stored record names
// it, so the windows are monotone along an edge: erase_after@r is no longer than the window of each resource r names, and no shorter than the
// window of each resource that names r (a self edge goes with its row); on a cycle of resources a window of never is no order, so the first of two
// windows is written alone (in a /batch or one by one) and the second must equal it. keep_for@r is refused while an edge names r, since a deleted record that
// is named could not be deleted. The windows are read where the write sees them, so two writes that cross abort one (40001) and the retry sees
// the other.
// Law: Reference.due_referrers_due
func retentionRule(ctx context.Context, snap *settingSnap, base, q string, qualified bool, raw json.RawMessage) error {
	if base != eraseAfter.Key && base != keepFor.Key {
		return nil
	}
	fault := func(format string, a ...any) error { return &settingFault{"/key", fmt.Sprintf(format, a...)} }
	r, ok := snap.peers[q]
	if raw == nil && (!qualified || !ok || r.Unstored) { // a stale row of a resource this release no longer has may be reset
		return nil
	}
	switch {
	case !qualified:
		return fault("%q is read only as %s@<resource>: the bare key is refused", base, base)
	case !ok || r.Unstored:
		return fault("%q is no stored resource of the app", q)
	}
	var w time.Duration
	if raw != nil {
		w, _ = eraseAfter.parse(raw) // d.check has held it to the bounds: both settings are a Duration of the same bounds
	}
	if base == keepFor.Key {
		if w > 0 && r.Private {
			return fault("keep_for@%s is refused: %s is Private, and only the cascade of a record it names deletes one; use erase_after", q, q)
		}
		if w > 0 && len(r.Inbound) > 0 {
			return fault("keep_for@%s is refused: another record names %s (%s), so a deleted one could stay named for ever; use erase_after", q, q, r.Inbound[0].From)
		}
		return nil
	}
	le := func(a, b time.Duration) bool { return b == 0 || a != 0 && a <= b } // a <= b, 0 read as never
	window := func(res string) (time.Duration, error) { return eraseAfter.committedAt(ctx, eraseAfter.Key+"@"+res) }
	for _, f := range r.Fields {
		if t := snap.peers[f.Target]; f.Type != model.Ref || f.Target == q || t.Unstored {
			continue
		}
		wt, err := window(f.Target)
		if err != nil {
			return err
		}
		if (w == 0 || wt == 0) && reaches(snap.peers, f.Target, q) { // on a cycle the first window written has no other to meet: never is not an order
			continue
		}
		if !le(w, wt) {
			return fault("erase_after@%s is longer than the window of %s, which %s names in %s: a record is erased before the ones that name it", q, f.Target, q, f.Name)
		}
	}
	for _, in := range r.Inbound {
		if in.From == q || snap.peers[in.From].Unstored {
			continue
		}
		ws, err := window(in.From)
		if err != nil {
			return err
		}
		if (w == 0 || ws == 0) && reaches(snap.peers, q, in.From) {
			continue
		}
		if !le(ws, w) {
			return fault("erase_after@%s is shorter than the window of %s, which names %s in %s: %s would be erased while it is still named", q, in.From, q, in.Field, q)
		}
	}
	return nil
}

// reaches says whether a path of Ref edges leads from resource a to resource b (a itself when a is b).
func reaches(peers map[string]model.Resource, a, b string) bool {
	seen := map[string]bool{}
	var walk func(string) bool
	walk = func(n string) bool {
		if n == b {
			return true
		}
		if seen[n] {
			return false
		}
		seen[n] = true
		for _, f := range peers[n].Fields {
			if f.Type == model.Ref && walk(f.Target) {
				return true
			}
		}
		return false
	}
	return walk(a)
}

// plugSettings: see Plugin.Settings.
func plugSettings(ss ...AnySetting) Option {
	return func(c *config) { c.settings = append(c.settings, ss...) }
}

// settingsFault is why the settings given are refused, nil when none is: a nil one, a bad declaration or a key given twice.
func (c config) settingsFault() error {
	seen := map[string]bool{}
	var errs []error
	for _, s := range c.settings {
		if s == nil || reflect.ValueOf(s).IsNil() {
			errs = append(errs, errors.New("Plugin.Settings is given a nil setting"))
			continue
		}
		d := s.decl()
		switch {
		case d.fault != nil:
			errs = append(errs, d.fault)
		case seen[d.key]:
			errs = append(errs, fmt.Errorf("setting %q is declared twice", d.key))
		}
		seen[d.key] = true
	}
	return errors.Join(errs...)
}

// settingsOf is the snapshot of the app c, nil when it registers no setting (Get then answers the defaults).
func settingsOf(ctx context.Context, c config, st model.Store, rs []model.Resource) (*settingSnap, settingSource, error) {
	if len(c.settings) == 0 {
		return nil, nil, nil
	}
	src, res := c.settingSrc, ""
	if r, ok := c.settingsResource(rs); ok {
		src, res = resSource{st, r.Name}, r.Name
	}
	decls := make([]settingDecl, len(c.settings))
	for i, s := range c.settings {
		decls[i] = s.decl()
	}
	snap, err := pinnedSettingSnap(ctx, decls, src, c.pins)
	if snap != nil {
		snap.res, snap.peers = res, peersOf(rs)
	}
	return snap, src, err
}

// pinSet is the values the deploy pins with Z0_SETTINGS: key and the JSON of its value, each checked by its declaration at the start.
type pinSet map[string]json.RawMessage

// pinsOf reads Z0_SETTINGS, a JSON object of key and value. Each key must be a setting the app declares (with no qualifier) and each
// value must pass its check: the start is refused otherwise. Nothing is stored.
func (c config) pinsOf(env string) (pinSet, error) {
	if strings.TrimSpace(env) == "" {
		return nil, nil
	}
	var m pinSet
	if err := json.Unmarshal([]byte(env), &m); err != nil {
		return nil, fmt.Errorf("Z0_SETTINGS must be a JSON object of setting key and value: %w", err)
	}
	decls := make(map[string]settingDecl, len(c.settings))
	for _, s := range c.settings {
		d := s.decl()
		decls[d.key] = d
	}
	var errs []error
	for k, raw := range m {
		d, ok := decls[k]
		if !ok {
			errs = append(errs, fmt.Errorf("Z0_SETTINGS: %q is no setting of this app", k))
		} else if err := d.check(raw); err != nil {
			errs = append(errs, fmt.Errorf("Z0_SETTINGS: %q %w", k, err))
		}
	}
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return m, errors.Join(errs...)
}

// settingSource is where the values an administrator stored are read from, once at the start; a module that stores them gives one.
type settingSource interface {
	load(ctx context.Context) (map[string]json.RawMessage, error)
}

// settingSnap is the settings of one app: what is declared, and the values stored, each decoded once into its type and held to the
// bounds declared now (a stored value that is outside them or does not decode is not here, and Get answers Default). It is immutable
// but for the swap of the values.
type settingSnap struct {
	decls map[string]settingDecl
	start map[string]any // read at the start: the value of a setting that is not Live
	vals  atomic.Pointer[map[string]any]
	src   settingSource             // where the values are read from (nil: none); [Setting.Committed] reads it
	res   string                    // the resource of the overrides, "" when src is another source
	peers map[string]model.Resource // the resources of the app by name: the rules of the retention settings read their edges
	pin   pinSet                    // Z0_SETTINGS: laid over the stored values at every swap, never stored; nil when none

	mu     sync.Mutex        // guards the two sets below: one entry per key at most, so they do not grow with the values stored
	logged map[string]string // key: the (cut) value of the last refused value logged for it
	unreg  map[any]error     // the settings of a Get that is not registered (one entry per Setting variable): their declFault, checked once
}

// newSettingSnap reads the stored values from src (none when it is nil) for the settings decls.
func newSettingSnap(ctx context.Context, decls []settingDecl, src settingSource) (*settingSnap, error) {
	return pinnedSettingSnap(ctx, decls, src, nil)
}

// pinnedSettingSnap is newSettingSnap with the values pin holds over the stored ones.
func pinnedSettingSnap(ctx context.Context, decls []settingDecl, src settingSource, pin pinSet) (*settingSnap, error) {
	n := &settingSnap{decls: make(map[string]settingDecl, len(decls)), src: src, pin: pin, logged: map[string]string{}, unreg: map[any]error{}}
	for _, d := range decls {
		n.decls[d.key] = d
	}
	var m map[string]json.RawMessage
	if src != nil {
		var err error
		if m, err = src.load(ctx); err != nil {
			return nil, fmt.Errorf("reading the settings: %w", err)
		}
	}
	n.start = n.decode(ctx, m)
	n.vals.Store(&n.start)
	return n, nil
}

// swap makes m the values of the Live settings.
func (n *settingSnap) swap(ctx context.Context, m map[string]json.RawMessage) {
	v := n.decode(ctx, m)
	n.vals.Store(&v)
}

// decode is the values of m that a setting declared now accepts; a refused one is logged, once for a key and value.
func (n *settingSnap) decode(ctx context.Context, m map[string]json.RawMessage) map[string]any {
	out := make(map[string]any, len(m))
	for k, raw := range n.pin { // Default < stored < pin; the start has checked each pin, so it decodes
		if v, err := n.decls[k].decode(raw); err == nil {
			out[k] = v
		}
	}
	for k, raw := range m {
		d, ok := n.decls[k] // a key with a qualifier, or of no setting declared now, is none of Get's
		if _, pinned := n.pin[k]; !ok || pinned {
			continue
		}
		v, err := d.decode(raw)
		if err == nil {
			out[k] = v
			continue
		}
		shown, fault := cut(string(raw), 64), err.Error()
		if d.redacted { // a log line is read by more people than the reveal scope: not the value, nor the bound that names it
			shown, fault = "(redacted)", "outside the declaration"
		}
		n.mu.Lock()
		prev, had := n.logged[k]
		seen := had && prev == shown
		n.logged[k] = shown
		n.mu.Unlock()
		if !seen {
			slog.WarnContext(ctx, "z0: a stored setting is outside the bounds declared now or does not decode: its default is used", "key", k, "value", shown, "fault", fault)
		}
	}
	return out
}

// cut is s of at most n bytes, whole characters, with "..." when it was cut.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

func (n *settingSnap) value(key string, live bool) (any, bool) {
	m := n.start
	if live {
		m = *n.vals.Load()
	}
	v, ok := m[key]
	return v, ok
}

// unregistered answers for a Get of a setting that is not registered with Plugin.Settings: its declFault, checked once (id is the Setting,
// fault its check), and one log line for the first Get of it.
func (n *settingSnap) unregistered(ctx context.Context, key string, id any, fault func() error) error {
	n.mu.Lock()
	err, seen := n.unreg[id]
	if !seen {
		err = fault()
		n.unreg[id] = err
	}
	n.mu.Unlock()
	if !seen && err == nil {
		slog.WarnContext(ctx, "z0: the setting is not registered with Plugin.Settings: its default is used", "key", key)
	}
	return err
}

type settingsCtxKey struct{}

func withSettings(ctx context.Context, n *settingSnap) context.Context {
	return context.WithValue(ctx, settingsCtxKey{}, n)
}

func settingsFrom(ctx context.Context) *settingSnap {
	n, _ := ctx.Value(settingsCtxKey{}).(*settingSnap)
	return n
}

// SettingInfo is what a module that stores settings needs of a declaration: whether it applies at once, and whether its value is for every reader.
type SettingInfo struct {
	Key      string // the declared key, without a qualifier
	Live     bool
	Redacted bool // its value is not for every reader: a module that stores it stamps the row, and a row of the policy hides it from the readers it names
	Pinned   bool // the deploy pinned it (Z0_SETTINGS): a module that stores overrides refuses every write of its row, qualified rows too
}

// LookupSetting is the declaration of key (a qualifier, "@q", is cut), false when the app declares none. It needs the context of a
// request of the app (the Hook's or the Rule's). A module that stores values decides who sees a row by the declaration NOW, never by a copy
// kept in the row.
func LookupSetting(ctx context.Context, key string) (SettingInfo, bool) {
	snap := settingsFrom(ctx)
	if snap == nil {
		return SettingInfo{}, false
	}
	base, _, _ := strings.Cut(key, "@")
	d, ok := snap.decls[base]
	_, pinned := snap.pin[base]
	return SettingInfo{Key: d.key, Live: d.live, Redacted: d.redacted, Pinned: pinned}, ok
}
