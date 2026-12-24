package weather_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func TestRejoinTafLines(t *testing.T) {
	t.Parallel()

	raw := "TAF LZA9 161415Z 1615/1721 13007KT 9999 FEW040\n  PROB30\n    TEMPO 1718/1721 0400 FG VV001=\n"
	got := weather.RejoinTafLines(raw)
	assert.Equal(t, "TAF LZA9 161415Z 1615/1721 13007KT 9999 FEW040 PROB30 TEMPO 1718/1721 0400 FG VV001=", got)
}

func TestParseMetar_CoreAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("gusts missing QNH and spread", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 19, 13, 14, 12, 0, time.UTC)
		m, err := weather.ParseMetar("METAR LZA1 191300Z 16015G25KT 9999 FEW040 13/08 Q////=", anchor)
		require.NoError(t, err)
		assert.Equal(t, weather.ReportKindMetar, m.ReportKind)
		assert.Equal(t, "LZA1", m.StationICAO)
		assert.Equal(t, time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC), m.IssuedAtUTC)
		assert.Empty(t, m.UnrecognizedTokens)
		assert.Nil(t, m.QNHHPa)
		assert.Equal(t, "hPa", m.RawAltimeterUnit)
		require.NotNil(t, m.SpreadC)
		assert.InDelta(t, 5.0, *m.SpreadC, 1e-9)
		require.NotNil(t, m.Elements.VisibilityM)
		assert.Equal(t, 10000, *m.Elements.VisibilityM)
		assert.True(t, m.Elements.Is10KmPlus)
		assert.Nil(t, m.Elements.CeilingFtAGL)
		require.NotNil(t, m.Elements.Wind)
		require.NotNil(t, m.Elements.Wind.SpeedKt)
		require.NotNil(t, m.Elements.Wind.GustKt)
		assert.InDelta(t, 15.0, *m.Elements.Wind.SpeedKt, 1e-9)
		assert.InDelta(t, 25.0, *m.Elements.Wind.GustKt, 1e-9)
	})

	t.Run("unknown pre-RMK token captured while RMK preserved verbatim", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 15, 30, 0, 0, time.UTC)
		m, err := weather.ParseMetar("METAR LZA9 161520Z 18008KT 9999 XYZZY FEW040 05/01 Q1024 RMK AO2 SLP240", anchor)
		require.NoError(t, err)
		assert.Equal(t, []string{"XYZZY"}, m.UnrecognizedTokens)
		assert.Equal(t, "RMK AO2 SLP240", m.RawRemarks)
	})

	t.Run("NIL report sets flag and no weather values", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 15, 30, 0, 0, time.UTC)
		m, err := weather.ParseMetar("METAR LZA4 161520Z NIL", anchor)
		require.NoError(t, err)
		assert.True(t, m.IsNil)
		assert.Nil(t, m.Elements.Wind)
		assert.Nil(t, m.Elements.VisibilityM)
		assert.Empty(t, m.UnrecognizedTokens)
	})

	t.Run("unit conversions MPS KMH inHg and directional/SM visibility", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

		mMPS, err := weather.ParseMetar(
			"SPECI LZA5 161200Z 27010MPS 4000 1800NE R26/1100U FG BKN001 02/02 A3012 NOSIG",
			anchor,
		)
		require.NoError(t, err)
		assert.Equal(t, weather.ReportKindSpeci, mMPS.ReportKind)
		assert.Empty(t, mMPS.UnrecognizedTokens)
		require.NotNil(t, mMPS.Elements.Wind.SpeedKt)
		assert.InDelta(t, 19.4384, *mMPS.Elements.Wind.SpeedKt, 0.001)
		assert.Equal(t, weather.WindUnitMPS, mMPS.Elements.Wind.RawUnit)
		require.NotNil(t, mMPS.Elements.VisibilityM)
		assert.Equal(t, 1800, *mMPS.Elements.VisibilityM)
		require.NotNil(t, mMPS.QNHHPa)
		assert.InDelta(t, 1019.98, *mMPS.QNHHPa, 0.01)
		assert.Len(t, mMPS.RVR, 1)
		assert.Equal(t, "26", mMPS.RVR[0].Runway)
		assert.True(t, mMPS.Elements.HasFG)
		require.NotNil(t, mMPS.Elements.CeilingFtAGL)
		assert.Equal(t, 100, *mMPS.Elements.CeilingFtAGL)

		mKMH, err := weather.ParseMetar(
			"METAR LZA6 161200Z 27030KMH 1 1/2SM -FZDZ VV/// M02/M03 Q1013 BECMG FM1300 9999 NSW",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, mKMH.UnrecognizedTokens)
		require.NotNil(t, mKMH.Elements.Wind.SpeedKt)
		assert.InDelta(t, 16.1987, *mKMH.Elements.Wind.SpeedKt, 0.001)
		assert.Equal(t, weather.WindUnitKMH, mKMH.Elements.Wind.RawUnit)
		require.NotNil(t, mKMH.Elements.VisibilityM)
		assert.Equal(t, 2414, *mKMH.Elements.VisibilityM)
		assert.True(t, mKMH.Elements.HasFreezingPrecip)
		assert.True(t, mKMH.Elements.CeilingUnknown)
		assert.Nil(t, mKMH.Elements.CeilingFtAGL)
		require.Len(t, mKMH.Trends, 1)
		assert.Equal(t, "BECMG", mKMH.Trends[0].Kind)
		assert.Equal(t, []string{"FM1300"}, mKMH.Trends[0].TimeTokens)
	})

	t.Run("missing slashes do not fabricate zero", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		m, err := weather.ParseMetar("METAR LZA7 161200Z AUTO ///// //// // BKN/// ///// Q////", anchor)
		require.NoError(t, err)
		assert.Empty(t, m.UnrecognizedTokens)
		assert.Contains(t, m.Modifiers, "AUTO")
		require.NotNil(t, m.Elements.Wind)
		assert.Nil(t, m.Elements.Wind.SpeedKt)
		assert.True(t, m.Elements.VisibilityUnknown)
		assert.Nil(t, m.Elements.VisibilityM)
		assert.True(t, m.Elements.WeatherUnknown)
		assert.True(t, m.Elements.CeilingUnknown)
		assert.Nil(t, m.TempC)
		assert.Nil(t, m.DewpointC)
		assert.Nil(t, m.QNHHPa)
	})

	t.Run("recent weather wind shear and runway state", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		m, err := weather.ParseMetar(
			"METAR LZA8 161200Z 00000KT P6SM SCT030TCU 10/05 Q1015 RETS WS ALL RWY R29/290595",
			anchor,
		)
		require.NoError(t, err)
		assert.Empty(t, m.UnrecognizedTokens)
		assert.True(t, m.Elements.Wind.IsCalm)
		assert.True(t, m.Elements.Is10KmPlus)
		assert.True(t, m.Elements.HasTCU)
		assert.False(t, m.Elements.HasCB)
		assert.Equal(t, []string{"RETS"}, m.RecentWeather)
		assert.Equal(t, []string{"WS ALL RWY"}, m.Elements.WindShear)
		assert.Equal(t, []string{"R29/290595"}, m.RunwayStates)
	})

	t.Run("AUTO convective cloud tokens with missing base", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		for _, tc := range []struct {
			tok    string
			wantCB bool
		}{
			{tok: "//////CB", wantCB: true},
			{tok: "///CB", wantCB: true},
			{tok: "//////TCU", wantCB: false},
			{tok: "///TCU", wantCB: false},
		} {
			m, err := weather.ParseMetar("METAR LZA7 161200Z AUTO 18008KT 9999 "+tc.tok+" 08/05 Q1015", anchor)
			require.NoError(t, err)
			assert.Empty(t, m.UnrecognizedTokens, "token %s", tc.tok)
			assert.True(t, m.Elements.CeilingUnknown, "token %s", tc.tok)
			assert.Equal(t, tc.wantCB, m.Elements.HasCB, "token %s", tc.tok)
			assert.Equal(t, !tc.wantCB, m.Elements.HasTCU, "token %s", tc.tok)
			require.Len(t, m.Elements.Clouds, 1)
			assert.Equal(t, "///", m.Elements.Clouds[0].Cover)
		}
	})
}

