package briefing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/skydemon"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// RoutePreviewParams holds the files of a route and the values which complete or replace those of the files.
type RoutePreviewParams struct {
	// GPXXML is the content of the .gpx file.
	GPXXML string
	// FlightPlanXML is the content of the .flightplan file, or nil.
	FlightPlanXML *string
	// LastPoint is LastPointAlternate or LastPointDestination, or nil. A .flightplan file decides it instead.
	LastPoint *string
	// MissingAltitudeFt is the altitude of the legs for which the .gpx file has none, or nil.
	MissingAltitudeFt *int
	// RegistrationID is the chosen aircraft, or nil for the one of the .flightplan file.
	RegistrationID *uuid.UUID
	// ETDUTC is the chosen departure time, or nil for the one of the .flightplan file.
	ETDUTC *time.Time
	// AlternateICAO is the chosen alternate, empty for none, or nil for the one of the files: that of the
	// .flightplan file, else the last point when LastPoint is LastPointAlternate.
	AlternateICAO *string
	// PerfOptions are the chosen cruise settings, or nil for those of the aircraft.
	PerfOptions *PerfOptions
}

// RoutePoint is a point of a route.
type RoutePoint struct {
	// Seq is 0 for the departure.
	Seq int
	// Name is the name of the .gpx file or of the aerodrome.
	Name *string
	// Code is the designator of the .gpx file.
	Code *string
	// ICAO is the code of the aerodrome.
	ICAO *string
	// Lat is the latitude of the .gpx file.
	Lat float64
	// Lon is the longitude of the .gpx file.
	Lon float64
	// Kind is one of the skydemon kinds.
	Kind string
	// ReferenceData reports whether the point is an aerodrome of the reference data.
	ReferenceData bool
}

// RouteAlternate is the alternate of a route. Its position is nil when only its code is known.
type RouteAlternate struct {
	// Name is the name of the aerodrome or of the .gpx file.
	Name *string
	// ICAO is the code of the aerodrome.
	ICAO *string
	// Lat is the latitude.
	Lat *float64
	// Lon is the longitude.
	Lon *float64
	// ReferenceData reports whether the alternate is an aerodrome of the reference data.
	ReferenceData bool
}

// RouteLeg is a leg of a route. Speed and time are nil without an aircraft or a cruise speed.
type RouteLeg struct {
	// Seq is 1 for the first leg, and the seq of the point it ends at.
	Seq int
	// AltitudeFt is the planned level in feet, or nil when the file has none and none is given.
	AltitudeFt *int
	// AltitudeTyped reports whether the altitude is the one of the request.
	AltitudeTyped bool
	// AltitudeRef is skydemon.RefAMSL, or "fl" for a flight level of a route which was stored from a .flightplan file.
	AltitudeRef string
	// DistanceNM is the great circle distance.
	DistanceNM float64
	// CourseDeg is the initial true course.
	CourseDeg int
	// TASKt is the true airspeed.
	TASKt *float64
	// TASSource is one of the TASSource constants.
	TASSource *string
	// ETEMin is the still air time in minutes.
	ETEMin *float64
}

// RouteTotals holds the sums of a route and the still air values of its alternate.
type RouteTotals struct {
	// DistanceNM is the distance from departure to destination.
	DistanceNM float64
	// ETEMin is the still air time, rounded up to whole minutes.
	ETEMin *int
	// ETAUTC is the still air arrival time.
	ETAUTC *time.Time
	// AlternateDistanceNM is the distance from destination to alternate.
	AlternateDistanceNM *float64
	// AlternateETEMin is the still air time to the alternate, rounded up to whole minutes.
	AlternateETEMin *int
	// AlternateETAUTC is the still air arrival time at the alternate.
	AlternateETAUTC *time.Time
}

// RouteAircraft is the aircraft of the times of a route.
type RouteAircraft struct {
	// RegistrationID is the app.registration UUID.
	RegistrationID uuid.UUID
	// Registration is the aircraft tail sign.
	Registration string
	// TypeCode is the aircraft type code.
	TypeCode string
	// Source is one of RouteAircraftRequested, RouteAircraftFile, ResolutionSourcePreferred or
	// ResolutionSourceLastUsed.
	Source string
	// Unverified is true when the type or registration revision is not confirmed.
	Unverified bool
}

