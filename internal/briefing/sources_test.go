package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/sources"
)

func TestSnapshotSources(t *testing.T) {
	t.Parallel()

	early := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	text := "LZZ1 281000Z 27005KT CAVOK 05/01 Q1018"
	report := func(source string, fetched time.Time) briefing.SnapshotInput {
		return briefing.SnapshotInput{Source: source, FetchedAt: fetched, Payload: &text}
	}
	// a station without a report keeps its code, but no payload
	station := "LZZ1"
	empty := briefing.SnapshotInput{Source: "metar", StationICAO: &station, FetchedAt: early}

	edition, name, url := "261225-dev", "Test eAIP", "https://eaip.example.test/"
	attributed := []briefing.SnapshotReference{
		{Kind: briefing.ReferenceKindReference, Edition: &edition, AttributionName: &name, AttributionURL: &url},
	}
	plain := []briefing.SnapshotReference{{Kind: briefing.ReferenceKindReference, Edition: &edition}}

	weather := func(fetched time.Time, products ...string) briefing.DataSource {
		return briefing.DataSource{
			Kind: sources.KindWeather, Name: sources.NOAAName, URL: new(sources.NOAAPage),
			Products: products, FetchedAt: &fetched,
		}
	}
	aerodromes := briefing.DataSource{
		Kind: sources.KindAerodromes, Name: name, URL: &url, Products: []string{}, Edition: &edition,
	}
	operator := briefing.DataSource{
		Kind: sources.KindAerodromes, Name: sources.OperatorReferenceName, Products: []string{}, Edition: &edition,
	}

	for label, tc := range map[string]struct {
		inputs []briefing.SnapshotInput
		refs   []briefing.SnapshotReference
		route  []briefing.AerodromeRating
		want   []briefing.DataSource
	}{
		"metar and taf, oldest fetch": {
			inputs: []briefing.SnapshotInput{report("taf", late), report("metar", early), report("metar", late)},
			refs:   attributed,
			want:   []briefing.DataSource{weather(early, "metar", "taf"), aerodromes},
		},
		"metar only": {
			inputs: []briefing.SnapshotInput{report("metar", late), empty},
			want:   []briefing.DataSource{weather(late, "metar")},
		},
		"no report": {
			inputs: []briefing.SnapshotInput{empty},
			refs:   plain,
			want:   []briefing.DataSource{operator},
		},
		"route": {
			refs:  attributed,
			route: []briefing.AerodromeRating{{}, {ReferenceData: true}},
			want:  []briefing.DataSource{aerodromes},
		},
		"route outside the reference data": {
			refs:  attributed,
			route: []briefing.AerodromeRating{{}, {}},
			want:  []briefing.DataSource{},
		},
		"nothing": {want: []briefing.DataSource{}},
	} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, briefing.SnapshotSourcesForTest(tc.inputs, tc.refs, tc.route))
		})
	}
}
