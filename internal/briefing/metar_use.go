package briefing

import "github.com/muhlba91/flight-briefing-backend/internal/weather"

// metarUsage is what the METAR of a station may do for an aerodrome.
type metarUsage int

const (
	// metarNote leaves the METAR out of the ratings.
	metarNote metarUsage = iota
	// metarWorsens lets the METAR make a check worse, never green.
	metarWorsens
	// metarRates lets the METAR rate a check like any report.
	metarRates
)

// metarUse is the one place which decides what the METAR of a station may do for an aerodrome.
func metarUse(role string, st weather.SelectedStation, mode metarEvalMode) metarUsage {
	departing := role == RoleQuickCheck || role == RoleDeparture
	switch {
	case mode == metarModeContextOnly:
		return metarNote
	// destination and alternate use own and reference stations only
	case !departing && st.Category == weather.StationCategoryDistantProxy:
		return metarNote
	case mode == metarModeEscalation:
		return metarWorsens
	default:
		return metarRates
	}
}
