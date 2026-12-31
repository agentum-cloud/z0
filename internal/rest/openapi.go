// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/version"
)

type obj = map[string]any

// unanswered is the problem codes a service of rs cannot answer with. action_refused stays where there is an action: the answer's own code only of
// an outbox action, it is the code of an item of errors for any other.
func unanswered(rs []model.Resource, bearer bool) []string {
	var omit []string
	none := func(has func(model.Resource) bool, codes ...string) {
		if !slices.ContainsFunc(rs, has) {
			omit = append(omit, codes...)
		}
	}
	none(func(r model.Resource) bool { return len(r.Inbound) > 0 }, model.CodeReferenced, model.CodeUnknownReference)
	none(func(r model.Resource) bool {
		return slices.ContainsFunc(r.Fields, func(f model.Field) bool { return f.Type == model.Ref && f.Target == r.Name })
	}, model.CodeChainTooDeep)
	if !bearer {
		omit = append(omit, model.CodeUnauthorized, model.CodeInsufficientUserAuthentication)
	}
	none(func(r model.Resource) bool { return r.Hook != nil }, model.CodeHookRefused)
	none(func(r model.Resource) bool { return len(r.Actions) > 0 }, model.CodeActionRefused)
	none(model.Resource.OnOutbox, model.CodeStale)
	return omit
}

