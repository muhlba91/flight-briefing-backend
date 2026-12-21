package rules

import "errors"

var (
	// ErrInvalidRules is returned when a rules document fails schema or semantic validation.
	ErrInvalidRules = errors.New("invalid rules configuration")
	// ErrYAMLAliasForbidden is returned when a rules YAML document uses anchors or aliases.
	ErrYAMLAliasForbidden = errors.New("yaml aliases are forbidden in rules configuration")
	// ErrYAMLTooComplex is returned when a rules YAML document exceeds nesting or node bounds.
	ErrYAMLTooComplex = errors.New("rules yaml exceeds complexity bounds")
)
