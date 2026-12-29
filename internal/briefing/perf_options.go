package briefing

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

// PerfOptions are the chosen cruise settings of a flight or an aircraft, as keys of the cruise profiles of the type.
type PerfOptions struct {
	// Default is the option which sets the speeds and times. It stands first, as a briefing read from the database
	// holds its keys sorted, and a new one must compare equal to it.
	Default string `json:"default"`
	// Options holds the chosen settings, sorted.
	Options []string `json:"options"`
}

// CheckPerfOptions returns the settings with sorted options, or why the aircraft type cannot take them.
// settings: The chosen settings.
// cruise: The cruise profiles of the type, or nil.
func CheckPerfOptions(
	settings PerfOptions,
	cruise *profiles.AircraftTypeCruiseProfiles,
) (PerfOptions, []profiles.Message) {
	settings = sortedPerfOptions(settings)
	options := settings.Options
	if len(options) == 0 || len(options) > maxPerfOptions ||
		len(slices.Compact(slices.Clone(options))) != len(options) ||
		!slices.Contains(options, settings.Default) {
		return PerfOptions{}, invalidText(fieldPerfOptions, "invalid_perf_options",
			fmt.Sprintf("give 1 to %d different options, with the default one among them", maxPerfOptions))
	}
	for _, key := range options {
		if !hasProfile(cruise, key) {
			return PerfOptions{}, invalidText(fieldPerfOptions, "unknown_cruise_setting",
				fmt.Sprintf("the aircraft type has no cruise setting %q", key))
		}
	}
	return settings, nil
}

func sortedPerfOptions(settings PerfOptions) PerfOptions {
	settings.Options = slices.Sorted(slices.Values(settings.Options))
	return settings
}

func hasProfile(cruise *profiles.AircraftTypeCruiseProfiles, key string) bool {
	if cruise == nil {
		return false
	}
	_, ok := cruise.Profiles[key]
	return ok
}

// SelectedPerfOptions returns nil for an empty selection, which stands for the settings of the aircraft.
// settings: The settings of a request, or nil.
func SelectedPerfOptions(settings *PerfOptions) *PerfOptions {
	if settings == nil || len(settings.Options) == 0 && settings.Default == "" {
		return nil
	}
	return settings
}

// PrunePerfOptions leaves out the options which the aircraft type does not have, and returns them. Without the default
// one nothing stays.
// settings: Stored settings.
// cruise: The cruise profiles of the type, or nil.
func PrunePerfOptions(settings PerfOptions, cruise *profiles.AircraftTypeCruiseProfiles) (*PerfOptions, []string) {
	var kept, lost []string
	for _, key := range settings.Options {
		if hasProfile(cruise, key) {
			kept = append(kept, key)
		} else {
			lost = append(lost, key)
		}
	}
	if !slices.Contains(kept, settings.Default) {
		return nil, lost
	}
	return &PerfOptions{Default: settings.Default, Options: kept}, lost
}

// resolvePerfOptions returns the preferred settings of the aircraft, else the default of its type, else nil. lost
// reports whether a preferred option is not in the type.
func resolvePerfOptions(aircraft *AircraftInput) (*PerfOptions, bool) {
	lost := false
	if preferred := aircraft.PreferredPerfOptions; preferred != nil {
		kept, missing := PrunePerfOptions(*preferred, aircraft.CruiseProfiles)
		lost = len(missing) > 0
		if kept != nil {
			return kept, lost
		}
	}
	if key := aircraft.CruiseDefault.Profile; key != nil && hasProfile(aircraft.CruiseProfiles, *key) {
		return &PerfOptions{Default: *key, Options: []string{*key}}, lost
	}
	return nil, lost
}

// effectivePerfOptions returns the settings a flight flies with: its own ones which the type has, and without their
// default one those of the aircraft. lost holds the own ones which the type does not have.
func effectivePerfOptions(own PerfOptions, aircraft *AircraftInput) (*PerfOptions, []string) {
	kept, lost := PrunePerfOptions(own, aircraft.CruiseProfiles)
	if kept == nil {
		kept, _ = resolvePerfOptions(aircraft)
	}
	return kept, lost
}

// encodePerfOptions returns the value of the database column. No settings are the JSON null, as the SQL NULL marks a
// flight of an earlier version.
func encodePerfOptions(settings *PerfOptions) ([]byte, error) {
	raw, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("failed to encode the cruise settings: %w", err)
	}
	return raw, nil
}

// DecodePerfOptions reads the value of a database column, nil without settings.
// raw: The stored JSON, or nil.
func DecodePerfOptions(raw []byte) (*PerfOptions, error) {
	if raw == nil {
		return nil, nil //nolint:nilnil // no settings is a valid value
	}
	var settings *PerfOptions
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, fmt.Errorf("failed to decode the cruise settings: %w", err)
	}
	return settings, nil
}

// samePerfOptions compares stored values by content, as the database reformats JSON. An unreadable one is different,
// and so are the SQL NULL of an earlier version and the JSON null of no settings.
func samePerfOptions(a, b []byte) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	x, xErr := DecodePerfOptions(a)
	y, yErr := DecodePerfOptions(b)
	return xErr == nil && yErr == nil && reflect.DeepEqual(x, y)
}
