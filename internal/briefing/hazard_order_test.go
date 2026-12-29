package briefing_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

func TestSortFindings_ThunderstormAndFreezingPrecipitationComeFirstOfTheirRating(t *testing.T) {
	t.Parallel()

	finding := func(check, rating string) briefing.Finding {
		return briefing.Finding{Kind: briefing.KindCheck, CheckCode: &check, Rating: &rating}
	}
	for name, tc := range map[string]struct {
		in, want []string
	}{
		"both among red": {
			[]string{"ceiling red", "thunderstorm red", "visibility red", "freezing_precip red"},
			[]string{"thunderstorm red", "freezing_precip red", "ceiling red", "visibility red"},
		},
		"not before a worse rating": {
			[]string{"thunderstorm amber", "ceiling red", "ceiling amber", "freezing_precip amber"},
			[]string{"ceiling red", "thunderstorm amber", "freezing_precip amber", "ceiling amber"},
		},
		"others keep their order": {
			[]string{"daylight green", "ceiling green", rules.CheckThunderstorm + " green"},
			[]string{"thunderstorm green", "daylight green", "ceiling green"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var findings []briefing.Finding
			for _, pair := range tc.in {
				check, rating, _ := strings.Cut(pair, " ")
				findings = append(findings, finding(check, rating))
			}

			briefing.SortFindings(findings)

			var got []string
			for _, f := range findings {
				got = append(got, *f.CheckCode+" "+*f.Rating)
			}
			assert.Equal(t, tc.want, got, name)
		})
	}
}
