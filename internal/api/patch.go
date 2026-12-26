package api

import "encoding/json"

// Patch is a value of a request body, which tells a missing field from null.
type Patch[T any] struct {
	// Set is true when the field is present.
	Set bool
	// Value is nil when the field is null.
	Value *T
}

// UnmarshalJSON reads a value or null.
// data: JSON value of the field.
func (p *Patch[T]) UnmarshalJSON(data []byte) error {
	p.Set = true
	return json.Unmarshal(data, &p.Value)
}
