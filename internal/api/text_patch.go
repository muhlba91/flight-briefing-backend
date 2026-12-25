package api

import "encoding/json"

// TextPatch is a text of a request body, which tells a missing field from null.
type TextPatch struct {
	// Value is nil when the field is missing, and empty when it is null.
	Value *string
	// Null is true when the field is null.
	Null bool
}

// UnmarshalJSON reads a text or null.
// data: JSON value of the field.
func (p *TextPatch) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	p.Value = &text
	p.Null = string(data) == "null"
	return nil
}
