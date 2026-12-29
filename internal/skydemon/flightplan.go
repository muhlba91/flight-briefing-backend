package skydemon

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var coordinatePattern = regexp.MustCompile(
	`^([NS])(\d{2})(\d{2})(\d{2}\.\d+)\s+([EW])(\d{3})(\d{2})(\d{2}\.\d+)$`)

// Position is a position of a route.
type Position struct {
	// Lat is the latitude in decimal degrees.
	Lat float64
	// Lon is the longitude in decimal degrees.
	Lon float64
}

// Plan is what of a .flightplan file pre-fills a route and checks that both files are of the same one.
type Plan struct {
	// Registration is the aircraft of the file as written, or empty.
	Registration string
	// ETD is the departure time of the file, or nil.
	ETD *time.Time
	// Points holds the departure, the points along the route and the destination.
	Points []Position
	// Alternate is the alternate of the file, or nil.
	Alternate *Position
}

// ParseFlightPlan reads a .flightplan file, and rejects anything which could give a wrong route.
// The user exports the file from SkyDemon (https://www.skydemon.aero/) and uploads it; nothing is fetched from
// SkyDemon. Its subscription terms apply: https://www.skydemon.aero/Store/subscriptionterms_1.htm.
// content: Text of the file, with or without a byte order mark.
func ParseFlightPlan(content string) (Plan, error) {
	plan, rejection := parseFlightPlan(content)
	if rejection != nil {
		return Plan{}, rejection
	}
	return plan, nil
}

func parseFlightPlan(content string) (Plan, *Error) {
	f := file{field: FieldFlightPlan, name: nameFlightPlanForUser}
	var plan Plan
	root, rejection := f.document(content)
	if rejection != nil {
		return plan, rejection
	}
	if root.name.Space != "" || root.name.Local != rootFlightPlan {
		return plan, f.reject(codeWrongRoot, "is not a SkyDemon flight plan")
	}
	aircraft, rejection := f.single(root, "Aircraft")
	if rejection != nil {
		return plan, rejection
	}
	if aircraft != nil {
		plan.Registration = aircraft.attrs["Registration"]
	}
	route, rejection := f.single(root, "PrimaryRoute")
	if rejection != nil {
		return plan, rejection
	}
	if route == nil {
		return plan, f.reject(codeMissingRoute, "has no route")
	}
	return plan, f.route(route, &plan)
}

func (f file) route(route *element, plan *Plan) *Error {
	if rules, ok := route.attrs["Rules"]; ok && !strings.EqualFold(rules, "Vfr") {
		return f.reject(codeUnsupportedRules, "is not planned under VFR; only VFR routes are supported")
	}
	if raw, ok := route.attrs["Time"]; ok {
		etd, rejection := f.filetime(raw)
		if rejection != nil {
			return rejection
		}
		plan.ETD = &etd
	}

	if slices.ContainsFunc(route.children, hidesTarget) {
		return f.reject(codeUnsupportedLeg, "has a leg of a type which is not supported")
	}
	legs := route.childrenNamed(elementLeg)
	switch {
	case len(legs) == 0:
		return f.reject(codeEmptyRoute, "has a route without legs")
	case len(legs) > MaxLegs:
		return f.reject(codeTooManyLegs, "has more than %d legs", MaxLegs)
	}

	start, rejection := f.point(route, "Start", "at the departure")
	if rejection != nil {
		return rejection
	}
	plan.Points = []Position{start}
	for i, leg := range legs {
		point, legRejection := f.point(leg, "To", "on leg "+strconv.Itoa(i+1))
		if legRejection != nil {
			return legRejection
		}
		plan.Points = append(plan.Points, point)
	}

	alternate, rejection := f.single(route, elementAlt)
	if rejection != nil || alternate == nil {
		return rejection
	}
	point, rejection := f.point(alternate, "To", "at the alternate")
	if rejection != nil {
		return rejection
	}
	plan.Alternate = &point
	return nil
}

// hidesTarget reports whether a child of the route leads to a point which is not read, and so would be missing
// in the check against the .gpx file.
func hidesTarget(child *element) bool {
	known := child.name.Space == "" && (child.name.Local == elementLeg || child.name.Local == elementAlt)
	return !known && child.hasTarget() || slices.ContainsFunc(child.children, (*element).hasTarget)
}

func (f file) point(e *element, positionAttr, where string) (Position, *Error) {
	raw := e.attrs[positionAttr]
	if raw == "" {
		return Position{}, f.reject(codeMissingCoords, "has no position %s", where)
	}
	lat, lon, ok := parseCoordinates(raw)
	if !ok {
		return Position{}, f.reject(codeInvalidCoords, "has an invalid position %s", where)
	}
	return Position{Lat: lat, Lon: lon}, nil
}

// filetime converts the 100 ns ticks since 1601 of a departure time.
func (f file) filetime(raw string) (time.Time, *Error) {
	ticks, err := strconv.ParseInt(raw, 10, 64)
	if err == nil && ticks > 0 {
		etd := time.Unix(ticks/ticksPerSecond-filetimeEpochOffset, ticks%ticksPerSecond*nanosPerTick).UTC()
		first := time.Date(minETDYear, time.January, 1, 0, 0, 0, 0, time.UTC)
		last := time.Date(maxETDYear, time.January, 1, 0, 0, 0, 0, time.UTC)
		if !etd.Before(first) && !etd.After(last) {
			return etd, nil
		}
	}
	return time.Time{}, f.reject(codeInvalidETD, "has an invalid departure time")
}

// parseCoordinates reads a position like "N471500.00 E0143000.00" in degrees, minutes and seconds.
func parseCoordinates(raw string) (float64, float64, bool) {
	m := coordinatePattern.FindStringSubmatch(raw)
	if m == nil {
		return 0, 0, false
	}
	lat, latOK := degrees(m[1] == "S", m[2], m[3], m[4], maxLatitude)
	lon, lonOK := degrees(m[5] == "W", m[6], m[7], m[8], maxLongitude)
	return lat, lon, latOK && lonOK
}

func degrees(negative bool, deg, minutes, seconds string, limit float64) (float64, bool) {
	d, errD := strconv.ParseFloat(deg, 64)
	m, errM := strconv.ParseFloat(minutes, 64)
	s, errS := strconv.ParseFloat(seconds, 64)
	if errD != nil || errM != nil || errS != nil || m >= minutesPerDeg || s >= minutesPerDeg {
		return 0, false
	}
	value := d + m/minutesPerDeg + s/secondsPerDeg
	if value > limit {
		return 0, false
	}
	if negative {
		value = -value
	}
	return value, true
}
