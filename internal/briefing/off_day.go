package briefing

import (
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// noteOffDayForecasts names the next expected forecast of each station whose TAF a check rests on or misses, when an
// issue time before it does not apply on its day. It changes no rating and no end.
func noteOffDayForecasts(findings []Finding, wctx *aerodromeWeatherContext, in EvalInput) []Finding {
	var notes []Finding
	icao := wctx.aerodrome.Aerodrome.ICAO
	now := in.NowUTC.UTC()
	for _, sr := range wctx.aerodrome.Stations {
		st := sr.Selected
		next, off := st.Station.NextTafIssueAfterOffDays(datedTaf(sr.Taf, now), now, wctx.tafDelay)
		// after an unusable answer or a failed request there is something to retry, which the note would deny
		if !off || sr.TafCarried || hasFailedTaf(wctx, st.Station.ICAO) {
			continue
		}
		missed := slices.ContainsFunc(wctx.missingItems, func(m InputsStatusMissingItem) bool {
			return m.Subject == st.Station.ICAO && m.Source == sourceTaf
		})
		if !missed && len(ratedTafInputs(findings, wctx, st.Station.ICAO)) == 0 {
			continue
		}
		until := next.Format("1504Z") + dateSuffix(next, now)
		noteID := NoteIDOffDayForecast
		note := Finding{
			ID:       mustUUIDv7(),
			Kind:     KindNote,
			NoteID:   &noteID,
			Subject:  icao,
			Reason:   fmt.Sprintf("No forecast expected until %s.", until),
			InputIDs: tafInputs(wctx, st.Station.ICAO),
		}
		if st.Station.ICAO != icao {
			note.Reason = fmt.Sprintf("No forecast expected from %s (%.0f NM) until %s.",
				st.Station.ICAO, st.DistanceNM, until)
			note.Values = map[string]any{valKeyStationICAO: st.Station.ICAO, valKeyDistanceNM: st.DistanceNM}
		}
		notes = append(notes, note)
	}
	return notes
}

// hasFailedTaf reports whether a TAF answer of a station could not be used or trusted, also the one before the newest.
func hasFailedTaf(wctx *aerodromeWeatherContext, station string) bool {
	untrusted := slices.ContainsFunc(wctx.failedInputs, func(m InputsStatusMissingItem) bool {
		return m.Subject == station && m.Source == sourceTaf
	})
	return untrusted || slices.ContainsFunc(wctx.inputs, func(input SnapshotInput) bool {
		return input.Source == sourceTaf && input.Status == InputStatusFailed &&
			input.StationICAO != nil && *input.StationICAO == station
	})
}

// tafInputs are the TAF inputs of a station, also those without a report.
func tafInputs(wctx *aerodromeWeatherContext, station string) []uuid.UUID {
	var ids []uuid.UUID
	for _, input := range wctx.inputs {
		if input.Source == sourceTaf && input.StationICAO != nil && *input.StationICAO == station {
			ids = append(ids, input.ID)
		}
	}
	return ids
}
