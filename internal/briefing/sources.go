package briefing

import (
	"slices"
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/sources"
)

// snapshotSources names what a snapshot used. It is computed when the snapshot is read, so that it covers earlier
// snapshots and follows a corrected attribution.
func snapshotSources(inputs []SnapshotInput, refs []SnapshotReference, aerodromes []AerodromeRating) []DataSource {
	out := []DataSource{}

	var products []string
	var oldest time.Time
	for _, input := range inputs {
		// without a report an input still names its station, so only the payload shows that data was used
		if input.Payload == nil {
			continue
		}
		if oldest.IsZero() || input.FetchedAt.Before(oldest) {
			oldest = input.FetchedAt
		}
		products = append(products, input.Source)
	}
	if len(products) > 0 {
		slices.Sort(products)
		page := sources.NOAAPage
		out = append(out, DataSource{
			Kind: sources.KindWeather, Name: sources.NOAAName, URL: &page,
			Products: slices.Compact(products), FetchedAt: &oldest,
		})
	}

	// a route cites the edition also when none of its aerodromes is in it
	if len(aerodromes) > 0 &&
		!slices.ContainsFunc(aerodromes, func(a AerodromeRating) bool { return a.ReferenceData }) {
		return out
	}
	for _, ref := range refs {
		if ref.Kind != ReferenceKindReference {
			continue
		}
		source := DataSource{
			Kind: sources.KindAerodromes, Name: sources.OperatorReferenceName,
			Products: []string{}, Edition: ref.Edition,
		}
		if ref.AttributionName != nil {
			source.Name, source.URL = *ref.AttributionName, ref.AttributionURL
		}
		out = append(out, source)
	}
	return out
}
