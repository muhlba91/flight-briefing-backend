package briefing

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const capReasonReplacedTaf = "no forecast until the newest one starts"

// coverageStart is the time from which a TAF has to cover a window: its start, and now while the window is running.
func coverageStart(windowStart, windowEnd, nowUTC time.Time) time.Time {
	if nowUTC.After(windowStart) && nowUTC.Before(windowEnd) {
		return nowUTC.UTC()
	}
	return windowStart.UTC()
}

// validAt reports whether the answer is a TAF which holds at nowUTC, as only such a one can stand before a newer one.
func (r *TafReport) validAt(nowUTC time.Time) bool {
	t := r.Taf
	return r.FetchErr == nil && r.ParseErr == nil && t != nil && !t.IsNil && !t.IsCanceled &&
		!isIssuedInFuture(t.IssuedAtUTC, nowUTC) &&
		!t.ValidFromUTC.After(nowUTC) && nowUTC.Before(t.ValidToUTC)
}

// readReplacedInput adds the input of the TAF which a newer one is about to replace and returns it for the rating.
// Without one which is valid now, the time until the newer one starts is listed as missing and bars green.
func readReplacedInput(
	wctx *aerodromeWeatherContext,
	st weather.SelectedStation,
	report *TafReport,
	ad AerodromeEvalInput,
	nowUTC time.Time,
) (*weather.Taf, uuid.UUID) {
	icao := st.Station.ICAO
	rec := newStationSnapshotInput(mustUUIDv7(), sourceTaf, ad.Aerodrome.ICAO, st, report.FetchedAt, nowUTC)
	rec.replaced = true
	if report.Raw != "" {
		raw := report.Raw
		rec.Payload = &raw
	}
	if t := report.Taf; t != nil && !t.IsNil && !t.IsCanceled {
		validFrom, validTo := t.ValidFromUTC.UTC(), t.ValidToUTC.UTC()
		rec.IssuedAt, rec.ValidFrom, rec.ValidTo = issueTime(t.IssuedAtUTC), &validFrom, &validTo
	}

	var cause string
	switch {
	case report.validAt(nowUTC):
		rec.Status = InputStatusOK
		wctx.inputs = append(wctx.inputs, rec)
		recordSkippedTafs(wctx, icao, report.Taf)
		return report.Taf, rec.ID
	case report.FetchErr != nil:
		rec.Status, cause = InputStatusFailed, fetchFailureCause(report.FetchErr)
	case report.ParseErr != nil:
		rec.Status, cause = InputStatusFailed, "received, but unreadable"
		var unreadable *weather.UnreadableReportError
		if errors.As(report.ParseErr, &unreadable) {
			recordUnreadableReports(wctx, icao, sourceTaf, unreadable.Reports)
		}
	default:
		rec.Status, cause = InputStatusMissing, "the weather service gave none which is valid now"
	}
	wctx.inputs = append(wctx.inputs, rec)
	wctx.hasUncoveredTaf = true
	wctx.missingItems = append(wctx.missingItems, InputsStatusMissingItem{
		Subject: icao, Source: sourceTaf, Status: InputStatusMissing,
	})
	recordFailedReport(wctx, icao, sourceTaf, capReasonReplacedTaf,
		fmt.Sprintf("%s TAF until the newest one starts (could not be checked: %s)", icao, cause))
	return nil, rec.ID
}

// coverAsPair reports whether a TAF and the newer one which replaces it can be trusted and cover the window together.
func coverAsPair(old, newest *weather.Taf, from, to, nowUTC time.Time) bool {
	return len(old.SameTime) == 0 && old.DateProblem(nowUTC) == "" && newest.DateProblem(nowUTC) == "" &&
		coverTogether([]*weather.Taf{cutTaf(old, newest.ValidFromUTC), newest}, from, to)
}

// cutTaf ends a TAF where a newer one starts, so that nothing of it from then on rates. What cannot be read of it
// stays, also a change group outside its validity, whose time cannot be trusted.
func cutTaf(taf *weather.Taf, at time.Time) *weather.Taf {
	if !at.Before(taf.ValidToUTC) {
		return taf
	}
	cut := *taf
	cut.ValidToUTC = at.UTC()
	cut.Groups = make([]weather.TafGroup, 0, len(taf.Groups))
	for _, group := range taf.Groups {
		if !group.OutOfValidity {
			if !group.ValidFromUTC.Before(at) {
				continue
			}
			if group.ValidToUTC.After(at) {
				group.ValidToUTC = at.UTC()
			}
		}
		cut.Groups = append(cut.Groups, group)
	}
	return &cut
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// tafHazards are the hazards without a check of the conditions of a TAF over the window.
func tafHazards(eval weather.TafEvalResult) []string {
	var hazards []string
	for _, seg := range eval.PrevailingSegments {
		if seg.Before != nil {
			hazards = append(hazards, seg.Before.UnratedHazards()...)
		}
		hazards = append(hazards, seg.Elements.UnratedHazards()...)
	}
	for _, group := range eval.OverlappingChangeGroups {
		hazards = append(hazards, group.Elements.UnratedHazards()...)
	}
	return hazards
}
