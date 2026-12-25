package briefing

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

type legSpeed struct {
	tasKt  float64
	source string
	// aboveTable is set when the level is above the highest altitude of the table.
	aboveTable bool
}

type tablePoint struct {
	altitudeFt float64
	tasKt      float64
}

// cruiseSpeed returns the true airspeed at a level: from the cruise table, else the default speed. A speed below
// minCruiseKt means that none is known.
func cruiseSpeed(table []tablePoint, defaultKt float64, altitudeFt int) legSpeed {
	if len(table) == 0 {
		return legSpeed{tasKt: defaultKt, source: TASSourceDefault}
	}
	altitude := float64(altitudeFt)
	lowest, highest := table[0], table[len(table)-1]
	switch {
	case altitude > highest.altitudeFt:
		return legSpeed{tasKt: highest.tasKt, source: TASSourceClamped, aboveTable: true}
	case altitude < lowest.altitudeFt:
		return legSpeed{tasKt: lowest.tasKt, source: TASSourceClamped}
	}
	above := slices.IndexFunc(table, func(p tablePoint) bool { return p.altitudeFt >= altitude })
	upper := table[above]
	if upper.altitudeFt <= altitude {
		return legSpeed{tasKt: upper.tasKt, source: TASSourceProfile}
	}
	lower := table[above-1]
	share := (altitude - lower.altitudeFt) / (upper.altitudeFt - lower.altitudeFt)
	return legSpeed{tasKt: lower.tasKt + share*(upper.tasKt-lower.tasKt), source: TASSourceProfile}
}

// cruiseTable returns the points with a speed of the cruise setting, sorted by altitude. It is empty when no
// or more than one profile of the type matches.
func cruiseTable(aircraft *AircraftInput, setting string) []tablePoint {
	wanted := cruiseKey(setting)
	if wanted == "" || aircraft.CruiseProfiles == nil {
		return nil
	}
	var matches []string
	for key := range aircraft.CruiseProfiles.Profiles {
		if cruiseKey(key) == wanted {
			matches = append(matches, key)
		}
	}
	if len(matches) != 1 {
		return nil
	}

	var table []tablePoint
	for _, point := range aircraft.CruiseProfiles.Profiles[matches[0]].Points {
		altitude, hasAltitude := point["pressure_alt_ft"].(float64)
		tas, hasTAS := point["tas_kt"].(float64)
		if hasAltitude && hasTAS && tas >= minCruiseKt {
			table = append(table, tablePoint{altitudeFt: altitude, tasKt: tas})
		}
	}
	// of two speeds at one altitude the lower one stays, which gives the longer time
	slices.SortFunc(table, func(a, b tablePoint) int {
		return cmp.Or(cmp.Compare(a.altitudeFt, b.altitudeFt), cmp.Compare(a.tasKt, b.tasKt))
	})
	return slices.CompactFunc(table, func(a, b tablePoint) bool { return a.altitudeFt == b.altitudeFt })
}

// cruiseKey makes "65 % - Performance" of a file and the profile key "65_performance" equal.
func cruiseKey(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '%' || r == '-' || r == '_' {
			return -1
		}
		return unicode.ToLower(r)
	}, name)
}