// OpenAPI returns the OpenAPI 3.1 document of rs as indented JSON. The output
// is deterministic: encoding/json sorts map keys. Its operations are those of
// the operations table.
func OpenAPI(rs []model.Resource, opts ...Option) ([]byte, error) {
	if err := model.ValidateAll(rs); err != nil {
		return nil, err
	}
	cfg, err := newOptions(opts)
	if err != nil {
		return nil, err
	}
	rs = model.Link(rs)
	omit := unanswered(rs, cfg.bearer)
	fieldCodes := model.FieldCodes
	for code, has := range map[string]func(model.Resource, model.Field) bool{
		model.CodeImmutable: func(r model.Resource, f model.Field) bool { // an Immutable field, or the Input of an action r.Only gives (onlyFault)
			return f.Immutable || slices.ContainsFunc(r.Actions, func(m model.Action) bool {
				_, only := r.ActionOwner(m.Name)
				return only && slices.Contains(m.Input, f.Name)
			})
		},
		model.CodeGenerated: func(_ model.Resource, f model.Field) bool { return f.Given() }, // a Digest resource's created_at answers it too, and it has a Digest field
		model.CodeTooDeep:   func(_ model.Resource, f model.Field) bool { return f.Type == model.JSON },
	} {
		if !slices.ContainsFunc(rs, func(r model.Resource) bool {
			return slices.ContainsFunc(r.Fields, func(f model.Field) bool { return has(r, f) })
		}) {
			fieldCodes = slices.DeleteFunc(slices.Clone(fieldCodes), func(c string) bool { return c == code })
		}
	}
	if !model.HasFile(rs) {
		fieldCodes = slices.DeleteFunc(slices.Clone(fieldCodes), func(c string) bool { return c == model.CodeFileUnavailable })
	}
	paths, schemas := obj{}, obj{}
	for _, r := range rs {
		if !r.Routed() { // no path and no record schema
			continue
		}
		schema := model.Schema(r)
		if r.Name == model.ResDecisionVersion {
			text := obj{"type": "string"}
			names := obj{"type": "array", "items": text}
			dependency := obj{"type": "array", "items": obj{"type": "object", "properties": obj{"name": text, "operation": text, "before": text, "after": text, "phase": text, "id": text, "version_id": text, "older": obj{"type": "boolean"}}}}
			schema["properties"].(obj)["_replacement"] = obj{"type": "object", "readOnly": true, "description": "On a single version read. Only visible dependencies are compared.", "required": []string{"scope"}, "properties": obj{
				"scope": obj{"const": "visible", "type": "string"}, "verdict": text, "active_version_id": text, "visitors": obj{"type": "boolean"},
				"touched": obj{"anyOf": []obj{{"type": "null"}, {"type": "array", "items": obj{"type": "object", "required": []string{"who", "owner", "kind", "actions", "before", "after", "fields"}, "properties": obj{
					"who": obj{"enum": []string{"named", "others", "visitor", "no_actor"}}, "actor": text, "owner": obj{"type": "boolean"}, "kind": text, "actions": names, "before": text, "after": text, "fields": names,
				}}}}},
				"handlers": obj{"type": "array", "items": obj{"type": "object", "properties": obj{"name": text, "operation": text, "before": text, "after": text}}}, "flows": obj{"anyOf": []obj{dependency, {"type": "null"}}},
			}}
		}
		schemas[r.Name] = schema
		schemas[r.Name+"_replace"] = model.ReplaceSchema(r)
		schemas[r.Name+"_patch"] = model.PatchSchema(r)
		schemas[r.Name+"_create"] = model.CreateSchema(r)
		if _, digest := r.DigestField(); digest {
			schemas[r.Name+"_issued"] = model.IssuedSchema(r)
		}
		maps.Copy(schemas, model.Grammars(r))
		for _, q := range r.Reads {
			maps.Copy(schemas, q.Schemas)
		}
		for _, op := range operations(r) {
			path := "/" + r.Plural + op.Path
			item, ok := paths[path].(obj)
			if !ok {
				item = obj{}
				paths[path] = item
				if op.On == model.OnRecord { // every operation on a record names it in the path
					item["parameters"] = []obj{{"name": "id", "in": "path", "required": true, "schema": obj{"type": "string"}}}
				}
			}
			item[strings.ToLower(op.Method)] = cfg.overrides.describe(op.ID, specOperation(r, op))
		}
	}
	batch := specOperation(model.Resource{}, batchOperation(rs))
	batch["requestBody"] = batchRequestBody(rs, cfg)
	batch["responses"].(obj)["200"].(obj)["content"] = obj{"application/json": obj{"schema": batchResult(rs)}}
	paths["/batch"] = obj{"post": batch}
	paths["/"] = obj{"get": obj{"operationId": "entry", "summary": "the entry of the service: a link to every resource",
		"description": "Answers only in " + mediaHyper + "; a client that knows this URL finds the rest from it (docs/hypermedia.md).",
		"responses": obj{
			"200":     obj{"description": "the entry document", "content": obj{mediaHyper: hyperContent}},
			"406":     problemResp("the Accept names nothing but other types"),
			"default": problemResp("an error"),
		}}}
	schemas["problem"] = obj{ // RFC 9457 problem details
		"type": "object",
		"properties": obj{
			"status":           obj{"type": "integer"},
			"title":            obj{"type": "string"},
			"code":             obj{"type": "string", "enum": codesOf(problemCodes, omit), "description": "which failure; stable, for a client to branch on"},
			"detail":           obj{"type": "string"},
			"errors_truncated": obj{"type": "boolean", "description": "whether more fields were refused by the hook than are listed"},
			"errors": obj{"type": "array", "description": "every fault: of a field of the record, a Unique field that is taken, or an operation of a batch", "items": obj{
				"type": "object", "required": []string{"code", "detail"},
				"properties": obj{
					"field":  obj{"type": "string", "description": "a JSON Pointer (RFC 6901) to the member at fault"},
					"index":  obj{"type": "integer", "description": "the operation of a batch the fault is in"},
					"status": obj{"type": "integer", "description": "what the operation of a batch answers with"},
					"code":   obj{"type": "string", "enum": slices.Concat(fieldCodes, codesOf(problemCodes, omit)), "description": "the fault of a field, or the problem code of the operation"},
					"detail": obj{"type": "string"},
				},
			}},
		},
		"required": []string{"status", "title", "code"},
	}
	schemas["problem"].(obj)["properties"].(obj)["scope"] = obj{"type": "string", "description": "with the code insufficient_scope: the scopes the token lacks, separated by spaces; a service with WithAuth also names them in its challenge header"}
	for name, of := range map[string]string{"decision": "the name of the decision table that refused", "row": "the key of its row that refused, or default", "row_title": "the title of that row, for a person; left out where it has none"} {
		schemas["problem"].(obj)["properties"].(obj)[name] = obj{"type": "string", "description": "with the code forbidden or undetermined, when a decision table refused: " + of}
	}
	schemas["problem"].(obj)["properties"].(obj)["near"] = obj{"type": "object", "description": "with the code forbidden or undetermined, when a decision table refused and the caller may read what it names: the allow row nearest to letting the request through; failed are JSON Pointers (RFC 6901) into the table of the version, one for each top-level condition of the row that is false or unknown; no value is ever sent",
		"properties": obj{"row": obj{"type": "string"}, "row_title": obj{"type": "string"}, "version_id": obj{"type": "string"}, "failed": obj{"type": "array", "items": obj{"type": "string"}}},
		"required":   []string{"row", "version_id", "failed"}}
	schemas["z0_document"] = obj{"type": "object", "description": "a z0 Hypermedia document (docs/hypermedia.md): the members of a record, then _links, _fields and _controls",
		"properties": obj{"_links": obj{"type": "object"}, "_fields": obj{"type": "array", "items": obj{"type": "object"}}, "_controls": obj{"type": "object"}},
		"required":   []string{"_links"}}
	doc := obj{
		"openapi": "3.1.0",
		"servers": []obj{{"url": cfg.basePath + "/"}}, // the paths are relative to where the handler is mounted; WithBasePath says where when the handler cannot see it
		"info":    info(),
		"paths":   paths,
		"components": obj{"schemas": schemas, "parameters": obj{approvalParam: obj{"name": headerApproval, "in": "header", "description": "the id of an approval_request this request cites. A write it is the one run of: the request must be open, made by the caller for this very operation, record, version and body, and a table of permissions may count its votes; the write marks it used. A get, a list or a read action binds it as $request.approval_request only when the request is open, made by the caller for this resource (and record), and marks nothing. A batch names it in the member approval_request of an operation, and the header on a batch is 400",
			"schema": obj{"type": "string", "format": "uuid"}}}},
	}
	if cfg.bearer {
		bearerScheme(doc, paths, rs, cfg.routeScopes)
	}
	if err := mergeDocs(doc, cfg.docs); err != nil {
		return nil, err
	}
	return json.MarshalIndent(doc, "", "  ")
}

