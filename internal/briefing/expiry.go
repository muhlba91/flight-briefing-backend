package briefing

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

// forecastEnd is when the newest TAF of a station is overtaken: at the end of its validity, and when the next one is
// due, zero without listed issue times.
type forecastEnd struct {
	validTo, nextDue time.Time
}

// endRatings ends every weather finding which rests on a report as soon as its data is overtaken, whatever its color:
// when the next forecast is due, when the forecast ends, when a METAR which counts is too old, and at the start of the
// departure refresh window if it was evaluated before that.
func endRatings(findings []Finding, wctx *aerodromeWeatherContext, in EvalInput) {
	phaseStart := in.ETD.UTC().Add(-in.refreshWindow())
	forecasts := forecastEnds(wctx, in)

	for i := range findings {
		f := &findings[i]
		if f.Kind != KindCheck || f.CheckCode == nil || *f.CheckCode == rules.CheckDaylight ||
			// a check without a rating has nothing which could end
			f.Rating == nil || *f.Rating == RatingUnknown {
			continue
		}
		inputs := restsOn(wctx, f.InputIDs)
		if len(inputs) == 0 {
			continue
		}
		var nextDue time.Time
		// a report carried from before the refresh window does not count as checked within it
		if slices.ContainsFunc(inputs, func(input SnapshotInput) bool {
			return input.CarriedOver && input.FetchedAt.Before(phaseStart)
		}) {
			f.StaleAt = minTimePtr(f.StaleAt, &phaseStart)
			nameTime(f, valKeyDepartureRefresh, phaseStart)
		}
		for _, input := range inputs {
			if input.Source == sourceTaf {
				nextDue = endWithForecast(f, forecasts[*input.StationICAO], nextDue)
			}
		}
		if !phaseStart.Before(in.NowUTC.UTC()) {
			f.StaleAt = minTimePtr(f.StaleAt, &phaseStart)
			nameTime(f, valKeyDepartureRefresh, phaseStart)
		}
		if !nextDue.IsZero() {
			nameTime(f, valKeyNextForecastDue, nextDue)
		}
	}
}

// endWithForecast ends a finding with the forecast of a station and returns the earliest time at which one of its
// forecasts so far is due.
func endWithForecast(f *Finding, end forecastEnd, nextDue time.Time) time.Time {
	f.StaleAt = minTimePtr(f.StaleAt, &end.validTo)
	if end.nextDue.IsZero() {
		return nextDue
	}
	f.StaleAt = minTimePtr(f.StaleAt, &end.nextDue)
	if !nextDue.IsZero() {
		return earliest(nextDue, end.nextDue)
	}
	return end.nextDue
}

// nameTime names a time at which a finding may end, so that a client can tell the cause.
func nameTime(f *Finding, key string, at time.Time) {
	if f.Values == nil {
		f.Values = map[string]any{}
	}
	f.Values[key] = at.UTC().Format(time.RFC3339)
}

// restsOn returns the inputs of a finding which hold a current report.
func restsOn(wctx *aerodromeWeatherContext, ids []uuid.UUID) []SnapshotInput {
	var out []SnapshotInput
	for _, input := range wctx.inputs {
		if input.Status == InputStatusOK && input.Payload != nil && slices.Contains(ids, input.ID) {
			out = append(out, input)
		}
	}
	return out
}

// forecastEnds gives the end of the newest TAF of each station, which also ends the TAF it replaces.
func forecastEnds(wctx *aerodromeWeatherContext, in EvalInput) map[string]forecastEnd {
	out := map[string]forecastEnd{}
	for _, sr := range wctx.aerodrome.Stations {
		taf := sr.Taf
		if taf == nil || taf.IsNil || taf.IsCanceled {
			continue
		}
		fetchedAt := sr.TafFetchedAt
		if fetchedAt.IsZero() {
			fetchedAt = in.NowUTC
		}
		end := forecastEnd{validTo: taf.ValidToUTC.UTC()}
		if due, ok := sr.Selected.Station.NextTafDue(
			datedTaf(taf, judgedAt(sr.TafCarried, fetchedAt, in.NowUTC)),
			fetchedAt,
			wctx.tafDelay,
		); ok {
			end.nextDue = due.UTC()
		}
		out[sr.Selected.Station.ICAO] = end
	}
	return out
}
