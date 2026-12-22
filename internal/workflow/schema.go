package workflow

import _ "embed"

//go:embed workflow.schema.json
var schema []byte

// Schema is the JSON Schema of workflow.yaml, every field documented; the
// same file as docs/schemas/workflow.schema.json.
func Schema() []byte { return schema }