func TestParseTaf_CorruptGroupAndCNLAndRollover(t *testing.T) {
	t.Parallel()

	t.Run("malformed TEMP0 does not promote 3000 BR into prevailing", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		raw := "TAF LZA9 161115Z 1612/1712 18008KT 9999 FEW040 TEMP0 1614/1616 3000 BR"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasCorruptGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "TEMP0")
		require.Len(t, taf.Groups, 1)
		require.NotNil(t, taf.Groups[0].Elements.VisibilityM)
		assert.Equal(t, 10000, *taf.Groups[0].Elements.VisibilityM)
		assert.False(t, taf.Groups[0].Elements.HasBR)
	})

	t.Run("malformed FM BECMG TEMPO headers quarantine trailing CAVOK", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		cases := []string{
			"TAF LZA9 161115Z 1612/1712 18008KT 0400 FG VV001 FM162500 CAVOK",
			"TAF LZA9 161115Z 1612/1712 18008KT 0400 FG VV001 FM161400Z CAVOK",
			"TAF LZA9 161115Z 1612/1712 18008KT 0400 FG VV001 BECMG1614/1616 CAVOK",
			"TAF LZA9 161115Z 1612/1712 18008KT 0400 FG VV001 TEMPO 1618-1622 CAVOK",
		}
		for _, raw := range cases {
			taf, err := weather.ParseTaf(raw, anchor)
			require.NoError(t, err)
			assert.True(t, taf.HasCorruptGroup, raw)
			assert.False(t, taf.Groups[0].Elements.CAVOK, raw)
			require.NotNil(t, taf.Groups[0].Elements.VisibilityM, raw)
			assert.Equal(t, 400, *taf.Groups[0].Elements.VisibilityM, raw)
			assert.True(t, taf.Groups[0].Elements.HasFG, raw)
			assert.Contains(t, taf.UnrecognizedTokens, "CAVOK", raw)
		}
	})

	t.Run("CNL TAF sets IsCanceled with zero weather", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		taf, err := weather.ParseTaf("TAF LZA9 161115Z 1612/1712 CNL", anchor)
		require.NoError(t, err)
		assert.True(t, taf.IsCanceled)
		assert.Empty(t, taf.Groups)
		assert.Empty(t, taf.UnrecognizedTokens)
	})

	t.Run("year-end rollover and hour 24", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 31, 17, 15, 0, 0, time.UTC)
		raw := "TAF LZA9 311700Z 3118/0124 18005KT 9999 FEW040 TX04/0112Z TNM03/0105Z TEMPO 0100/0104 3000 -SN"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.Empty(t, taf.UnrecognizedTokens)
		assert.Equal(t, time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC), taf.ValidFromUTC)
		assert.Equal(t, time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC), taf.ValidToUTC)
		require.Len(t, taf.Temperatures, 2)
		assert.Equal(t, 4, taf.Temperatures[0].TempC)
		assert.Equal(t, -3, taf.Temperatures[1].TempC)
		require.Len(t, taf.Groups, 2)
		assert.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), taf.Groups[1].ValidFromUTC)
		assert.Equal(t, time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC), taf.Groups[1].ValidToUTC)
	})

	t.Run("inverted or over-48h validity fails loudly", func(t *testing.T) {
		t.Parallel()
		anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		_, err := weather.ParseTaf("TAF LZA9 161115Z 1618/1612 18005KT CAVOK", anchor)
		require.Error(t, err)
		require.ErrorIs(t, err, weather.ErrInvalidValidity)

		_, err = weather.ParseTaf("TAF LZA9 161115Z 1612/1912 18005KT CAVOK", anchor)
		require.Error(t, err)
		require.ErrorIs(t, err, weather.ErrInvalidValidity)
	})
}

