// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// The codes of the validator. Every fault is a z0.FieldError whose Field is the JSON pointer into the record ("/definition/nodes/3/retry/max")
// and whose Detail says what is allowed; one answer holds every fault, not the first.
const (
	faultSyntax        = "syntax"
	faultDuplicateKey  = "duplicate_key"
	faultUnknownMember = "unknown_member"
	faultSchema        = "schema"
	faultTooLarge      = "too_large"
	faultBadName       = "bad_name"
	faultDuplicateName = "duplicate_name"
	faultAfterNotEarly = "after_not_earlier"
	faultUnknownNode   = "unknown_node"
	faultRetryNoMax    = "retry_unbounded"
	faultRetryMax      = "retry_max"
	faultWaitNoTimeout = "wait_no_timeout"
	faultBadDuration   = "bad_duration"
	faultTargetNotLit  = "target_not_literal"
	faultUnknownTarget = "unknown_target"
	faultCompMany      = "compensate_many"
	faultCompOnWait    = "compensate_on_wait"
	faultSwitchCases   = "switch_cases"
	faultSwitchNoDef   = "switch_no_default"
	faultThenNotLater  = "then_not_later"
	faultNotSupported  = "not_supported"
	faultUnknownFunc   = "unknown_function"
	faultUnknownConn   = "unknown_connection"
)

const (
	maxBytes    = 256 << 10
	maxNodes    = 100
	maxUI       = 4 << 10
	maxNote     = 2000
	maxDuration = 90 * 24 * time.Hour
	base        = "/definition"
)

var (
	nodeName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	duration = regexp.MustCompile(`^([0-9]{1,9}h)?([0-9]{1,9}m)?([0-9]{1,9}s)?$`)
	kinds    = []string{"call", "wait", "switch", "fn"}
	inKinds  = []string{"string", "int", "bool", "time", "date", "decimal", "text"}
	common   = []string{"name", "kind", "after", "disabled", "ui", "note", "sample", "connection", "retry", "timeout", "on_error", "compensate"}
	byKind   = map[string][]string{"call": {"target", "input"}, "wait": {"delay", "for"}, "switch": {"cases", "default"}, "fn": {"func", "input"}}
)

// moduleResources are the resources of this module: never the target of a node.
var moduleResources = []string{"flow", "flow_version", "flow_run", "flow_step", "flow_connection", "flow_task", "flow_trigger"}

// functions are the names an fn node may call. ponytail: empty until the functions are registered (a later story), so every fn is refused.
var functions = map[string]struct{}{}

// Validate checks a definition against the catalogue of the app (the one Schemas holds) and returns every fault, each a z0.FieldError at its
// JSON pointer under /definition, joined; nil when the definition is valid. It cannot look up the connections a node names: saving does.
func Validate(def []byte) error {
	c, _ := current()
	if c == nil {
		return errors.New("flow: the app did not build its schemas with flow.Schemas, so a definition cannot be checked")
	}
	fs, _, _ := check(def, c, nil)
	errs := make([]error, len(fs))
	for i, f := range fs {
		errs[i] = f
	}
	return errors.Join(errs...)
}

// plan is what a valid definition calls and reads: the operations of its targets and compensations, of the resource a wait looks at (list) and of the
// trigger record (get), sorted and unique by name, and the connections its nodes name.
type plan struct {
	ops   []z0.Operation
	conns []string // the connections the nodes name, sorted and unique
}

type checker struct {
	c     *catalogue
	conn  func(name string) (bool, error)
	errs  []z0.FieldError
	err   error
	ops   map[string]z0.Operation
	conns map[string]struct{}
	names map[string]int
	on    []z0.FieldInfo
	decl  z0.Decl
}

func (v *checker) fail(at, code, detail string) {
	v.errs = append(v.errs, z0.FieldError{Field: at, Code: code, Detail: detail})
}

func esc(s string) string { return strings.NewReplacer("~", "~0", "/", "~1").Replace(s) }

