package profiles

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
)

// ErrDocumentTooLarge is returned when canonicalized JSON exceeds MaxStoredJSONBytes.
var ErrDocumentTooLarge = errors.New("canonical json exceeds maximum allowed size")

// DocumentTooLargeMessage returns a 422 validation message for oversized revision payloads.
func DocumentTooLargeMessage() Message {
	return errMsg(
		codeDocumentTooLarge,
		fieldDocument,
		fmt.Sprintf("canonical JSON exceeds maximum size of %d bytes", MaxStoredJSONBytes),
	)
}

// SHA256Hex computes the lowercase hexadecimal SHA-256 digest of data.
// data: The raw bytes to hash.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CanonicalJSON marshals v into deterministic JSON bytes and returns its SHA-256 hex hash.
// v: The Go value to serialize canonically.
func CanonicalJSON(v any) ([]byte, string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, "", fmt.Errorf("failed to marshal canonical json: %w", err)
	}
	if len(raw) > MaxStoredJSONBytes {
		return nil, "", fmt.Errorf("%w: %d bytes exceeds %d", ErrDocumentTooLarge, len(raw), MaxStoredJSONBytes)
	}
	// round-trip through any so struct and map representations share identical key ordering
	var normalized any
	if err = json.Unmarshal(raw, &normalized); err != nil {
		return nil, "", fmt.Errorf("failed to normalize canonical json: %w", err)
	}
	canonical, err := json.Marshal(normalized)
	if err != nil {
		return nil, "", fmt.Errorf("failed to encode canonical json: %w", err)
	}
	if len(canonical) > MaxStoredJSONBytes {
		return nil, "", fmt.Errorf("%w: %d bytes exceeds %d", ErrDocumentTooLarge, len(canonical), MaxStoredJSONBytes)
	}
	return canonical, SHA256Hex(canonical), nil
}

// AircraftTypeSnapshotJSON merges top-level code and name with the JSON object keys of dataRaw
// and returns the canonical snapshot JSON and its SHA-256 hex hash.
// code: The aircraft type code stored on the revision.
// name: The aircraft type name stored on the revision.
// dataRaw: The JSON payload of AircraftTypeData.
func AircraftTypeSnapshotJSON(code string, name string, dataRaw []byte) ([]byte, string, error) {
	snap, err := unmarshalJSONObject(dataRaw)
	if err != nil {
		return nil, "", fmt.Errorf("failed to decode aircraft type snapshot data: %w", err)
	}
	snap[fieldCode] = code
	snap[fieldName] = name
	return CanonicalJSON(snap)
}

// RegistrationSnapshotJSON merges top-level registration, type_code and active with the JSON object keys
// of dataRaw and returns the canonical snapshot JSON and its SHA-256 hex hash.
// registration: The aircraft registration string stored on the revision.
// typeCode: The parent aircraft type code stored on the revision.
// active: The active flag stored on the revision.
// dataRaw: The JSON payload of RegistrationData.
func RegistrationSnapshotJSON(
	registration string,
	typeCode string,
	active bool,
	dataRaw []byte,
) ([]byte, string, error) {
	snap, err := unmarshalJSONObject(dataRaw)
	if err != nil {
		return nil, "", fmt.Errorf("failed to decode registration snapshot data: %w", err)
	}
	snap["registration"] = registration
	snap["type_code"] = typeCode
	snap["active"] = active
	return CanonicalJSON(snap)
}

func unmarshalJSONObject(raw []byte) (map[string]any, error) {
	obj := make(map[string]any)
	if len(raw) == 0 {
		return obj, nil
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("failed to unmarshal json object: %w", err)
	}
	if obj == nil {
		return make(map[string]any), nil
	}
	return obj, nil
}

// DiffJSON compares two JSON documents and returns leaf-level differences ordered by path.
// oldRaw: The JSON bytes of the previous revision.
// newRaw: The JSON bytes of the current revision.
func DiffJSON(oldRaw []byte, newRaw []byte) ([]DiffItem, error) {
	if len(oldRaw) == 0 || len(newRaw) == 0 {
		return []DiffItem{}, nil
	}
	var oldVal, newVal any
	if err := json.Unmarshal(oldRaw, &oldVal); err != nil {
		return nil, fmt.Errorf("failed to unmarshal previous revision json: %w", err)
	}
	if err := json.Unmarshal(newRaw, &newVal); err != nil {
		return nil, fmt.Errorf("failed to unmarshal current revision json: %w", err)
	}
	diffs := make([]DiffItem, 0)
	diffValues("", oldVal, newVal, &diffs)
	slices.SortFunc(diffs, func(a, b DiffItem) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return diffs, nil
}

func diffValues(prefix string, oldVal any, newVal any, out *[]DiffItem) {
	oldMap, oldIsMap := oldVal.(map[string]any)
	newMap, newIsMap := newVal.(map[string]any)
	if oldIsMap && newIsMap {
		keys := make(map[string]struct{})
		for k := range oldMap {
			keys[k] = struct{}{}
		}
		for k := range newMap {
			keys[k] = struct{}{}
		}
		for k := range keys {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			ov, okOld := oldMap[k]
			nv, okNew := newMap[k]
			switch {
			case !okOld:
				*out = append(*out, DiffItem{Path: path, OldValue: nil, NewValue: nv})
			case !okNew:
				*out = append(*out, DiffItem{Path: path, OldValue: ov, NewValue: nil})
			default:
				diffValues(path, ov, nv, out)
			}
		}
		return
	}
	if !reflect.DeepEqual(oldVal, newVal) {
		*out = append(*out, DiffItem{Path: prefix, OldValue: oldVal, NewValue: newVal})
	}
}