// RouteWarning names something of a preview which the pilot has to check.
type RouteWarning struct {
	// Code is the stable identifier.
	Code string
	// Message is a human-readable explanation.
	Message string
}

// RoutePreview is a route with its distances and times, of a preview or of a stored flight.
type RoutePreview struct {
	// Name is the name of the .gpx file, else built from departure and destination, while LastPointRequired from
	// the departure alone.
	Name string
	// NameFromFile reports whether the name is the one of the .gpx file.
	NameFromFile bool
	// Points holds departure, points along the route and destination.
	Points []RoutePoint
	// Legs holds one leg less than Points, none while LastPointRequired.
	Legs []RouteLeg
	// Totals holds the sums.
	Totals RouteTotals
	// Alternate is the effective alternate, or nil.
	Alternate *RouteAlternate
	// ETDUTC is the departure time of the arrival times, or nil.
	ETDUTC *time.Time
	// FileETDUTC is the departure time of the .flightplan file, or nil.
	FileETDUTC *time.Time
	// FileRegistration is the aircraft of the .flightplan file, or nil.
	FileRegistration *string
	// PerfOptions are the cruise settings of the times, or nil.
	PerfOptions *PerfOptions
	// Aircraft is the aircraft of the times, or nil.
	Aircraft *RouteAircraft
	// Warnings lists what has to be checked.
	Warnings []RouteWarning
	// LastPointRequired reports that it is not known where the route ends: Points holds all points of the file,
	// and there are no legs, totals or alternate.
	LastPointRequired bool
	// LastPointHint is what the route name suggests the last point is, or nil.
	LastPointHint *string
}

// routeData is what a preview reads from the database.
type routeData struct {
	seed       SeedInfo
	aerodromes []sqlc.ListCurrentSeedAerodromesRow
	aircraft   *AircraftInput
	source     string
}

// legLevel is the planned level of a leg.
type legLevel struct {
	altitudeFt *int
	ref        string
	typed      bool
}

// filePoint is the alternate of the files before its match with the reference data, its texts as written.
type filePoint struct {
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	Name string  `json:"name,omitempty"`
	Code string  `json:"code,omitempty"`
}

type routeBuilder struct {
	// plan is nil without a .flightplan file.
	plan    *skydemon.Plan
	gpxName string
	// gpxPoints are those of the route, so without an alternate.
	gpxPoints     []skydemon.GPXPoint
	fileAlternate *filePoint
	levels        []legLevel
	aerodromes    []sqlc.ListCurrentSeedAerodromesRow
	preview       RoutePreview
}

// PreviewRoute reads the route files and returns distances and still air times without storing anything.
// ctx: The request context.
// userID: The user whose aircraft are used.
// params: The files and the values which replace those of the files.
func (s *Service) PreviewRoute(ctx context.Context, userID uuid.UUID, params RoutePreviewParams) (RoutePreview, error) {
	if s.pool == nil {
		return RoutePreview{}, ErrNilPool
	}
	params, err := validateRoutePreviewParams(params)
	if err != nil {
		return RoutePreview{}, err
	}
	b, err := parseRouteFiles(params)
	if err != nil {
		return RoutePreview{}, err
	}
	if b.plan != nil {
		b.preview.FileRegistration = b.text(b.plan.Registration, "the registration in the .flightplan file")
	}
	data, err := s.loadRouteData(ctx, userID, params.RegistrationID, b.preview.FileRegistration, false)
	if err != nil {
		return RoutePreview{}, err
	}
	b.aerodromes = data.aerodromes

	etd := b.departureTime(params.ETDUTC, s.now().UTC())
	b.points()
	b.alternate(params.AlternateICAO)
	b.name()
	b.aircraft(data, params.RegistrationID != nil)
	if err = b.perfOptions(data.aircraft, params.PerfOptions); err != nil {
		return RoutePreview{}, err
	}
	if !b.preview.LastPointRequired {
		b.legs(data.aircraft)
		b.totals(etd)
	}

	at := s.now().UTC()
	if etd != nil {
		at = *etd
	}
	if outdated, _, _, _ := checkSeedValidity(data.seed, at, at); outdated {
		b.warn("reference_data_not_current", "the aerodrome data is not current, check the aerodromes yourself")
	}
	return b.preview, nil
}

