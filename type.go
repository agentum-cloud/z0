package z0

type Type int

const (
	String Type = iota
	Int
	Bool
	Time
	Email
	Phone
	URL
	Domain
)

// typeSchemas is the one list of valid types and their JSON schema; Validate
// and OpenAPI both read it, so a new Type is added in one place.
var typeSchemas = map[Type]map[string]any{
	String: {"type": "string"},
	Int:    {"type": "integer", "format": "int64"},
	Bool:   {"type": "boolean"},
	Time:   {"type": "string", "format": "date-time"},
	Email:  {"type": "string", "format": "email"},
	Phone:  {"type": "string", "pattern": e164.String()}, // no standard format name for phone
	URL:    {"type": "string", "format": "uri"},
	Domain: {"type": "string", "format": "hostname"},
}
