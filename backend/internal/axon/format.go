package axon

import "encoding/json"

// Format is the response_format of a request.
type Format struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

// JSON asks for an answer of the form that the JSON Schema describes. A schema fixes the form
// only: what the answer says still has to be checked.
func JSON(name, schema string) *Format {
	return &Format{Type: "json_schema", JSONSchema: jsonSchema{Name: name, Strict: true, Schema: json.RawMessage(schema)}}
}
