package z0

type Type int

const (
	String Type = iota
	Int
	Bool
	Time
	Email
)

// typeSchemas is the one list of valid types and their JSON schema; Validate
// and OpenAPI both read it, so a new Type is added in one place.
var typeSchemas = map[Type]map[string]any{
	String: {"type": "string"},
	Int:    {"type": "integer", "format": "int64"},
	Bool:   {"type": "boolean"},
	Time:   {"type": "string", "format": "date-time"},
	Email:  {"type": "string", "format": "email"},
}