func validateRoutePreviewParams(params RoutePreviewParams) (RoutePreviewParams, error) {
	msgs := make([]profiles.Message, 0)
	if params.GPXXML == "" {
		msgs = append(msgs, invalidText(skydemon.FieldGPX, "gpx_required",
			"choose the .gpx file of the route; a .flightplan file alone is not enough")...)
	}
	if last := params.LastPoint; last != nil && *last != LastPointAlternate && *last != LastPointDestination {
		msgs = append(msgs, invalidText(fieldLastPoint, "invalid_last_point",
			"the last point is the alternate or the destination")...)
	}
	if ft := params.MissingAltitudeFt; ft != nil && (*ft < 0 || *ft > skydemon.MaxAltitudeFt) {
		msgs = append(msgs, invalidText(fieldMissingAltitude, "invalid_altitude",
			fmt.Sprintf("enter an altitude from 0 to %d ft", skydemon.MaxAltitudeFt))...)
	}
	if params.ETDUTC != nil {
		msgs = appendETDRangeValidation(msgs, *params.ETDUTC)
	}
	if params.AlternateICAO != nil {
		icao := strings.ToUpper(strings.TrimSpace(*params.AlternateICAO))
		if *params.AlternateICAO != "" && !profiles.IsValidICAO(icao) {
			msgs = append(msgs, invalidText(fieldAlternateICAO, "invalid_aerodrome_icao",
				"alternate must be a 4-character ICAO code")...)
		}
		params.AlternateICAO = &icao
	}
	if len(msgs) > 0 {
		return RoutePreviewParams{}, &ValidationError{Messages: msgs}
	}
	return params, nil
}

// parseRouteFiles reads the files and decides where the route ends and the altitudes of its legs.
func parseRouteFiles(params RoutePreviewParams) (*routeBuilder, error) {
	gpx, err := skydemon.ParseGPX(params.GPXXML)
	if err != nil {
		return nil, routeFileError(err)
	}
	b := &routeBuilder{gpxName: gpx.Name, gpxPoints: gpx.Points, preview: RoutePreview{Warnings: []RouteWarning{}}}
	if params.FlightPlanXML != nil {
		err = b.endByFlightPlan(*params.FlightPlanXML, gpx, params.LastPoint)
	} else {
		b.endByAnswer(params.LastPoint)
	}
	if err != nil {
		return nil, routeFileError(err)
	}
	if err = b.altitudes(params.MissingAltitudeFt); err != nil {
		return nil, routeFileError(err)
	}
	return b, nil
}

func (b *routeBuilder) endByFlightPlan(content string, gpx skydemon.GPX, answer *string) error {
	plan, err := skydemon.ParseFlightPlan(content)
	if err != nil {
		return err
	}
	points, alternate, err := skydemon.Match(plan, gpx)
	if err != nil {
		return err
	}
	b.plan, b.gpxPoints = &plan, points
	switch {
	case alternate != nil:
		b.fileAlternate = alternateOfGPX(*alternate)
	case plan.Alternate != nil:
		b.fileAlternate = &filePoint{Lat: plan.Alternate.Lat, Lon: plan.Alternate.Lon}
	}
	// whether the .gpx file ends with the alternate is what the pilot was asked
	if answer != nil && (alternate != nil) != (*answer == LastPointAlternate) {
		b.warn("last_point_replaced",
			"the .flightplan file says otherwise than your answer what the last point is, the file is used")
	}
	return nil
}