func TestSelectLatestMetar(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 19, 13, 15, 0, 0, time.UTC)
	payload := "" +
		"METAR LZA1 191100Z 16010KT 9999 FEW040 11/07 Q1018\n" +
		"METAR LZA1 191200Z 16012KT 9999 FEW040 12/07 Q1017\n" +
		"METAR LZA1 191300Z 16015KT 9999 FEW040 13/08 Q1016\n" +
		"METAR COR LZA1 191300Z 16015G25KT 9999 FEW040 13/08 Q1016\n"

	latest, err := weather.SelectLatestMetar(payload, anchor)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC), latest.IssuedAtUTC)
	assert.Contains(t, latest.Modifiers, "COR")
	require.NotNil(t, latest.Elements.Wind.GustKt)
	assert.InDelta(t, 25.0, *latest.Elements.Wind.GustKt, 1e-9)

	t.Run("newer NIL supersedes older valid METAR", func(t *testing.T) {
		t.Parallel()
		p := "METAR LZA1 191200Z 16012KT CAVOK 12/07 Q1017\n" +
			"METAR LZA1 191300Z NIL\n"
		got, selErr := weather.SelectLatestMetar(p, anchor)
		require.NoError(t, selErr)
		assert.True(t, got.IsNil)
		assert.Equal(t, time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC), got.IssuedAtUTC)
	})

	t.Run("equal timestamp CNL supersedes valid METAR", func(t *testing.T) {
		t.Parallel()
		p := "METAR LZA1 191300Z 16012KT CAVOK 12/07 Q1017\n" +
			"METAR LZA1 191300Z CNL\n"
		got, selErr := weather.SelectLatestMetar(p, anchor)
		require.NoError(t, selErr)
		assert.True(t, got.IsCanceled)
		assert.Equal(t, time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC), got.IssuedAtUTC)
	})

	t.Run("unparseable lines in multi-line payload are surfaced on returned METAR", func(t *testing.T) {
		t.Parallel()
		p := "METAR LZA1 191200Z 16012KT CAVOK 12/07 Q1017\n" +
			"METAR LZA1 199999Z GARBAGE LINE\n"
		got, selErr := weather.SelectLatestMetar(p, anchor)
		require.NoError(t, selErr)
		assert.Equal(t, time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC), got.IssuedAtUTC)
		assert.Equal(t, []string{"METAR LZA1 199999Z GARBAGE LINE"}, got.SkippedUnparseableLines)
	})
}

