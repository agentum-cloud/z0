// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"slices"
	"strings"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Effect is what an [Operation] does to the world.
type Effect string

const (
	EffectRead       Effect = Effect(model.EffectRead)       // it changes nothing
	EffectWrite      Effect = Effect(model.EffectWrite)      // it changes records of the application
	EffectHighImpact Effect = Effect(model.EffectHighImpact) // an action declared HighImpact: a client asks its person first
)

// Result is what an [Operation] answers with on success.
type Result string

const (
	ResultNone   Result = "none"   // no record: a delete answers no body, an upload the metadata of the file
	ResultRecord Result = "record" // one record
	ResultPage   Result = "page"   // a page of records
	ResultFile   Result = "file"   // the bytes of a file
	ResultBatch  Result = "batch"  // the results of a batch
)

var results = [...]Result{model.ResultNone: ResultNone, model.ResultRecord: ResultRecord, model.ResultPage: ResultPage, model.ResultFile: ResultFile, model.ResultBatch: ResultBatch}

// ResourceName is the name of the resource of s, what [Operation.Resource] carries: APIKey is "api_key". It is "" for a type with no
// name. A schema [New] refuses has a name too.
func ResourceName(s Interface) string {
	r, _, _ := resourceOf(s) // its errors are those of the declaration, which New reports
	return r.Name
}

// TableName is the name of the table that holds the records of s, "order_lines" for OrderLine, and "" for a schema with none to write to: a type with no
// name, an Unstored resource, and a Private one, whose table is its module's alone. It asks nothing of the other resources, so code that writes SQL for a
// table (an audit trigger) needs no list that holds the target of every edge.
func TableName(s Interface) string {
	r, _, _ := resourceOf(s) // its errors are those of the declaration, which New reports
	if r.Unstored || r.Private {
		return ""
	}
	return r.Plural
}

// Columns lists the columns of s: those z0 adds to every table (id, version, created_at, updated_at, created_by, updated_by, created_kind and
// created_via; the two of a delete are left out), then the declared fields and the edges (customer_id, its Target the resource it points to),
// and last the Secrets, each marked Secret, so that code that copies the columns of a record (an audit trigger) leaves them out. A schema with
// Writers() also lists writers, the name a condition reads, which is no column: the column is z0_writers. The error is that of a schema [New]
// would refuse by its type or a builder.
func Columns(s Interface) ([]FieldInfo, error) {
	r, _, err := resourceOf(s)
	if err != nil {
		return nil, err
	}
	var out []FieldInfo
	for _, v := range r.Vocabulary() {
		f, _ := r.Field(v.Name) // the zero Field for a system column, which has no scale
		out = append(out, FieldInfo{Name: v.Name, Kind: v.Kind, Enum: len(v.Enum) > 0, Scale: f.Scale, Target: f.Target})
	}
	for _, f := range r.Fields {
		if f.Secret {
			out = append(out, FieldInfo{Name: f.Name, Kind: model.Types[f.Type].Name, Secret: true})
		}
	}
	return out, nil
}