func alternateOfGPX(p skydemon.GPXPoint) *filePoint {
	return &filePoint{Lat: p.Lat, Lon: p.Lon, Name: p.Name, Code: p.Code}
}

// endByAnswer ends the route where the pilot says. Two points are a departure and a destination.
func (b *routeBuilder) endByAnswer(answer *string) {
	last := len(b.gpxPoints) - 1
	switch {
	case len(b.gpxPoints) <= minRoutePoints:
		if answer != nil && *answer == LastPointAlternate {
			b.warn("last_point_replaced",
				"the .gpx file has only 2 points, so the last one is the destination and not the alternate")
		}
	case answer == nil:
		b.preview.LastPointRequired = true
		b.preview.LastPointHint = lastPointHint(b.gpxName, b.gpxPoints)
	case *answer == LastPointAlternate:
		b.fileAlternate = alternateOfGPX(b.gpxPoints[last])
		b.gpxPoints = b.gpxPoints[:last]
	}
}

// lastPointHint reads a route name of SkyDemon, which ends with the name of the destination.
func lastPointHint(route string, points []skydemon.GPXPoint) *string {
	route = strings.ToLower(strings.TrimSpace(route))
	endsWith := func(p skydemon.GPXPoint) bool {
		name := strings.ToLower(strings.TrimSpace(p.Name))
		return name != "" && strings.HasSuffix(route, " "+name)
	}
	last, previous := endsWith(points[len(points)-1]), endsWith(points[len(points)-2])
	switch {
	case previous && !last:
		return new(LastPointAlternate)
	case last && !previous:
		return new(LastPointDestination)
	}
	return nil
}

func (b *routeBuilder) altitudes(typed *int) error {
	points := b.gpxPoints
	// the legs which the route has whatever the last point is
	if b.preview.LastPointRequired {
		points = points[:len(points)-1]
	}
	altitudes, err := skydemon.Altitudes(points)
	if err != nil {
		return err
	}
	for _, altitude := range altitudes {
		level := legLevel{altitudeFt: altitude, ref: skydemon.RefAMSL}
		if altitude == nil && typed != nil {
			level.altitudeFt, level.typed = typed, true
		}
		b.levels = append(b.levels, level)
	}
	return nil
}

func (b *routeBuilder) missingAltitude() bool {
	return slices.ContainsFunc(b.levels, func(l legLevel) bool { return l.altitudeFt == nil })
}

func routeFileError(err error) error {
	var rejection *skydemon.Error
	if !errors.As(err, &rejection) {
		return fmt.Errorf("failed to read the route file: %w", err)
	}
	return &ValidationError{Messages: invalidText(rejection.Field, rejection.Code, rejection.Message)}
}

func (s *Service) loadRouteData(
	ctx context.Context,
	userID uuid.UUID,
	requested *uuid.UUID,
	fileRegistration *string,
	requireSeed bool,
) (routeData, error) {
	var data routeData
	// one view of the data: a reference import or a saved aircraft must not change it in between
	err := db.WithReadTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		if data.seed, _, err = loadSeedInfo(txCtx, q); err != nil {
			return err
		}
		if requireSeed && data.seed.ID == nil {
			return ErrNoReferenceData
		}
		if data.aerodromes, err = q.ListCurrentSeedAerodromes(txCtx, nil); err != nil {
			return fmt.Errorf("failed to list seed aerodromes: %w", err)
		}
		id, source, err := resolveRouteAircraft(txCtx, q, userID, requested, fileRegistration)
		if err != nil || id == nil {
			return err
		}
		data.source = source
		data.aircraft, err = loadAircraftInput(txCtx, q, userID, *id, false)
		return err
	})
	return data, err
}

