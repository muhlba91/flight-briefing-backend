package briefing

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

const (
	subjectFlight    = "flight"
	paramNone        = "none"
	paramNotRecorded = "not recorded"
)

// SortFindings sorts findings in place according to display priority:
// red, amber(exceeds_red), purple(judgement, exceeds_red), unknown,
// amber, purple(judgement), purple(incomplete), green, then note.
// Of equal priority, thunderstorm and freezing precipitation come first. The others preserve their original flight and
// check order.
// findings: The slice of findings to sort in place.
func SortFindings(findings []Finding) {
	slices.SortStableFunc(findings, func(a, b Finding) int {
		pa := findingSortPriority(a)
		pb := findingSortPriority(b)
		if pa < pb {
			return -1
		}
		if pa > pb {
			return 1
		}
		return hazardOrder(a) - hazardOrder(b)
	})
}

// hazardOrder puts the checks of hazards to flee before the others of their rating.
func hazardOrder(f Finding) int {
	if f.CheckCode != nil && (*f.CheckCode == rules.CheckThunderstorm || *f.CheckCode == rules.CheckFreezingPrecip) {
		return 0
	}
	return 1
}

// AggregateDirection computes the overall automated direction across check findings.
// Notes (kind = "note" or nil rating) are excluded. Fails closed to purple incomplete when no checks exist.
// findings: The evaluated findings across all aerodromes of the snapshot.
func AggregateDirection(findings []Finding) Direction {
	_, direction := worstCheck(findings)
	return direction
}

// worstCheck returns the worst direction of the checks with its rank, which keeps exceeds_red apart.
func worstCheck(findings []Finding) (int, Direction) {
	bestRank := -1
	var (
		bestRating  string
		bestSubType *string
	)

	for _, f := range findings {
		if f.Kind != KindCheck || f.Rating == nil {
			continue
		}
		rank, rating, sub := directionRank(*f.Rating, f.SubType, f.ExceedsRed)
		if rank > bestRank {
			bestRank = rank
			bestRating = rating
			bestSubType = sub
		}
	}
	if bestRank < 0 {
		sub := SubTypeIncomplete
		return dirRankIncomplete, Direction{
			Rating:  RatingPurple,
			SubType: &sub,
		}
	}
	return bestRank, Direction{
		Rating:  bestRating,
		SubType: bestSubType,
	}
}

// ComputeChangeSinceMark compares a marked briefing snapshot against the latest snapshot
// and returns deterministic human-readable change items for direction, checks, and flight parameters.
// marked: The previously marked briefing snapshot.
// latest: The latest briefing snapshot for the same flight.
func ComputeChangeSinceMark(marked, latest SnapshotDetail) []SnapshotChangeItem {
	changes := make([]SnapshotChangeItem, 0)

	if !directionsEqual(marked.AutoDirection, latest.AutoDirection) {
		changes = append(changes, SnapshotChangeItem{
			Subject: subjectFlight,
			Label:   "Overall direction",
			From:    formatDirectionLabel(marked.AutoDirection),
			To:      formatDirectionLabel(latest.AutoDirection),
		})
	}

	changes = append(changes, diffFindingsSinceMark(marked.Findings, latest.Findings)...)
	changes = append(changes, diffFlightParamsSinceMark(marked.FlightParams, latest.FlightParams)...)
	return changes
}

func findingSortPriority(f Finding) int {
	if f.Kind == KindNote || f.Rating == nil {
		return sortPriorityNote
	}
	switch *f.Rating {
	case RatingRed:
		return sortPriorityRed
	case RatingAmber:
		if f.ExceedsRed {
			return sortPriorityAmberRed
		}
		return sortPriorityAmber
	case RatingPurple:
		if f.SubType != nil && *f.SubType == SubTypeJudgement {
			if f.ExceedsRed {
				return sortPriorityJudgeRed
			}
			return sortPriorityJudge
		}
		return sortPriorityIncomplete
	case RatingUnknown:
		return sortPriorityUnknown
	case RatingGreen:
		return sortPriorityGreen
	default:
		return sortPriorityNote
	}
}

func directionRank(rating string, subType *string, exceedsRed bool) (int, string, *string) {
	switch rating {
	case RatingRed:
		return dirRankRed, RatingRed, nil
	case RatingUnknown:
		return dirRankUnknown, RatingUnknown, nil
	case RatingAmber:
		if exceedsRed {
			return dirRankAmberRed, RatingAmber, nil
		}
		return dirRankAmber, RatingAmber, nil
	case RatingPurple:
		if subType != nil && *subType == SubTypeJudgement {
			s := SubTypeJudgement
			if exceedsRed {
				return dirRankJudgementRed, RatingPurple, &s
			}
			return dirRankJudgement, RatingPurple, &s
		}
		s := SubTypeIncomplete
		return dirRankIncomplete, RatingPurple, &s
	case RatingGreen:
		return dirRankGreen, RatingGreen, nil
	default:
		s := SubTypeIncomplete
		return dirRankIncomplete, RatingPurple, &s
	}
}