// bearerScheme makes the document say what the authentication of the root package does: every operation, the entry and /openapi.json
// itself need a bearer token (one top-level security requirement covers them), and every operation of paths may answer 401. The
// other statuses of the pipeline (400 invalid_header, 503, 500) are the default answer.
func bearerScheme(doc, paths obj, rs []model.Resource, routeScopes []string) {
	var scopes []string
	for _, r := range rs {
		if r.Routed() {
			scopes = append(scopes, r.ScopeNames()...)
		}
	}
	scopes = append(scopes, routeScopes...)
	doc["security"] = []obj{{"bearer": []string{}}}
	c := doc["components"].(obj)
	c["securitySchemes"] = obj{"bearer": obj{"type": "http", "scheme": "bearer",
		"description": "an access token (RFC 6750) from the authorization server named by /.well-known/oauth-protected-resource (RFC 9728), made for the address of this service. " +
			"The scope names the schema derives, which the service checks for a token that asks for it (one scope for each operation, none implies another): " + strings.Join(scopes, " ")}}
	c["responses"] = obj{"Unauthorized": obj{"description": "no token, or a token that is refused: the WWW-Authenticate challenge names where to learn which authorization server to ask",
		"headers": obj{"WWW-Authenticate": obj{"description": `Bearer resource_metadata="<the address of the metadata document>", with scope="<scopes>" where the service declares the scopes of its resource`, "schema": obj{"type": "string"}}},
		"content": obj{"application/problem+json": obj{"schema": obj{"$ref": "#/components/schemas/problem"}}}}}
	for _, item := range paths {
		for _, v := range item.(obj) {
			if op, ok := v.(obj); ok { // "parameters" is a list, the rest are operations
				op["responses"].(obj)["401"] = obj{"$ref": "#/components/responses/Unauthorized"}
				if r403, ok := op["responses"].(obj)["403"].(obj); ok { // a rule or a hook that asks for scopes
					r403["headers"] = obj{"WWW-Authenticate": obj{"description": `with the code insufficient_scope: Bearer error="insufficient_scope", scope="<scopes>", resource_metadata="<the address of the metadata document>"`, "schema": obj{"type": "string"}}}
				}
			}
		}
	}
}