func TestParseTaf_OutOfValidityChangeGroups(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 16, 11, 30, 0, 0, time.UTC)

	t.Run("TEMPO after TAF validity flags HasOutOfValidityGroup and diagnostic token", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZZ1 161115Z 1612/1712 27008KT CAVOK TEMPO 1813/1818 0300 FG VV001"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:TEMPO 1813/1818")
		require.Len(t, taf.Groups, 2)
		assert.Equal(t, "TEMPO 1813/1818", taf.Groups[1].RawHeader)
	})

	t.Run("FM after TAF validity flags HasOutOfValidityGroup and diagnostic token", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZZ1 161115Z 1612/1712 27008KT CAVOK FM181500 27008KT 0300 FG VV001"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:FM181500")
		require.Len(t, taf.Groups, 2)
		assert.Equal(t, "FM181500", taf.Groups[1].RawHeader)
	})

	t.Run("BECMG starting before TAF ValidFrom flags out_of_validity", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZZ1 161115Z 1612/1712 27008KT CAVOK BECMG 1611/1614 0400 FG VV001"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:BECMG 1611/1614")
	})

	t.Run("PROB30 TEMPO ending after TAF ValidTo flags out_of_validity", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZZ1 161115Z 1612/1712 27008KT CAVOK PROB30 TEMPO 1710/1714 0400 FG VV001"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.True(t, taf.HasOutOfValidityGroup)
		assert.Contains(t, taf.UnrecognizedTokens, "out_of_validity:PROB30 TEMPO 1710/1714")
	})

	t.Run("in-bounds FM and TEMPO do not flag out_of_validity", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZZ1 161115Z 1612/1712 27008KT CAVOK FM161800 27010KT 9999 FEW030 TEMPO 1700/1712 4000 BR"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		assert.False(t, taf.HasOutOfValidityGroup)
		assert.Empty(t, taf.UnrecognizedTokens)
	})
}

