package weather_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func selected(icao, category string, distanceNM float64) weather.SelectedStation {
	return weather.SelectedStation{
		Station:    weather.Station{ICAO: icao},
		Category:   category,
		DistanceNM: distanceNM,
	}
}

func icaos(selections [][]weather.SelectedStation) [][]string {
	out := make([][]string, len(selections))
	for i, selection := range selections {
		out[i] = []string{}
		for _, s := range selection {
			out[i] = append(out[i], s.Station.ICAO)
		}
	}
	return out
}

func TestLimitStations(t *testing.T) {
	t.Parallel()

	const (
		own     = weather.StationCategoryOwn
		ref     = weather.StationCategoryReference
		distant = weather.StationCategoryDistantProxy
	)

	tests := []struct {
		name       string
		selections [][]weather.SelectedStation
		limit      int
		kept       [][]string
		left       [][]string
	}{
		{
			name:       "all within the limit",
			selections: [][]weather.SelectedStation{{selected("LZA1", own, 0), selected("LZA2", ref, 5)}},
			limit:      2,
			kept:       [][]string{{"LZA1", "LZA2"}},
			left:       [][]string{{}},
		},
		{
			name: "every aerodrome gets its best station before any second one",
			selections: [][]weather.SelectedStation{
				{selected("LZA1", own, 0), selected("LZA2", ref, 1)},
				{selected("LZB1", ref, 30), selected("LZB2", ref, 40)},
				{selected("LZC1", own, 0), selected("LZC2", ref, 2)},
			},
			limit: 4,
			kept:  [][]string{{"LZA1", "LZA2"}, {"LZB1"}, {"LZC1"}},
			left:  [][]string{{}, {"LZB2"}, {"LZC2"}},
		},
		{
			name: "without an own station the nearest is the best, whatever its category",
			selections: [][]weather.SelectedStation{
				{selected("LZA1", ref, 20), selected("LZA2", distant, 10)},
				{selected("LZB1", own, 0)},
			},
			limit: 2,
			kept:  [][]string{{"LZA2"}, {"LZB1"}},
			left:  [][]string{{"LZA1"}, {}},
		},
		{
			name: "a shared station counts once and is kept for every aerodrome",
			selections: [][]weather.SelectedStation{
				{selected("LZA1", own, 0), selected("LZS1", ref, 8)},
				{selected("LZS1", ref, 4), selected("LZB2", ref, 6)},
			},
			limit: 3,
			kept:  [][]string{{"LZA1", "LZS1"}, {"LZS1", "LZB2"}},
			left:  [][]string{{}, {}},
		},
		{
			name: "the others follow by distance and then by code, in the order of the selection",
			selections: [][]weather.SelectedStation{
				{
					selected("LZA1", own, 0),
					selected("LZA4", ref, 9),
					selected("LZA3", ref, 7),
					selected("LZA2", ref, 7),
				},
			},
			limit: 2,
			kept:  [][]string{{"LZA1", "LZA2"}},
			left:  [][]string{{"LZA4", "LZA3"}},
		},
		{
			name:       "the own station comes before another one at the same place",
			selections: [][]weather.SelectedStation{{selected("LZA1", ref, 0), selected("LZA2", own, 0)}},
			limit:      1,
			kept:       [][]string{{"LZA2"}},
			left:       [][]string{{"LZA1"}},
		},
		{
			name: "more aerodromes than the limit",
			selections: [][]weather.SelectedStation{
				{selected("LZA1", own, 0)}, {selected("LZB1", own, 0)}, {selected("LZC1", own, 0)},
			},
			limit: 2,
			kept:  [][]string{{"LZA1"}, {"LZB1"}, {}},
			left:  [][]string{{}, {}, {"LZC1"}},
		},
		{
			name:       "a limit of 0",
			selections: [][]weather.SelectedStation{{selected("LZA1", own, 0)}},
			limit:      0,
			kept:       [][]string{{}},
			left:       [][]string{{"LZA1"}},
		},
		{
			name:       "an aerodrome without stations",
			selections: [][]weather.SelectedStation{{}, {selected("LZB1", ref, 3)}},
			limit:      3,
			kept:       [][]string{{}, {"LZB1"}},
			left:       [][]string{{}, {}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			kept, left := weather.LimitStations(tc.selections, tc.limit)

			assert.Equal(t, tc.kept, icaos(kept))
			assert.Equal(t, tc.left, icaos(left))
		})
	}
}
