package briefing

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// carryOver gives each report whose request failed in an outage the one of the shown briefing, while that has not
// expired: a METAR until it is stale, a TAF until its validity ends. Any answer carries nothing, also an unreadable
// one or one without a report. The answers of the run stay as they are, the returned ones are rated.
func carryOver(
	shown SnapshotDetail,
	reports []StationReportInput,
	nowUTC time.Time,
	metarStaleAfterMin int,
) []StationReportInput {
	out := slices.Clone(reports)
	for i := range out {
		carryMetar(shown, &out[i], nowUTC, metarStaleAfterMin)
		carryTaf(shown, &out[i], nowUTC)
	}
	return out
}

func carryMetar(shown SnapshotDetail, r *StationReportInput, nowUTC time.Time, staleAfterMin int) {
	if !isOutageError(r.MetarFetchErr) {
		return
	}
	station := r.Selected.Station
	for _, input := range shownReports(shown, sourceMetar, station.ICAO) {
		// dated as when it was fetched
		metar, err := weather.SelectLatestMetar(keptText(input, "\n"), input.FetchedAt)
		if err != nil || !nowUTC.Before(weather.MetarStaleAt(station, metar.IssuedAtUTC, staleAfterMin)) {
			continue
		}
		r.MetarFetched, r.MetarFetchedAt, r.MetarFetchErr = true, input.FetchedAt, nil
		r.MetarRaw, r.Metar = *input.Payload, metar
		r.MetarCarried, r.MetarCarriedPartly = true, hasShownGap(shown, sourceMetar, station.ICAO)
		return
	}
}

// carryTaf carries the newest TAF of the shown briefing and, while that one is not valid yet, the one before it. A
// newer TAF of the run which is not valid yet can take the TAF valid now from there as well.
func carryTaf(shown SnapshotDetail, r *StationReportInput, nowUTC time.Time) {
	failed := isOutageError(r.TafFetchErr)
	replacedFailed := r.Replaced != nil && isOutageError(r.Replaced.FetchErr)
	if !failed && !replacedFailed {
		return
	}
	station := r.Selected.Station.ICAO
	var tafs []TafReport
	for _, input := range shownReports(shown, sourceTaf, station) {
		// the "=" ends a report, so that the next line starts one
		taf, err := weather.SelectLatestTaf(keptText(input, "=\n"), input.FetchedAt)
		if err == nil && nowUTC.Before(taf.ValidToUTC) {
			tafs = append(tafs, TafReport{FetchedAt: input.FetchedAt, Raw: *input.Payload, Taf: taf, Carried: true})
		}
	}
	if len(tafs) == 0 {
		return
	}
	// the one which starts last is the newest
	slices.SortStableFunc(tafs, func(a, b TafReport) int {
		return cmp.Or(b.Taf.ValidFromUTC.Compare(a.Taf.ValidFromUTC), b.Taf.IssuedAtUTC.Compare(a.Taf.IssuedAtUTC))
	})
	if failed {
		r.TafFetched, r.TafFetchedAt, r.TafFetchErr = true, tafs[0].FetchedAt, nil
		r.TafRaw, r.Taf = tafs[0].Raw, tafs[0].Taf
		r.TafCarried, r.TafCarriedPartly = true, hasShownGap(shown, sourceTaf, station)
	}
	// a replaced TAF of this run which was answered stands as it is. A valid newer one which cannot be trusted
	// replaces nothing
	at := judgedAt(r.TafCarried, r.TafFetchedAt, nowUTC)
	if !r.Taf.ValidFromUTC.After(nowUTC) && isTrustedTaf(r.Taf, at) || r.Replaced != nil && !replacedFailed {
		return
	}
	for _, old := range tafs {
		if !old.Taf.ValidFromUTC.After(nowUTC) && old.Raw != r.TafRaw {
			r.Replaced = &old
			r.TafCarriedPartly = hasShownGap(shown, sourceTaf, station)
			return
		}
	}
}

// keptText is the answer of an input as far as it was kept: its report and the further ones of the same issue time.
func keptText(input SnapshotInput, separator string) string {
	return strings.Join(append([]string{*input.Payload}, input.SameTime...), separator)
}

// shownReports are the inputs of the shown briefing which hold a current report of a station.
func shownReports(shown SnapshotDetail, source, station string) []SnapshotInput {
	var out []SnapshotInput
	for _, input := range shown.Inputs {
		if isStationInput(input) && input.Source == source && *input.StationICAO == station && holdsReport(input) {
			out = append(out, input)
		}
	}
	return out
}

func holdsReport(input SnapshotInput) bool {
	return input.Status == InputStatusOK && input.Payload != nil
}

// hasShownGap reports whether the shown briefing lists any gap for a station and report type. A request failure must
// not improve a result, and one entry can stand for several causes.
func hasShownGap(shown SnapshotDetail, source, station string) bool {
	return slices.ContainsFunc(shown.InputsStatus.MissingInputs, func(m InputsStatusMissingItem) bool {
		return m.Subject == station && m.Source == source
	})
}

// isTrustedTaf reports whether a TAF can replace the forecast before it.
func isTrustedTaf(t *weather.Taf, nowUTC time.Time) bool {
	return len(t.SameTime) == 0 && datedTaf(t, nowUTC) != nil
}

// judgedAt is the time at which the dates of a report are judged: the fetch of a carried one, as nothing was learned
// of it since.
func judgedAt(carried bool, fetchedAt, nowUTC time.Time) time.Time {
	if carried {
		return fetchedAt
	}
	return nowUTC
}