// codesOf is codes without those of omit: the codes of a feature the service does not use (edges, a policy), so that the
// document of one without is what it was.
func codesOf(codes, omit []string) []string {
	return slices.DeleteFunc(slices.Clone(codes), func(c string) bool { return slices.Contains(omit, c) })
}

// specOperation is the OpenAPI operation of op, made from the table row alone
// and the Unique fields of r.
func specOperation(r model.Resource, op operation) obj {
	o := obj{"operationId": op.ID, "summary": op.Summary}
	if op.Action != nil && op.Action.Comment != "" {
		o["description"] = op.Action.Comment
	}
	if op.Effect == model.EffectHighImpact {
		o["x-z0-high-impact"] = true
	}

	var params []obj
	if op.Result == model.ResultPage {
		params = listParams(r)
	}
	if q := expandParam(r); q != nil && op.Result == model.ResultRecord && !op.Writes && op.Read == nil { // the get row
		params = append(params, q)
	}
	if op.Version {
		params = append(params, obj{"name": "If-Match", "in": "header", "required": true, "description": "the ETag of the record from an earlier answer; the write is refused with 428 when it is missing or *, and with 412 when the record has changed",
			"schema": obj{"type": "string"}})
	}
	if op.Writes && op.Body != model.BodyBatch { // a batch operation names its own request: the member approval_request
		params = append(params, obj{"$ref": "#/components/parameters/" + approvalParam})
	}
	if op.Idempotent {
		params = append(params, obj{"name": "Idempotency-Key", "in": "header", "description": fmt.Sprintf("a key of the client's choosing (1 to %d printable ASCII characters); sent again with the same request within a day, the answer of the first is returned and nothing is written twice", maxKey),
			"schema": obj{"type": "string", "minLength": 1, "maxLength": maxKey}})
	}
	if len(params) > 0 {
		o["parameters"] = params
	}

	ref := obj{"$ref": "#/components/schemas/" + r.Name}
	switch op.Body {
	case model.BodyRecord:
		replace := obj{"$ref": "#/components/schemas/" + r.Name + "_replace"}
		o["requestBody"] = obj{"required": true, "content": obj{"application/json": obj{"schema": replace}}}
	case model.BodyCreate: // the one write that may carry an id
		create := obj{"$ref": "#/components/schemas/" + r.Name + "_create"}
		o["requestBody"] = obj{"required": true, "content": obj{"application/json": obj{"schema": create}}}
	case model.BodyFile: // the raw bytes, under one of the types the field accepts
		content := obj{}
		for _, t := range mustField(r, op.Field).Accept {
			content[t] = obj{"schema": obj{"type": "string", "format": "binary"}}
		}
		o["requestBody"] = obj{"required": true, "content": content}
	case model.BodyRead:
		o["requestBody"] = obj{"required": true, "content": obj{"application/json": obj{"schema": op.Read.Body}}}
	case model.BodyAction:
		o["requestBody"] = obj{"required": op.Action.Any, "content": obj{"application/json": obj{"schema": model.ActionSchema(r, *op.Action)}}} // no body is the empty object
	case model.BodyPatch: // a merge patch may be sent as plain JSON too
		patch := obj{"schema": obj{"$ref": "#/components/schemas/" + r.Name + "_patch"}}
		o["requestBody"] = obj{"required": true, "content": obj{"application/merge-patch+json": patch, "application/json": patch}}
	}

	responses := obj{strconv.Itoa(op.Success): specSuccess(r, op, ref)}
	texts := map[int][]string{} // one response a status: the meanings of its outcomes joined (a Unique clash; or the record kept changing)
	for _, oc := range op.Outcomes {
		if oc.When.Holds(r) {
			texts[oc.Status] = append(texts[oc.Status], oc.Text)
		}
	}
	for status, t := range texts {
		responses[strconv.Itoa(status)] = problemResp(strings.Join(t, "; or "))
	}
	if op.Returns {
		responses["200"] = obj{"description": "z0 Hypermedia only (Accept: " + mediaHyper + "): " + op.SuccessMsg + ", and the record as it is now",
			"content": obj{mediaHyper: hyperContent}}
	}
	responses["403"] = problemResp(textForbidden) // a resource with no rule refuses everything, so every operation can answer it
	if op.Result == model.ResultFile {
		responses["206"] = obj{"description": "the part of the file named by Range"}
		responses["304"] = obj{"description": "the If-None-Match names the file as it is"}
		responses["416"] = problemResp("the Range is not satisfiable")
	}
	if op.Body == model.BodyFile {
		f := mustField(r, op.Field)
		responses["413"] = problemResp(fmt.Sprintf("the file is larger than %d bytes", f.MaxSize))
		responses["415"] = problemResp("the Content-Type is not one of " + strings.Join(f.Accept, ", ") + ", or the body is HTML or XML under another type")
	} else if op.Body != model.BodyNone {
		responses["413"] = problemResp("the body is larger than 4,259,840 bytes")
		responses["415"] = problemResp("the Content-Type is not JSON")
	}
	if op.Version {
		responses["412"] = problemResp("the record changed since the If-Match version")
		responses["428"] = problemResp("there is no If-Match, or it is *")
	}
	hooked := r.Hook != nil && op.Hooked
	switch {
	case op.Idempotent && hooked:
		responses["422"] = problemResp("the hook of the resource refused the record, or the Idempotency-Key was used with a different request")
	case hooked:
		responses["422"] = problemResp("the hook of the resource refused the record")
	case op.Idempotent:
		responses["422"] = problemResp("the Idempotency-Key was used with a different request")
	}
	responses["default"] = problemResp("any other error")
	o["responses"] = responses
	return o
}

