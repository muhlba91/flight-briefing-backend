package weather

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
)

// GreatCircleDistanceNM computes the WGS-84 spherical great-circle distance in nautical miles.
// lat1: Origin latitude in decimal degrees.
// lon1: Origin longitude in decimal degrees.
// lat2: Destination latitude in decimal degrees.
// lon2: Destination longitude in decimal degrees.
func GreatCircleDistanceNM(lat1, lon1, lat2, lon2 float64) float64 {
	phi1 := lat1 * degToRad
	phi2 := lat2 * degToRad
	dPhi := (lat2 - lat1) * degToRad
	dLam := (lon2 - lon1) * degToRad

	sinDPhi := math.Sin(dPhi / twoFactor)
	sinDLam := math.Sin(dLam / twoFactor)
	a := sinDPhi*sinDPhi + math.Cos(phi1)*math.Cos(phi2)*sinDLam*sinDLam
	if a > 1.0 {
		a = 1.0
	}
	if a < 0.0 {
		a = 0.0
	}
	c := twoFactor * math.Atan2(math.Sqrt(a), math.Sqrt(1.0-a))
	return earthRadiusNM * c
}

// InitialBearingDeg computes the initial WGS-84 great-circle bearing from point 1 to point 2, rounded to 0..359.
// lat1: Origin latitude in decimal degrees.
// lon1: Origin longitude in decimal degrees.
// lat2: Destination latitude in decimal degrees.
// lon2: Destination longitude in decimal degrees.
func InitialBearingDeg(lat1, lon1, lat2, lon2 float64) int {
	phi1 := lat1 * degToRad
	phi2 := lat2 * degToRad
	dLam := (lon2 - lon1) * degToRad

	y := math.Sin(dLam) * math.Cos(phi2)
	x := math.Cos(phi1)*math.Sin(phi2) - math.Sin(phi1)*math.Cos(phi2)*math.Cos(dLam)
	brg := math.Mod(math.Atan2(y, x)*radToDeg+fullCircleDeg, fullCircleDeg)
	rounded := int(math.Round(brg)) % int(fullCircleDeg)
	if rounded < 0 {
		rounded += int(fullCircleDeg)
	}
	return rounded
}

// SelectStations resolves the weather station set for an aerodrome from user pins or automatic fallback.
// aerodrome: Target aerodrome reference coordinates and elevation.
// pins: User station pins for aerodrome; when empty or none is in the catalog, automatic fallback runs.
// stations: Active weather station catalog.
// maxDistNM: Maximum distance in NM for reference stations sourced from rules.
// maxElevDiffFt: Maximum elevation delta in ft for reference stations sourced from rules.
func SelectStations(
	aerodrome AerodromeRef,
	pins []StationPin,
	stations []Station,
	maxDistNM float64,
	maxElevDiffFt int,
) []SelectedStation {
	byICAO := make(map[string]Station, len(stations))
	for _, st := range stations {
		byICAO[strings.ToUpper(strings.TrimSpace(st.ICAO))] = st
	}

	adICAO := strings.ToUpper(strings.TrimSpace(aerodrome.ICAO))
	matchingPins := filterPinsForAerodrome(adICAO, pins)
	if len(matchingPins) > 0 {
		if pinned := resolvePinnedStations(
			aerodrome, adICAO, matchingPins, byICAO, maxDistNM, maxElevDiffFt,
		); len(pinned) > 0 {
			return pinned
		}
	}
	return resolveAutomaticStations(aerodrome, adICAO, stations, byICAO, maxDistNM, maxElevDiffFt)
}

