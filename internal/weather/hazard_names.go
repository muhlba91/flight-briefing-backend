package weather

import (
	"slices"
	"strings"
)

// HazardNames returns the names of the hazards of a group of UnratedHazards or RecentHazards.
// group: Weather or wind shear group as returned by UnratedHazards or RecentHazards.
func HazardNames(group string) []string {
	if strings.HasPrefix(group, "WS") {
		return []string{"wind shear"}
	}
	codes := strings.TrimLeft(group, "+-")
	codes = strings.TrimPrefix(strings.TrimPrefix(codes, "RE"), "VC")
	var names []string
	// a weather group is a sequence of codes of two letters
	for ; len(codes) >= 2; codes = codes[2:] {
		switch codes[:2] {
		case "GR":
			names = append(names, "hail")
		case "GS":
			names = append(names, "small hail")
		case "PL":
			names = append(names, "ice pellets")
		case "VA":
			names = append(names, "volcanic ash")
		case "PO":
			names = append(names, "dust or sand whirls")
		case "SQ":
			names = append(names, "squalls")
		case "FC":
			names = append(names, "funnel cloud")
		case "SS":
			names = append(names, "sandstorm")
		case "DS":
			names = append(names, "dust storm")
		}
	}
	return names
}

// FogGroups returns the groups with fog at the aerodrome, as reported. Shallow fog and fog in the vicinity do not
// limit the visibility there and are left out.
func (e Elements) FogGroups() []string {
	var groups []string
	for _, w := range e.Weather {
		if w.Intensity != "VC" && !slices.Contains(w.Descriptors, "MI") && slices.Contains(w.Obscuration, "FG") {
			groups = append(groups, w.Raw)
		}
	}
	return groups
}