// hyperContent is a z0 Hypermedia answer: one generic schema, since the document says
// itself what a record has (docs/hypermedia.md).
var hyperContent = obj{"schema": obj{"$ref": "#/components/schemas/z0_document"}}

// specSuccess is the answer of an operation that worked.
func specSuccess(r model.Resource, op operation, ref obj) obj {
	resp := obj{"description": op.SuccessMsg}
	headers := obj{}
	if op.Idempotent && op.Result != model.ResultNone {
		headers["Idempotent-Replayed"] = obj{"description": "true when this is the answer kept under the Idempotency-Key", "schema": obj{"type": "string"}}
	}
	if op.Body == model.BodyFile {
		resp["content"] = obj{"application/json": obj{"schema": fileSchema()}}
		return resp
	}
	if op.Read != nil { // what it answers is its own, and no record
		resp["content"] = obj{"application/json": obj{"schema": op.Read.Answer}}
		return resp
	}
	switch op.Result {
	case model.ResultFile: // the bytes, under the stored type: one of the types the field accepts
		headers["ETag"] = obj{"description": "the SHA-256 of the bytes, for If-None-Match", "schema": obj{"type": "string"}}
		headers["Content-Disposition"] = obj{"description": "attachment (download) or inline (open), with the name of the file", "schema": obj{"type": "string"}}
		headers["X-Content-Type-Options"] = obj{"description": "nosniff", "schema": obj{"type": "string"}}
		resp["headers"] = headers
		content := obj{}
		for _, t := range mustField(r, op.Field).Accept {
			content[t] = obj{"schema": obj{"type": "string", "format": "binary"}}
		}
		resp["content"] = content
	case model.ResultRecord:
		headers["ETag"] = obj{"description": "the version of the record, for If-Match", "schema": obj{"type": "string"}}
		if op.Success == http.StatusCreated {
			headers["Location"] = obj{"description": "the URL of the new record", "schema": obj{"type": "string"}}
		}
		answer := ref
		if _, digest := r.DigestField(); digest && (op.Op == model.OpCreate || op.Action != nil && (op.Action.Name == model.ActionActivate || op.Action.Name == model.ActionRegenerate)) { // the answers that may hold the value
			answer = obj{"$ref": "#/components/schemas/" + r.Name + "_issued"}
			headers["Cache-Control"] = obj{"description": "no-store when the answer holds the value of a Digest field", "schema": obj{"type": "string"}}
			resp["description"] = op.SuccessMsg + "; to a person it also holds the value of the Digest field, once (never in a replay, a read or an answer to an agent)"
		}
		resp["headers"] = headers
		resp["content"] = obj{"application/json": obj{"schema": answer}, mediaHyper: hyperContent}
		if links := specLinks(r); links != nil {
			resp["links"] = links
		}
	case model.ResultPage:
		resp["headers"] = obj{"Link": obj{"description": `the first and the next page (RFC 8288): <href>; rel="first", <href>; rel="next"`, "schema": obj{"type": "string"}}}
		resp["content"] = obj{mediaHyper: hyperContent, "application/json": obj{"schema": pageSchema(ref)}}
	case model.ResultBatch:
		resp["headers"] = headers // the body names every resource: OpenAPI adds it
	}
	return resp
}

