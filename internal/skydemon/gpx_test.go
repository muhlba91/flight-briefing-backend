package skydemon_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/skydemon"
)

func gpxFile(points ...string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<gpx xmlns="http://www.topografix.com/GPX/1/1" version="1.1"><rte><name>Test Route</name>` +
		strings.Join(points, "") + `</rte></gpx>`
}

func rtept(lat, lon, name, code string) string {
	return `<rtept lat="` + lat + `" lon="` + lon + `"><name>` + name + `</name><sym>` + code + `</sym></rtept>`
}

func validPoints() []string {
	return []string{
		rtept("46.5", "10.5", "Alpha", "LZZ1"),
		rtept("46.65", "10.85", "Town", ""),
		rtept("46.8", "11.2", "Beta", "LZZ2"),
		rtept("46.2", "10.9", "Gamma", "LZZ3"),
	}
}

func leveled(extensions, lat string) string {
	return `<rtept lat="` + lat + `" lon="10.5"><ele>1234</ele><extensions>` + extensions + `</extensions></rtept>`
}

func level(kind, value string) string {
	return `<level xmlns="http://www.skydemon.aero/gpxextensions" type="` + kind + `" value="` + value + `" />`
}

func TestAltitudes(t *testing.T) {
	gpx, err := skydemon.ParseGPX(gpxFile(
		leveled(level("A", "0"), "46.1"),
		leveled("", "46.2"),
		leveled(`<level type="A" value="100" />`, "46.3"),
		leveled(level("A", "60000"), "46.4"),
		// the last point starts no leg, so its level is not read
		leveled(level("F", "secret"), "46.5"),
	))
	require.NoError(t, err)

	altitudes, err := skydemon.Altitudes(gpx.Points)

	require.NoError(t, err)
	assert.Equal(t, []*int{new(0), nil, nil, new(60000)}, altitudes)
}

func TestAltitudes_Prefixed(t *testing.T) {
	content := strings.Replace(gpxFile(leveled(`<skd:level type="A" value="3000" />`, "46.1"), leveled("", "46.2")),
		"<gpx ", `<gpx xmlns:skd="http://www.skydemon.aero/gpxextensions" `, 1)
	gpx, err := skydemon.ParseGPX(content)
	require.NoError(t, err)

	altitudes, err := skydemon.Altitudes(gpx.Points)

	require.NoError(t, err)
	assert.Equal(t, []*int{new(3000)}, altitudes)
}

func TestAltitudes_Rejects(t *testing.T) {
	for name, tc := range map[string]struct {
		level string
		code  string
	}{
		"flight level":  {level("F", "65"), "unknown_altitude_type"},
		"small letter":  {level("a", "3000"), "unknown_altitude_type"},
		"without type":  {`<level xmlns="http://www.skydemon.aero/gpxextensions" value="1" />`, "unknown_altitude_type"},
		"without value": {level("A", ""), "invalid_altitude"},
		"negative":      {level("A", "-1"), "invalid_altitude"},
		"above limit":   {level("A", "60001"), "invalid_altitude"},
		"with a unit":   {level("A", "3000ft"), "invalid_altitude"},
		"not a number":  {level("A", "secret"), "invalid_altitude"},
		"decimals":      {level("A", "3000.5"), "invalid_altitude"},
	} {
		t.Run(name, func(t *testing.T) {
			gpx, err := skydemon.ParseGPX(gpxFile(leveled(tc.level, "46.1"), leveled("", "46.2")))
			require.NoError(t, err)

			_, err = skydemon.Altitudes(gpx.Points)

			requireCode(t, err, tc.code, skydemon.FieldGPX)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestParseGPX(t *testing.T) {
	gpx, err := skydemon.ParseGPX("\ufeff" + gpxFile(validPoints()...))

	require.NoError(t, err)
	assert.Equal(t, "Test Route", gpx.Name)
	require.Len(t, gpx.Points, 4)
	assert.Equal(t, skydemon.GPXPoint{Lat: 46.5, Lon: 10.5, Name: "Alpha", Code: "LZZ1"}, gpx.Points[0])
}

func TestParseGPX_Rejects(t *testing.T) {
	valid := gpxFile(validPoints()...)
	replaced := func(old, replacement string) string {
		return strings.Replace(valid, old, replacement, 1)
	}
	for name, tc := range map[string]struct {
		content string
		code    string
	}{
		"truncated":       {valid[:150], "invalid_route_xml"},
		"DTD":             {replaced("<gpx", "<!DOCTYPE gpx><gpx"), "dtd_not_allowed"},
		"flight plan":     {validPlan(), "wrong_root_element"},
		"other namespace": {replaced("GPX/1/1", "GPX/1/0"), "wrong_root_element"},
		"no route":        {`<gpx xmlns="http://www.topografix.com/GPX/1/1"/>`, "missing_route"},
		"two routes":      {replaced("</gpx>", "<rte/></gpx>"), "duplicate_element"},
		"two names":       {replaced("<sym>", "<name>b</name><sym>"), "duplicate_element"},
		"no latitude":     {replaced(`lat="46.5"`, ""), "missing_coordinates"},
		"one point":       {gpxFile(validPoints()[0]), "empty_route"},
		"two levels": {
			gpxFile(leveled(level("A", "1")+level("A", "2"), "46.1"), leveled("", "46.2")), "duplicate_element",
		},
		"two extensions":  {replaced("<sym>", "<extensions/><extensions/><sym>"), "duplicate_element"},
		"not a number":    {replaced(`lat="46.5"`, `lat="NaN"`), "invalid_coordinates"},
		"out of range":    {replaced(`lon="10.5"`, `lon="180.5"`), "invalid_coordinates"},
		"too many points": {gpxFile(strings.Repeat(validPoints()[0], skydemon.MaxLegs+3)), "too_many_legs"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := skydemon.ParseGPX(tc.content)

			requireCode(t, err, tc.code, skydemon.FieldGPX)
		})
	}
}

func TestMatch(t *testing.T) {
	plan, err := skydemon.ParseFlightPlan(validPlan())
	require.NoError(t, err)
	noAlternate := plan
	noAlternate.Alternate = nil
	points := validPoints()
	moved := func(i int, lat, lon string) []string {
		out := append([]string{}, points...)
		out[i] = rtept(lat, lon, "", "")
		return out
	}

	for name, tc := range map[string]struct {
		plan      skydemon.Plan
		points    []string
		alternate bool
		rejected  bool
	}{
		"with the appended alternate":     {plan, points, true, false},
		"without the alternate":           {plan, points[:3], false, false},
		"no alternate at all":             {noAlternate, points[:3], false, false},
		"at the tolerance":                {plan, moved(1, "46.652", "10.848"), true, false},
		"latitude beyond the tolerance":   {plan, moved(1, "46.6521", "10.85"), false, true},
		"longitude beyond the tolerance":  {plan, moved(2, "46.8", "11.2021"), false, true},
		"another alternate":               {plan, moved(3, "46.3", "10.9"), false, true},
		"a point too few":                 {plan, points[:2], false, true},
		"a point more than the alternate": {plan, append(append([]string{}, points...), points[3]), false, true},
		"an extra point without alternate": {
			noAlternate, points, false, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			gpx, parseErr := skydemon.ParseGPX(gpxFile(tc.points...))
			require.NoError(t, parseErr)

			matched, alternate, matchErr := skydemon.Match(tc.plan, gpx)

			if tc.rejected {
				requireCode(t, matchErr, "gpx_flightplan_mismatch", skydemon.FieldGPX)
				return
			}
			require.NoError(t, matchErr)
			assert.Len(t, matched, 3)
			assert.Equal(t, tc.alternate, alternate != nil)
		})
	}
}

func FuzzParseGPX(f *testing.F) {
	f.Add(gpxFile(validPoints()...))
	f.Add(validPlan())
	f.Fuzz(func(t *testing.T, content string) {
		gpx, err := skydemon.ParseGPX(content)
		if err != nil {
			requireRejection(t, err, skydemon.FieldGPX)
			return
		}
		if len(gpx.Points) > skydemon.MaxLegs+2 {
			t.Fatalf("%d points", len(gpx.Points))
		}
		for _, p := range gpx.Points {
			if !(p.Lat >= -90 && p.Lat <= 90 && p.Lon >= -180 && p.Lon <= 180) {
				t.Fatal("a point is out of range")
			}
		}
	})
}

func TestMatch_AcrossTheAntimeridian(t *testing.T) {
	plan := skydemon.Plan{Points: []skydemon.Position{{Lat: 46, Lon: 180}, {Lat: 46, Lon: -179.9995}}}

	_, _, err := skydemon.Match(plan, skydemon.GPX{Points: []skydemon.GPXPoint{
		{Lat: 46, Lon: -180}, {Lat: 46, Lon: 179.9995},
	}})
	require.NoError(t, err)

	_, _, err = skydemon.Match(plan, skydemon.GPX{Points: []skydemon.GPXPoint{
		{Lat: 46, Lon: -180}, {Lat: 46, Lon: 179.99},
	}})
	requireCode(t, err, "gpx_flightplan_mismatch", skydemon.FieldGPX)
}

func FuzzMatch(f *testing.F) {
	f.Add(validPlan(), gpxFile(validPoints()...))
	f.Add(validPlan(), gpxFile(validPoints()[:3]...))
	f.Fuzz(func(t *testing.T, planContent, gpxContent string) {
		plan, planErr := skydemon.ParseFlightPlan(planContent)
		gpx, gpxErr := skydemon.ParseGPX(gpxContent)
		if planErr != nil || gpxErr != nil {
			return
		}
		points, alternate, err := skydemon.Match(plan, gpx)
		if err != nil {
			requireRejection(t, err, skydemon.FieldGPX)
			return
		}
		if len(points) != len(plan.Points) || alternate != nil && plan.Alternate == nil {
			t.Fatalf("%d points for %d, alternate %t", len(points), len(plan.Points), alternate != nil)
		}
	})
}
