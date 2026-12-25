package weather

import "slices"

// compareBest puts the station of the aerodrome first, also before another one at the same place.
func compareBest(a, b SelectedStation) int {
	aOwn, bOwn := a.Category == StationCategoryOwn, b.Category == StationCategoryOwn
	switch {
	case aOwn && !bOwn:
		return -1
	case bOwn && !aOwn:
		return 1
	default:
		return compareDistance(a, b)
	}
}

// LimitStations splits the stations of the aerodromes of a briefing into those which are used and those above the
// limit, both per aerodrome and in their order. A station of several aerodromes counts once. Every aerodrome first
// gets its best station, its own or else the nearest; the others follow by distance.
// selections: Selected stations of each aerodrome, in the order of the aerodromes.
// limit: Number of different stations which are used at most.
func LimitStations(selections [][]SelectedStation, limit int) ([][]SelectedStation, [][]SelectedStation) {
	used := make(map[string]bool)
	use := func(s SelectedStation) {
		if len(used) < limit {
			used[s.Station.ICAO] = true
		}
	}
	for _, selection := range selections {
		if len(selection) > 0 {
			use(slices.MinFunc(selection, compareBest))
		}
	}
	others := slices.Concat(selections...)
	slices.SortFunc(others, compareDistance)
	for _, s := range others {
		use(s)
	}

	kept := make([][]SelectedStation, len(selections))
	left := make([][]SelectedStation, len(selections))
	for i, selection := range selections {
		kept[i] = make([]SelectedStation, 0, len(selection))
		for _, s := range selection {
			if used[s.Station.ICAO] {
				kept[i] = append(kept[i], s)
			} else {
				left[i] = append(left[i], s)
			}
		}
	}
	return kept, left
}
