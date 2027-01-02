package briefing

import (
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// noteOverdueForecasts notes each station whose TAF a check rests on while the forecast after it is overdue. It changes
// no rating and no end. A carried TAF counts as of its fetch, as nothing was learned of later ones.
func noteOverdueForecasts(findings []Finding, wctx *aerodromeWeatherContext, in EvalInput) []Finding {
	var notes []Finding
	icao := wctx.aerodrome.Aerodrome.ICAO
	for _, sr := range wctx.aerodrome.Stations {
		if sr.Taf == nil || sr.Taf.IsNil || sr.Taf.IsCanceled {
			continue
		}
		at := in.NowUTC.UTC()
		if sr.TafCarried {
			at = sr.TafFetchedAt.UTC()
		}
		st := sr.Selected
		issue, overdue := st.Station.OverdueTafIssue(datedTaf(sr.Taf, at), at, wctx.tafDelay)
		if !overdue {
			continue
		}
		inputIDs := ratedTafInputs(findings, wctx, st.Station.ICAO)
		if len(inputIDs) == 0 {
			continue
		}
		on := dateSuffix(issue, in.NowUTC)
		noteID := NoteIDOverdueForecast
		note := Finding{
			ID:       mustUUIDv7(),
			Kind:     KindNote,
			NoteID:   &noteID,
			Subject:  icao,
			Reason:   fmt.Sprintf("The %sZ forecast%s is overdue.", issue.Format("1504"), on),
			InputIDs: inputIDs,
		}
		if st.Station.ICAO != icao {
			note.Reason = fmt.Sprintf("The %sZ forecast of %s (%.0f NM)%s is overdue.",
				issue.Format("1504"), st.Station.ICAO, st.DistanceNM, on)
			note.Values = map[string]any{valKeyStationICAO: st.Station.ICAO, valKeyDistanceNM: st.DistanceNM}
		}
		notes = append(notes, note)
	}
	return notes
}

// ratedTafInputs are the TAF inputs of a station which a rated weather check rests on.
func ratedTafInputs(findings []Finding, wctx *aerodromeWeatherContext, station string) []uuid.UUID {
	var ids []uuid.UUID
	for _, f := range findings {
		if f.Kind != KindCheck || f.Rating == nil || *f.Rating == RatingUnknown {
			continue
		}
		for _, input := range restsOn(wctx, f.InputIDs) {
			if input.Source == sourceTaf && *input.StationICAO == station && !slices.Contains(ids, input.ID) {
				ids = append(ids, input.ID)
			}
		}
	}
	return ids
}
