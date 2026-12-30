package briefing

import (
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// isDistantPin reports whether the station is pinned and outside the limits for a reference station.
func isDistantPin(st weather.SelectedStation) bool {
	return st.Category == weather.StationCategoryDistantPin
}

func isDistantCategory(cat string) bool {
	return cat == weather.StationCategoryDistantProxy || cat == weather.StationCategoryDistantPin
}

func distantName(cat string) string {
	if cat == weather.StationCategoryDistantPin {
		return "distant pin"
	}
	return "distant proxy"
}

func distantNameOf(wctx *aerodromeWeatherContext, icao string) string {
	i := slices.IndexFunc(wctx.aerodrome.Stations, func(sr StationReportInput) bool {
		return sr.Selected.Station.ICAO == icao
	})
	if i < 0 {
		return distantName("")
	}
	return distantName(wctx.aerodrome.Stations[i].Selected.Category)
}

// isNeverGreen reports whether the METAR of the station can only make a check worse.
func isNeverGreen(st weather.SelectedStation) bool {
	return isTafStation(st) || isDistantPin(st)
}

// forecastsNearby reports whether the TAF of the station counts as one from nearby: of the aerodrome, of a reference
// station, or of a distant pin at about the height of the aerodrome.
func forecastsNearby(pt preparedTaf) bool {
	return isOwnOrRefCategory(pt.selected.Category) || pt.distantCovers
}

// listDistantTafLeftOut lists a pinned TAF which is too high or too low to stand in for a nearby forecast.
func listDistantTafLeftOut(wctx *aerodromeWeatherContext, st weather.SelectedStation) {
	if !isDistantPin(st) || distantPinCovers(wctx, st) {
		return
	}
	wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
		ID: mustUUIDv7(),
		Item: fmt.Sprintf("%s TAF not used as forecast: elevation differs by %+d ft",
			st.Station.ICAO, st.ElevDiffFt),
		Reason: ReasonNotRated,
	})
}

func distantPinCovers(wctx *aerodromeWeatherContext, st weather.SelectedStation) bool {
	return isDistantPin(st) && max(st.ElevDiffFt, -st.ElevDiffFt) <= wctx.maxElevDiffFt
}

// reportDistantForecast gives the note that the forecast of an aerodrome is the one of a distant pin.
func reportDistantForecast(wctx *aerodromeWeatherContext) []Finding {
	i := slices.IndexFunc(wctx.overlappingTafs, func(pt preparedTaf) bool {
		return pt.distantCovers && pt.selected.Station.ICAO == wctx.tafSubstitute
	})
	if i < 0 {
		return nil
	}
	pt := wctx.overlappingTafs[i]
	noteID := NoteIDDistantForecast
	icao := wctx.aerodrome.Aerodrome.ICAO
	reason := fmt.Sprintf("Forecast from %s, %.0f NM away.", pt.selected.Station.ICAO, pt.selected.DistanceNM)
	nearby := slices.ContainsFunc(wctx.inputs, func(in SnapshotInput) bool {
		return in.Status == InputStatusOK && in.StationCategory != nil && isOwnOrRefCategory(*in.StationCategory)
	})
	if !nearby {
		reason += fmt.Sprintf(" No report from %s or nearby.", icao)
	}
	return []Finding{{
		ID:      mustUUIDv7(),
		Kind:    KindNote,
		NoteID:  &noteID,
		Subject: icao,
		Reason:  reason,
		Values: map[string]any{
			valKeyStationICAO: pt.selected.Station.ICAO,
			valKeyDistanceNM:  pt.selected.DistanceNM,
		},
		// with a TAF before it the forecast of the station has two inputs
		InputIDs: tafInputIDs(wctx, pt.selected.Station.ICAO),
	}}
}

func tafInputIDs(wctx *aerodromeWeatherContext, icao string) []uuid.UUID {
	var ids []uuid.UUID
	for _, pt := range wctx.overlappingTafs {
		if pt.selected.Station.ICAO == icao {
			ids = append(ids, pt.inputID)
		}
	}
	return dedupUUIDs(ids)
}