func TestParse_ContradictoryAndRepeatedGroupsKeepWorse(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	t.Run("METAR adverse weather followed by CAVOK preserves hazards and flags conflict", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZZ1 161200Z 27008KT 0300 FG VV001 CAVOK 02/02 Q1015", anchor)
		require.NoError(t, err)
		assert.False(t, m.Elements.CAVOK)
		require.NotNil(t, m.Elements.VisibilityM)
		assert.Equal(t, 300, *m.Elements.VisibilityM)
		assert.True(t, m.Elements.HasFG)
		require.NotNil(t, m.Elements.CeilingFtAGL)
		assert.Equal(t, 100, *m.Elements.CeilingFtAGL)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:CAVOK")
	})

	t.Run("METAR CAVOK followed by adverse weather preserves hazards and flags conflict", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZZ1 161200Z 27008KT CAVOK 0300 FG VV001 02/02 Q1015", anchor)
		require.NoError(t, err)
		assert.False(t, m.Elements.CAVOK)
		require.NotNil(t, m.Elements.VisibilityM)
		assert.Equal(t, 300, *m.Elements.VisibilityM)
		assert.True(t, m.Elements.HasFG)
		require.NotNil(t, m.Elements.CeilingFtAGL)
		assert.Equal(t, 100, *m.Elements.CeilingFtAGL)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:0300")
	})

	t.Run("TAF TSRA followed by CAVOK preserves HasTS and flags conflict", func(t *testing.T) {
		t.Parallel()
		taf, err := weather.ParseTaf("TAF LZZ1 161115Z 1612/1712 27008KT TSRA CAVOK", anchor)
		require.NoError(t, err)
		require.Len(t, taf.Groups, 1)
		assert.False(t, taf.Groups[0].Elements.CAVOK)
		assert.True(t, taf.Groups[0].Elements.HasTS)
		assert.Contains(t, taf.UnrecognizedTokens, "conflict:CAVOK")
	})

	t.Run("TAF adverse weather followed by CAVOK preserves vis and ceiling", func(t *testing.T) {
		t.Parallel()
		taf, err := weather.ParseTaf("TAF LZZ1 161115Z 1612/1712 27008KT 0300 FG VV001 CAVOK", anchor)
		require.NoError(t, err)
		require.Len(t, taf.Groups, 1)
		el := taf.Groups[0].Elements
		assert.False(t, el.CAVOK)
		require.NotNil(t, el.VisibilityM)
		assert.Equal(t, 300, *el.VisibilityM)
		assert.True(t, el.HasFG)
		require.NotNil(t, el.CeilingFtAGL)
		assert.Equal(t, 100, *el.CeilingFtAGL)
		assert.Contains(t, taf.UnrecognizedTokens, "conflict:CAVOK")
	})

	t.Run("METAR repeated wind 27035G45KT 00000KT keeps worse wind and flags conflict", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZZ1 161200Z 27035G45KT 00000KT 9999 FEW040 10/05 Q1015", anchor)
		require.NoError(t, err)
		require.NotNil(t, m.Elements.Wind)
		assert.False(t, m.Elements.Wind.IsCalm)
		require.NotNil(t, m.Elements.Wind.SpeedKt)
		require.NotNil(t, m.Elements.Wind.GustKt)
		assert.InDelta(t, 35.0, *m.Elements.Wind.SpeedKt, 1e-9)
		assert.InDelta(t, 45.0, *m.Elements.Wind.GustKt, 1e-9)
		require.NotNil(t, m.Elements.Wind.DirectionDeg)
		assert.Equal(t, 270, *m.Elements.Wind.DirectionDeg)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:00000KT")
	})

	t.Run("TAF TEMPO repeated wind 27030G48KT 27005KT keeps worse wind and flags conflict", func(t *testing.T) {
		t.Parallel()
		raw := "TAF LZZ1 161115Z 1612/1712 27008KT CAVOK TEMPO 1613/1618 27030G48KT 27005KT"
		taf, err := weather.ParseTaf(raw, anchor)
		require.NoError(t, err)
		require.Len(t, taf.Groups, 2)
		w := taf.Groups[1].Elements.Wind
		require.NotNil(t, w)
		require.NotNil(t, w.SpeedKt)
		require.NotNil(t, w.GustKt)
		assert.InDelta(t, 30.0, *w.SpeedKt, 1e-9)
		assert.InDelta(t, 48.0, *w.GustKt, 1e-9)
		assert.Contains(t, taf.UnrecognizedTokens, "conflict:27005KT")
	})

	t.Run("repeated wind with conflicting directions marks IsVariable", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZZ1 161200Z 27015KT 18015KT 9999 FEW040 10/05 Q1015", anchor)
		require.NoError(t, err)
		require.NotNil(t, m.Elements.Wind)
		assert.True(t, m.Elements.Wind.IsVariable)
		assert.Nil(t, m.Elements.Wind.DirectionDeg)
		require.NotNil(t, m.Elements.Wind.SpeedKt)
		assert.InDelta(t, 15.0, *m.Elements.Wind.SpeedKt, 1e-9)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:18015KT")
	})

	t.Run("repeated prevailing visibility keeps min and flags conflict while directional does not", func(t *testing.T) {
		t.Parallel()
		mDup, err := weather.ParseMetar("METAR LZZ1 161200Z 27008KT 4000 9999 FEW040 10/05 Q1015", anchor)
		require.NoError(t, err)
		require.NotNil(t, mDup.Elements.VisibilityM)
		assert.Equal(t, 4000, *mDup.Elements.VisibilityM)
		assert.False(t, mDup.Elements.Is10KmPlus)
		assert.Contains(t, mDup.UnrecognizedTokens, "conflict:9999")

		mDir, err := weather.ParseMetar("METAR LZZ1 161200Z 27008KT 5000 1800NE FEW040 10/05 Q1015", anchor)
		require.NoError(t, err)
		require.NotNil(t, mDir.Elements.VisibilityM)
		assert.Equal(t, 1800, *mDir.Elements.VisibilityM)
		assert.Empty(t, mDir.UnrecognizedTokens)
	})

	t.Run("repeated temp/dewpoint and QNH flag conflict and keep worse value", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZZ1 161200Z 27008KT 9999 FEW040 15/02 10/09 Q1015 Q0995", anchor)
		require.NoError(t, err)
		require.NotNil(t, m.SpreadC)
		assert.InDelta(t, 1.0, *m.SpreadC, 1e-9)
		require.NotNil(t, m.QNHHPa)
		assert.InDelta(t, 995.0, *m.QNHHPa, 1e-9)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:10/09")
		assert.Contains(t, m.UnrecognizedTokens, "conflict:Q0995")
	})

	t.Run("repeated variable wind 31014KT 040V220 290V320 flags conflict and keeps all ranges", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZZ1 161200Z 31014KT 040V220 290V320 9999 FEW040 10/05 Q1015", anchor)
		require.NoError(t, err)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:290V320")
		require.NotNil(t, m.Elements.Wind)
		require.NotNil(t, m.Elements.Wind.VarFromDeg)
		require.NotNil(t, m.Elements.Wind.VarToDeg)
		assert.Equal(t, 40, *m.Elements.Wind.VarFromDeg)
		assert.Equal(t, 220, *m.Elements.Wind.VarToDeg)
		assert.Equal(t, [][2]int{{290, 320}}, m.Elements.Wind.ExtraVarRanges)
		assert.Equal(t, [][2]int{{40, 220}, {290, 320}}, m.Elements.Wind.AllVarRanges())

		mTrend, err := weather.ParseMetar(
			"METAR LZZ1 161200Z 27008KT 9999 FEW040 10/05 Q1015 TEMPO 31014KT 040V220 290V320",
			anchor,
		)
		require.NoError(t, err)
		assert.Contains(t, mTrend.UnrecognizedTokens, "conflict:290V320")
		require.Len(t, mTrend.Trends, 1)
		require.NotNil(t, mTrend.Trends[0].Elements.Wind)
		assert.Equal(t, [][2]int{{40, 220}, {290, 320}}, mTrend.Trends[0].Elements.Wind.AllVarRanges())

		taf, err := weather.ParseTaf(
			"TAF LZZ1 161115Z 1612/1712 31014KT 040V220 290V320 9999 FEW040",
			anchor,
		)
		require.NoError(t, err)
		assert.Contains(t, taf.UnrecognizedTokens, "conflict:290V320")
		require.Len(t, taf.Groups, 1)
		require.NotNil(t, taf.Groups[0].Elements.Wind)
		assert.Equal(t, [][2]int{{40, 220}, {290, 320}}, taf.Groups[0].Elements.Wind.AllVarRanges())
	})

	t.Run("contradictory wind 31006G24KT 31022KT preserves readings in AllReadings", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZZ1 161200Z 31006G24KT 31022KT 9999 FEW040 10/05 Q1015", anchor)
		require.NoError(t, err)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:31022KT")
		require.NotNil(t, m.Elements.Wind)
		readings := m.Elements.AllWinds()
		require.Len(t, readings, 2)
		require.NotNil(t, readings[0].SpeedKt)
		require.NotNil(t, readings[0].GustKt)
		assert.InDelta(t, 6.0, *readings[0].SpeedKt, 1e-9)
		assert.InDelta(t, 24.0, *readings[0].GustKt, 1e-9)
		require.NotNil(t, readings[1].SpeedKt)
		assert.InDelta(t, 22.0, *readings[1].SpeedKt, 1e-9)
		assert.Nil(t, readings[1].GustKt)
	})
}

