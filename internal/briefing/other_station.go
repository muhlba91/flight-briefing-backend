package briefing

import (
	"cmp"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// otherReport is a METAR or TAF answer of another station than the aerodrome, while it can count for the rating.
type otherReport struct {
	inputID uuid.UUID
	station weather.SelectedStation
	// unread is set when a part of the answer cannot be read or trusted
	unread bool
}

// processOtherMetar processes the METAR of another station than the aerodrome. What cannot be read of it bars green
// only for the checks which the METAR of the aerodrome itself does not cover, so it is kept apart.
func processOtherMetar(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) {
	var inputID uuid.UUID
	reason, unread, groups := capsApart(wctx, func() {
		inputID = processStationMetar(wctx, sr, ad, nowUTC, mode, thresholds)
		if slices.ContainsFunc(wctx.ratedMetars, func(pm preparedMetar) bool {
			return pm.inputID == inputID && pm.hasUnknownToks
		}) {
			wctx.hasUnknownTokens = true
		}
	})
	wctx.otherMetarCapReason = cmp.Or(wctx.otherMetarCapReason, reason)
	wctx.otherMetarUnknownGroups = append(wctx.otherMetarUnknownGroups, groups...)
	if stationMetarUse(ad.Role, sr.Selected, mode) != metarNote {
		wctx.otherMetars = append(wctx.otherMetars, otherReport{
			inputID: inputID, station: sr.Selected, unread: unread,
		})
	}
}

func processOtherTaf(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	thresholds weather.TafThresholds,
) {
	var inputIDs []uuid.UUID
	reason, unread, groups := capsApart(wctx, func() {
		inputIDs = processStationTaf(wctx, sr, ad, nowUTC, thresholds)
	})
	wctx.otherTafCapReason = cmp.Or(wctx.otherTafCapReason, reason)
	wctx.otherTafUnknownGroups = append(wctx.otherTafUnknownGroups, groups...)
	for _, inputID := range inputIDs {
		wctx.otherTafs = append(wctx.otherTafs,
			otherReport{inputID: inputID, station: sr.Selected, unread: unread})
	}
}

// processOwnTaf processes the TAF of the aerodrome itself and remembers an answer which cannot be trusted in full.
func processOwnTaf(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	thresholds weather.TafThresholds,
) {
	failed, unknown := len(wctx.failedInputs), wctx.hasUnknownTokens
	wctx.hasUnknownTokens = false
	processStationTaf(wctx, sr, ad, nowUTC, thresholds)
	// unknown groups can hold anything, also in a TAF which misses the window
	if sr.TafParseErr != nil || len(wctx.failedInputs) > failed || wctx.hasUnknownTokens {
		wctx.ownTafDoubtful = true
	}
	wctx.hasUnknownTokens = wctx.hasUnknownTokens || unknown
}

// capsApart runs process and returns why its report bars green, which it keeps from the aerodrome as a whole. It
// also reports whether that is because a part of the report cannot be read or trusted, and what a headline names.
func capsApart(wctx *aerodromeWeatherContext, process func()) (string, bool, []string) {
	unknown, failed, replaced := wctx.hasUnknownTokens, wctx.failedCapReason, wctx.replacedCapReason
	groups := wctx.unknownGroups
	wctx.unknownGroups = nil
	wctx.hasUnknownTokens, wctx.failedCapReason, wctx.replacedCapReason = false, "", ""
	process()
	reason := wctx.failedCapReason
	if wctx.hasUnknownTokens {
		reason = capReasonUnknownGroup
	}
	unread := reason != ""
	named := wctx.unknownGroups
	wctx.unknownGroups = groups
	reason = cmp.Or(reason, wctx.replacedCapReason)
	wctx.hasUnknownTokens, wctx.failedCapReason, wctx.replacedCapReason = unknown, failed, replaced
	return reason, unread, named
}

// gapCapReason says why a green check is not to be trusted, or is empty.
func (wctx *aerodromeWeatherContext) gapCapReason(check string) string {
	reason := wctx.weatherGapCapReason
	if !ownMetarComplete(wctx, check) {
		reason = cmp.Or(reason, wctx.otherMetarCapReason)
		if wctx.otherRunwayShear && !ownMetarComplete(wctx, rules.CheckSurfaceWind) {
			reason = cmp.Or(reason, capReasonHazard)
		}
	}
	// no TAF has a dewpoint, so the own METAR decides there what another station's TAF may cap
	spreadFromOwn := check == rules.CheckDewpointSpread && ownMetarComplete(wctx, check)
	if !ownTafComplete(wctx, check) && !spreadFromOwn {
		reason = cmp.Or(reason, wctx.otherTafCapReason)
	}
	return reason
}