// check reads a definition: every fault, and what it calls. conn says whether a connection of that name exists (nil: not asked); its error is
// the database's and is returned as it is.
func check(def []byte, c *catalogue, conn func(string) (bool, error)) ([]z0.FieldError, *plan, error) {
	v := &checker{c: c, conn: conn, ops: map[string]z0.Operation{}, conns: map[string]struct{}{}, names: map[string]int{}, decl: z0.Decl{"actor": {{Name: "id", Kind: "string"}, {Name: "kind", Kind: "string"}}}}
	switch {
	case len(def) > maxBytes:
		v.fail(base, faultTooLarge, "at most 262144 bytes")
	case !json.Valid(def):
		v.fail(base, faultSyntax, "not one JSON value")
	default:
		dec := json.NewDecoder(bytes.NewReader(def))
		dec.UseNumber()
		var root any
		if err := dec.Decode(&root); err != nil {
			v.fail(base, faultSyntax, "not one JSON value")
			break
		}
		if dups(json.NewDecoder(bytes.NewReader(def)), base, func(at string) { v.fail(at, faultDuplicateKey, "a member name appears once in an object") }) != nil {
			v.fail(base, faultSyntax, "not one JSON value")
			break
		}
		v.top(root)
	}
	if v.err != nil || len(v.errs) > 0 {
		return v.errs, nil, v.err
	}
	p := &plan{}
	for _, o := range v.ops {
		p.ops = append(p.ops, o)
	}
	p.conns = slices.Sorted(mapsKeysOf(v.conns))
	sort.Slice(p.ops, func(i, j int) bool { return p.ops[i].Resource+"."+p.ops[i].Name < p.ops[j].Resource+"."+p.ops[j].Name })
	return nil, p, nil
}

// dups reports every member name that an object of the document holds twice, at the pointer of its second appearance.
func dups(dec *json.Decoder, at string, out func(string)) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	if d == '{' {
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			k, _ := kt.(string)
			child := at + "/" + esc(k)
			if seen[k] {
				out(child)
			}
			seen[k] = true
			if err := dups(dec, child, out); err != nil {
				return err
			}
		}
	} else {
		for i := 0; dec.More(); i++ {
			if err := dups(dec, at+"/"+strconv.Itoa(i), out); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token()
	return err
}

// members refuses the members of o that the grammar does not have.
func (v *checker) members(o map[string]any, at string, allowed ...string) {
	for _, k := range slices.Sorted(mapsKeys(o)) {
		if !slices.Contains(allowed, k) {
			v.fail(at+"/"+esc(k), faultUnknownMember, "allowed: "+strings.Join(allowed, " "))
		}
	}
}

func mapsKeysOf(m map[string]struct{}) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func mapsKeys(o map[string]any) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range o {
			if !yield(k) {
				return
			}
		}
	}
}

// str reads a member that is a string; a member of another type is a fault and a missing one is not (the caller says when it is required).
func (v *checker) str(o map[string]any, k, at string) (string, bool) {
	x, ok := o[k]
	if !ok {
		return "", false
	}
	s, ok := x.(string)
	if !ok {
		v.fail(at+"/"+k, faultSchema, "allowed: a string")
	}
	return s, ok
}

func (v *checker) top(root any) {
	o, ok := root.(map[string]any)
	if !ok {
		v.fail(base, faultSchema, "allowed: an object")
		return
	}
	v.members(o, base, "schema", "on", "input", "nodes")
	if n, ok := o["schema"].(json.Number); !ok || n.String() != "1" {
		v.fail(base+"/schema", faultSchema, "allowed: 1 (required)")
	}
	if on, ok := v.str(o, "on", base); ok {
		fs, known := v.c.fields[on]
		switch {
		case slices.Contains(moduleResources, on):
			v.read(base+"/on", on, "get") // refused
		case !known:
			v.fail(base+"/on", faultUnknownTarget, "allowed: a resource of the app")
		case v.read(base+"/on", on, "get"):
			v.on = fs
			v.decl["trigger"] = fs
		}
	}
	if in, ok := o["input"]; ok {
		v.input(in)
	}
	nodes, ok := o["nodes"].([]any)
	switch {
	case !ok:
		v.fail(base+"/nodes", faultSchema, "allowed: a list of 1 to 100 nodes (required)")
		return
	case len(nodes) == 0:
		v.fail(base+"/nodes", faultSchema, "allowed: a list of 1 to 100 nodes (required)")
		return
	case len(nodes) > maxNodes:
		v.fail(base+"/nodes", faultTooLarge, "allowed: at most 100 nodes")
		nodes = nodes[:maxNodes]
	}
	for i, n := range nodes { // the names first: a node may only name an earlier one, and a fault says whether the name is absent or only not earlier
		if m, ok := n.(map[string]any); ok {
			if s, ok := m["name"].(string); ok {
				if _, dup := v.names[s]; dup {
					v.fail(base+"/nodes/"+strconv.Itoa(i)+"/name", faultDuplicateName, "a node name appears once")
				} else {
					v.names[s] = i
				}
			}
		}
	}
	for i, n := range nodes {
		v.node(i, n)
	}
}

