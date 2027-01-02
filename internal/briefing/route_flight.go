package briefing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// CreateRouteFlightParams holds the files and values of a new route flight.
type CreateRouteFlightParams struct {
	// Route holds the files and the values of the route. Its departure time is not used.
	Route RoutePreviewParams
	// TargetAerodrome must be empty, as a flight has either a route or a target.
	TargetAerodrome string
	// ETDUTC is the planned departure timestamp in UTC.
	ETDUTC time.Time
	// ETDBeforeMin optionally overrides the default minutes before ETD.
	ETDBeforeMin *int
	// ETDAfterMin optionally overrides the default minutes after ETD.
	ETDAfterMin *int
	// Title optionally overrides the name of the route.
	Title *string
	// Description is an optional free text of the pilot.
	Description *string
}

// routeMeta is what of a route has no column of its own.
type routeMeta struct {
	Codes         []*string `json:"codes,omitempty"`
	AlternateName *string   `json:"alternate_name,omitempty"`
	// TypedLegs holds the seq of each leg with a typed altitude.
	TypedLegs []int `json:"typed_legs,omitempty"`
	// FileAlternate is the alternate of the files, which a later change of the alternate can choose again.
	FileAlternate *filePoint `json:"file_alternate,omitempty"`
}

// storedRoute is the route of a flight as the database holds it.
type storedRoute struct {
	name      string
	meta      routeMeta
	waypoints []sqlc.ListRouteWaypointsRow
}

// CreateRouteFlight creates a flight along a route and queues its first briefing job. The route, its waypoints,
// the flight and the job are written together, or nothing is.
// ctx: Request context.
// userID: Authenticated user UUID.
// params: Route flight parameters.
func (w *JobWorker) CreateRouteFlight(
	ctx context.Context,
	userID uuid.UUID,
	params CreateRouteFlightParams,
) (FlightDetail, error) {
	s := w.service
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}
	if s.rules == nil {
		return FlightDetail{}, ErrNilRules
	}

	params, err := validateCreateRouteFlightParams(params)
	if err != nil {
		return FlightDetail{}, err
	}
	// before anything is written
	b, err := parseCompleteRoute(params.Route)
	if err != nil {
		return FlightDetail{}, err
	}
	// on its own, as it can write the default settings
	if _, err = s.loadTimeInputs(
		ctx, sqlc.New(s.pool), userID, params.ETDUTC, params.ETDBeforeMin, params.ETDAfterMin, true,
	); err != nil {
		return FlightDetail{}, err
	}
	data, err := s.loadRouteData(ctx, userID, params.Route.RegistrationID, nil, true)
	if err != nil {
		return FlightDetail{}, err
	}
	b.aerodromes = data.aerodromes
	b.points()
	b.alternate(params.Route.AlternateICAO)
	b.name()
	if err = b.perfOptions(data.aircraft, params.Route.PerfOptions); err != nil {
		return FlightDetail{}, err
	}
	b.legs(data.aircraft)
	b.totals(&params.ETDUTC)
	// with a time for the destination an alternate has one too, except one of which only the code is known
	if b.preview.Totals.ETAUTC == nil {
		return FlightDetail{}, &ValidationError{Messages: noCruiseSpeed()}
	}
	stored := storedFromPreview(b.preview)
	stored.meta.FileAlternate = b.storedFileAlternate()
	flight := newRouteFlight(userID, params, b.preview, stored.name)
	if flight.PerfOptions, err = encodePerfOptions(b.preview.PerfOptions); err != nil {
		return FlightDetail{}, err
	}

	var detail FlightDetail
	var sequence int64
	err = db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if limitErr := w.checkQueueLimits(txCtx, q, userID); limitErr != nil {
			return limitErr
		}
		if lockErr := lockActiveRegistrationForFlight(txCtx, q, userID, *flight.RegistrationID); lockErr != nil {
			return lockErr
		}
		if createErr := createRouteTx(txCtx, q, userID, *flight.RouteID, params.Route, stored); createErr != nil {
			return createErr
		}
		created, createErr := q.CreateRouteFlight(txCtx, sqlc.CreateRouteFlightParams{
			ID:             flight.ID,
			UserID:         userID,
			Title:          flight.Title,
			RouteID:        flight.RouteID,
			EtdUtc:         flight.EtdUtc,
			EtdBeforeMin:   flight.EtdBeforeMin,
			EtdAfterMin:    flight.EtdAfterMin,
			RegistrationID: flight.RegistrationID,
			Description:    flight.Description,
			AlternateIcao:  flight.AlternateIcao,
			AlternateLat:   flight.AlternateLat,
			AlternateLon:   flight.AlternateLon,
			PerfOptions:    flight.PerfOptions,
		})
		if createErr != nil {
			return fmt.Errorf("failed to create route flight: %w", createErr)
		}
		if _, _, sequence, createErr = w.queueJob(txCtx, q, userID, created.ID, TriggerCreate); createErr != nil {
			return createErr
		}
		detail, createErr = loadFlightDetailInTx(txCtx, q, userID, created, s.refreshWindow)
		return createErr
	})
	if err != nil {
		return FlightDetail{}, err
	}
	w.Publish(detail.Flight.ID, sequence)
	return detail, nil
}

