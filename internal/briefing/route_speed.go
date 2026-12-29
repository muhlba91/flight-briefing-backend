package briefing

import (
	"cmp"
	"slices"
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

// cruiseTable returns the points with a speed of the cruise profile with this key, sorted by altitude.
func cruiseTable(aircraft *AircraftInput, key string) []tablePoint {
	if aircraft.CruiseProfiles == nil {
		return nil
	}
	var table []tablePoint
	for _, point := range aircraft.CruiseProfiles.Profiles[key].Points {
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