func (v *checker) input(in any) {
	list, ok := in.([]any)
	if !ok {
		v.fail(base+"/input", faultSchema, "allowed: a list of {name, kind}")
		return
	}
	var fs []z0.FieldInfo
	for i, x := range list {
		at := base + "/input/" + strconv.Itoa(i)
		o, ok := x.(map[string]any)
		if !ok {
			v.fail(at, faultSchema, "allowed: {name, kind}")
			continue
		}
		v.members(o, at, "name", "kind")
		name, _ := o["name"].(string)
		kind, _ := o["kind"].(string)
		if !nodeName.MatchString(name) {
			v.fail(at+"/name", faultBadName, "allowed: [a-z][a-z0-9_]{0,39}")
		}
		if !slices.Contains(inKinds, kind) {
			v.fail(at+"/kind", faultSchema, "allowed: "+strings.Join(inKinds, " "))
		}
		fs = append(fs, z0.FieldInfo{Name: name, Kind: kind})
	}
	v.decl["input"] = fs
}

// dur reads a duration: hours, minutes and seconds only, more than zero and at most 90 days.
func (v *checker) dur(at string, x any) {
	s, ok := x.(string)
	if ok && s != "" && duration.MatchString(s) {
		if d, err := time.ParseDuration(s); err == nil && d > 0 && d <= maxDuration {
			return
		}
	}
	v.fail(at, faultBadDuration, "allowed: hours, minutes and seconds (1h30m, 45s), more than zero and at most 2160h")
}

// subject is the declaration a condition judges against: the slots of the definition, and the fields its atoms test.
func (v *checker) subject(fs []z0.FieldInfo) z0.Decl {
	d := make(z0.Decl, len(v.decl)+1)
	for k, x := range v.decl {
		d[k] = x
	}
	if fs != nil {
		d[z0.SubjectSlot] = fs
	}
	return d
}

// cond reads and checks a condition at its pointer; every fault is the condition's own, moved under the node's pointer.
func (v *checker) cond(at string, x any, decl z0.Decl) {
	b, err := json.Marshal(x)
	if err == nil {
		var c z0.Condition
		if c, err = z0.ParseCondition(b); err == nil {
			err = c.Check(decl, z0.ModeFlow)
		}
	}
	v.condFaults(at, err, false)
}

// condFaults moves the faults of a condition error under at; flat puts every one at at itself (the condition was made up from a call's input).
func (v *checker) condFaults(at string, err error, flat bool) {
	var ce *z0.ConditionError
	if !errors.As(err, &ce) {
		if err != nil {
			v.fail(at, faultSchema, "allowed: a condition")
		}
		return
	}
	for _, f := range ce.Faults {
		if flat {
			v.fail(at, f.Code, f.Detail)
		} else {
			v.fail(at+f.Field, f.Code, f.Detail)
		}
	}
}