// resolveRouteAircraft picks the requested aircraft, else the one of the .flightplan file, the preferred or the last used
// one.
func resolveRouteAircraft(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	requested *uuid.UUID,
	fileRegistration *string,
) (*uuid.UUID, string, error) {
	if requested != nil {
		return requested, RouteAircraftRequested, nil
	}
	regs, err := q.ListRegistrations(ctx, userID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list registrations: %w", err)
	}
	for _, r := range regs {
		if fileRegistration != nil && r.Active && strings.EqualFold(r.Registration, *fileRegistration) {
			return &r.ID, RouteAircraftFile, nil
		}
	}
	settings, err := q.GetSettings(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("failed to load settings: %w", err)
	}
	lastUsed, err := q.GetLastUsedActiveRegistration(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("failed to load last used registration: %w", err)
	}
	id, source, _ := ResolvePreferredAircraft(settings.PreferredRegistrationID, regs, lastUsed)
	return id, source, nil
}

func (b *routeBuilder) warn(code, message string) {
	warning := RouteWarning{Code: code, Message: message}
	if !slices.Contains(b.preview.Warnings, warning) {
		b.preview.Warnings = append(b.preview.Warnings, warning)
	}
}

// text returns a text of a file which may go to a client, under the rules of a flight title.
func (b *routeBuilder) text(raw, subject string) *string {
	value, msgs := validateFlightTitle(raw)
	if len(msgs) > 0 {
		b.warn("invalid_name", subject+" cannot be used and is left out")
		return nil
	}
	if value == "" {
		return nil
	}
	return &value
}

func (b *routeBuilder) departureTime(chosen *time.Time, now time.Time) *time.Time {
	var etd *time.Time
	if b.plan != nil {
		etd = b.plan.ETD
	}
	b.preview.FileETDUTC = etd
	if chosen != nil {
		utc := chosen.UTC()
		etd = &utc
	}
	switch {
	case etd == nil:
		b.warn("missing_etd", "no departure time is set, so no arrival times are computed")
	case etd.Before(now):
		b.warn("etd_in_past", "the departure time is in the past and is not used for arrival times")
		etd = nil
	}
	b.preview.ETDUTC = etd
	return etd
}

func (b *routeBuilder) points() {
	last := len(b.gpxPoints) - 1
	for i, p := range b.gpxPoints {
		point := RoutePoint{Seq: i, Lat: p.Lat, Lon: p.Lon, Kind: skydemon.KindUnknown}
		role := fmt.Sprintf("point %d", i+1)
		where := role
		switch i {
		case 0:
			role, where = RoleDeparture, "the departure"
		case last:
			if !b.preview.LastPointRequired {
				role, where = RoleDestination, "the destination"
			}
		}
		point.Name = b.text(p.Name, "the name of "+where+" in the .gpx file")
		point.Code = b.text(p.Code, "the code of "+where+" in the .gpx file")
		switch {
		case b.preview.LastPointRequired && i >= last-1:
			// one of the two is the destination, so both match like it; the warnings follow the answer
			warnings := len(b.preview.Warnings)
			b.matchAerodrome(&point, role, true)
			b.preview.Warnings = b.preview.Warnings[:warnings]
		default:
			b.matchAerodrome(&point, role, i == 0 || i == last)
		}
		b.preview.Points = append(b.preview.Points, point)
	}
}

// icaoOfFile returns the code of the .gpx file when it is written like an ICAO code, or an empty text. Only that
// of a departure, destination or alternate counts, as the code of another point only looks like one.
func icaoOfFile(point RoutePoint) string {
	if point.Code == nil || !profiles.IsValidICAO(*point.Code) {
		return ""
	}
	return *point.Code
}

func (b *routeBuilder) aerodrome(icao string) *sqlc.ListCurrentSeedAerodromesRow {
	i := slices.IndexFunc(b.aerodromes, func(ad sqlc.ListCurrentSeedAerodromesRow) bool { return ad.Icao == icao })
	if i < 0 {
		return nil
	}
	return &b.aerodromes[i]
}