func TestParse_PartlyUnknownHazardTokens(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	t.Run("unknown cloud cover with height and optional CB or TCU", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			tok      string
			wantBase int
			wantCB   bool
			wantTCU  bool
		}{
			{tok: "///025CB", wantBase: 2500, wantCB: true},
			{tok: "///030CB", wantBase: 3000, wantCB: true},
			{tok: "///025TCU", wantBase: 2500, wantTCU: true},
			{tok: "///025", wantBase: 2500},
		}
		for _, tc := range cases {
			m, err := weather.ParseMetar("METAR LZZ1 161200Z AUTO 27008KT 9999 "+tc.tok+" 08/05 Q1015", anchor)
			require.NoError(t, err)
			assert.Contains(t, m.UnrecognizedTokens, "partial_unknown:"+tc.tok, tc.tok)
			assert.True(t, m.Elements.CeilingUnknown, tc.tok)
			assert.Equal(t, tc.wantCB, m.Elements.HasCB, tc.tok)
			assert.Equal(t, tc.wantTCU, m.Elements.HasTCU, tc.tok)
			require.Len(t, m.Elements.Clouds, 1, tc.tok)
			assert.Equal(t, "///", m.Elements.Clouds[0].Cover, tc.tok)
			require.NotNil(t, m.Elements.Clouds[0].BaseFtAGL, tc.tok)
			assert.Equal(t, tc.wantBase, *m.Elements.Clouds[0].BaseFtAGL, tc.tok)
		}
	})

	t.Run("unknown wind direction with known speed and gust across units", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			tok       string
			wantSpdKt float64
			wantGstKt *float64
		}{
			{tok: "///04KT", wantSpdKt: 4.0},
			{tok: "///35G48KT", wantSpdKt: 35.0, wantGstKt: floatPtr(48.0)},
			{tok: "///35KT", wantSpdKt: 35.0},
			{tok: "///35G48MPS", wantSpdKt: 35.0 * 3600.0 / 1852.0, wantGstKt: floatPtr(48.0 * 3600.0 / 1852.0)},
			{tok: "///35KMH", wantSpdKt: 35.0 / 1.852},
		}
		for _, tc := range cases {
			m, err := weather.ParseMetar("METAR LZZ1 161200Z AUTO "+tc.tok+" 9999 FEW040 08/05 Q1015", anchor)
			require.NoError(t, err)
			assert.Contains(t, m.UnrecognizedTokens, "partial_unknown:"+tc.tok, tc.tok)
			w := m.Elements.Wind
			require.NotNil(t, w, tc.tok)
			assert.True(t, w.IsVariable, tc.tok)
			assert.True(t, w.DirectionUnknown, tc.tok)
			assert.Nil(t, w.DirectionDeg, tc.tok)
			require.NotNil(t, w.SpeedKt, tc.tok)
			assert.InDelta(t, tc.wantSpdKt, *w.SpeedKt, 0.01, tc.tok)
			if tc.wantGstKt != nil {
				require.NotNil(t, w.GustKt, tc.tok)
				assert.InDelta(t, *tc.wantGstKt, *w.GustKt, 0.01, tc.tok)
			} else {
				assert.Nil(t, w.GustKt, tc.tok)
			}
		}
	})

	t.Run("unknown steady wind speed with optional known gust", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			tok       string
			wantDir   *int
			wantVar   bool
			wantGstKt *float64
		}{
			{tok: "240//KT", wantDir: intPtr(240)},
			{tok: "240//G48KT", wantDir: intPtr(240), wantGstKt: floatPtr(48.0)},
			{tok: "VRB//KT", wantVar: true},
			{tok: "VRB//G48KT", wantVar: true, wantGstKt: floatPtr(48.0)},
			{tok: "/////G48KT", wantVar: true, wantGstKt: floatPtr(48.0)},
		}
		for _, tc := range cases {
			m, err := weather.ParseMetar("METAR LZZ1 161200Z AUTO "+tc.tok+" 9999 FEW040 08/05 Q1015", anchor)
			require.NoError(t, err)
			assert.Contains(t, m.UnrecognizedTokens, "partial_unknown:"+tc.tok, tc.tok)
			w := m.Elements.Wind
			require.NotNil(t, w, tc.tok)
			assert.True(t, w.SpeedUnknown, tc.tok)
			assert.Nil(t, w.SpeedKt, tc.tok)
			assert.Equal(t, tc.wantVar, w.IsVariable, tc.tok)
			if tc.wantDir != nil {
				require.NotNil(t, w.DirectionDeg, tc.tok)
				assert.Equal(t, *tc.wantDir, *w.DirectionDeg, tc.tok)
			} else {
				assert.Nil(t, w.DirectionDeg, tc.tok)
			}
			if tc.wantGstKt != nil {
				require.NotNil(t, w.GustKt, tc.tok)
				assert.InDelta(t, *tc.wantGstKt, *w.GustKt, 1e-9, tc.tok)
			} else {
				assert.Nil(t, w.GustKt, tc.tok)
			}
		}
	})
}

