package api

import (
	"bytes"
	"encoding/json"
	"reflect"
)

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
	dec := json.NewDecoder(bytes.NewReader(data))
	// the outer decoder does not check the fields of a type which unmarshals itself
	dec.DisallowUnknownFields()
	return dec.Decode(&p.Value)
}

// Wrapped returns the type of the value, so that its required fields can be checked.
func (Patch[T]) Wrapped() reflect.Type {
	return reflect.TypeFor[T]()
}