// aerodromeAt returns the aerodrome of the reference data at a point, and how many are close to it. The one
// which the file names goes before a nearer one.
func (b *routeBuilder) aerodromeAt(point RoutePoint, fileICAO string) (*sqlc.ListCurrentSeedAerodromesRow, int) {
	var match *sqlc.ListCurrentSeedAerodromesRow
	nearest, inRange := math.Inf(1), 0
	for i, ad := range b.aerodromes {
		distance := weather.GreatCircleDistanceNM(point.Lat, point.Lon, ad.Lat, ad.Lon)
		if distance > aerodromeMatchNM {
			continue
		}
		inRange++
		if ad.Icao == fileICAO {
			distance = -1
		}
		if distance < nearest {
			match, nearest = &b.aerodromes[i], distance
		}
	}
	return match, inRange
}

// matchAerodrome takes the aerodrome at a point from the reference data. A departure, destination or alternate
// without data keeps the code of the .gpx file, unless that aerodrome is elsewhere.
func (b *routeBuilder) matchAerodrome(point *RoutePoint, role string, landing bool) {
	var fileICAO string
	if landing {
		fileICAO = icaoOfFile(*point)
	}
	match, inRange := b.aerodromeAt(*point, fileICAO)
	if match != nil {
		point.ICAO, point.ReferenceData, point.Kind = &match.Icao, true, skydemon.KindAerodrome
		if point.Name == nil {
			point.Name = &match.Name
		}
		switch {
		case fileICAO == match.Icao:
		case fileICAO != "":
			b.warn("aerodrome_code_mismatch", fmt.Sprintf("%s: the .gpx file names %s, but the aerodrome at this "+
				"point is %s, which is used; check that it is the right one", role, fileICAO, match.Icao))
		case landing && inRange > 1:
			b.warn("ambiguous_aerodrome", fmt.Sprintf("%s: more than one aerodrome is close to this point, the "+
				"nearest is used (%s); check that it is the right one", role, match.Icao))
		}
		return
	}
	if !landing {
		return
	}
	if b.aerodrome(fileICAO) != nil {
		b.warn("aerodrome_code_mismatch", fmt.Sprintf("%s: the .gpx file names %s, but that aerodrome is more than "+
			"0.5 NM away, so no aerodrome data is used; check the route in SkyDemon", role, fileICAO))
		return
	}
	if fileICAO != "" {
		point.ICAO = &fileICAO
	}
	b.warnUnknownAerodrome(role, routeLabel(point.ICAO, point.Lat, point.Lon))
}

func (b *routeBuilder) warnUnknownAerodrome(role, label string) {
	b.warn("unknown_aerodrome", fmt.Sprintf("%s %s: no aerodrome data, check it yourself", role, label))
}

func routeLabel(icao *string, lat, lon float64) string {
	if icao != nil {
		return *icao
	}
	return fmt.Sprintf("%.4f, %.4f", lat, lon)
}

// alternatePoint returns the alternate of the files before its match, or nil.
func (b *routeBuilder) alternatePoint() *RoutePoint {
	p := b.fileAlternate
	if p == nil {
		return nil
	}
	return &RoutePoint{
		Lat: p.Lat, Lon: p.Lon, Kind: skydemon.KindUnknown,
		Name: b.text(p.Name, "the name of the alternate in the .gpx file"),
		Code: b.text(p.Code, "the code of the alternate in the .gpx file"),
	}
}

func (b *routeBuilder) alternate(chosen *string) {
	var alternate *RouteAlternate
	switch {
	case b.preview.LastPointRequired:
	case chosen == nil:
		if point := b.alternatePoint(); point != nil {
			alternate = b.matchAlternate(point)
		}
	case *chosen != "":
		alternate = b.chosenAlternate(*chosen)
	}
	if alternate == nil {
		return
	}
	b.preview.Alternate = alternate

	destination := b.preview.Points[len(b.preview.Points)-1]
	if sameAerodrome(destination, *alternate) {
		b.warn("alternate_equals_destination", fmt.Sprintf(
			"the alternate is the destination (%s), so no other aerodrome is planned for a diversion",
			routeLabel(destination.ICAO, destination.Lat, destination.Lon)))
	}
}

