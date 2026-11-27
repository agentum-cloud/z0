package z0

import (
	"encoding/json"
	"strings"
)

type obj = map[string]any

// OpenAPI returns the OpenAPI 3.1 document of rs as indented JSON. The output
// is deterministic: encoding/json sorts map keys.
func OpenAPI(rs []Resource) ([]byte, error) {
	if err := validateAll(rs); err != nil {
		return nil, err
	}
	paths, schemas := obj{}, obj{}
	for _, r := range rs {
		schemas[r.Name] = schema(r)
		ref := obj{"$ref": "#/components/schemas/" + r.Name}
		body := obj{"required": true, "content": obj{"application/json": obj{"schema": ref}}}
		one := func(code, desc string) obj {
			return obj{code: obj{"description": desc,
				"headers": obj{"ETag": obj{"description": "the version of the record, for If-Match", "schema": obj{"type": "string"}}},
				"content": obj{"application/json": obj{"schema": ref}}}}
		}
		condition := []obj{{"name": "If-Match", "in": "header", "description": "an ETag from an earlier answer, or *; the write is refused with 412 when the record has changed",
			"schema": obj{"type": "string"}}}
		stale := problemResp("the record changed since the If-Match version")
		id := []obj{{"name": "id", "in": "path", "required": true, "schema": obj{"type": "string"}}}

		schemas[r.Name+"_patch"] = patchSchema(r)
		paths["/"+r.Plural+"/batch"] = batchSpec(r)
		patchBody := obj{"required": true, "content": obj{"application/merge-patch+json": obj{
			"schema": obj{"$ref": "#/components/schemas/" + r.Name + "_patch"}}}}
		paths["/"+r.Plural+"/{id}/restore"] = obj{
			"parameters": id,
			"post": obj{
				"operationId": "restore_" + r.Name,
				"summary":     "bring a deleted record back",
				"responses":   merge(one("200", "restored"), obj{"404": problemResp("not found")}),
			},
		}
		paths["/"+r.Plural] = obj{
			"get": obj{
				"operationId": "list_" + r.Plural,
				"parameters":  listParams(r),
				"responses": merge(obj{"200": obj{"description": "a page of " + r.Plural, "content": obj{"application/json": obj{"schema": obj{
					"type": "object",
					"properties": obj{
						"items": obj{"type": "array", "items": ref},
						"next":  obj{"type": "string", "description": "cursor of the next page; absent on the last page"},
					},
					"required": []string{"items"},
				}}}}}, obj{"400": problemResp("invalid parameter")}),
			},
			"post": obj{
				"operationId": "create_" + r.Name,
				"requestBody": body,
				"responses":   merge(one("201", "created"), obj{"400": problemResp("invalid")}),
			},
		}
		paths["/"+r.Plural+"/{id}"] = obj{
			"parameters": id,
			"get": obj{
				"operationId": "get_" + r.Name,
				"responses":   merge(one("200", r.Name), obj{"404": problemResp("not found")}),
			},
			"put": obj{
				"operationId": "update_" + r.Name,
				"parameters":  condition,
				"requestBody": body,
				"responses": merge(one("200", "updated"),
					obj{"400": problemResp("invalid"), "404": problemResp("not found"), "412": stale}),
			},
			"patch": obj{
				"operationId": "patch_" + r.Name,
				"parameters":  condition,
				"summary":     "JSON Merge Patch: a field is set, null removes it, absent is kept",
				"requestBody": patchBody,
				"responses": merge(one("200", "patched"),
					obj{"400": problemResp("invalid"), "404": problemResp("not found"), "412": stale}),
			},
			"delete": obj{
				"summary":     "hide the record; restore brings it back",
				"operationId": "delete_" + r.Name,
				"parameters":  condition,
				"responses":   obj{"204": obj{"description": "deleted"}, "404": problemResp("not found"), "412": stale},
			},
		}
	}
	for _, r := range rs { // the bodies are JSON, and a merge patch may be sent as plain JSON too
		item := paths["/"+r.Plural+"/{id}"].(obj)
		content := item["patch"].(obj)["requestBody"].(obj)["content"].(obj)
		content["application/json"] = content["application/merge-patch+json"]
		for _, op := range []obj{paths["/"+r.Plural].(obj)["post"].(obj), item["put"].(obj), item["patch"].(obj), paths["/"+r.Plural+"/batch"].(obj)["post"].(obj)} {
			op["responses"].(obj)["415"] = problemResp("the Content-Type is not JSON")
		}
	}
	for _, r := range rs {
		if len(r.UniqueIndexes()) == 0 {
			continue
		}
		item := paths["/"+r.Plural+"/{id}"].(obj)
		for _, op := range []obj{paths["/"+r.Plural].(obj)["post"].(obj), item["put"].(obj), item["patch"].(obj),
			paths["/"+r.Plural+"/{id}/restore"].(obj)["post"].(obj)} {
			op["responses"].(obj)["409"] = problemResp("a Unique field already has this value")
		}
	}
	for _, r := range rs { // the Idempotency-Key of the writes that are not idempotent already
		item := paths["/"+r.Plural+"/{id}"].(obj)
		keyParam := obj{"name": "Idempotency-Key", "in": "header", "description": "a key of the client's choosing (1 to 255 printable ASCII characters); sent again with the same request within a day, the answer of the first is returned and nothing is written twice",
			"schema": obj{"type": "string", "minLength": 1, "maxLength": 255}}
		replay := obj{"description": "true when this is the answer kept under the Idempotency-Key", "schema": obj{"type": "string"}}
		for _, op := range []obj{paths["/"+r.Plural].(obj)["post"].(obj), item["patch"].(obj), paths["/"+r.Plural+"/{id}/restore"].(obj)["post"].(obj),
			paths["/"+r.Plural+"/batch"].(obj)["post"].(obj)} {
			params, _ := op["parameters"].([]obj)
			op["parameters"] = append(params, keyParam)
			op["responses"].(obj)["422"] = problemResp("the Idempotency-Key was used with a different request")
			for code, resp := range op["responses"].(obj) {
				if code[0] == '2' && code != "204" {
					resp.(obj)["headers"].(obj)["Idempotent-Replayed"] = replay
				}
			}
		}
	}
	for _, r := range rs { // answers every operation can give, and the Location of a created record
		item := paths["/"+r.Plural+"/{id}"].(obj)
		post := paths["/"+r.Plural].(obj)["post"].(obj)
		post["responses"].(obj)["201"].(obj)["headers"].(obj)["Location"] = obj{"description": "the URL of the new record", "schema": obj{"type": "string"}}
		patch := item["patch"].(obj)["responses"].(obj)
		if patch["409"] == nil {
			patch["409"] = problemResp("the record kept changing; try again")
		}
		item["delete"].(obj)["responses"].(obj)["400"] = problemResp("the If-Match header cannot be used")
		for method, op := range item {
			if method != "parameters" {
				op.(obj)["responses"].(obj)["default"] = problemResp("any other error")
			}
		}
		for _, op := range []obj{paths["/"+r.Plural].(obj)["get"].(obj), post, item["get"].(obj), item["put"].(obj), item["patch"].(obj),
			item["delete"].(obj), paths["/"+r.Plural+"/{id}/restore"].(obj)["post"].(obj)} {
			if op["summary"] == nil { // "list_orders" reads "List orders"
				words := strings.ReplaceAll(op["operationId"].(string), "_", " ")
				op["summary"] = strings.ToUpper(words[:1]) + words[1:]
			}
		}
		paths["/"+r.Plural].(obj)["get"].(obj)["responses"].(obj)["default"] = problemResp("any other error")
		post["responses"].(obj)["default"] = problemResp("any other error")
		paths["/"+r.Plural+"/{id}/restore"].(obj)["post"].(obj)["responses"].(obj)["default"] = problemResp("any other error")
		paths["/"+r.Plural+"/batch"].(obj)["post"].(obj)["responses"].(obj)["default"] = problemResp("any other error")
	}
	schemas["problem"] = obj{ // RFC 9457 problem details
		"type": "object",
		"properties": obj{
			"status": obj{"type": "integer"},
			"title":  obj{"type": "string"},
			"detail": obj{"type": "string"},
			"errors": obj{"type": "array", "description": "the operations of a batch at fault", "items": obj{
				"type": "object", "required": []string{"index", "status", "detail"},
				"properties": obj{"index": obj{"type": "integer"}, "status": obj{"type": "integer"}, "detail": obj{"type": "string"}},
			}},
		},
		"required": []string{"status", "title"},
	}
	doc := obj{
		"openapi":    "3.1.0",
		"servers":    []obj{{"url": "/"}},                        // ponytail: the paths are relative to where the handler is mounted; take the prefix as a parameter when one is used
		"info":       obj{"title": "z0 API", "version": "0.0.0"}, // ponytail: fixed info, take it as a parameter when a caller needs another
		"paths":      paths,
		"components": obj{"schemas": schemas},
	}
	return json.MarshalIndent(doc, "", "  ")
}