func TestParse_OutOfOrderAndConflictingVarWind(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)

	t.Run("variable wind before wind flags out_of_order and attaches range", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZA1 260900Z 300V320 13012KT 9999 FEW045 04/M02 Q1022", anchor)
		require.NoError(t, err)
		assert.Contains(t, m.UnrecognizedTokens, "out_of_order:300V320")
		require.NotNil(t, m.Elements.Wind)
		require.NotNil(t, m.Elements.Wind.DirectionDeg)
		assert.Equal(t, 130, *m.Elements.Wind.DirectionDeg)
		assert.Equal(t, [][2]int{{300, 320}}, m.Elements.Wind.AllVarRanges())
	})

	t.Run("variable wind without any wind token is flagged out_of_order", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZA1 260900Z 300V320 9999 FEW045 04/M02 Q1022", anchor)
		require.NoError(t, err)
		assert.Contains(t, m.UnrecognizedTokens, "out_of_order:300V320")
	})

	t.Run("variable wind applies to all conflicting winds in group", func(t *testing.T) {
		t.Parallel()
		m, err := weather.ParseMetar("METAR LZA1 260900Z 31006KT 040V220 31022KT 9999 FEW045 04/M02 Q1022", anchor)
		require.NoError(t, err)
		assert.Contains(t, m.UnrecognizedTokens, "conflict:31022KT")
		require.NotNil(t, m.Elements.Wind)
		assert.Equal(t, [][2]int{{40, 220}}, m.Elements.Wind.AllVarRanges())
		readings := m.Elements.AllWinds()
		require.Len(t, readings, 2)
		for i, rd := range readings {
			assert.Equal(t, [][2]int{{40, 220}}, rd.AllVarRanges(), "reading %d missing var range", i)
		}
	})
}

func TestParse_TwoVarWindsBeforeWindAndConflictingReattach(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)

	t.Run("two variable wind arcs before wind preserve both ranges and flag out_of_order", func(t *testing.T) {
		t.Parallel()
		assertTwoVarWindsBeforeWind(t, anchor, "300V320 040V220 13012KT", 300, 320, [][2]int{{40, 220}},
			[][2]int{{300, 320}, {40, 220}}, []string{"out_of_order:300V320", "out_of_order:040V220"})
		assertTwoVarWindsBeforeWind(t, anchor, "040V220 300V320 13012KT", 40, 220, [][2]int{{300, 320}},
			[][2]int{{40, 220}, {300, 320}}, []string{"out_of_order:040V220", "out_of_order:300V320"})
	})

	t.Run("variable wind after conflicting winds re-attaches to every conflicting reading", func(t *testing.T) {
		t.Parallel()
		assertVarWindAfterConflictingWinds(t, anchor, "31006KT 31022KT 040V220",
			[][2]int{{40, 220}}, []string{"conflict:31022KT"})
		assertVarWindAfterConflictingWinds(t, anchor, "31006KT 31022KT 040V220 290V320",
			[][2]int{{40, 220}, {290, 320}}, []string{"conflict:31022KT", "conflict:290V320"})
	})
}

