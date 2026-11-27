package z0

import (
	"encoding/json"
	"fmt"
)

type obj = map[string]any

// OpenAPI returns the OpenAPI 3.1 document of rs as indented JSON. The output
// is deterministic: encoding/json sorts map keys.
func OpenAPI(rs []Resource) ([]byte, error) {
	names, plurals := map[string]bool{}, map[string]bool{}
	paths, schemas := obj{}, obj{}
	for _, r := range rs {
		if err := r.Validate(); err != nil {
			return nil, err
		}
		if names[r.Name] || plurals[r.Plural] {
			return nil, fmt.Errorf("resource %q: name or plural %q already used", r.Name, r.Plural)
		}
		names[r.Name], plurals[r.Plural] = true, true

		schemas[r.Name] = schema(r)
		ref := obj{"$ref": "#/components/schemas/" + r.Name}
		body := obj{"required": true, "content": obj{"application/json": obj{"schema": ref}}}
		one := func(code, desc string) obj {
			return obj{code: obj{"description": desc, "content": obj{"application/json": obj{"schema": ref}}}}
		}
		id := []obj{{"name": "id", "in": "path", "required": true, "schema": obj{"type": "string"}}}

		paths["/"+r.Plural] = obj{
			"get": obj{
				"operationId": "list_" + r.Plural,
				"responses": obj{"200": obj{"description": "list of " + r.Plural, "content": obj{
					"application/json": obj{"schema": obj{"type": "array", "items": ref}}}}},
			},
			"post": obj{
				"operationId": "create_" + r.Name,
				"requestBody": body,
				"responses":   merge(one("201", "created"), obj{"400": obj{"description": "invalid"}}),
			},
		}
		paths["/"+r.Plural+"/{id}"] = obj{
			"parameters": id,
			"get": obj{
				"operationId": "get_" + r.Name,
				"responses":   merge(one("200", r.Name), obj{"404": obj{"description": "not found"}}),
			},
			"put": obj{
				"operationId": "update_" + r.Name,
				"requestBody": body,
				"responses": merge(one("200", "updated"),
					obj{"400": obj{"description": "invalid"}, "404": obj{"description": "not found"}}),
			},
			"delete": obj{
				"operationId": "delete_" + r.Name,
				"responses":   obj{"204": obj{"description": "deleted"}, "404": obj{"description": "not found"}},
			},
		}
	}
	doc := obj{
		"openapi":    "3.1.0",
		"info":       obj{"title": "z0 API", "version": "0.0.0"}, // ponytail: fixed info, take it as a parameter when a caller needs another
		"paths":      paths,
		"components": obj{"schemas": schemas},
	}
	return json.MarshalIndent(doc, "", "  ")
}

// schema is the JSON schema of r; id is added by z0 and read-only.
func schema(r Resource) obj {
	props := obj{"id": obj{"type": "string", "readOnly": true}}
	var required []string
	for _, f := range r.Fields {
		props[f.Name] = typeSchemas[f.Type]
		if f.Required {
			required = append(required, f.Name)
		}
	}
	s := obj{"type": "object", "properties": props}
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
