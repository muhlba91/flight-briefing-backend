package skydemon_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/skydemon"
)

const (
	posA   = "N463000.00 E0103000.00"
	posB   = "N463900.00 E0105100.00"
	posC   = "N464800.00 E0111200.00"
	posAlt = "N461200.00 E0105400.00"

	legB = `<RhumbLineRoute To="` + posB + `" ToType="Town" Level="MSL" />`
	legC = `<RhumbLineRoute To="` + posC + `" ToType="Aerodrome" Level="FL065" LevelChange="B" />`
	alt  = `<Alternate To="` + posAlt + `" ToType="Aerodrome" Level="MSL" />`
	head = `Rules="Vfr" Start="` + posA + `" StartType="Aerodrome" Level="3000"`
)

func flightPlan(attributes, children string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<DivelementsFlightPlanner><Aircraft Registration="ZZ-TST1" />
<PrimaryRoute ` + attributes + `>` + children + `</PrimaryRoute></DivelementsFlightPlanner>`
}

func validPlan() string {
	return flightPlan(head+` CruiseProfile="65 %" Time="134427528000000000"`, legB+legC+alt)
}

func requireCode(t *testing.T, err error, code, field string) {
	t.Helper()

	var rejection *skydemon.Error
	require.ErrorAs(t, err, &rejection)
	assert.Equal(t, code, rejection.Code, rejection.Message)
	assert.Equal(t, field, rejection.Field)
}

func TestParseFlightPlan(t *testing.T) {
	for name, content := range map[string]string{
		"without a byte order mark": validPlan(),
		"with a byte order mark":    "\ufeff" + validPlan(),
	} {
		t.Run(name, func(t *testing.T) {
			plan, err := skydemon.ParseFlightPlan(content)
			require.NoError(t, err)

			assert.Equal(t, "ZZ-TST1", plan.Registration)
			assert.Equal(t, "65 %", plan.CruiseProfile)
			require.NotNil(t, plan.ETD)
			assert.Equal(t, time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC), *plan.ETD)
			require.Len(t, plan.Points, 3)
			assert.InDelta(t, 46.65, plan.Points[1].Lat, 1e-9)
			assert.InDelta(t, 10.85, plan.Points[1].Lon, 1e-9)
			assert.Equal(t, skydemon.KindTown, plan.Points[1].Kind)
			assert.Equal(t, []skydemon.Level{
				{AltitudeFt: 3000, Ref: skydemon.RefAMSL}, {AltitudeFt: 6500, Ref: skydemon.RefFL},
			}, plan.Levels)
			require.NotNil(t, plan.Alternate)
			assert.InDelta(t, 46.2, plan.Alternate.Lat, 1e-9)
		})
	}
}

func TestParseFlightPlan_Optional(t *testing.T) {
	south := `Start="S010000.00 W0020000.00" StartType="Unknown" Level="FL100"`

	plan, err := skydemon.ParseFlightPlan(flightPlan(south, legB))

	require.NoError(t, err)
	assert.Nil(t, plan.ETD)
	assert.Nil(t, plan.Alternate)
	assert.InDelta(t, -1, plan.Points[0].Lat, 1e-9)
	assert.InDelta(t, -2, plan.Points[0].Lon, 1e-9)
	assert.Equal(t, skydemon.Level{AltitudeFt: 10000, Ref: skydemon.RefFL}, plan.Levels[0])
}

func TestParseFlightPlan_LegLimit(t *testing.T) {
	plan, err := skydemon.ParseFlightPlan(flightPlan(head, strings.Repeat(legB, skydemon.MaxLegs)))
	require.NoError(t, err)
	assert.Len(t, plan.Levels, skydemon.MaxLegs)

	_, err = skydemon.ParseFlightPlan(flightPlan(head, strings.Repeat(legB, skydemon.MaxLegs+1)))
	requireCode(t, err, "too_many_legs", skydemon.FieldFlightPlan)
}

func TestParseFlightPlan_Rejects(t *testing.T) {
	var manyAttributes strings.Builder
	manyAttributes.WriteString("<a")
	for i := range 101 {
		manyAttributes.WriteString(" b" + strconv.Itoa(i) + `="1"`)
	}
	manyAttributes.WriteString("/>")
	replaced := func(old, replacement string) string {
		return strings.Replace(validPlan(), old, replacement, 1)
	}
	for name, tc := range map[string]struct {
		content string
		code    string
	}{
		"empty":               {"", "invalid_route_xml"},
		"no XML":              {"secret text", "invalid_route_xml"},
		"truncated":           {validPlan()[:120], "invalid_route_xml"},
		"second root":         {validPlan() + "<a/>", "invalid_route_xml"},
		"text after root":     {validPlan() + "a", "invalid_route_xml"},
		"not UTF-8":           {validPlan() + "\xff", "invalid_route_xml"},
		"other encoding":      {replaced("utf-8", "iso-8859-1"), "invalid_route_xml"},
		"repeated attribute":  {replaced(`Level="3000"`, `Level="3000" Level="4000"`), "invalid_route_xml"},
		"too deep":            {strings.Repeat("<a>", 40) + strings.Repeat("</a>", 40), "invalid_route_xml"},
		"DTD":                 {replaced("<Divel", `<!DOCTYPE d [<!ENTITY a "b">]><Divel`), "dtd_not_allowed"},
		"too large":           {validPlan() + strings.Repeat(" ", 2<<20), "file_too_large"},
		"too many attributes": {manyAttributes.String(), "invalid_route_xml"},
		"too many elements":   {"<a>" + strings.Repeat("<b/>", 10_000) + "</a>", "too_many_elements"},
		"other root":          {gpxFile(), "wrong_root_element"},
		"no route":            {"<DivelementsFlightPlanner/>", "missing_route"},
		"two routes":          {replaced("</Div", "<PrimaryRoute/></Div"), "duplicate_element"},
		"two alternates":      {replaced(alt, alt+alt), "duplicate_element"},
		"no legs":             {flightPlan(head, alt), "empty_route"},
		"unknown leg type":    {replaced(legC, `<OtherLeg To="`+posC+`"/>`), "unsupported_leg"},
		"leg inside another":  {replaced(legC, "<Legs>"+legC+"</Legs>"), "unsupported_leg"},
		"leg inside a leg": {
			replaced(legC, strings.Replace(legC, "/>", ">"+legC+"</RhumbLineRoute>", 1)), "unsupported_leg",
		},
		"leg in a namespace":   {replaced(legC, `<x:RhumbLineRoute To="`+posC+`"/>`), "unsupported_leg"},
		"IFR":                  {replaced(`"Vfr"`, `"Ifr"`), "unsupported_flight_rules"},
		"empty rules":          {replaced(`"Vfr"`, `""`), "unsupported_flight_rules"},
		"no start":             {replaced(`Start="`+posA+`"`, ""), "missing_coordinates"},
		"no leg target":        {replaced(`To="`+posB+`"`, ""), "missing_coordinates"},
		"no alternate target":  {replaced(`To="`+posAlt+`"`, ""), "missing_coordinates"},
		"decimal position":     {replaced(posA, "46.5 10.5"), "invalid_coordinates"},
		"minutes of 60":        {replaced(posB, "N466000.00 E0105100.00"), "invalid_coordinates"},
		"seconds of 60":        {replaced(posB, "N463960.00 E0105100.00"), "invalid_coordinates"},
		"latitude above 90":    {replaced(posB, "N900000.01 E0105100.00"), "invalid_coordinates"},
		"longitude above 180":  {replaced(posB, "N463900.00 E1800000.01"), "invalid_coordinates"},
		"no route level":       {replaced(`Level="3000"`, ""), "missing_level"},
		"no leg level":         {replaced(`Level="FL065"`, ""), "missing_level"},
		"no alternate level":   {replaced(alt, `<Alternate To="`+posAlt+`" ToType="Town"/>`), "missing_level"},
		"route level MSL":      {replaced(`Level="3000"`, `Level="MSL"`), "invalid_level"},
		"negative level":       {replaced(`Level="FL065"`, `Level="-100"`), "invalid_level"},
		"level above limit":    {replaced(`Level="FL065"`, `Level="60001"`), "invalid_level"},
		"flight level above":   {replaced(`Level="FL065"`, `Level="FL601"`), "invalid_level"},
		"level with a unit":    {replaced(`Level="FL065"`, `Level="3000ft"`), "invalid_level"},
		"no point type":        {replaced(`ToType="Town"`, ""), "missing_point_type"},
		"other point type":     {replaced(`ToType="Town"`, `ToType="Secret"`), "invalid_point_type"},
		"time not a number":    {replaced("134427528000000000", "soon"), "invalid_etd_filetime"},
		"time of zero":         {replaced("134427528000000000", "0"), "invalid_etd_filetime"},
		"time before 2000":     {replaced("134427528000000000", "125000000000000000"), "invalid_etd_filetime"},
		"time after 2100":      {replaced("134427528000000000", "160000000000000000"), "invalid_etd_filetime"},
		"time beyond integers": {replaced("134427528000000000", strings.Repeat("9", 30)), "invalid_etd_filetime"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := skydemon.ParseFlightPlan(tc.content)

			requireCode(t, err, tc.code, skydemon.FieldFlightPlan)
			assert.NotContains(t, strings.ToLower(err.Error()), "secret")
		})
	}
}

func FuzzParseFlightPlan(f *testing.F) {
	f.Add(validPlan())
	f.Add("\ufeff" + validPlan())
	f.Add(flightPlan(head, legB))
	f.Add("<!DOCTYPE a><DivelementsFlightPlanner/>")
	f.Add(gpxFile(validPoints()...))
	f.Fuzz(func(t *testing.T, content string) {
		plan, err := skydemon.ParseFlightPlan(content)
		if err != nil {
			requireRejection(t, err, skydemon.FieldFlightPlan)
			return
		}
		requireWithinLimits(t, plan)
	})
}

func requireRejection(t *testing.T, err error, field string) {
	t.Helper()

	var rejection *skydemon.Error
	if !errors.As(err, &rejection) || rejection.Code == "" || rejection.Field != field {
		t.Fatalf("rejection without a code or for another file: %v", err)
	}
}

func requireWithinLimits(t *testing.T, plan skydemon.Plan) {
	t.Helper()

	if len(plan.Levels) < 1 || len(plan.Levels) > skydemon.MaxLegs || len(plan.Points) != len(plan.Levels)+1 {
		t.Fatalf("%d points and %d levels", len(plan.Points), len(plan.Levels))
	}
	points := plan.Points
	if plan.Alternate != nil {
		points = append(points, *plan.Alternate)
	}
	for i, p := range points {
		if !(p.Lat >= -90 && p.Lat <= 90 && p.Lon >= -180 && p.Lon <= 180) {
			t.Fatalf("point %d is out of range", i)
		}
	}
	if plan.ETD != nil && (plan.ETD.Year() < 2000 || plan.ETD.Year() > 2100) {
		t.Fatalf("departure time %s is out of range", plan.ETD)
	}
	for _, level := range plan.Levels {
		if level.AltitudeFt < 0 || level.AltitudeFt > 60000 {
			t.Fatalf("level %d is out of range", level.AltitudeFt)
		}
	}
}