func sameAerodrome(destination RoutePoint, alternate RouteAlternate) bool {
	if alternate.ICAO != nil && destination.ICAO != nil && *alternate.ICAO == *destination.ICAO {
		return true
	}
	return alternate.Lat != nil && alternate.Lon != nil && weather.GreatCircleDistanceNM(
		destination.Lat, destination.Lon, *alternate.Lat, *alternate.Lon) <= sameAerodromeNM
}

func (b *routeBuilder) matchAlternate(point *RoutePoint) *RouteAlternate {
	b.matchAerodrome(point, RoleAlternate, true)
	return &RouteAlternate{
		Name: point.Name, ICAO: point.ICAO, Lat: &point.Lat, Lon: &point.Lon, ReferenceData: point.ReferenceData,
	}
}

func (b *routeBuilder) chosenAlternate(icao string) *RouteAlternate {
	if ad := b.aerodrome(icao); ad != nil {
		return &RouteAlternate{Name: &ad.Name, ICAO: &ad.Icao, Lat: &ad.Lat, Lon: &ad.Lon, ReferenceData: true}
	}
	if b.fileLocates(icao) {
		return b.matchAlternate(b.alternatePoint())
	}
	b.warnUnknownAerodrome(RoleAlternate, icao)
	return &RouteAlternate{ICAO: &icao}
}

// fileLocates reports whether the alternate of the files has this code and no other aerodrome is at its point. It
// warns about nothing, as another alternate of the files is not used.
func (b *routeBuilder) fileLocates(icao string) bool {
	p := b.fileAlternate
	if p == nil {
		return false
	}
	code, msgs := validateFlightTitle(p.Code)
	if len(msgs) > 0 {
		return false
	}
	point := RoutePoint{Lat: p.Lat, Lon: p.Lon, Code: &code}
	match, _ := b.aerodromeAt(point, icaoOfFile(point))
	return match == nil && icaoOfFile(point) == icao
}

func (b *routeBuilder) name() {
	if name := b.text(b.gpxName, "the route name in the .gpx file"); name != nil {
		b.preview.Name, b.preview.NameFromFile = *name, true
		return
	}
	first, last := b.preview.Points[0], b.preview.Points[len(b.preview.Points)-1]
	departure := routeLabel(first.ICAO, first.Lat, first.Lon)
	// the last point may be the alternate, which is no part of a name
	if b.preview.LastPointRequired {
		b.preview.Name = departure
		return
	}
	destination := routeLabel(last.ICAO, last.Lat, last.Lon)
	if departure == destination {
		b.preview.Name = departure + " local"
		return
	}
	b.preview.Name = departure + " → " + destination
}

func (b *routeBuilder) aircraft(data routeData, requested bool) {
	if b.plan != nil && !requested && data.source != RouteAircraftFile {
		b.warn("unmatched_registration", "the file names no active aircraft of yours")
	}
	if data.aircraft == nil {
		b.warn("no_aircraft", "no aircraft is set, so no times are computed")
		return
	}
	b.preview.Aircraft = &RouteAircraft{
		RegistrationID: data.aircraft.RegistrationID,
		Registration:   data.aircraft.Registration,
		TypeCode:       data.aircraft.TypeCode,
		Source:         data.source,
		Unverified:     data.aircraft.TypeUnverified || data.aircraft.RegUnverified,
	}
	if b.preview.Aircraft.Unverified {
		b.warn("aircraft_unverified", "aircraft profile unverified, verify against POH/weighing report")
	}
}

// perfOptions gives the route the chosen cruise settings, else those of the aircraft. Without an aircraft it has
// none.
func (b *routeBuilder) perfOptions(aircraft *AircraftInput, chosen *PerfOptions) error {
	if aircraft == nil {
		return nil
	}
	if chosen = SelectedPerfOptions(chosen); chosen != nil {
		settings, msgs := CheckPerfOptions(*chosen, aircraft.CruiseProfiles)
		if len(msgs) > 0 {
			return &ValidationError{Messages: msgs}
		}
		b.preview.PerfOptions = &settings
		return nil
	}
	settings, lost := resolvePerfOptions(aircraft)
	if lost {
		b.warn("cruise_setting_unavailable", "the aircraft type no longer has a preferred cruise setting")
	}
	b.preview.PerfOptions = settings
	return nil
}