// target reads {"resource", "control"}: both literal, and an operation of the catalogue. It returns the operation.
func (v *checker) target(at string, x any) (z0.Operation, bool) {
	o, ok := x.(map[string]any)
	if !ok {
		v.fail(at, faultSchema, `allowed: {"resource": ..., "control": ...}`)
		return z0.Operation{}, false
	}
	v.members(o, at, "resource", "control")
	var s [2]string
	good := true
	for i, k := range []string{"resource", "control"} {
		switch t := o[k].(type) {
		case string:
			s[i] = t
		case nil:
			v.fail(at, faultSchema, k+" is required")
			good = false
		case map[string]any:
			v.fail(at+"/"+k, faultTargetNotLit, "allowed: a literal name, never a reference")
			good = false
		default:
			v.fail(at+"/"+k, faultSchema, "allowed: a string")
			good = false
		}
	}
	if !good {
		return z0.Operation{}, false
	}
	if slices.Contains(moduleResources, s[0]) { // enforced before any lookup: whatever the catalogue holds, a flow never calls the module's own resources
		v.fail(at, faultUnknownTarget, "the flow module's own resources cannot be called by a flow")
		return z0.Operation{}, false
	}
	op, ok := v.c.ops[s[0]+"."+s[1]]
	if !ok {
		v.fail(at, faultUnknownTarget, "allowed: a control of the app, as resource and control")
	}
	return op, ok
}

// read says a flow reads the resource with its control (a wait looks at the list, the trigger is one get): the operation joins what the version calls, so
// the digest, the allow-list and the scopes of the publisher cover it. The module's own resources are refused before any lookup.
func (v *checker) read(at, res, control string) bool {
	if slices.Contains(moduleResources, res) {
		v.fail(at, faultUnknownTarget, "the flow module's own resources cannot be read by a flow")
		return false
	}
	op, ok := v.c.ops[res+"."+control]
	if !ok {
		v.fail(at, faultUnknownTarget, "allowed: a resource of the app that has a "+control+" control")
		return false
	}
	v.ops[res+"."+control] = op
	return true
}

// ref reads the name of a node that must come after node i (earlier false) or before it (earlier true): a fault says whether the name is
// absent or only on the wrong side, so the order is the topological order and a cycle cannot be written.
func (v *checker) ref(at string, x any, i int, earlier bool, code string) {
	s, ok := x.(string)
	if !ok {
		v.fail(at, faultSchema, "allowed: the name of a node")
		return
	}
	side := "after"
	if earlier {
		side = "before"
	}
	switch j, known := v.names[s]; {
	case !known:
		v.fail(at, faultUnknownNode, "allowed: the name of a node of the list")
	case earlier && j >= i, !earlier && j <= i:
		v.fail(at, code, "allowed: a node "+side+" this one in the list")
	}
}

func (v *checker) node(i int, x any) {
	at := base + "/nodes/" + strconv.Itoa(i)
	o, ok := x.(map[string]any)
	if !ok {
		v.fail(at, faultSchema, "allowed: an object")
		return
	}
	kind, _ := v.str(o, "kind", at)
	if _, has := o["kind"]; !has {
		v.fail(at, faultSchema, "kind is required: "+strings.Join(kinds, " "))
	} else if kind != "" && !slices.Contains(kinds, kind) {
		v.fail(at+"/kind", faultNotSupported, "allowed: "+strings.Join(kinds, " "))
	}
	if slices.Contains(kinds, kind) {
		v.members(o, at, append(slices.Clone(common), byKind[kind]...)...)
	}
	name, has := v.str(o, "name", at)
	if !has && o["name"] == nil {
		v.fail(at, faultSchema, "name is required")
	} else if !nodeName.MatchString(name) || name == "fail" || name == "continue" {
		v.fail(at+"/name", faultBadName, "allowed: [a-z][a-z0-9_]{0,39}, not fail or continue")
	}
	v.after(at, o, i)
	v.extras(at, o)
	var target z0.Operation
	var hasTarget bool
	switch kind {
	case "call":
		target, hasTarget = v.call(at, o)
	case "wait":
		v.wait(at, o)
	case "switch":
		v.switchNode(at, o, i)
	case "fn":
		v.fn(at, o)
	}
	var subj []z0.FieldInfo
	if hasTarget {
		subj = v.c.fields[target.Resource]
	}
	if r, ok := o["retry"]; ok {
		v.retry(at+"/retry", r, v.subject(subj))
	}
	if t, ok := o["timeout"]; ok {
		v.dur(at+"/timeout", t)
	}
	if e, ok := o["on_error"]; ok {
		if s, _ := e.(string); s != "fail" && s != "continue" {
			v.ref(at+"/on_error", e, i, false, faultThenNotLater)
		}
	}
	if c, ok := o["compensate"]; ok {
		v.compensate(at+"/compensate", c, kind)
	}
	if hasTarget && name != "" { // a later node may read what this one answered
		v.decl["steps."+name] = v.c.fields[target.Resource]
	}
}