// Operation is one thing the API can do, read as data: the same row the routes, the OpenAPI description and the hypermedia controls
// are made from.
type Operation struct {
	Resource   string   `json:"resource,omitempty"` // the resource's name ("order"), "" for batch
	Name       string   `json:"name"`               // "update", "approve"; with the resource, the key "order.update"
	ID         string   `json:"id"`                 // the operationId of OpenAPI
	Method     string   `json:"method"`             // "GET"
	Path       string   `json:"path"`               // "/orders/{id}/approve"
	Effect     Effect   `json:"effect"`             // read, write or high_impact
	Op         Op       `json:"op,omitempty"`       // what the rule of the resource is asked for it; "" for batch and an upload
	Result     Result   `json:"result"`             // what a success answers with
	Scope      string   `json:"scope,omitempty"`    // the scope a token needs ("orders:approve"), "" for batch, which needs those of its operations
	From       []string `json:"from,omitempty"`     // of an action: the values of its field it starts from, empty for an action from any value
	To         string   `json:"to,omitempty"`       // of an action: the value it ends in, "" when the body chooses it
	Input      []string `json:"input,omitempty"`    // of an action: the fields its body may set
	Sets       string   `json:"sets,omitempty"`     // of an action: the Enum field it changes
	Idempotent bool     `json:"idempotent"`         // takes an Idempotency-Key
	IfMatch    bool     `json:"if_match"`           // takes an If-Match
	Flow       []string `json:"flow,omitempty"`     // what a flow may do with it: "start" from it, call it in a "step"; empty for neither
	Errors     []string `json:"errors"`             // the codes of the problem documents it can answer, sorted; one may be added

	Label        string          `json:"label"`                   // the row's summary in words ("Approve order")
	Description  string          `json:"description,omitempty"`   // of an action, its Comment, else the resource's Comment, else ""
	Group        string          `json:"group,omitempty"`         // the resource, "" for batch
	Fields       []FormField     `json:"fields,omitempty"`        // the input form: the _fields entries of the hypermedia documents for this operation, their href from the root of the service; none when it has no body, and for batch and evaluate
	Query        []FormField     `json:"query,omitempty"`         // of an operation that answers a page: the fields of the search control (the filters, sort, limit), as the hypermedia list offers them to a person who may list everything
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`  // the JSON Schema of the body, nil when the operation takes none; every $ref inlined, but the recursive entries of a grammar, which are its own $defs
	OutputSchema json.RawMessage `json:"output_schema,omitempty"` // the JSON Schema of a success answer (the record, a page, the batch answer), nil for none; every $ref inlined
	Outputs      []string        `json:"outputs"`                 // the ports of the node: always "ok" and "error"; error carries the problem document, its code one of Errors
	Route        bool            `json:"route,omitempty"`         // the row of a plugin's route behind the token that overrides no action (its Scope is "routes:<ID>"), given by Operations when the options name the plugin; it is no resource's operation: Resource is "", and the catalogue leaves it out
}

// FormField is one field of the form of an [Operation]: an entry of the _fields of the hypermedia documents, with the same JSON names.
type FormField struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Options     any      `json:"options,omitempty"` // an Enum's values, or {"href", "value"} for the choices of an edge, and in a search field {"href", "value", "search"}: the list of the target, the member to send, the _contains parameter of its title (absent: none)
	List        bool     `json:"list,omitempty"`    // of a search field: the client sends a comma list, minItems to maxItems values
	MinItems    int      `json:"minItems,omitempty"`
	MaxItems    int      `json:"maxItems,omitempty"`
	MinLength   *int     `json:"minLength,omitempty"`
	MaxLength   *int     `json:"maxLength,omitempty"`
	Minimum     any      `json:"minimum,omitempty"`
	Maximum     any      `json:"maximum,omitempty"`
	WriteOnly   bool     `json:"writeOnly,omitempty"`
	ReadOnly    bool     `json:"readOnly,omitempty"`
	Immutable   bool     `json:"immutable,omitempty"`
	Description string   `json:"description,omitempty"`
	Strict      bool     `json:"strict,omitempty"`    // an Enum that changes only by the actions that name it
	Precision   int      `json:"precision,omitempty"` // of a Decimal: the digits in all
	Scale       *int     `json:"scale,omitempty"`     // of a Decimal: the digits after the point, 0 included
	Accept      []string `json:"accept,omitempty"`    // of a File: the media types it takes
	MaxSize     int64    `json:"maxSize,omitempty"`   // of a File: the most bytes
	Label       string   `json:"label,omitempty"`     // the name of the field in words for people
	Title       bool     `json:"title,omitempty"`     // the field that names a record of the resource
}

// Operations lists every operation of schemas, the batch included, ordered by path and method as the OpenAPI description lists
// them. The schemas are checked as [New] checks them, with the same errors. The options are those of the app, [WithPlugin] chiefly: they add a
// row (Route true, Scope "routes:<ID>") for each route behind the token that overrides no action, the one source of a route's scope.
func Operations(schemas []Interface, opts ...Option) ([]Operation, error) {
	rs, err := resources(schemas)
	if err != nil {
		return nil, err
	}
	var c config
	for _, o := range opts {
		o(&c)
	}
	rs = new(config).judged(c.mounted(rs)) // with core's hooks and the routes of the plugins, as the app serves them
	if err := c.validateScopeDescriptions(rs); err != nil {
		return nil, wrongSetup(err)
	}
	out, err := operationsOf(rs, c.batchOverrides(rs)...)
	if err != nil {
		return nil, err
	}
	out = append(out, c.routeOperations(rs)...)
	slices.SortStableFunc(out, byPath)
	return out, nil
}

// byPath orders operations by path and method, as the OpenAPI description lists them.
func byPath(a, b Operation) int { return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method) }

// operationsOf is Operations of the linked resources rs; opts are the overrides of the document (config.batchOverrides), which decide what
// the batch node holds.
func operationsOf(rs []model.Resource, opts ...rest.Option) ([]Operation, error) {
	nodes, err := rest.Nodes(rs, opts...)
	if err != nil {
		return nil, err
	}
	uses := fl.Uses(rs)
	var out []Operation
	for _, r := range rs {
		if !r.Routed() { // no route: its vocabulary is in the catalogue's resources only
			continue
		}
		for _, o := range model.Catalogue(r) {
			op := publicOperation(&r, "/"+r.Plural+o.Path, o, nodes[o.ID])
			op.Flow = uses[o.ID]
			out = append(out, op)
		}
	}
	b := model.BatchOperation(rs)
	out = append(out, publicOperation(nil, "/batch", b, nodes[b.ID]))
	slices.SortStableFunc(out, byPath)
	return out, nil
}

func publicOperation(r *model.Resource, path string, o model.Operation, n rest.Node) Operation {
	op := Operation{Name: o.Name, ID: o.ID, Method: o.Method, Path: path, Effect: Effect(o.Effect), Op: o.Op, Result: results[o.Result], Scope: o.Scope,
		From: slices.Clone(o.From), To: o.To, Idempotent: o.Idempotent, IfMatch: o.Version, Errors: slices.Clone(o.Errors),
		Label: o.Summary, InputSchema: n.Input, OutputSchema: n.Output, Outputs: []string{"ok", "error"}}
	if r != nil {
		op.Resource, op.Group, op.Description = r.Name, r.Name, r.Comment
	}
	if o.Action != nil {
		op.Input, op.Sets = slices.Clone(o.Action.Input), o.Action.Field
		if s := o.Action.Served; s != nil {
			op.Input = nil
			for _, f := range s.Body {
				op.Input = append(op.Input, f.Name)
			}
		}
		if o.Action.Comment != "" {
			op.Description = o.Action.Comment
		}
	}
	op.Fields, op.Query = formFields(n.Fields), formFields(n.Query)
	return op
}

// compactOperation is the row of /catalogue.json?view=compact: what names an operation and what it takes, with no schema. input and
// query are the names of the fields of its form and of its search control; an empty member is left out.
func compactOperation(o Operation) map[string]any {
	row := map[string]any{"id": o.ID, "name": o.Name, "method": o.Method, "path": o.Path, "effect": o.Effect}
	set := func(k string, v []string) {
		if len(v) > 0 {
			row[k] = v
		}
	}
	names := func(fs []FormField) (out []string) {
		for _, f := range fs {
			out = append(out, f.Name)
		}
		return out
	}
	set("input", names(o.Fields))
	set("query", names(o.Query))
	set("from", o.From)
	set("flow", o.Flow)
	if o.Resource != "" {
		row["resource"] = o.Resource
		row["scope"] = o.Scope
	}
	if o.To != "" {
		row["to"] = o.To
	}
	return row
}

// formFields reads the entries of a hypermedia document as the struct that names their members.
func formFields(docs []map[string]any) (out []FormField) {
	for _, d := range docs {
		var f FormField
		b, _ := json.Marshal(d)
		_ = json.Unmarshal(b, &f) // the entries are made of JSON types
		out = append(out, f)
	}
	return out
}