// specLinks are the links of an answer with one record (OpenAPI 4.8.20): the get of the target of each edge, and the list of the
// records that name this one, found by the value the record has; nil for a resource with neither.
func specLinks(r model.Resource) obj {
	links := obj{}
	for _, f := range r.Fields {
		if f.Type == model.Ref {
			links[model.EdgeName(f)] = obj{"operationId": "get_" + f.Target, "parameters": obj{"id": "$response.body#/" + f.Name}}
		}
	}
	for _, in := range r.Inbound {
		if r.Peers[in.From].Private { // no list to name
			continue
		}
		links[in.Name] = obj{"operationId": "list_" + in.Plural, "parameters": obj{in.Field: "$response.body#/id"}}
	}
	if len(links) == 0 {
		return nil
	}
	return links
}

// problemResp is an error response in the RFC 9457 shape the handler sends.
func problemResp(desc string) obj {
	return obj{"description": desc, "content": obj{"application/problem+json": obj{
		"schema": obj{"$ref": "#/components/schemas/problem"}}}}
}

// expandParam is the parameter expand of a list or a get of r, nil when r has no edge: z0 Hypermedia only, the names of its edges.
func expandParam(r model.Resource) obj {
	names := model.ExpandNames(r)
	if len(names) == 0 {
		return nil
	}
	for _, p := range model.ListParams {
		if p.Edges {
			return obj{"name": p.Name, "in": "query", "description": p.Desc, "style": "form", "explode": false,
				"schema": obj{"type": "array", "items": obj{"type": "string", "enum": names}, "minItems": 1, "maxItems": model.MaxExpand, "uniqueItems": true}}
		}
	}
	return nil
}