// legs gives each leg its distance and, when every altitude is known, its time.
func (b *routeBuilder) legs(aircraft *AircraftInput) {
	var table []tablePoint
	if settings := b.preview.PerfOptions; aircraft != nil && settings != nil {
		table = cruiseTable(aircraft, settings.Default)
	}
	timed := aircraft != nil
	if b.missingAltitude() {
		timed = false
		b.warn("missing_altitude", "the .gpx file has no altitude for every leg, so no times are computed")
	}
	for i, level := range b.levels {
		from, to := b.preview.Points[i], b.preview.Points[i+1]
		leg := RouteLeg{
			Seq:           i + 1,
			AltitudeFt:    level.altitudeFt,
			AltitudeTyped: level.typed,
			AltitudeRef:   level.ref,
			DistanceNM:    weather.GreatCircleDistanceNM(from.Lat, from.Lon, to.Lat, to.Lon),
			CourseDeg:     weather.InitialBearingDeg(from.Lat, from.Lon, to.Lat, to.Lon),
		}
		if timed {
			b.legTime(&leg, aircraft, cruiseSpeed(table, aircraft.CruiseDefault.TASKt, *level.altitudeFt))
		}
		b.preview.Legs = append(b.preview.Legs, leg)
	}
}

func (b *routeBuilder) legTime(leg *RouteLeg, aircraft *AircraftInput, speed legSpeed) {
	if speed.tasKt < minCruiseKt {
		b.warn("no_cruise_speed", "the aircraft has no usable cruise speed, so no times are computed")
		return
	}
	if speed.source == TASSourceDefault {
		reason := "no cruise setting is chosen"
		if key := aircraft.CruiseDefault.Profile; key != nil && !hasProfile(aircraft.CruiseProfiles, *key) {
			reason = fmt.Sprintf("the default cruise profile %q of the aircraft type is not one of its tables", *key)
		}
		if settings := b.preview.PerfOptions; settings != nil {
			reason = fmt.Sprintf("the aircraft has no usable cruise table for %q", settings.Default)
		}
		b.warn("cruise_profile_fallback", reason+", so the default cruise speed of the aircraft is used")
	}
	if speed.aboveTable {
		b.warn("altitude_outside_cruise_table",
			"a level is above the cruise table, the speed of its highest point is used")
	}
	minutes := leg.DistanceNM / speed.tasKt * minutesPerHour
	leg.TASKt, leg.TASSource, leg.ETEMin = &speed.tasKt, &speed.source, &minutes
}

func (b *routeBuilder) totals(etd *time.Time) {
	var totals RouteTotals
	var minutes float64
	timed := true
	for _, leg := range b.preview.Legs {
		totals.DistanceNM += leg.DistanceNM
		if leg.ETEMin == nil {
			timed = false
			continue
		}
		minutes += *leg.ETEMin
	}
	if timed {
		totals.ETEMin, totals.ETAUTC = wholeMinutes(minutes, etd)
	}

	alternate := b.preview.Alternate
	if alternate != nil && alternate.Lat != nil {
		destination := b.preview.Points[len(b.preview.Points)-1]
		distance := weather.GreatCircleDistanceNM(destination.Lat, destination.Lon, *alternate.Lat, *alternate.Lon)
		totals.AlternateDistanceNM = &distance
		// the alternate is flown at the speed of the last leg
		if tas := b.preview.Legs[len(b.preview.Legs)-1].TASKt; tas != nil {
			alternateMin := distance / *tas * minutesPerHour
			totals.AlternateETEMin, totals.AlternateETAUTC = wholeMinutes(alternateMin, totals.ETAUTC)
		}
	}
	b.preview.Totals = totals
}

func wholeMinutes(minutes float64, start *time.Time) (*int, *time.Time) {
	whole := int(math.Ceil(minutes))
	if start == nil {
		return &whole, nil
	}
	end := start.Add(time.Duration(whole) * time.Minute)
	return &whole, &end
}
