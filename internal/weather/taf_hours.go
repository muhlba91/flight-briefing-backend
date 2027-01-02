package weather

import (
	"encoding/json"

	"go.yaml.in/yaml/v4"
)

// TafIssue is one listed issue time of the routine TAFs of a station. Without further keys it is written as "HHMM".
type TafIssue struct {
	// At is the issue time as HHMM in UTC.
	At string `json:"at" yaml:"at"`
	// Days is TafDaysMonFri, empty for every day. It counts by the UTC date of the issue.
	Days string `json:"days,omitempty" yaml:"days"`
}

// MarshalJSON writes an issue time without further keys as a string.
func (i TafIssue) MarshalJSON() ([]byte, error) {
	if i == (TafIssue{At: i.At}) {
		return json.Marshal(i.At)
	}
	type object TafIssue
	return json.Marshal(object(i))
}

// UnmarshalJSON reads a string or an object.
// data: The JSON value.
func (i *TafIssue) UnmarshalJSON(data []byte) error {
	var at string
	if err := json.Unmarshal(data, &at); err == nil {
		*i = TafIssue{At: at}
		return nil
	}
	type object TafIssue
	return json.Unmarshal(data, (*object)(i))
}

// UnmarshalYAML reads a string or an object without unknown keys.
// node: The YAML value.
func (i *TafIssue) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*i = TafIssue{At: node.Value}
		return nil
	}
	type object TafIssue
	var decoded object
	if err := node.Load(&decoded, yaml.WithUniqueKeys(), yaml.WithKnownFields()); err != nil {
		return err
	}
	*i = TafIssue(decoded)
	return nil
}