func (v *checker) after(at string, o map[string]any, i int) {
	a, ok := o["after"]
	if !ok {
		return
	}
	list, ok := a.([]any)
	if !ok {
		v.fail(at+"/after", faultSchema, "allowed: a list of earlier node names")
		return
	}
	for k, x := range list {
		v.ref(at+"/after/"+strconv.Itoa(k), x, i, true, faultAfterNotEarly)
	}
}

// extras reads the members every kind has: disabled, ui, note, sample, connection.
func (v *checker) extras(at string, o map[string]any) {
	if d, ok := o["disabled"]; ok {
		if _, isBool := d.(bool); !isBool {
			v.fail(at+"/disabled", faultSchema, "allowed: true or false")
		}
	}
	for _, k := range []string{"ui", "sample"} {
		if x, ok := o[k]; ok {
			if _, isObj := x.(map[string]any); !isObj {
				v.fail(at+"/"+k, faultSchema, "allowed: an object")
			} else if b, _ := json.Marshal(x); k == "ui" && len(b) > maxUI {
				v.fail(at+"/ui", faultTooLarge, "allowed: at most 4096 bytes")
			}
		}
	}
	if s, ok := v.str(o, "note", at); ok && len(s) > maxNote {
		v.fail(at+"/note", faultTooLarge, "allowed: at most 2000 characters")
	}
	if s, ok := v.str(o, "connection", at); ok {
		v.conns[s] = struct{}{}
		if v.conn != nil && v.err == nil {
			found, err := v.conn(s)
			if err != nil {
				v.err = err
			} else if !found {
				v.fail(at+"/connection", faultUnknownConn, "allowed: the name of a connection of the app")
			}
		}
	}
}

func (v *checker) call(at string, o map[string]any) (z0.Operation, bool) {
	t, ok := o["target"]
	if !ok {
		v.fail(at, faultSchema, "target is required")
		return z0.Operation{}, false
	}
	op, good := v.target(at+"/target", t)
	if good {
		v.ops[op.Resource+"."+op.Name] = op
	}
	if in, ok := o["input"]; ok {
		m, isObj := in.(map[string]any)
		if !isObj {
			v.fail(at+"/input", faultSchema, "allowed: an object of field: value")
			return op, good
		}
		for _, k := range slices.Sorted(mapsKeys(m)) {
			if !good { // with no known target no field can be checked
				continue
			}
			v.callField(at+"/input/"+esc(k), k, m[k], op.Resource)
		}
	}
	return op, good
}

// callField checks a value a call gives to a field of its target as the condition "the field is equal to the value" is checked: it must be
// a field of the target, of a kind the value fits, and a reference must name a slot that is declared.
func (v *checker) callField(at, field string, val any, resource string) {
	b, err := json.Marshal(map[string]any{"field": field, "eq": val})
	if err == nil {
		var c z0.Condition
		if c, err = z0.ParseCondition(b); err == nil {
			err = c.Check(v.subject(v.c.fields[resource]), z0.ModeFlow)
		}
	}
	v.condFaults(at, err, true)
}