// schema is the JSON schema of r; id is added by z0 and read-only.
func schema(r Resource) obj {
	props := obj{}
	for _, sf := range systemFields {
		c := obj{"readOnly": true}
		for k, v := range sf.schema {
			c[k] = v
		}
		props[sf.name] = c
	}
	var required []string
	for _, f := range r.Fields {
		props[f.Name] = types[f.Type].schema
		if f.Required {
			required = append(required, f.Name)
		}
	}
	s := obj{"type": "object", "properties": props, "additionalProperties": false}
	if required != nil {
		s["required"] = required
	}
	return s
}

func merge(a, b obj) obj {
	for k, v := range b {
		a[k] = v
	}
	return a
}

// problemResp is an error response in the RFC 9457 shape the handler sends.
func problemResp(desc string) obj {
	return obj{"description": desc, "content": obj{"application/problem+json": obj{
		"schema": obj{"$ref": "#/components/schemas/problem"}}}}
}

// patchSchema is the merge-patch body of r: every field optional, and null
// allowed because null removes a field.
func patchSchema(r Resource) obj {
	props := obj{}
	for _, f := range r.Fields {
		c := obj{}
		for k, v := range types[f.Type].schema {
			c[k] = v
		}
		c["type"] = []string{types[f.Type].schema["type"].(string), "null"}
		delete(c, "required") // a patch may name part of an object
		props[f.Name] = c
	}
	return obj{"type": "object", "properties": props, "additionalProperties": false}
}

// listParams are the query parameters of the list of r: paging, sort, deleted
// and one per filter, all read from the same lists the handler uses.
func listParams(r Resource) []obj {
	var sorts []string
	for _, k := range sortKeys(r) {
		sorts = append(sorts, k.Name, "-"+k.Name)
	}
	ps := []obj{
		{"name": "limit", "in": "query", "schema": obj{"type": "integer", "minimum": 1, "maximum": maxLimit, "default": defaultLimit}},
		{"name": "cursor", "in": "query", "description": "the next value of the previous page; it belongs to the sort that made it", "schema": obj{"type": "string"}},
		{"name": "sort", "in": "query", "description": "a - in front sorts downwards; the record id breaks ties",
			"schema": obj{"type": "string", "enum": sorts, "default": "created_at"}},
		{"name": "include_deleted", "in": "query", "description": "also list the deleted records", "schema": obj{"type": "boolean", "default": false}},
	}
	for _, p := range filterParams(r) {
		s := obj{}
		for k, v := range types[p.Type].schema {
			s[k] = v
		}
		ps = append(ps, obj{"name": p.Name, "in": "query", "description": p.Field + " " + opWords[p.Op] + " the value", "schema": s})
	}
	return ps
}