// EvaluateStationHours determines whether a station is currently inside its scheduled METAR operating hours.
// station: The weather station including coordinates and operating schedule.
// nowUTC: The injected evaluation clock timestamp in UTC.
func EvaluateStationHours(station Station, nowUTC time.Time) StationAvailability {
	if station.Hours.Metar == nil {
		return StationAvailability{IsOpen: true}
	}
	now := nowUTC.UTC()
	schedule := activeScheduleString(station.Hours.Metar, now)
	if strings.EqualFold(schedule, hoursH24) || schedule == "" {
		return StationAvailability{IsOpen: true}
	}

	openUTC, closeUTC, ok := parseScheduleWindow(schedule, station.Lat, station.Lon, now)
	if !ok {
		return StationAvailability{IsOpen: true}
	}

	// Overnight window (for example 18:00-02:00): open until closeUTC from yesterday's shift,
	// closed between closeUTC and openUTC, then open from openUTC until next-day closeUTC.
	if !closeUTC.After(openUTC) {
		if !now.After(closeUTC) {
			return StationAvailability{
				IsOpen:   true,
				ClosesAt: &closeUTC,
			}
		}
		nextCloseUTC := closeUTC.AddDate(0, 0, 1)
		if now.Before(openUTC) {
			return StationAvailability{
				IsOpen:          false,
				NotYetAvailable: true,
				ExpectedAt:      &openUTC,
				ClosesAt:        &nextCloseUTC,
			}
		}
		return StationAvailability{
			IsOpen:   true,
			ClosesAt: &nextCloseUTC,
		}
	}

	if now.Before(openUTC) {
		return StationAvailability{
			IsOpen:          false,
			NotYetAvailable: true,
			ExpectedAt:      &openUTC,
			ClosesAt:        &closeUTC,
		}
	}
	if now.After(closeUTC) {
		return StationAvailability{
			IsOpen:   false,
			ClosesAt: &closeUTC,
		}
	}
	return StationAvailability{
		IsOpen:   true,
		ClosesAt: &closeUTC,
	}
}

// MetarStaleAt returns the staleness timestamp for a METAR observation:
// min(issuedAt + staleAfterMin, closingTime) for scheduled stations, or issuedAt + staleAfterMin for H24 stations.
// station: The reporting station metadata and operating schedule.
// issuedAt: The UTC issue timestamp of the METAR report.
// staleAfterMin: Staleness duration in minutes sourced from rules (non-positive fails closed at issuedAt).
func MetarStaleAt(station Station, issuedAt time.Time, staleAfterMin int) time.Time {
	issued := issuedAt.UTC()
	if staleAfterMin <= 0 {
		return issued
	}
	base := issued.Add(time.Duration(staleAfterMin) * time.Minute)
	if station.Hours.Metar == nil {
		return base
	}
	schedule := activeScheduleString(station.Hours.Metar, issued)
	if strings.EqualFold(schedule, hoursH24) || schedule == "" {
		return base
	}
	openUTC, closeUTC, ok := parseScheduleWindow(schedule, station.Lat, station.Lon, issued)
	if !ok {
		return base
	}
	if !closeUTC.After(openUTC) && !issued.Before(openUTC) {
		closeUTC = closeUTC.AddDate(0, 0, 1)
	}
	if closeUTC.After(issued) && closeUTC.Before(base) {
		return closeUTC
	}
	return base
}

func filterPinsForAerodrome(adICAO string, pins []StationPin) []StationPin {
	out := make([]StationPin, 0, len(pins))
	for _, p := range pins {
		if strings.EqualFold(strings.TrimSpace(p.AerodromeICAO), adICAO) {
			out = append(out, p)
		}
	}
	return out
}

func resolvePinnedStations(
	ad AerodromeRef,
	adICAO string,
	pins []StationPin,
	byICAO map[string]Station,
	maxDistNM float64,
	maxElevDiffFt int,
) []SelectedStation {
	seen := make(map[string]struct{}, len(pins))
	out := make([]SelectedStation, 0, len(pins))
	for _, pin := range pins {
		stICAO := strings.ToUpper(strings.TrimSpace(pin.StationICAO))
		if _, dup := seen[stICAO]; dup {
			continue
		}
		st, ok := byICAO[stICAO]
		if !ok {
			continue
		}
		seen[stICAO] = struct{}{}
		sel := buildSelectedStation(ad, adICAO, st, maxDistNM, maxElevDiffFt, pin.Role)
		out = append(out, sel)
	}
	sortSelectedStations(out)
	return out
}