func (v *checker) wait(at string, o map[string]any) {
	d, hasDelay := o["delay"]
	f, hasFor := o["for"]
	if hasDelay == hasFor {
		v.fail(at, faultSchema, "allowed: delay or for, one of them")
	}
	if hasDelay {
		v.dur(at+"/delay", d)
	}
	if !hasFor {
		return
	}
	if _, ok := o["timeout"]; !ok {
		v.fail(at, faultWaitNoTimeout, "a wait for a condition names a timeout")
	}
	fo, ok := f.(map[string]any)
	if !ok {
		v.fail(at+"/for", faultSchema, `allowed: {"resource": ..., "where": <condition>}`)
		return
	}
	v.members(fo, at+"/for", "resource", "where")
	res, _ := v.str(fo, "resource", at+"/for")
	fs, known := v.c.fields[res]
	switch {
	case slices.Contains(moduleResources, res):
		v.read(at+"/for/resource", res, "list") // refused
		known = false
	case !known:
		v.fail(at+"/for/resource", faultUnknownTarget, "allowed: a resource of the app")
	default:
		known = v.read(at+"/for/resource", res, "list")
	}
	w, ok := fo["where"]
	if !ok {
		v.fail(at+"/for", faultSchema, "where is required")
		return
	}
	if known {
		v.cond(at+"/for/where", w, v.subject(fs))
	}
}

func (v *checker) switchNode(at string, o map[string]any, i int) {
	cases, ok := o["cases"].([]any)
	if !ok || len(cases) == 0 || len(cases) > 16 {
		v.fail(at+"/cases", faultSwitchCases, "allowed: 1 to 16 cases")
		cases = nil
	}
	for k, x := range cases {
		cat := at + "/cases/" + strconv.Itoa(k)
		co, ok := x.(map[string]any)
		if !ok {
			v.fail(cat, faultSchema, `allowed: {"when": <condition>, "then": <later node>}`)
			continue
		}
		v.members(co, cat, "when", "then")
		if w, ok := co["when"]; ok {
			v.cond(cat+"/when", w, v.subject(v.on))
		} else {
			v.fail(cat, faultSchema, "when is required")
		}
		if t, ok := co["then"]; ok {
			v.ref(cat+"/then", t, i, false, faultThenNotLater)
		} else {
			v.fail(cat, faultSchema, "then is required")
		}
	}
	if d, ok := o["default"]; !ok {
		v.fail(at, faultSwitchNoDef, "allowed: a default naming a later node (required)")
	} else {
		v.ref(at+"/default", d, i, false, faultThenNotLater)
	}
}

func (v *checker) fn(at string, o map[string]any) {
	name, ok := v.str(o, "func", at)
	if !ok && o["func"] == nil {
		v.fail(at, faultSchema, "func is required")
		return
	}
	if _, known := functions[name]; ok && !known {
		v.fail(at+"/func", faultUnknownFunc, "allowed: a registered function")
	}
	// ponytail: the input of an fn is read where the functions are registered; none are yet, so every fn is refused above.
}

func (v *checker) retry(at string, x any, decl z0.Decl) {
	o, ok := x.(map[string]any)
	if !ok {
		v.fail(at, faultSchema, `allowed: {"max": 1..10, "until": <condition>, "backoff": <duration>}`)
		return
	}
	v.members(o, at, "max", "until", "backoff")
	m, has := o["max"]
	switch n, isNum := m.(json.Number); {
	case !has:
		v.fail(at, faultRetryNoMax, "allowed: a max of 1..10 (required)")
	case !isNum:
		v.fail(at+"/max", faultRetryMax, "allowed: 1..10")
	default:
		if k, err := strconv.Atoi(n.String()); err != nil || k < 1 || k > 10 {
			v.fail(at+"/max", faultRetryMax, "allowed: 1..10")
		}
	}
	if u, ok := o["until"]; ok {
		v.cond(at+"/until", u, decl)
	}
	if b, ok := o["backoff"]; ok {
		v.dur(at+"/backoff", b)
	}
}

func (v *checker) compensate(at string, x any, kind string) {
	if _, many := x.([]any); many {
		v.fail(at, faultCompMany, "allowed: one compensation, an object")
		return
	}
	if kind != "call" {
		v.fail(at, faultCompOnWait, "allowed: a compensation on a call node only")
		return
	}
	if op, ok := v.target(at, x); ok {
		v.ops[op.Resource+"."+op.Name] = op
	}
}