// listParams are the query parameters of the list of r: paging, sort, deleted
// and one per filter, all read from the same lists the handler uses.
func listParams(r model.Resource) []obj {
	var ps []obj
	for _, p := range model.ListParams {
		if p.Edges {
			if q := expandParam(r); q != nil {
				ps = append(ps, q)
			}
			continue
		}
		s := obj{}
		maps.Copy(s, model.Types[p.Type].Schema)
		delete(s, "format") // a list parameter is a plain integer, not an int64
		if p.Default != nil {
			s["default"] = p.Default
		}
		if p.Max != 0 {
			s["minimum"], s["maximum"] = p.Min, p.Max
		}
		if p.Name == "sort" {
			s["enum"] = model.SortOptions(r)
		}
		q := obj{"name": p.Name, "in": "query", "schema": s}
		if p.Desc != "" {
			q["description"] = p.Desc
		}
		ps = append(ps, q)
	}
	for _, p := range model.FilterParams(r) {
		s := obj{}
		maps.Copy(s, model.Types[p.Type].Schema)
		if p.Enum != nil {
			s["enum"] = p.Enum
		}
		q := obj{"name": p.Name, "in": "query", "description": p.Field + " " + model.Cmps[p.Op].Words + " the value", "schema": s}
		switch p.Op {
		case model.Ne:
			q["description"] = p.Field + " not equal to the value; a record whose " + p.Field + " is empty is one"
		case model.IsNull:
			q["description"] = "true: " + p.Field + " is empty; false: it holds a value"
		case model.Contains:
			q["description"] = p.Field + " holds the text, as one run of letters at any place, case and accents aside as the service's fold says; white space at its two ends is left out; at most " + strconv.Itoa(model.MaxSearchBytes) + " bytes, and text that folds to nothing is no filter"
			s["maxLength"] = model.MaxSearchBytes
		}
		if model.Cmps[p.Op].List { // ?customer_id_in=a,b,c
			q["description"] = p.Field + " " + model.Cmps[p.Op].Words + " the values"
			q["schema"] = obj{"type": "array", "items": s, "minItems": 1, "maxItems": model.MaxIn}
			q["style"], q["explode"] = "form", false
		}
		if o := refOptions(r, p); o != nil { // where the choices are: the list of the target, as the search control of the hypermedia list says
			q["x-z0-options"] = o
		}
		ps = append(ps, q)
	}
	return ps
}

// readBuildInfo is where the program's own name and version come from; the tests that compare a
// whole OpenAPI document set it to a fixed value.
var readBuildInfo = seam[func() (*debug.BuildInfo, bool)]{def: debug.ReadBuildInfo}

// isMajor says whether a path element is a major-version suffix such as v2.
func isMajor(e string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(e, "v"))
	return err == nil && n >= 2 && strings.HasPrefix(e, "v") && !strings.ContainsAny(e[1:], "+-")
}

// info is the info object of the document: the title is the last element of the main module's
// path of the program that serves it, the version version.Of's.
func info() obj {
	title := "API"
	bi, ok := readBuildInfo.Get()()
	if ok {
		if p := bi.Main.Path; p != "" {
			title = path.Base(p)
			if isMajor(title) && strings.Contains(p, "/") { // example.com/orders/v2 is "orders"
				title = path.Base(path.Dir(p))
			}
		}
	}
	return obj{"title": title, "version": version.Of(bi, ok)}
}

func mustField(r model.Resource, name string) model.Field {
	f, _ := r.Field(name)
	return f
}

// fileSchema is the JSON Schema of the answer of an upload: the metadata of the stored file.
func fileSchema() obj {
	return obj{"type": "object", "required": []string{"id", "name", "size", "content_type", "sha256"}, "properties": obj{
		"id": obj{"type": "string", "format": "uuid"}, "name": obj{"type": "string"}, "size": obj{"type": "integer"}, "content_type": obj{"type": "string"}, "sha256": obj{"type": "string"}}}
}