func resolveAutomaticStations(
	ad AerodromeRef,
	adICAO string,
	stations []Station,
	byICAO map[string]Station,
	maxDistNM float64,
	maxElevDiffFt int,
) []SelectedStation {
	out := make([]SelectedStation, 0)
	if ad.OwnMetar || ad.OwnTaf {
		if ownSt, ok := byICAO[adICAO]; ok {
			out = append(out, buildSelectedStation(ad, adICAO, ownSt, maxDistNM, maxElevDiffFt, ""))
		}
	}

	refs := make([]SelectedStation, 0)
	distant := make([]SelectedStation, 0)
	for _, st := range stations {
		stICAO := strings.ToUpper(strings.TrimSpace(st.ICAO))
		if stICAO == adICAO || len(st.Reports) == 0 {
			continue
		}
		sel := buildSelectedStation(ad, adICAO, st, maxDistNM, maxElevDiffFt, "")
		if sel.Category == StationCategoryReference {
			refs = append(refs, sel)
		} else {
			distant = append(distant, sel)
		}
	}

	sortSelectedStations(refs)
	refs = pickReferenceStations(refs)
	out = append(out, refs...)

	if len(refs) == 0 && len(distant) > 0 {
		out = append(out, selectDistantBracketing(distant)...)
	}
	return out
}

// pickReferenceStations returns the nearest of the sorted reference stations. When they have no METAR or no TAF
// between them, the nearest further one which has the missing report is added.
func pickReferenceStations(refs []SelectedStation) []SelectedStation {
	if len(refs) <= maxAutoRefStations {
		return refs
	}
	picked := slices.Clone(refs[:maxAutoRefStations])
	further := refs[maxAutoRefStations:]
	for _, report := range []string{FetchKindMetar, FetchKindTaf} {
		has := func(s SelectedStation) bool { return s.Station.SupportsReport(report) }
		if slices.ContainsFunc(picked, has) {
			continue
		}
		if i := slices.IndexFunc(further, has); i >= 0 {
			picked = append(picked, further[i])
		}
	}
	sortSelectedStations(picked)
	return picked
}

func selectDistantBracketing(distant []SelectedStation) []SelectedStation {
	sortSelectedStations(distant)
	if len(distant) == 1 {
		return distant[:1]
	}

	bestA := -1
	bestB := -1
	bestScore := math.Inf(1)
	for i := range distant {
		for j := i + 1; j < len(distant); j++ {
			sep := bearingSeparationDeg(distant[i].BearingDeg, distant[j].BearingDeg)
			if sep < bracketingMinSepDeg {
				continue
			}
			score := distant[i].DistanceNM + distant[j].DistanceNM
			if score < bestScore {
				bestScore = score
				bestA = i
				bestB = j
			}
		}
	}
	if bestA >= 0 && bestB >= 0 {
		pair := []SelectedStation{distant[bestA], distant[bestB]}
		sortSelectedStations(pair)
		return pair
	}
	return distant[:1]
}

func bearingSeparationDeg(b1, b2 int) float64 {
	diff := math.Abs(float64(b1 - b2))
	if diff > halfCircleDeg {
		diff = fullCircleDeg - diff
	}
	return diff
}

