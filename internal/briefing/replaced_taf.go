package briefing

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// coverageStart is the time from which a TAF has to cover a window: its start, and now while the window is running.
func coverageStart(windowStart, windowEnd, nowUTC time.Time) time.Time {
	if nowUTC.After(windowStart) && nowUTC.Before(windowEnd) {
		return nowUTC.UTC()
	}
	return windowStart.UTC()
}

// holdsAt reports whether the answer is a forecast whose validity includes nowUTC, as only such a one can stand
// before a newer one.
func (r *TafReport) holdsAt(nowUTC time.Time) bool {
	t := r.Taf
	return r.FetchErr == nil && r.ParseErr == nil && t != nil && !t.IsNil && !t.IsCanceled &&
		!t.ValidFromUTC.After(nowUTC) && nowUTC.Before(t.ValidToUTC)
}

// validAt reports whether the answer holds at nowUTC and can be trusted to cover.
func (r *TafReport) validAt(nowUTC time.Time) bool {
	return r.holdsAt(nowUTC) && !isIssuedInFuture(r.Taf.IssuedAtUTC, nowUTC)
}

// readReplacedInput adds the input of the TAF which a newer one is about to replace and returns it for the rating,
// nil without one which is valid now. It reports whether that gap is listed here and bars green, as the service gave
// no answer which can be read. An answer without such a TAF is missing coverage like any other.
func readReplacedInput(
	wctx *aerodromeWeatherContext,
	st weather.SelectedStation,
	report *TafReport,
	ad AerodromeEvalInput,
	nowUTC time.Time,
) (*weather.Taf, uuid.UUID, bool) {
	icao := st.Station.ICAO
	rec := newStationSnapshotInput(mustUUIDv7(), sourceTaf, ad.Aerodrome.ICAO, st, report.FetchedAt, nowUTC)
	rec.replaced, rec.CarriedOver = true, report.Carried
	if report.Raw != "" {
		raw := report.Raw
		rec.Payload = &raw
	}
	t := report.Taf
	if t != nil && !t.IsNil && !t.IsCanceled {
		validFrom, validTo := t.ValidFromUTC.UTC(), t.ValidToUTC.UTC()
		rec.IssuedAt, rec.ValidFrom, rec.ValidTo = issueTime(t.IssuedAtUTC), &validFrom, &validTo
		rec.SameTime = tafTexts(t.SameTime)
	}

	fetchErr, parseErr := classifyReportErrors(report.FetchErr, report.ParseErr)
	if fetchErr != nil || parseErr != nil {
		rec.Status = InputStatusFailed
		wctx.inputs = append(wctx.inputs, rec)
		recordReplacedFailure(wctx, icao, fetchErr, parseErr)
		return nil, rec.ID, true
	}

	// as for the newest answer: what is skipped is listed, and a future issue time is not current data
	recordSkippedTafs(wctx, icao, t)
	judged := judgedAt(report.Carried, report.FetchedAt, nowUTC)
	if t != nil && isIssuedInFuture(t.IssuedAtUTC, judged) {
		recordFailedReport(wctx, icao, sourceTaf, capReasonFutureReport,
			fmt.Sprintf("%s TAF issue time is in the future", icao))
	}
	if report.holdsAt(nowUTC) {
		rec.Status = InputStatusOK
		wctx.inputs = append(wctx.inputs, rec)
		return t, rec.ID, false
	}
	// an ended forecast holds nothing any more
	if t != nil && (t.IsNil || t.IsCanceled || nowUTC.Before(t.ValidToUTC)) && recordUnknownTafTokens(wctx, icao, t) {
		wctx.hasUnknownTokens = true
	}
	// dates which cannot be confirmed can hide that it holds
	if t != nil && !t.IsNil && !t.IsCanceled {
		recordTafDateProblem(wctx, icao, t, judged)
	}
	rec.Status = InputStatusMissing
	wctx.inputs = append(wctx.inputs, rec)
	return nil, rec.ID, false
}

// recordReplacedFailure lists the time until the newest TAF starts as missing, when the one valid now could not be
// fetched or read. A failed request never gives a green.
func recordReplacedFailure(wctx *aerodromeWeatherContext, icao string, fetchErr, parseErr error) {
	cause := "received, but unreadable"
	if fetchErr != nil {
		cause = fetchFailureCause(fetchErr)
	} else {
		// it can hold any hazard
		wctx.hasUnknownTokens = true
		var future *weather.FutureIssueError
		var unreadable *weather.UnreadableReportError
		switch {
		case errors.As(parseErr, &future):
			recordFutureLines(wctx, icao, sourceTaf, future.Lines)
			recordUnreadableReports(wctx, icao, sourceTaf, future.Unreadable)
		case errors.As(parseErr, &unreadable):
			recordUnreadableReports(wctx, icao, sourceTaf, unreadable.Reports)
		}
	}
	wctx.hasUncoveredTaf = true
	wctx.missingItems = append(wctx.missingItems, InputsStatusMissingItem{
		Subject: icao, Source: sourceTaf, Status: InputStatusMissing,
	})
	// apart from failedCapReason, so that a note on another station does not call its groups unreadable
	wctx.replacedCapReason = capReasonReplacedTaf
	recordFailedReport(wctx, icao, sourceTaf, "",
		fmt.Sprintf("%s TAF until the newest one starts (could not be checked: %s)", icao, cause))
}

// coverAsPair reports whether a TAF and the newer one which replaces it can be trusted and cover the window together.
func coverAsPair(old, newest *weather.Taf, from, to, oldAt, newestAt time.Time) bool {
	return isTrustedTaf(old, oldAt) && newest.DateProblem(newestAt) == "" &&
		coverTogether([]*weather.Taf{cutTaf(old, newest.ValidFromUTC), newest}, from, to)
}

// cutTaf ends a TAF where a newer one starts, so that nothing of it from then on rates. What cannot be read of it
// stays, also a change group outside its validity, whose time cannot be trusted.
func cutTaf(taf *weather.Taf, at time.Time) *weather.Taf {
	if at.After(taf.ValidToUTC) {
		return taf
	}
	cut := *taf
	cut.ValidToUTC = at.UTC()
	cut.CutShort = true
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

// tafHazards are the hazards without a check of the conditions of a TAF over the window, by forecast period.
func tafHazards(eval weather.TafEvalResult) []hazardGroups {
	var hazards []hazardGroups
	add := func(period string, groups []string) {
		if len(groups) > 0 {
			hazards = append(hazards, hazardGroups{period: period, groups: groups})
		}
	}
	for _, seg := range eval.PrevailingSegments {
		if seg.Before != nil {
			add(seg.Period(), seg.Before.UnratedHazards())
		}
		add(seg.Period(), seg.Elements.UnratedHazards())
	}
	for _, group := range eval.OverlappingChangeGroups {
		add(group.Period(), group.Elements.UnratedHazards())
	}
	return hazards
}