// parseCompleteRoute reads the route files and rejects a route of which the end or an altitude is not known.
func parseCompleteRoute(params RoutePreviewParams) (*routeBuilder, error) {
	b, err := parseRouteFiles(params)
	if err != nil {
		return nil, err
	}
	msgs := make([]profiles.Message, 0)
	if b.preview.LastPointRequired {
		msgs = append(msgs, invalidText(fieldLastPoint, "last_point_required",
			"say whether the last point is the alternate or the destination")...)
	}
	if b.missingAltitude() {
		msgs = append(msgs, invalidText(fieldMissingAltitude, "altitude_required",
			"the .gpx file has no altitude for every leg, enter one for those legs")...)
	}
	if len(msgs) > 0 {
		return nil, &ValidationError{Messages: msgs}
	}
	return b, nil
}

// storedFileAlternate returns the alternate of the files with the texts which may be shown.
func (b *routeBuilder) storedFileAlternate() *filePoint {
	if b.fileAlternate == nil {
		return nil
	}
	usable := func(raw string) string {
		value, msgs := validateFlightTitle(raw)
		if len(msgs) > 0 {
			return ""
		}
		return value
	}
	p := *b.fileAlternate
	p.Name, p.Code = usable(p.Name), usable(p.Code)
	return &p
}

func validateCreateRouteFlightParams(params CreateRouteFlightParams) (CreateRouteFlightParams, error) {
	msgs := make([]profiles.Message, 0)
	if params.TargetAerodrome != "" {
		msgs = append(msgs, invalidText(fieldTargetAerodrome, "target_and_route",
			"give either target_aerodrome or the route files, not both")...)
	}
	if params.Route.RegistrationID == nil {
		msgs = append(msgs, noAircraft()...)
	}
	msgs = appendETDValidation(msgs, params.ETDUTC)
	msgs = appendETDWindowValidation(msgs, fieldETDBeforeMin, params.ETDBeforeMin)
	msgs = appendETDWindowValidation(msgs, fieldETDAfterMin, params.ETDAfterMin)
	title, description, textMsgs := validateNewTexts(params.Title, params.Description)
	msgs = append(msgs, textMsgs...)

	files, err := validateRoutePreviewParams(params.Route)
	var invalid *ValidationError
	switch {
	case errors.As(err, &invalid):
		msgs = append(msgs, invalid.Messages...)
	case err != nil:
		return CreateRouteFlightParams{}, err
	}
	if len(msgs) > 0 {
		return CreateRouteFlightParams{}, &ValidationError{Messages: msgs}
	}
	params.Route, params.Title, params.Description = files, title, description
	return params, nil
}