func assertTwoVarWindsBeforeWind(
	t *testing.T,
	anchor time.Time,
	windTokens string,
	wantFrom int,
	wantTo int,
	wantExtra [][2]int,
	wantAll [][2]int,
	wantFlags []string,
) {
	t.Helper()
	m, err := weather.ParseMetar("METAR LZA1 260900Z "+windTokens+" 9999 FEW045 04/M02 Q1022", anchor)
	require.NoError(t, err)
	for _, fl := range wantFlags {
		assert.Contains(t, m.UnrecognizedTokens, fl)
	}
	require.NotNil(t, m.Elements.Wind)
	require.NotNil(t, m.Elements.Wind.VarFromDeg)
	require.NotNil(t, m.Elements.Wind.VarToDeg)
	assert.Equal(t, wantFrom, *m.Elements.Wind.VarFromDeg)
	assert.Equal(t, wantTo, *m.Elements.Wind.VarToDeg)
	assert.Equal(t, wantExtra, m.Elements.Wind.ExtraVarRanges)
	assert.Equal(t, wantAll, m.Elements.Wind.AllVarRanges())

	taf, err := weather.ParseTaf("TAF LZA1 260800Z 2609/2618 "+windTokens+" 9999 FEW045", anchor)
	require.NoError(t, err)
	for _, fl := range wantFlags {
		assert.Contains(t, taf.UnrecognizedTokens, fl)
	}
	require.Len(t, taf.Groups, 1)
	require.NotNil(t, taf.Groups[0].Elements.Wind)
	assert.Equal(t, wantAll, taf.Groups[0].Elements.Wind.AllVarRanges())
}

func assertVarWindAfterConflictingWinds(
	t *testing.T,
	anchor time.Time,
	windTokens string,
	wantAll [][2]int,
	wantFlags []string,
) {
	t.Helper()
	m, err := weather.ParseMetar("METAR LZA1 260900Z "+windTokens+" 9999 FEW045 04/M02 Q1022", anchor)
	require.NoError(t, err)
	for _, fl := range wantFlags {
		assert.Contains(t, m.UnrecognizedTokens, fl)
	}
	require.NotNil(t, m.Elements.Wind)
	assert.Equal(t, wantAll, m.Elements.Wind.AllVarRanges())
	require.Len(t, m.Elements.Wind.ConflictingWinds, 2)
	for i, cw := range m.Elements.Wind.ConflictingWinds {
		assert.Equal(t, wantAll, cw.AllVarRanges(), "conflicting wind %d missing var ranges", i)
	}
}

func TestParse_RejectsNULAndInvalidUTF8(t *testing.T) {
	t.Parallel()

	anchor := time.Date(2026, 12, 26, 9, 15, 0, 0, time.UTC)
	badInputs := []struct {
		name  string
		metar string
		taf   string
	}{
		{
			name:  "embedded NUL byte",
			metar: "METAR LZA1 260900Z 31006KT CAVOK\x00 04/M02 Q1022",
			taf:   "TAF LZA1 260800Z 2609/2618 31006KT\x00 CAVOK",
		},
		{
			name:  "invalid UTF-8 sequence",
			metar: "METAR LZA1 260900Z 31006KT CAVOK \xff\xfe 04/M02 Q1022",
			taf:   "TAF LZA1 260800Z 2609/2618 31006KT \xff\xfe CAVOK",
		},
	}

	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := weather.ParseMetar(tc.metar, anchor)
			require.ErrorIs(t, err, weather.ErrInvalidWeatherText)

			_, err = weather.SelectLatestMetar(tc.metar, anchor)
			require.ErrorIs(t, err, weather.ErrInvalidWeatherText)

			_, err = weather.ParseTaf(tc.taf, anchor)
			require.ErrorIs(t, err, weather.ErrInvalidWeatherText)
		})
	}
}

func intPtr(v int) *int {
	return &v
}

func floatPtr(v float64) *float64 {
	return &v
}

func TestSelectLatestMetar_FutureIssueTime(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 9, 0, 0, 0, time.UTC)
	const older = "METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022"

	t.Run("older report wins over a future one", func(t *testing.T) {
		t.Parallel()
		m, err := weather.SelectLatestMetar(older+"\nMETAR LZA1 260911Z 31006KT CAVOK 04/M02 Q1022", now)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, time.December, 26, 8, 50, 0, 0, time.UTC), m.IssuedAtUTC)
		assert.Len(t, m.SkippedFutureLines, 1)
	})

	t.Run("10 min ahead is allowed", func(t *testing.T) {
		t.Parallel()
		m, err := weather.SelectLatestMetar(older+"\nMETAR LZA1 260910Z 31006KT CAVOK 04/M02 Q1022", now)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, time.December, 26, 9, 10, 0, 0, time.UTC), m.IssuedAtUTC)
		assert.Empty(t, m.SkippedFutureLines)
	})

	t.Run("only future reports", func(t *testing.T) {
		t.Parallel()
		_, err := weather.SelectLatestMetar("METAR LZA1 270850Z 31006KT CAVOK 04/M02 Q1022", now)
		require.ErrorIs(t, err, weather.ErrNoValidMetar)
		var future *weather.FutureIssueError
		require.ErrorAs(t, err, &future)
		assert.Len(t, future.Lines, 1)
	})

	t.Run("invalid text beside a future report", func(t *testing.T) {
		t.Parallel()
		_, err := weather.SelectLatestMetar("METAR LZA1 270850Z 31006KT CAVOK 04/M02 Q1022\nMETAR \x00", now)
		require.ErrorIs(t, err, weather.ErrInvalidWeatherText)
		var future *weather.FutureIssueError
		assert.NotErrorAs(t, err, &future)
	})
}
