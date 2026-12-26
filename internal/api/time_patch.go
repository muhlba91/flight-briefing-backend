package api

import (
	"encoding/json"
	"time"
)

// TimePatch is a time of a request body, which tells a missing field from null.
type TimePatch struct {
	// Value is nil when the field is missing, and the zero time when it is null.
	Value *time.Time
}

// UnmarshalJSON reads a time or null.
// data: JSON value of the field.
func (p *TimePatch) UnmarshalJSON(data []byte) error {
	var value time.Time
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	p.Value = &value
	return nil
}