func newRouteFlight(
	userID uuid.UUID,
	params CreateRouteFlightParams,
	preview RoutePreview,
	routeName string,
) sqlc.AppFlight {
	routeID := mustUUIDv7()
	flight := sqlc.AppFlight{
		ID:             mustUUIDv7(),
		UserID:         userID,
		Title:          params.Title,
		RouteID:        &routeID,
		EtdUtc:         params.ETDUTC.UTC(),
		EtdBeforeMin:   db.ToInt32Ptr(params.ETDBeforeMin),
		EtdAfterMin:    db.ToInt32Ptr(params.ETDAfterMin),
		RegistrationID: params.Route.RegistrationID,
		Description:    params.Description,
	}
	if flight.Title == nil {
		flight.Title = &routeName
	}
	if alternate := preview.Alternate; alternate != nil {
		flight.AlternateIcao, flight.AlternateLat, flight.AlternateLon = alternate.ICAO, alternate.Lat, alternate.Lon
	}
	return flight
}

// storedFromPreview keeps of a route what a briefing needs. A level belongs to the point its leg ends at.
func storedFromPreview(preview RoutePreview) storedRoute {
	stored := storedRoute{
		name: preview.Name,
	}
	for i, p := range preview.Points {
		waypoint := sqlc.ListRouteWaypointsRow{
			Seq:  int32(i),
			Name: p.Name, Icao: p.ICAO, Lat: p.Lat, Lon: p.Lon, Kind: p.Kind,
		}
		if i > 0 {
			leg := preview.Legs[i-1]
			waypoint.AltitudeFt, waypoint.AltitudeRef = db.ToInt32Ptr(leg.AltitudeFt), &leg.AltitudeRef
			if leg.AltitudeTyped {
				stored.meta.TypedLegs = append(stored.meta.TypedLegs, leg.Seq)
			}
		}
		stored.waypoints = append(stored.waypoints, waypoint)
		stored.meta.Codes = append(stored.meta.Codes, p.Code)
	}
	if preview.Alternate != nil {
		stored.meta.AlternateName = preview.Alternate.Name
	}
	return stored
}

func createRouteTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	routeID uuid.UUID,
	files RoutePreviewParams,
	stored storedRoute,
) error {
	meta, err := json.Marshal(stored.meta)
	if err != nil {
		return fmt.Errorf("failed to encode the route: %w", err)
	}
	route := sqlc.CreateRouteParams{
		ID:           routeID,
		UserID:       userID,
		Name:         stored.name,
		SourceFormat: "gpx",
		PlanMeta:     meta,
		SourceFile:   []byte(files.GPXXML),
		SourceSha256: fileHash(files.GPXXML),
	}
	// with both files the .flightplan file is the source and the .gpx file is stored beside it
	if files.FlightPlanXML != nil {
		route.SourceFormat = "flightplan+gpx"
		route.GpxFile = route.SourceFile
		route.GpxSha256 = new(route.SourceSha256)
		route.SourceFile = []byte(*files.FlightPlanXML)
		route.SourceSha256 = fileHash(*files.FlightPlanXML)
	}
	if err = q.CreateRoute(ctx, route); err != nil {
		return fmt.Errorf("failed to create route: %w", err)
	}
	waypoints := make([]sqlc.CreateRouteWaypointsParams, 0, len(stored.waypoints))
	for _, w := range stored.waypoints {
		waypoints = append(waypoints, sqlc.CreateRouteWaypointsParams{
			ID:          mustUUIDv7(),
			RouteID:     routeID,
			Seq:         w.Seq,
			Name:        w.Name,
			Icao:        w.Icao,
			Lat:         w.Lat,
			Lon:         w.Lon,
			AltitudeFt:  w.AltitudeFt,
			AltitudeRef: w.AltitudeRef,
			Kind:        w.Kind,
		})
	}
	if _, err = q.CreateRouteWaypoints(ctx, waypoints); err != nil {
		return fmt.Errorf("failed to create route waypoints: %w", err)
	}
	return nil
}

func fileHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func loadStoredRoute(ctx context.Context, q *sqlc.Queries, userID, routeID uuid.UUID) (storedRoute, error) {
	row, err := q.GetRoute(ctx, sqlc.GetRouteParams{ID: routeID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return storedRoute{}, ErrFlightNotFound
	}
	if err != nil {
		return storedRoute{}, fmt.Errorf("failed to load route: %w", err)
	}
	stored := storedRoute{name: row.Name}
	if err = json.Unmarshal(row.PlanMeta, &stored.meta); err != nil {
		return storedRoute{}, fmt.Errorf("failed to decode the route: %w", err)
	}
	stored.waypoints, err = q.ListRouteWaypoints(ctx, sqlc.ListRouteWaypointsParams{RouteID: routeID, UserID: userID})
	if err != nil {
		return storedRoute{}, fmt.Errorf("failed to list route waypoints: %w", err)
	}
	// a departure and a destination
	if len(stored.waypoints) < minRoutePoints {
		return storedRoute{}, fmt.Errorf("route %q has less than %d points", routeID, minRoutePoints)
	}
	for _, w := range stored.waypoints[1:] {
		if w.AltitudeFt == nil || w.AltitudeRef == nil {
			return storedRoute{}, fmt.Errorf("route %q has no level for point %d", routeID, w.Seq)
		}
	}
	return stored, nil
}

// known returns the aerodrome of the reference data with this code at this point, or nil. A point without a
// position matches by its code alone.
func (b *routeBuilder) known(icao *string, lat, lon *float64) *sqlc.ListCurrentSeedAerodromesRow {
	if icao == nil {
		return nil
	}
	ad := b.aerodrome(*icao)
	if ad == nil {
		return nil
	}
	if lat != nil && lon != nil &&
		weather.GreatCircleDistanceNM(*lat, *lon, ad.Lat, ad.Lon) > aerodromeMatchNM {
		return nil
	}
	return ad
}

// storedAlternate returns the alternate of a stored flight, or nil. A code without a position takes the one of
// the reference data.
func (b *routeBuilder) storedAlternate(name *string, flight sqlc.AppFlight) *RouteAlternate {
	if flight.AlternateIcao == nil && flight.AlternateLat == nil {
		return nil
	}
	alternate := &RouteAlternate{
		Name: name, ICAO: flight.AlternateIcao, Lat: flight.AlternateLat, Lon: flight.AlternateLon,
	}
	ad := b.known(alternate.ICAO, alternate.Lat, alternate.Lon)
	if ad == nil {
		return alternate
	}
	alternate.ReferenceData = true
	if alternate.Lat == nil {
		alternate.Lat, alternate.Lon = &ad.Lat, &ad.Lon
	}
	if alternate.Name == nil {
		alternate.Name = &ad.Name
	}
	return alternate
}

// resolveStoredRoute gives a stored route its distances and times, with the current reference data and aircraft.
func resolveStoredRoute(
	stored storedRoute,
	flight sqlc.AppFlight,
	aerodromes []sqlc.ListCurrentSeedAerodromesRow,
	aircraft *AircraftInput,
) (RoutePreview, error) {
	settings, err := DecodePerfOptions(flight.PerfOptions)
	if err != nil {
		return RoutePreview{}, err
	}
	b := &routeBuilder{aerodromes: aerodromes, preview: RoutePreview{
		Name: stored.name, PerfOptions: settings, Warnings: []RouteWarning{},
	}}
	for i, w := range stored.waypoints {
		if i > 0 {
			typed := slices.Contains(stored.meta.TypedLegs, i)
			b.levels = append(
				b.levels,
				legLevel{altitudeFt: db.ToIntPtr(w.AltitudeFt), ref: *w.AltitudeRef, typed: typed},
			)
		}
		point := RoutePoint{Seq: i, Name: w.Name, ICAO: w.Icao, Lat: w.Lat, Lon: w.Lon, Kind: w.Kind}
		if i < len(stored.meta.Codes) {
			point.Code = stored.meta.Codes[i]
		}
		point.ReferenceData = b.known(w.Icao, &w.Lat, &w.Lon) != nil
		b.preview.Points = append(b.preview.Points, point)
	}
	b.preview.Alternate = b.storedAlternate(stored.meta.AlternateName, flight)
	if settings != nil && aircraft != nil {
		var lost []string
		b.preview.PerfOptions, lost = effectivePerfOptions(*settings, aircraft)
		for _, key := range lost {
			b.warn("cruise_setting_unavailable",
				fmt.Sprintf("the aircraft type no longer has the cruise setting %q", key))
		}
	}
	b.legs(aircraft)
	etd := flight.EtdUtc.UTC()
	b.preview.ETDUTC = &etd
	b.totals(&etd)
	return b.preview, nil
}

// routeAerodrome is a departure, destination or alternate before its data is loaded.
type routeAerodrome struct {
	role      string
	name      *string
	icao      *string
	lat, lon  *float64
	reference bool
	// time is the ETD or the arrival time, nil without one.
	time *time.Time
	same bool
}

func routeAerodromes(route RoutePreview) []routeAerodrome {
	departure, destination := route.Points[0], route.Points[len(route.Points)-1]
	out := []routeAerodrome{
		{
			role: RoleDeparture, name: departure.Name, icao: departure.ICAO, lat: &departure.Lat, lon: &departure.Lon,
			reference: departure.ReferenceData, time: route.ETDUTC,
		},
		{
			role: RoleDestination, name: destination.Name, icao: destination.ICAO,
			lat: &destination.Lat, lon: &destination.Lon,
			reference: destination.ReferenceData, time: route.Totals.ETAUTC,
		},
	}
	if alternate := route.Alternate; alternate != nil {
		out = append(out, routeAerodrome{
			role: RoleAlternate, name: alternate.Name, icao: alternate.ICAO, lat: alternate.Lat, lon: alternate.Lon,
			reference: alternate.ReferenceData, time: route.Totals.AlternateETAUTC,
			same: sameAerodrome(destination, *alternate),
		})
	}
	return out
}

// loadRouteInputs reads all a briefing of a stored route needs, by the rules of a refresh. An aerodrome without data is not an error.
func (s *Service) loadRouteInputs(
	ctx context.Context,
	q *sqlc.Queries,
	loadBundle func(context.Context, string) (seedAerodromeBundle, error),
	flight sqlc.AppFlight,
	stored storedRoute,
) (loadedEvalInputs, error) {
	inputs, err := s.loadTimeInputs(
		ctx, q, flight.UserID, flight.EtdUtc,
		db.ToIntPtr(flight.EtdBeforeMin), db.ToIntPtr(flight.EtdAfterMin), false,
	)
	if err != nil {
		return loadedEvalInputs{}, err
	}
	if inputs.seed, inputs.seedState, err = loadSeedInfo(ctx, q); err != nil {
		return loadedEvalInputs{}, err
	}
	if inputs.seed.ID == nil {
		return loadedEvalInputs{}, ErrNoReferenceData
	}
	aerodromes, err := q.ListCurrentSeedAerodromes(ctx, nil)
	if err != nil {
		return loadedEvalInputs{}, fmt.Errorf("failed to list seed aerodromes: %w", err)
	}
	if err = s.loadProfileInputs(
		ctx, q, flight.UserID, flight.RegistrationID, true, &inputs,
	); err != nil {
		return loadedEvalInputs{}, err
	}

	route, err := resolveStoredRoute(stored, flight, aerodromes, inputs.aircraft)
	if err != nil {
		return loadedEvalInputs{}, err
	}
	inputs.route = &route
	for _, ra := range routeAerodromes(route) {
		ad, loadErr := s.loadRouteAerodrome(ctx, q, loadBundle, flight.UserID, ra)
		if loadErr != nil {
			return loadedEvalInputs{}, loadErr
		}
		inputs.aerodromes = append(inputs.aerodromes, ad)
	}
	s.limitStations(inputs.aerodromes)
	return inputs, nil
}

func (s *Service) loadRouteAerodrome(
	ctx context.Context,
	q *sqlc.Queries,
	loadBundle func(context.Context, string) (seedAerodromeBundle, error),
	userID uuid.UUID,
	ra routeAerodrome,
) (loadedAerodrome, error) {
	var ref weather.AerodromeRef
	if ra.lat != nil && ra.lon != nil {
		ref.Lat, ref.Lon = *ra.lat, *ra.lon
	}
	ref.ICAO = routeLabel(ra.icao, ref.Lat, ref.Lon)
	unrated := loadedAerodrome{
		role:              ra.role,
		ref:               ref,
		target:            ra.time,
		outOfSeed:         !ra.reference,
		sameAsDestination: ra.same,
	}
	if ra.name != nil {
		unrated.name = *ra.name
	}
	if ra.same || !ra.reference {
		return unrated, nil
	}

	bundle, err := loadBundle(ctx, *ra.icao)
	// the reference data changed since the list was read
	if errors.Is(err, ErrAerodromeNotFound) {
		return loadedAerodrome{}, errInputsChanged
	}
	if err != nil {
		return loadedAerodrome{}, err
	}
	if ra.time == nil {
		unrated.name = bundle.aerodrome.Name
		return unrated, nil
	}
	ad, err := s.loadAerodromeInput(ctx, q, userID, bundle)
	if err != nil {
		return loadedAerodrome{}, err
	}
	ad.role, ad.target = ra.role, ra.time
	return ad, nil
}

// automaticRouteName returns the name of the route which stands in for an empty title, else an empty text.
func automaticRouteName(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	title string,
	routeID *uuid.UUID,
) (string, error) {
	if title != "" || routeID == nil {
		return "", nil
	}
	stored, err := loadStoredRoute(ctx, q, userID, *routeID)
	return stored.name, err
}

// deleteRouteTx deletes the route of a deleted flight, which holds its files. Only that flight refers to it.
func deleteRouteTx(ctx context.Context, q *sqlc.Queries, userID uuid.UUID, routeID *uuid.UUID) error {
	if routeID == nil {
		return nil
	}
	rows, err := q.DeleteRoute(ctx, sqlc.DeleteRouteParams{ID: *routeID, UserID: userID})
	if err != nil {
		return fmt.Errorf("failed to delete route: %w", err)
	}
	if rows != 1 {
		return fmt.Errorf("failed to delete route: %d rows", rows)
	}
	return nil
}

// loadDetailRoute returns the stored route of a flight with still air times of the current aircraft data.
func loadDetailRoute(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	flight sqlc.AppFlight,
) (RoutePreview, error) {
	stored, err := loadStoredRoute(ctx, q, userID, *flight.RouteID)
	if err != nil {
		return RoutePreview{}, err
	}
	aerodromes, err := q.ListCurrentSeedAerodromes(ctx, nil)
	if err != nil {
		return RoutePreview{}, fmt.Errorf("failed to list seed aerodromes: %w", err)
	}
	var aircraft *AircraftInput
	if flight.RegistrationID != nil {
		if aircraft, err = loadAircraftInput(ctx, q, userID, *flight.RegistrationID, true); err != nil {
			return RoutePreview{}, err
		}
	}
	return resolveStoredRoute(stored, flight, aerodromes, aircraft)
}

func routeEnd(icao, name *string, lat, lon *float64) *RouteEnd {
	if lat == nil || lon == nil {
		return nil
	}
	return &RouteEnd{ICAO: icao, Name: name, Lat: *lat, Lon: *lon}
}

func listedRouteEnds(r sqlc.ListFlightsByUserRow) (*RouteEnd, *RouteEnd) {
	return routeEnd(r.DepartureIcao, r.DepartureName, r.DepartureLat, r.DepartureLon),
		routeEnd(r.DestinationIcao, r.DestinationName, r.DestinationLat, r.DestinationLon)
}
