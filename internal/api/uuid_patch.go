package api

import (
	"encoding/json"

	openapi_types "github.com/oapi-codegen/runtime/types"
)

// UUIDPatch is a UUID of a request body, which tells a missing field from null.
type UUIDPatch struct {
	// Set is true when the field is present.
	Set bool
	// Value is nil when the field is null.
	Value *openapi_types.UUID
}

// UnmarshalJSON reads a UUID or null.
// data: JSON value of the field.
func (p *UUIDPatch) UnmarshalJSON(data []byte) error {
	p.Set = true
	return json.Unmarshal(data, &p.Value)
}
