package briefing

import "github.com/muhlba91/flight-briefing-backend/internal/weather"

// setViaStation names the station other than the aerodrome which decides a finding, with its distance and elevation
// difference. The reason does not change.
func setViaStation(f *Finding, wctx *aerodromeWeatherContext, icao string) {
	// a later pass can give the check to another station, while the values still name the one of the window; without
	// via_station, an elevation difference is one of the check itself and stays
	if _, named := f.Values[valKeyViaStation]; named {
		for _, key := range []string{valKeyViaStation, valKeyDistanceNM, valKeyElevDiffFt} {
			delete(f.Values, key)
		}
	}
	for _, sr := range wctx.aerodrome.Stations {
		if sr.Selected.Station.ICAO == icao && sr.Selected.Category != weather.StationCategoryOwn {
			f.Values[valKeyViaStation] = icao
			f.Values[valKeyDistanceNM] = sr.Selected.DistanceNM
			f.Values[valKeyElevDiffFt] = sr.Selected.ElevDiffFt
			return
		}
	}
}

func applyViaStations(findings []Finding, wctx *aerodromeWeatherContext) {
	for i := range findings {
		icao, ok := findings[i].Values[valKeyStationICAO].(string)
		if ok && findings[i].Kind == KindCheck {
			setViaStation(&findings[i], wctx, icao)
		}
	}
}
