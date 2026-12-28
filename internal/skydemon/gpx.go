package skydemon

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

var decimalPattern = regexp.MustCompile(`^-?\d{1,3}(\.\d+)?$`)

// GPXPoint is a route point of a .gpx file.
type GPXPoint struct {
	// Lat is the latitude in decimal degrees.
	Lat float64
	// Lon is the longitude in decimal degrees.
	Lon float64
	// Name is the display name, or empty.
	Name string
	// Code is the ICAO or reporting point designator, or empty.
	Code string
}

// GPX is the route of a .gpx file.
type GPX struct {
	// Name is the name of the route, or empty.
	Name string
	// Points holds the route points, with an exported alternate as the last one.
	Points []GPXPoint
}

// ParseGPX reads the route of a .gpx file.
// The user exports the file from SkyDemon (https://www.skydemon.aero/) and uploads it; nothing is fetched from
// SkyDemon. Its subscription terms apply: https://www.skydemon.aero/Store/subscriptionterms_1.htm.
// content: Text of the file, with or without a byte order mark.
func ParseGPX(content string) (GPX, error) {
	gpx, rejection := parseGPX(content)
	if rejection != nil {
		return GPX{}, rejection
	}
	return gpx, nil
}

func parseGPX(content string) (GPX, *Error) {
	f := file{field: FieldGPX, name: nameGPXForUser}
	var gpx GPX
	root, rejection := f.document(content)
	if rejection != nil {
		return gpx, rejection
	}
	if root.name.Space != namespaceGPX || root.name.Local != "gpx" {
		return gpx, f.reject(codeWrongRoot, "is not a GPX 1.1 file")
	}
	route, rejection := f.single(root, "rte")
	if rejection != nil {
		return gpx, rejection
	}
	if route == nil {
		return gpx, f.reject(codeMissingRoute, "has no route")
	}
	if gpx.Name, rejection = f.childText(route, "name"); rejection != nil {
		return gpx, rejection
	}
	points := route.childrenNamed("rtept")
	// one more than legs, and the alternate
	if len(points) > MaxLegs+2 {
		return gpx, f.reject(codeTooManyLegs, "has more than %d legs", MaxLegs)
	}
	for i, e := range points {
		point, pointRejection := f.gpxPoint(e, "at point "+strconv.Itoa(i+1))
		if pointRejection != nil {
			return gpx, pointRejection
		}
		gpx.Points = append(gpx.Points, point)
	}
	return gpx, nil
}

func (f file) childText(parent *element, name string) (string, *Error) {
	child, rejection := f.single(parent, name)
	if rejection != nil || child == nil {
		return "", rejection
	}
	// the caller checks control characters before it trims
	return string(child.text), nil
}

func (f file) gpxPoint(e *element, where string) (GPXPoint, *Error) {
	var point GPXPoint
	rawLat, rawLon := e.attrs["lat"], e.attrs["lon"]
	if rawLat == "" || rawLon == "" {
		return point, f.reject(codeMissingCoords, "has no position %s", where)
	}
	var latOK, lonOK bool
	point.Lat, latOK = parseDecimal(rawLat, maxLatitude)
	point.Lon, lonOK = parseDecimal(rawLon, maxLongitude)
	if !latOK || !lonOK {
		return point, f.reject(codeInvalidCoords, "has an invalid position %s", where)
	}
	var rejection *Error
	if point.Name, rejection = f.childText(e, "name"); rejection != nil {
		return point, rejection
	}
	point.Code, rejection = f.childText(e, "sym")
	return point, rejection
}

func parseDecimal(raw string, limit float64) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if !decimalPattern.MatchString(raw) {
		return 0, false
	}
	value, err := strconv.ParseFloat(raw, 64)
	return value, err == nil && math.Abs(value) <= limit
}

// Match returns the points of gpx which belong to the points and to the alternate of plan. The alternate
// is nil when the file has none. Files of different routes are rejected.
// plan: Route of the .flightplan file.
// gpx: Route of the .gpx file.
func Match(plan Plan, gpx GPX) ([]GPXPoint, *GPXPoint, error) {
	f := file{field: FieldGPX, name: nameGPXForUser}
	n := len(plan.Points)
	withAlternate := plan.Alternate != nil && len(gpx.Points) == n+1
	if len(gpx.Points) != n && !withAlternate {
		return nil, nil, f.reject(codeGPXMismatch,
			"has another number of points than the .flightplan file; export both again from the same route")
	}
	for i, p := range plan.Points {
		if !near(p, gpx.Points[i]) {
			return nil, nil, f.reject(codeGPXMismatch,
				"differs from the .flightplan file at point %d; export both again from the same route", i+1)
		}
	}
	if !withAlternate {
		return gpx.Points, nil, nil
	}
	if !near(*plan.Alternate, gpx.Points[n]) {
		return nil, nil, f.reject(codeGPXMismatch,
			"has another alternate than the .flightplan file; export both again from the same route")
	}
	return gpx.Points[:n], &gpx.Points[n], nil
}

func near(a Point, b GPXPoint) bool {
	// 180 degrees west and east are the same longitude
	lon := math.Remainder(a.Lon-b.Lon, fullCircle)
	return math.Abs(a.Lat-b.Lat) <= pointTolerance+floatSlack && math.Abs(lon) <= pointTolerance+floatSlack
}
