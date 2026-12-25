package weather_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func TestSelectStations_ReportTypesLeavePinsAsTheyAre(t *testing.T) {
	t.Parallel()

	ad := weather.AerodromeRef{ICAO: "LZA1", Lat: 47, Lon: 14}
	stations := []weather.Station{{ICAO: "LZT1", Lat: 47.3, Lon: 14, Reports: []string{"taf"}}}
	var pins []weather.StationPin
	want := []string{"LZR1", "LZR2", "LZR3", "LZR4"}
	for i, icao := range want {
		stations = append(stations, weather.Station{
			ICAO: icao, Lat: 47.05 + float64(i)*0.05, Lon: 14, Reports: []string{"metar"},
		})
		pins = append(pins, weather.StationPin{AerodromeICAO: ad.ICAO, StationICAO: icao, Role: "reference"})
	}

	var got []string
	for _, s := range weather.SelectStations(ad, pins, stations, 30, 1000) {
		got = append(got, s.Station.ICAO)
	}

	assert.Equal(t, want, got)
}

func TestSelectStations_ReportTypes(t *testing.T) {
	t.Parallel()

	const (
		maxDistNM     = 30
		maxElevDiffFt = 1000
	)
	ad := weather.AerodromeRef{ICAO: "LZA1", Lat: 47, Lon: 14, ElevationFt: 1000}
	// the further north, the further away: 0.1 degrees are 6 NM
	station := func(icao string, north float64, elevationFt int, reports ...string) weather.Station {
		return weather.Station{ICAO: icao, Lat: 47 + north, Lon: 14, ElevationFt: elevationFt, Reports: reports}
	}
	metar := func(icao string, north float64) weather.Station { return station(icao, north, 1000, "metar") }
	taf := func(icao string, north float64) weather.Station { return station(icao, north, 1000, "taf") }
	threeMetar := []weather.Station{metar("LZR1", 0.05), metar("LZR2", 0.1), metar("LZR3", 0.15)}

	tests := []struct {
		name     string
		stations []weather.Station
		want     []string
	}{
		{
			name:     "the nearest further station with a TAF is added",
			stations: append([]weather.Station{taf("LZT2", 0.3), metar("LZR4", 0.2), taf("LZT1", 0.25)}, threeMetar...),
			want:     []string{"LZR1", "LZR2", "LZR3", "LZT1"},
		},
		{
			name: "the nearest further station with a METAR is added",
			stations: []weather.Station{
				taf("LZT1", 0.05), taf("LZT2", 0.1), taf("LZT3", 0.15), taf("LZT4", 0.2), metar("LZR1", 0.25),
			},
			want: []string{"LZT1", "LZT2", "LZT3", "LZR1"},
		},
		{
			name: "both reports missing, sorted by distance",
			stations: []weather.Station{
				station("LZS1", 0.05, 1000, "speci"), station("LZS2", 0.1, 1000, "speci"),
				station("LZS3", 0.15, 1000, "speci"), taf("LZT1", 0.2), metar("LZR1", 0.25),
			},
			want: []string{"LZS1", "LZS2", "LZS3", "LZT1", "LZR1"},
		},
		{
			name: "one further station with both missing reports is added once",
			stations: []weather.Station{
				station("LZS1", 0.05, 1000, "speci"), station("LZS2", 0.1, 1000, "speci"),
				station("LZS3", 0.15, 1000, "speci"), station("LZB1", 0.2, 1000, "metar", "taf"),
			},
			want: []string{"LZS1", "LZS2", "LZS3", "LZB1"},
		},
		{
			name: "both reports among the three",
			stations: []weather.Station{
				metar("LZR1", 0.05), metar("LZR2", 0.1), taf("LZT1", 0.15), taf("LZT2", 0.2),
			},
			want: []string{"LZR1", "LZR2", "LZT1"},
		},
		{
			name: "no further reference station has the report",
			stations: append([]weather.Station{
				taf("LZD1", 0.6), station("LZD2", 0.3, 3000, "taf"), metar("LZR4", 0.2),
			}, threeMetar...),
			want: []string{"LZR1", "LZR2", "LZR3"},
		},
		{
			name:     "fewer than three reference stations",
			stations: []weather.Station{metar("LZR1", 0.05), metar("LZR2", 0.1), taf("LZD1", 0.6)},
			want:     []string{"LZR1", "LZR2"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got []string
			for _, s := range weather.SelectStations(ad, nil, tc.stations, maxDistNM, maxElevDiffFt) {
				got = append(got, s.Station.ICAO)
			}

			assert.Equal(t, tc.want, got)
		})
	}
}