func directionsEqual(a, b Direction) bool {
	if a.Rating != b.Rating {
		return false
	}
	if a.SubType == nil && b.SubType == nil {
		return true
	}
	if a.SubType == nil || b.SubType == nil {
		return false
	}
	return *a.SubType == *b.SubType
}

func formatDirectionLabel(d Direction) string {
	base := strings.ToUpper(d.Rating)
	if d.SubType != nil && *d.SubType != "" {
		return fmt.Sprintf("%s (%s)", base, *d.SubType)
	}
	return base
}

func formatFindingLabel(f Finding) string {
	if f.Rating == nil {
		return "NOTE"
	}
	base := strings.ToUpper(*f.Rating)
	if f.SubType != nil && *f.SubType != "" {
		base = fmt.Sprintf("%s (%s)", base, *f.SubType)
	}
	if f.ExceedsRed {
		base += " [exceeds RED]"
	}
	return base
}

type findingKey struct {
	subject   string
	role      string
	checkCode string
}

// keyOfFinding reads a finding older than the roles as the one of a quick check, the only flights there were.
func keyOfFinding(f Finding) findingKey {
	role := RoleQuickCheck
	if f.SubjectRole != nil {
		role = *f.SubjectRole
	}
	return findingKey{subject: f.Subject, role: role, checkCode: *f.CheckCode}
}

func findingChange(f Finding, from, to string) SnapshotChangeItem {
	code := *f.CheckCode
	label := fmt.Sprintf("%s %s", f.Subject, strings.ReplaceAll(code, "_", " "))
	role := keyOfFinding(f).role
	// the two ends of a round trip share their code
	if role != RoleQuickCheck {
		label += " (" + role + ")"
	}
	return SnapshotChangeItem{
		Subject:     f.Subject,
		SubjectRole: &role,
		CheckCode:   &code,
		Label:       label,
		From:        from,
		To:          to,
	}
}

func diffFindingsSinceMark(marked, latest []Finding) []SnapshotChangeItem {
	markedMap := make(map[findingKey]Finding, len(marked))
	for _, f := range marked {
		if f.Kind != KindCheck || f.CheckCode == nil {
			continue
		}
		markedMap[keyOfFinding(f)] = f
	}

	seen := make(map[findingKey]struct{}, len(latest))
	changes := make([]SnapshotChangeItem, 0)
	for _, cur := range latest {
		if cur.Kind != KindCheck || cur.CheckCode == nil {
			continue
		}
		k := keyOfFinding(cur)
		seen[k] = struct{}{}
		prev, ok := markedMap[k]
		if !ok {
			changes = append(changes, findingChange(cur, "not checked", formatFindingLabel(cur)))
			continue
		}
		prevLbl := formatFindingLabel(prev)
		curLbl := formatFindingLabel(cur)
		if prevLbl != curLbl {
			changes = append(changes, findingChange(cur, prevLbl, curLbl))
		}
	}

	for _, prev := range marked {
		if prev.Kind != KindCheck || prev.CheckCode == nil {
			continue
		}
		if _, ok := seen[keyOfFinding(prev)]; ok {
			continue
		}
		changes = append(changes, findingChange(prev, formatFindingLabel(prev), "not checked"))
	}
	return changes
}

func diffFlightParamsSinceMark(marked, latest map[string]any) []SnapshotChangeItem {
	type paramSpec struct {
		key   string
		label string
	}
	specs := []paramSpec{
		{key: fieldETDUTC, label: "ETD"},
		{key: fieldETDBeforeMin, label: "Window before ETD (min)"},
		{key: fieldETDAfterMin, label: "Window after ETD (min)"},
		{key: "registration", label: "Aircraft"},
	}

	changes := make([]SnapshotChangeItem, 0)
	for _, spec := range specs {
		oldVal := stringifyParam(marked[spec.key])
		newVal := stringifyParam(latest[spec.key])
		if oldVal != newVal {
			changes = append(changes, SnapshotChangeItem{
				Subject: subjectFlight,
				Label:   spec.label,
				From:    oldVal,
				To:      newVal,
			})
		}
	}
	// only a route briefing records them
	oldVal, newVal := formatPerfOptions(marked), formatPerfOptions(latest)
	if oldVal != newVal {
		changes = append(changes, SnapshotChangeItem{
			Subject: subjectFlight, Label: "Cruise setting", From: oldVal, To: newVal,
		})
	}
	return changes
}

// formatPerfOptions returns the recorded settings, the default one first, else whether none or nothing is recorded.
func formatPerfOptions(params map[string]any) string {
	v, ok := params[fieldPerfOptions]
	if !ok {
		return paramNotRecorded
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return paramNotRecorded
	}
	settings, err := DecodePerfOptions(raw)
	if err != nil {
		return paramNotRecorded
	}
	if settings == nil {
		return paramNone
	}
	others := slices.DeleteFunc(
		slices.Clone(settings.Options),
		func(key string) bool { return key == settings.Default },
	)
	if len(others) == 0 {
		return settings.Default
	}
	return fmt.Sprintf("%s (also %s)", settings.Default, strings.Join(others, ", "))
}

func stringifyParam(v any) string {
	if v == nil {
		return paramNone
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" {
		return paramNone
	}
	return s
}