func buildSelectedStation(
	ad AerodromeRef,
	adICAO string,
	st Station,
	maxDistNM float64,
	maxElevDiffFt int,
	pinRole string,
) SelectedStation {
	stICAO := strings.ToUpper(strings.TrimSpace(st.ICAO))
	dist := 0.0
	brg := 0
	if stICAO != adICAO {
		dist = GreatCircleDistanceNM(ad.Lat, ad.Lon, st.Lat, st.Lon)
		brg = InitialBearingDeg(ad.Lat, ad.Lon, st.Lat, st.Lon)
	}
	elevDiff := st.ElevationFt - ad.ElevationFt
	absElev := elevDiff
	if absElev < 0 {
		absElev = -absElev
	}

	cat := StationCategoryDistantProxy
	if stICAO == adICAO {
		cat = StationCategoryOwn
	} else if maxDistNM > 0 && maxElevDiffFt > 0 && dist <= maxDistNM && absElev <= maxElevDiffFt {
		cat = StationCategoryReference
	}
	if cat == StationCategoryDistantProxy && pinRole != "" {
		cat = StationCategoryDistantPin
	}

	return SelectedStation{
		Station:    st,
		DistanceNM: dist,
		BearingDeg: brg,
		ElevDiffFt: elevDiff,
		Category:   cat,
		PinRole:    pinRole,
	}
}

func sortSelectedStations(list []SelectedStation) {
	slices.SortFunc(list, func(a, b SelectedStation) int {
		if c := cmp.Compare(categoryOrder(a.Category), categoryOrder(b.Category)); c != 0 {
			return c
		}
		return compareDistance(a, b)
	})
}

func compareDistance(a, b SelectedStation) int {
	if math.Abs(a.DistanceNM-b.DistanceNM) > floatEps {
		return cmp.Compare(a.DistanceNM, b.DistanceNM)
	}
	return cmp.Compare(a.Station.ICAO, b.Station.ICAO)
}

func categoryOrder(cat string) int {
	switch cat {
	case StationCategoryOwn:
		return categoryRankOwn
	case StationCategoryReference:
		return categoryRankReference
	default:
		return categoryRankDistantProxy
	}
}

func activeScheduleString(hours *MetarHours, refUTC time.Time) string {
	if strings.TrimSpace(hours.SummerUTC) != "" && isSummerTime(refUTC) {
		return strings.TrimSpace(hours.SummerUTC)
	}
	return strings.TrimSpace(hours.WinterUTC)
}

func isSummerTime(refUTC time.Time) bool {
	loc, err := time.LoadLocation(viennaTimeZone)
	return err == nil && refUTC.In(loc).IsDST()
}

func parseScheduleWindow(schedule string, lat, lon float64, dateUTC time.Time) (time.Time, time.Time, bool) {
	parts := strings.Split(schedule, "-")
	if len(parts) != pairPartsCount {
		return time.Time{}, time.Time{}, false
	}
	openUTC, ok := parseClockPoint(strings.TrimSpace(parts[0]), lat, lon, dateUTC)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	closeUTC, ok := parseClockPoint(strings.TrimSpace(parts[1]), lat, lon, dateUTC)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	return openUTC, closeUTC, true
}

func parseClockPoint(spec string, lat, lon float64, dateUTC time.Time) (time.Time, bool) {
	switch strings.ToUpper(spec) {
	case hoursBCMT, hoursSR, hoursSS, hoursECET:
		st, err := daylight.ComputeSunTimes(lat, lon, dateUTC)
		if err != nil {
			return time.Time{}, false
		}
		switch strings.ToUpper(spec) {
		case hoursBCMT:
			return st.BCMT, true
		case hoursSR:
			return st.Sunrise, true
		case hoursSS:
			return st.Sunset, true
		default:
			return st.ECET, true
		}
	}
	parts := strings.Split(spec, ":")
	if len(parts) != pairPartsCount {
		return time.Time{}, false
	}
	hour, err1 := strconv.Atoi(parts[0])
	minute, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || hour < 0 || hour > maxHour || minute < 0 || minute > maxMinute {
		return time.Time{}, false
	}
	if hour == maxHour && minute != 0 {
		return time.Time{}, false
	}
	u := dateUTC.UTC()
	if hour == maxHour && minute == 0 {
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1), true
	}
	return time.Date(u.Year(), u.Month(), u.Day(), hour, minute, 0, 0, time.UTC), true
}
