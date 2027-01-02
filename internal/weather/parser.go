package weather

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type elementTracker struct {
	hasWind          bool
	hasVarWind       bool
	varRanges        [][2]int
	hasPrevailingVis bool
	hasAnyVis        bool
	hasWeather       bool
	hasClouds        bool
	hasNonClearCloud bool
	hasCAVOK         bool
}

type metarBodyState struct {
	elements   elementTracker
	tempParsed bool
	qnhParsed  bool
}

// RejoinTafLines joins whitespace-indented continuation lines onto the preceding line with a single space.
// raw: The raw multi-line TAF payload text.
func RejoinTafLines(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		isContinuation := line[0] == ' ' || line[0] == '\t'
		trimmed := strings.TrimSpace(line)
		if isContinuation && len(out) > 0 {
			out[len(out)-1] = out[len(out)-1] + " " + trimmed
		} else {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, "\n")
}

// ParseMetar strictly parses a single raw METAR or SPECI report against anchorUTC.
// raw: The raw METAR or SPECI report string.
// anchorUTC: Reference UTC timestamp used to resolve day/hour rollovers.
func ParseMetar(raw string, anchorUTC time.Time) (*Metar, error) {
	err := validateWeatherText(raw)
	if err != nil {
		return nil, err
	}
	cleaned := cleanRawReport(raw)
	if cleaned == "" {
		return nil, ErrEmptyReport
	}

	allTokens := strings.Fields(cleaned)
	if len(allTokens) == 0 {
		return nil, ErrEmptyReport
	}
	if len(allTokens) > maxInputTokens {
		return nil, fmt.Errorf("%w: token count %d exceeds limit %d", ErrInvalidHeader, len(allTokens), maxInputTokens)
	}

	bodyTokens, rawRemarks := splitRemarks(allTokens)
	metar := &Metar{
		RawText:    cleaned,
		RawRemarks: rawRemarks,
		ReportKind: ReportKindMetar,
	}

	idx, err := parseMetarHeader(bodyTokens, anchorUTC, metar)
	if err != nil {
		return nil, err
	}

	if metar.IsNil || metar.IsCanceled {
		for ; idx < len(bodyTokens); idx++ {
			tok := bodyTokens[idx]
			if tok == modAuto || tok == modCor || tok == modAmd {
				metar.Modifiers = appendUnique(metar.Modifiers, tok)
				continue
			}
			metar.UnrecognizedTokens = append(metar.UnrecognizedTokens, tok)
		}
		return metar, nil
	}

	parseMetarBody(bodyTokens[idx:], metar)
	return metar, nil
}

// ParseTaf strictly parses a single raw TAF report against anchorUTC without skipping RMK tokens.
// raw: The raw TAF report string (may span multiple indented lines).
// anchorUTC: Reference UTC timestamp used to resolve day/hour rollovers.
func ParseTaf(raw string, anchorUTC time.Time) (*Taf, error) {
	err := validateWeatherText(raw)
	if err != nil {
		return nil, err
	}
	rejoined := RejoinTafLines(raw)
	cleaned := cleanRawReport(rejoined)
	if cleaned == "" {
		return nil, ErrEmptyReport
	}

	tokens := strings.Fields(cleaned)
	if len(tokens) == 0 {
		return nil, ErrEmptyReport
	}
	if len(tokens) > maxInputTokens {
		return nil, fmt.Errorf("%w: token count %d exceeds limit %d", ErrInvalidHeader, len(tokens), maxInputTokens)
	}

	taf := &Taf{
		RawText:    cleaned,
		ReportKind: ReportKindTaf,
	}

	idx, err := parseTafHeader(tokens, anchorUTC, taf)
	if err != nil {
		return nil, err
	}

	if taf.IsNil || taf.IsCanceled {
		for ; idx < len(tokens); idx++ {
			taf.UnrecognizedTokens = append(taf.UnrecognizedTokens, tokens[idx])
		}
		return taf, nil
	}

	parseTafGroups(tokens[idx:], taf)
	return taf, nil
}

// SelectLatestMetar parses a multi-line METAR response (for example hours=3) and returns the latest report.
// Timestamps are compared across valid, NIL, and CNL reports together so a newer NIL/CNL report is never
// silently dropped in favor of an older observation. Any non-empty unparseable lines are recorded on the
// returned Metar in SkippedUnparseableLines, lines issued more than MaxIssueLead after anchorUTC in
// SkippedFutureLines, and differing reports with the same issue time, of which none replaces the other, in SameTime.
// rawLines: Newline-delimited raw METAR/SPECI reports for a single station.
// anchorUTC: Current UTC time, used to resolve day/hour rollovers and to skip future reports.
func SelectLatestMetar(rawLines string, anchorUTC time.Time) (*Metar, error) {
	if err := validateWeatherText(rawLines); err != nil {
		return nil, err
	}
	normalized := strings.ReplaceAll(rawLines, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var (
		current     []*Metar
		unparseable []string
		future      []string
		lastErr     error
	)

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parsed, err := ParseMetar(trimmed, anchorUTC)
		if err != nil {
			lastErr = err
			unparseable = append(unparseable, trimmed)
			continue
		}
		if parsed.IssuedAtUTC.After(anchorUTC.Add(MaxIssueLead)) {
			future = append(future, trimmed)
			continue
		}
		current = append(current, parsed)
	}

	if best, sameTime := latestReport(current); best != nil {
		best.SameTime = sameTime
		if len(unparseable) > 0 {
			best.SkippedUnparseableLines = unparseable
		}
		best.SkippedFutureLines = future
		return best, nil
	}
	if len(future) > 0 {
		return nil, fmt.Errorf("%w: %w", ErrNoValidMetar, &FutureIssueError{Lines: future, Unreadable: unparseable})
	}
	if lastErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoValidMetar, &UnreadableReportError{Reports: unparseable, err: lastErr})
	}
	return nil, ErrNoValidMetar
}

// SelectLatestTaf parses a response of one or more TAFs report by report and returns the latest one, in the order
// of SelectLatestMetar. A report issued more than MaxIssueLead after anchorUTC is returned only when there is no
// readable one which is current or has no issue time. The reports which are skipped are recorded on the returned Taf.
// raw: The TAF reports of a single station, each of which may span several lines.
// anchorUTC: Current UTC time, used to resolve day/hour rollovers and to skip future reports.
func SelectLatestTaf(raw string, anchorUTC time.Time) (*Taf, error) {
	if err := validateWeatherText(raw); err != nil {
		return nil, err
	}

	var (
		dated, future, undated []*Taf
		unparseable            []string
		lastErr                error
	)
	for _, report := range splitTafReports(raw) {
		parsed, err := ParseTaf(report, anchorUTC)
		switch {
		case err != nil:
			lastErr = err
			unparseable = append(unparseable, report)
		case parsed.IssuedAtUTC.IsZero():
			undated = append(undated, parsed)
		case parsed.IssuedAtUTC.After(anchorUTC.Add(MaxIssueLead)):
			future = append(future, parsed)
		default:
			dated = append(dated, parsed)
		}
	}

	best, sameTime := latestReport(dated)
	if best == nil {
		best, sameTime = latestReport(undated)
	}
	if best == nil {
		best, sameTime = latestReport(future)
	}
	if best == nil {
		if lastErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrNoValidTaf, &UnreadableReportError{Reports: unparseable, err: lastErr})
		}
		return nil, ErrNoValidTaf
	}
	best.SkippedUnparseableLines = unparseable
	rated := append([]*Taf{best}, sameTime...)
	best.SkippedFutureLines = unratedTexts(future, rated)
	best.SkippedUndatedLines = unratedTexts(undated, rated)
	best.SameTime = sameTime
	return best, nil
}

// splitTafReports cuts a payload before each line which starts a report, and after each line which ends in "=".
func splitTafReports(raw string) []string {
	var reports []string
	ended := true
	for line := range strings.SplitSeq(raw, "\n") {
		// indentation says nothing: a report may be indented as well as a continuation line
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if ended || fields[0] == ReportKindTaf || isHeaderModifier(fields[0]) || headerStation(line) != "" {
			reports = append(reports, line)
		} else {
			reports[len(reports)-1] += " " + line
		}
		ended = strings.HasSuffix(line, "=")
	}
	return reports
}

// weatherReport is a METAR or TAF as one of several of a station.
type weatherReport interface {
	comparable
	version() reportVersion
	text() string
	// validUntil is the end of a forecast, and zero for an observation
	validUntil() time.Time
}

// latestReport returns the report which no other one replaces, or nil, and those which it does not replace and
// which differ from it and from each other. Of several such, it takes the one which is valid the longest, so that
// the order of the payload does not decide whether the station has a current forecast.
func latestReport[R weatherReport](reports []R) (R, []R) {
	var best, none R
	for _, r := range reports {
		if best == none || r.version().supersedes(best.version()) ||
			(!best.version().supersedes(r.version()) && r.validUntil().After(best.validUntil())) {
			best = r
		}
	}
	if best == none {
		return none, nil
	}

	var others []R
	seen := map[string]bool{reportContent(best.text()): true}
	for _, r := range reports {
		content := reportContent(r.text())
		if !seen[content] && !best.version().supersedes(r.version()) {
			seen[content] = true
			others = append(others, r)
		}
	}
	return best, others
}

// reportContent is the text of a report without what may differ between copies of it: white space, a trailing "=",
// which is cut off already, and the leading report kind.
func reportContent(text string) string {
	fields := strings.Fields(text)
	for len(fields) > 0 && isReportKind(fields[0]) {
		fields = fields[1:]
	}
	return strings.Join(fields, " ")
}

// unratedTexts returns the texts of the reports which are neither rated nor a copy of a rated one, copies once.
func unratedTexts(tafs, rated []*Taf) []string {
	seen := make(map[string]bool, len(rated)+len(tafs))
	for _, taf := range rated {
		seen[reportContent(taf.RawText)] = true
	}
	var texts []string
	for _, taf := range tafs {
		if content := reportContent(taf.RawText); !seen[content] {
			seen[content] = true
			texts = append(texts, taf.RawText)
		}
	}
	return texts
}

// reportVersion is what decides which of two reports of a station replaces the other.
type reportVersion struct {
	issuedAt   time.Time
	isCanceled bool
	isNil      bool
	modifiers  []string
}

func (t *Taf) version() reportVersion {
	return reportVersion{t.IssuedAtUTC, t.IsCanceled, t.IsNil, t.Modifiers}
}

func (t *Taf) text() string { return t.RawText }

func (t *Taf) validUntil() time.Time { return t.ValidToUTC }

func (m *Metar) version() reportVersion {
	return reportVersion{m.IssuedAtUTC, m.IsCanceled, m.IsNil, m.Modifiers}
}

func (m *Metar) text() string { return m.RawText }

func (m *Metar) validUntil() time.Time { return time.Time{} }

func (v reportVersion) supersedes(current reportVersion) bool {
	// without issue times nothing shows which report is newer, so only a forecast replaces one without any
	if v.issuedAt.IsZero() && current.issuedAt.IsZero() {
		return v.hasForecast() && !current.hasForecast()
	}
	if v.issuedAt.After(current.issuedAt) {
		return true
	}
	if !v.issuedAt.Equal(current.issuedAt) {
		return false
	}
	if v.isCanceled != current.isCanceled {
		return v.isCanceled
	}
	if v.isNil != current.isNil {
		return !v.isNil
	}
	return isAmendedOrCorrected(v.modifiers) && !isAmendedOrCorrected(current.modifiers)
}

func (v reportVersion) hasForecast() bool { return !v.isNil && !v.isCanceled }

func isAmendedOrCorrected(mods []string) bool {
	for _, m := range mods {
		if m == modCor || m == modAmd {
			return true
		}
	}
	return false
}

func validateWeatherText(raw string) error {
	if strings.IndexByte(raw, 0) >= 0 {
		return fmt.Errorf("%w: contains NUL byte", ErrInvalidWeatherText)
	}
	if !utf8.ValidString(raw) {
		return fmt.Errorf("%w: invalid UTF-8", ErrInvalidWeatherText)
	}
	return nil
}

func cleanRawReport(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimRight(trimmed, "= \t\r\n")
	return strings.TrimSpace(trimmed)
}

func splitRemarks(tokens []string) ([]string, string) {
	for i, tok := range tokens {
		if tok == "RMK" {
			return tokens[:i], strings.Join(tokens[i:], " ")
		}
	}
	return tokens, ""
}

func isReportKind(token string) bool {
	return token == ReportKindMetar || token == ReportKindSpeci || token == ReportKindTaf
}

// isHeaderModifier reports whether a token before the station modifies the report, so that AUTO, which has the
// shape of a station, is never read as one. The standard puts it after the station, but not every report does.
func isHeaderModifier(token string) bool {
	return token == modAuto || token == modCor || token == modAmd
}

func parseMetarHeader(tokens []string, anchorUTC time.Time, m *Metar) (int, error) {
	idx := 0
	if idx < len(tokens) && (tokens[idx] == ReportKindMetar || tokens[idx] == ReportKindSpeci) {
		m.ReportKind = tokens[idx]
		idx++
	}
	for idx < len(tokens) && isHeaderModifier(tokens[idx]) {
		m.Modifiers = appendUnique(m.Modifiers, tokens[idx])
		idx++
	}
	if idx >= len(tokens) || !isICAO(tokens[idx]) {
		return 0, fmt.Errorf("%w: missing station ICAO", ErrInvalidHeader)
	}
	m.StationICAO = tokens[idx]
	idx++

	if idx >= len(tokens) {
		return 0, fmt.Errorf("%w: missing observation timestamp", ErrInvalidTimestamp)
	}
	ts, ok := parseTimestampZ(tokens[idx], anchorUTC)
	if !ok {
		return 0, fmt.Errorf("%w: invalid observation timestamp %q", ErrInvalidTimestamp, tokens[idx])
	}
	m.IssuedAtUTC = ts
	idx++

	for idx < len(tokens) {
		switch tokens[idx] {
		case modAuto, modCor, modAmd:
			m.Modifiers = appendUnique(m.Modifiers, tokens[idx])
			idx++
		case tokNil:
			m.IsNil = true
			idx++
		case tokCnl:
			m.IsCanceled = true
			idx++
		default:
			return idx, nil
		}
	}
	return idx, nil
}

func parseMetarBody(tokens []string, m *Metar) {
	var (
		currentTrend *MetarTrend
		trendTracker elementTracker
		bodyState    metarBodyState
	)

	for i := 0; i < len(tokens); {
		tok := tokens[i]
		nextTok := nextToken(tokens, i)

		if tok == tokNosig {
			if currentTrend != nil {
				finalizeMetarTrend(m, currentTrend, trendTracker)
				currentTrend = nil
			}
			m.Trends = append(m.Trends, MetarTrend{Kind: tokNosig})
			i++
			continue
		}
		if tok == GroupKindBECMG || tok == GroupKindTEMPO {
			if currentTrend != nil {
				finalizeMetarTrend(m, currentTrend, trendTracker)
			}
			m.Trends = append(m.Trends, MetarTrend{Kind: tok})
			currentTrend = &m.Trends[len(m.Trends)-1]
			trendTracker = elementTracker{}
			i++
			continue
		}

		if currentTrend != nil {
			consumed := consumeTrendToken(tok, nextTok, currentTrend, &trendTracker, &m.UnrecognizedTokens)
			i += consumed
			continue
		}

		consumed, ok := consumeMetarToken(tokens, i, m, &bodyState)
		if ok {
			i += consumed
			continue
		}
		m.UnrecognizedTokens = append(m.UnrecognizedTokens, tok)
		i++
	}

	if currentTrend != nil {
		finalizeMetarTrend(m, currentTrend, trendTracker)
	}
}

func finalizeMetarTrend(m *Metar, trend *MetarTrend, tracker elementTracker) {
	trend.HasWind = tracker.hasWind || tracker.hasVarWind
	trend.HasVisibility = tracker.hasAnyVis || trend.Elements.CAVOK
	trend.HasWeather = tracker.hasWeather || trend.Elements.CAVOK
	trend.HasClouds = tracker.hasClouds || trend.Elements.CAVOK

	if !trend.HasWind && !trend.HasVisibility && !trend.HasWeather && !trend.HasClouds {
		m.UnrecognizedTokens = append(m.UnrecognizedTokens, malformedTrendPrefix+trend.Kind)
	}

	startUTC, endUTC, hasTL, valid := ResolveMetarTrendWindow(m.IssuedAtUTC, trend.TimeTokens)
	trend.ValidFromUTC = startUTC
	trend.ValidToUTC = endUTC
	trend.HasExplicitTL = hasTL
	if !valid {
		m.UnrecognizedTokens = append(
			m.UnrecognizedTokens,
			malformedTrendPrefix+trend.Kind+" "+strings.Join(trend.TimeTokens, " "),
		)
	}
}

func consumeTrendToken(
	tok string,
	nextTok string,
	trend *MetarTrend,
	tracker *elementTracker,
	unrecognized *[]string,
) int {
	if isTrendTimeToken(tok) {
		trend.TimeTokens = append(trend.TimeTokens, tok)
		return 1
	}
	if consumed, ok := consumeWeatherElement(tok, nextTok, &trend.Elements, tracker, unrecognized, true); ok {
		return consumed
	}
	*unrecognized = append(*unrecognized, tok)
	return 1
}

func consumeMetarToken(tokens []string, idx int, m *Metar, st *metarBodyState) (int, bool) {
	tok := tokens[idx]
	nextTok := nextToken(tokens, idx)

	if tok == tokFiveSl && st.elements.hasWind && !st.tempParsed {
		st.tempParsed = true
		return 1, true
	}
	if consumed, ok := consumeWeatherElement(
		tok, nextTok, &m.Elements, &st.elements, &m.UnrecognizedTokens, !st.elements.hasWind,
	); ok {
		return consumed, true
	}
	if rvr, ok := parseRVRToken(tok); ok {
		m.RVR = append(m.RVR, rvr)
		return 1, true
	}
	if isRunwayStateToken(tok) {
		m.RunwayStates = append(m.RunwayStates, tok)
		return 1, true
	}
	if tVal, dVal, ok := parseTempDewToken(tok); ok {
		applyMetarTempDew(m, tok, tVal, dVal, &st.tempParsed)
		return 1, true
	}
	if hpa, unit, ok := parseAltimeterToken(tok); ok {
		applyMetarAltimeter(m, tok, hpa, unit, &st.qnhParsed)
		return 1, true
	}
	if isRecentWeatherToken(tok) {
		m.RecentWeather = append(m.RecentWeather, tok)
		return 1, true
	}
	if ws, consumed, ok := parseMetarWindShear(tokens, idx); ok {
		m.Elements.WindShear = append(m.Elements.WindShear, ws)
		return consumed, true
	}
	return 0, false
}

func applyMetarTempDew(m *Metar, tok string, tVal, dVal *float64, parsed *bool) {
	if !*parsed {
		*parsed = true
		m.TempC = tVal
		m.DewpointC = dVal
		if tVal != nil && dVal != nil {
			spread := *tVal - *dVal
			m.SpreadC = &spread
		}
		return
	}

	m.UnrecognizedTokens = append(m.UnrecognizedTokens, conflictPrefix+tok)
	if tVal == nil || dVal == nil {
		return
	}
	newSpread := *tVal - *dVal
	if m.SpreadC == nil || newSpread < *m.SpreadC {
		m.TempC = tVal
		m.DewpointC = dVal
		m.SpreadC = &newSpread
	}
}

func applyMetarAltimeter(m *Metar, tok string, hpa *float64, unit string, parsed *bool) {
	if !*parsed {
		*parsed = true
		m.QNHHPa = hpa
		m.RawAltimeterUnit = unit
		return
	}

	m.UnrecognizedTokens = append(m.UnrecognizedTokens, conflictPrefix+tok)
	if hpa == nil {
		m.QNHHPa = nil
		return
	}
	if m.QNHHPa != nil && *hpa < *m.QNHHPa {
		m.QNHHPa = hpa
		m.RawAltimeterUnit = unit
	}
}

func consumeWeatherElement(
	tok string,
	nextTok string,
	el *Elements,
	tracker *elementTracker,
	unrecognized *[]string,
	allowSlashWind bool,
) (int, bool) {
	if tok == tokCavok {
		applyCAVOKElement(el, tracker, unrecognized)
		return 1, true
	}
	if tok != tokFiveSl || allowSlashWind {
		if w, ok := parseWindToken(tok); ok {
			applyWindElement(el, w, tok, tracker, unrecognized)
			return 1, true
		}
	}
	if from, to, ok := parseVarWindToken(tok); ok {
		applyVarWindElement(el, from, to, tok, tracker, unrecognized)
		return 1, true
	}
	if pv, ok := parseVisibilityToken(tok, nextTok); ok {
		applyVisibilityElement(el, pv, tok, tracker, unrecognized)
		return pv.consumed, true
	}
	if layer, ceilUnk, ok := parseCloudToken(tok); ok {
		applyCloudElement(el, layer, ceilUnk, tok, tracker, unrecognized)
		return 1, true
	}
	if wp, ok := parseWeatherPhenomenon(tok); ok {
		applyWeatherElement(el, wp, tok, tracker, unrecognized)
		return 1, true
	}
	return 0, false
}

func applyCAVOKElement(el *Elements, tracker *elementTracker, unrecognized *[]string) {
	if tracker.hasCAVOK || tracker.hasAnyVis || tracker.hasWeather || tracker.hasClouds {
		*unrecognized = append(*unrecognized, conflictPrefix+tokCavok)
		clearContradictedCAVOK(el, tracker)
		tracker.hasCAVOK = true
		return
	}
	applyCAVOK(el)
	tracker.hasCAVOK = true
}

func clearContradictedCAVOK(el *Elements, tracker *elementTracker) {
	if !el.CAVOK {
		return
	}
	el.CAVOK = false
	if !tracker.hasAnyVis {
		el.VisibilityM = nil
		el.Is10KmPlus = false
	}
}

func applyVarWindElement(
	el *Elements,
	from int,
	to int,
	tok string,
	tracker *elementTracker,
	unrecognized *[]string,
) {
	if !tracker.hasWind {
		*unrecognized = append(*unrecognized, outOfOrderPrefix+tok)
	} else if tracker.hasVarWind {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
	}
	tracker.hasVarWind = true
	tracker.varRanges = append(tracker.varRanges, [2]int{from, to})

	if el.Wind == nil {
		el.Wind = &Wind{}
	}
	attachVarRange(el.Wind, from, to)
	for i := range el.Wind.ConflictingWinds {
		attachVarRange(&el.Wind.ConflictingWinds[i], from, to)
	}
}

func attachVarRange(w *Wind, from, to int) {
	if w.VarFromDeg == nil || w.VarToDeg == nil {
		f := from
		t := to
		w.VarFromDeg = &f
		w.VarToDeg = &t
		return
	}
	if *w.VarFromDeg == from && *w.VarToDeg == to {
		return
	}
	for _, existing := range w.ExtraVarRanges {
		if existing[0] == from && existing[1] == to {
			return
		}
	}
	w.ExtraVarRanges = append(w.ExtraVarRanges, [2]int{from, to})
}

func isPartialUnknownWind(w *Wind) bool {
	if w == nil {
		return false
	}
	if w.DirectionUnknown && w.SpeedUnknown && w.GustKt == nil {
		return false
	}
	return w.DirectionUnknown || w.SpeedUnknown
}

func isPartialUnknownCloud(layer CloudLayer) bool {
	return layer.Cover == tokThreeSl && layer.BaseFtAGL != nil
}

func applyWindElement(el *Elements, w *Wind, tok string, tracker *elementTracker, unrecognized *[]string) {
	if isPartialUnknownWind(w) {
		*unrecognized = append(*unrecognized, partialUnknownPrefix+tok)
	}
	for _, rng := range tracker.varRanges {
		attachVarRange(w, rng[0], rng[1])
	}
	if !tracker.hasWind || el.Wind == nil {
		el.Wind = w
		tracker.hasWind = true
		return
	}
	*unrecognized = append(*unrecognized, conflictPrefix+tok)
	readings := el.Wind.AllReadings()
	readings = append(readings, *cloneWindSingle(w))
	merged := mergeConflictingWind(el.Wind, w)
	merged.ConflictingWinds = readings
	el.Wind = merged
}

func mergeConflictingWind(a, b *Wind) *Wind {
	merged := &Wind{
		IsCalm:           a.IsCalm && b.IsCalm,
		DirectionUnknown: a.DirectionUnknown || b.DirectionUnknown,
		SpeedUnknown:     a.SpeedUnknown || b.SpeedUnknown,
		RawUnit:          WindUnitKT,
	}

	merged.SpeedKt = maxFloatPtr(a.SpeedKt, b.SpeedKt)
	merged.GustKt = maxFloatPtr(a.GustKt, b.GustKt)
	merged.RawSpeed = cloneFloatPtr(merged.SpeedKt)
	merged.RawGust = cloneFloatPtr(merged.GustKt)

	applyMergedWindDirection(merged, a, b)
	mergeWindVarRanges(merged, a, b)
	return merged
}

func mergeWindVarRanges(dst, a, b *Wind) {
	for _, rng := range a.AllVarRanges() {
		attachVarRange(dst, rng[0], rng[1])
	}
	for _, rng := range b.AllVarRanges() {
		attachVarRange(dst, rng[0], rng[1])
	}
}

func applyMergedWindDirection(merged, a, b *Wind) {
	if merged.IsCalm {
		return
	}
	if a.IsCalm && !b.IsCalm {
		copyWindDirection(merged, b)
		return
	}
	if b.IsCalm && !a.IsCalm {
		copyWindDirection(merged, a)
		return
	}
	if a.IsVariable || b.IsVariable || a.DirectionDeg == nil || b.DirectionDeg == nil {
		merged.IsVariable = true
		return
	}
	if *a.DirectionDeg != *b.DirectionDeg {
		merged.IsVariable = true
		return
	}
	copyWindDirection(merged, a)
}

func copyWindDirection(dst, src *Wind) {
	dst.IsVariable = src.IsVariable
	dst.DirectionDeg = cloneIntPtr(src.DirectionDeg)
}

func maxFloatPtr(a, b *float64) *float64 {
	if a == nil {
		return cloneFloatPtr(b)
	}
	if b == nil {
		return cloneFloatPtr(a)
	}
	v := max(*a, *b)
	return &v
}

func applyVisibilityElement(
	el *Elements,
	pv parsedVisibility,
	tok string,
	tracker *elementTracker,
	unrecognized *[]string,
) {
	if tracker.hasCAVOK {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
		clearContradictedCAVOK(el, tracker)
	} else if !pv.isDirectional && tracker.hasPrevailingVis {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
	}

	applyVisibility(el, pv.meters, pv.is10KmPlus, pv.isUnknown)
	if pv.isUnknown {
		el.UnreadableVisibility = tok
	}
	tracker.hasAnyVis = true
	if !pv.isDirectional {
		tracker.hasPrevailingVis = true
	}
}

func applyCloudElement(
	el *Elements,
	layer CloudLayer,
	ceilUnk bool,
	tok string,
	tracker *elementTracker,
	unrecognized *[]string,
) {
	if isPartialUnknownCloud(layer) {
		*unrecognized = append(*unrecognized, partialUnknownPrefix+tok)
	}
	if tracker.hasCAVOK {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
		clearContradictedCAVOK(el, tracker)
	}

	isClear := isClearSkyCover(layer.Cover)
	if isClear && tracker.hasNonClearCloud {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
		tracker.hasClouds = true
		return
	}
	if !isClear && el.ClearClouds {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
		el.ClearClouds = false
	}

	applyCloudLayer(el, layer, ceilUnk)
	if ceilUnk {
		el.UnreadableCeiling = tok
	}
	tracker.hasClouds = true
	if !isClear {
		tracker.hasNonClearCloud = true
	}
}

func applyWeatherElement(
	el *Elements,
	wp Phenomenon,
	tok string,
	tracker *elementTracker,
	unrecognized *[]string,
) {
	if tracker.hasCAVOK {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
		clearContradictedCAVOK(el, tracker)
	}

	if wp.Raw == tokNsw && (len(el.Weather) > 0 || el.WeatherUnknown) {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
		tracker.hasWeather = true
		return
	}
	if wp.Raw != tokNsw && el.NSW {
		*unrecognized = append(*unrecognized, conflictPrefix+tok)
		el.NSW = false
	}

	applyWeatherPhenomenon(el, wp)
	tracker.hasWeather = true
}

func isClearSkyCover(cover string) bool {
	return cover == "SKC" || cover == "CLR" || cover == "NSC" || cover == "NCD"
}

func applyCAVOK(el *Elements) {
	vis := visTenKmMeters
	el.CAVOK = true
	el.VisibilityM = &vis
	el.Is10KmPlus = true
	el.VisibilityUnknown, el.UnreadableVisibility = false, ""
	el.WeatherUnknown = false
	el.Weather = nil
	el.HasTS = false
	el.HasVCTS = false
	el.HasFreezingPrecip = false
	el.HasFG = false
	el.HasBR = false
	el.Clouds = nil
	el.VerticalVisibilityFt = nil
	el.CeilingFtAGL = nil
	el.CeilingUnknown, el.UnreadableCeiling = false, ""
	el.HasCB = false
	el.HasTCU = false
}

func applyVisibility(el *Elements, meters int, is10k, isUnknown bool) {
	if isUnknown {
		el.VisibilityUnknown = true
		return
	}
	if el.VisibilityM == nil || meters < *el.VisibilityM {
		v := meters
		el.VisibilityM = &v
		el.Is10KmPlus = is10k
		return
	}
	if meters == *el.VisibilityM && !is10k {
		el.Is10KmPlus = false
	}
}

func applyCloudLayer(el *Elements, layer CloudLayer, ceilUnknown bool) {
	if ceilUnknown {
		el.CeilingUnknown = true
	}
	if layer.Cover == "" {
		return
	}
	if isClearSkyCover(layer.Cover) {
		el.ClearClouds = true
	}
	el.Clouds = append(el.Clouds, layer)
	if layer.ConvectiveType == convCB {
		el.HasCB = true
	}
	if layer.ConvectiveType == convTCU {
		el.HasTCU = true
	}
	if layer.Cover == coverVV && layer.BaseFtAGL != nil {
		v := *layer.BaseFtAGL
		el.VerticalVisibilityFt = &v
	}
	if (layer.Cover == coverBKN || layer.Cover == coverOVC || layer.Cover == coverVV) && layer.BaseFtAGL != nil {
		if el.CeilingFtAGL == nil || *layer.BaseFtAGL < *el.CeilingFtAGL {
			v := *layer.BaseFtAGL
			el.CeilingFtAGL = &v
		}
	}
}

func applyWeatherPhenomenon(el *Elements, wp Phenomenon) {
	if wp.Raw == tokNsw {
		el.NSW = true
		return
	}
	if wp.Raw == tokTwoSl {
		el.WeatherUnknown = true
		return
	}
	el.Weather = append(el.Weather, wp)

	if slices.Contains(wp.Descriptors, "TS") {
		if wp.Intensity == "VC" {
			el.HasVCTS = true
		} else {
			el.HasTS = true
		}
	}
	if slices.Contains(wp.Descriptors, "FZ") && hasFreezingPrecipCode(wp.Precipitation) {
		el.HasFreezingPrecip = true
	}
	if slices.Contains(wp.Obscuration, "FG") {
		el.HasFG = true
	}
	if slices.Contains(wp.Obscuration, "BR") {
		el.HasBR = true
	}
}

func hasFreezingPrecipCode(precip []string) bool {
	return slices.Contains(precip, "RA") || slices.Contains(precip, "DZ") || slices.Contains(precip, "UP")
}

func parseTafHeader(tokens []string, anchorUTC time.Time, taf *Taf) (int, error) {
	idx := 0
	// some answers repeat the report kind
	for idx < len(tokens) && tokens[idx] == ReportKindTaf {
		idx++
	}
	for idx < len(tokens) && isHeaderModifier(tokens[idx]) {
		taf.Modifiers = appendUnique(taf.Modifiers, tokens[idx])
		idx++
	}
	if idx >= len(tokens) || !isICAO(tokens[idx]) {
		return 0, fmt.Errorf("%w: missing TAF station ICAO", ErrInvalidHeader)
	}
	taf.StationICAO = tokens[idx]
	idx++

	if idx < len(tokens) {
		if ts, ok := parseTimestampZ(tokens[idx], anchorUTC); ok {
			taf.IssuedAtUTC = ts
			idx++
		}
	}
	if consumeTafNilOrCancel(tokens, idx, taf) {
		return idx + 1, nil
	}

	if idx >= len(tokens) {
		return 0, fmt.Errorf("%w: missing TAF validity period", ErrInvalidValidity)
	}
	d1, h1, d2, h2, ok := parseValidityToken(tokens[idx])
	if !ok {
		return 0, fmt.Errorf("%w: invalid TAF validity token %q", ErrInvalidValidity, tokens[idx])
	}
	anchor := anchorUTC
	if !taf.IssuedAtUTC.IsZero() {
		anchor = taf.IssuedAtUTC
	}
	validFrom, validTo, err := ResolveValidityPeriod(d1, h1, d2, h2, anchor)
	if err != nil {
		return 0, err
	}
	taf.ValidFromUTC = validFrom
	taf.ValidToUTC = validTo
	idx++

	if consumeTafNilOrCancel(tokens, idx, taf) {
		return idx + 1, nil
	}
	return idx, nil
}

func consumeTafNilOrCancel(tokens []string, idx int, taf *Taf) bool {
	if idx >= len(tokens) {
		return false
	}
	switch tokens[idx] {
	case tokNil:
		taf.IsNil = true
		return true
	case tokCnl:
		taf.IsCanceled = true
		return true
	default:
		return false
	}
}

func parseTafGroups(tokens []string, taf *Taf) {
	taf.Groups = append(taf.Groups, TafGroup{
		Kind:         GroupKindBase,
		ValidFromUTC: taf.ValidFromUTC,
		ValidToUTC:   taf.ValidToUTC,
	})
	current := &taf.Groups[0]
	tracker := elementTracker{}
	inCorruptGroup := false

	for i := 0; i < len(tokens); {
		tok := tokens[i]
		if group, consumed, ok := tryStartTafChangeGroup(tokens, i, taf.ValidFromUTC); ok {
			if isChangeGroupOutOfValidity(group, taf.ValidFromUTC, taf.ValidToUTC) {
				group.OutOfValidity = true
				taf.HasOutOfValidityGroup = true
				taf.UnrecognizedTokens = append(taf.UnrecognizedTokens, outOfValidityPrefix+group.RawHeader)
			}
			taf.Groups = append(taf.Groups, group)
			current = &taf.Groups[len(taf.Groups)-1]
			tracker = elementTracker{}
			inCorruptGroup = false
			i += consumed
			continue
		}

		if inCorruptGroup {
			taf.UnrecognizedTokens = append(taf.UnrecognizedTokens, tok)
			i++
			continue
		}

		if looksLikeValiditySpan(tok) {
			taf.HasCorruptGroup = true
			taf.UnrecognizedTokens = append(taf.UnrecognizedTokens, tok)
			inCorruptGroup = true
			i++
			continue
		}

		if consumed, ok := consumeTafGroupToken(tokens, i, taf, current, &tracker); ok {
			i += consumed
			continue
		}

		taf.UnrecognizedTokens = append(taf.UnrecognizedTokens, tok)
		if isMalformedChangeGroupStart(tokens, i) {
			taf.HasCorruptGroup = true
			inCorruptGroup = true
		}
		i++
	}
}

func isChangeGroupOutOfValidity(g TafGroup, validFrom, validTo time.Time) bool {
	if g.Kind == GroupKindFM {
		return g.ValidFromUTC.Before(validFrom) || !g.ValidFromUTC.Before(validTo)
	}
	return g.ValidFromUTC.Before(validFrom) || g.ValidToUTC.After(validTo) || !g.ValidFromUTC.Before(validTo)
}

func isMalformedChangeGroupStart(tokens []string, idx int) bool {
	if hasChangeGroupPrefix(tokens[idx]) {
		return true
	}
	return idx+1 < len(tokens) && looksLikeValiditySpan(tokens[idx+1])
}

func hasChangeGroupPrefix(tok string) bool {
	for _, prefix := range [...]string{GroupKindFM, GroupKindTEMPO, "TEMP", GroupKindBECMG, "BECM", "PROB"} {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

func looksLikeValiditySpan(tok string) bool {
	if len(tok) != validityPairLen {
		return false
	}
	sep := tok[validitySlashIdx]
	if sep != '/' && sep != '-' {
		return false
	}
	return isAllDigits(tok[:validitySlashIdx]) && isAllDigits(tok[validitySlashIdx+1:])
}

func tryStartTafChangeGroup(tokens []string, idx int, anchorUTC time.Time) (TafGroup, int, bool) {
	if g, ok := tryParseTafFMGroup(tokens[idx], anchorUTC); ok {
		return g, 1, true
	}
	if g, consumed, ok := tryParseTafSpanGroup(tokens, idx, anchorUTC); ok {
		return g, consumed, true
	}
	return tryParseTafProbGroup(tokens, idx, anchorUTC)
}

func tryParseTafFMGroup(tok string, anchorUTC time.Time) (TafGroup, bool) {
	if !strings.HasPrefix(tok, GroupKindFM) || len(tok) != fmTokenLen || !isAllDigits(tok[fmDayStart:]) {
		return TafGroup{}, false
	}
	day, okD := parseTwoDigits(tok[fmDayStart:fmDayEnd])
	hour, okH := parseTwoDigits(tok[fmDayEnd:fmHourEnd])
	minute, okM := parseTwoDigits(tok[fmHourEnd:fmMinEnd])
	if !okD || !okH || !okM {
		return TafGroup{}, false
	}
	ts, err := ResolveDayHour(day, hour, minute, anchorUTC)
	if err != nil {
		return TafGroup{}, false
	}
	return TafGroup{Kind: GroupKindFM, RawHeader: tok, ValidFromUTC: ts}, true
}

func tryParseTafSpanGroup(tokens []string, idx int, anchorUTC time.Time) (TafGroup, int, bool) {
	tok := tokens[idx]
	if (tok != GroupKindBECMG && tok != GroupKindTEMPO) || idx+1 >= len(tokens) {
		return TafGroup{}, 0, false
	}
	spanTok := tokens[idx+1]
	vf, vt, ok := resolveSpanToken(spanTok, anchorUTC)
	if !ok {
		return TafGroup{}, 0, false
	}
	return TafGroup{Kind: tok, RawHeader: tok + " " + spanTok, ValidFromUTC: vf, ValidToUTC: vt}, pairPartsCount, true
}

func tryParseTafProbGroup(tokens []string, idx int, anchorUTC time.Time) (TafGroup, int, bool) {
	tok := tokens[idx]
	if tok != GroupKindPROB30 && tok != GroupKindPROB40 {
		return TafGroup{}, 0, false
	}
	if idx+pairPartsCount < len(tokens) && tokens[idx+1] == GroupKindTEMPO {
		return tryParseTafProbTempo(tok, tokens[idx+pairPartsCount], anchorUTC)
	}
	if idx+1 >= len(tokens) {
		return TafGroup{}, 0, false
	}
	spanTok := tokens[idx+1]
	vf, vt, ok := resolveSpanToken(spanTok, anchorUTC)
	if !ok {
		return TafGroup{}, 0, false
	}
	return TafGroup{Kind: tok, RawHeader: tok + " " + spanTok, ValidFromUTC: vf, ValidToUTC: vt}, pairPartsCount, true
}

func tryParseTafProbTempo(probTok, spanTok string, anchorUTC time.Time) (TafGroup, int, bool) {
	vf, vt, ok := resolveSpanToken(spanTok, anchorUTC)
	if !ok {
		return TafGroup{}, 0, false
	}
	kind := GroupKindPROB30TEMPO
	if probTok == GroupKindPROB40 {
		kind = GroupKindPROB40TEMPO
	}
	return TafGroup{
		Kind:         kind,
		RawHeader:    kind + " " + spanTok,
		ValidFromUTC: vf,
		ValidToUTC:   vt,
	}, 3, true //nolint:mnd // PROB + TEMPO + span tokens
}

func resolveSpanToken(tok string, anchorUTC time.Time) (time.Time, time.Time, bool) {
	d1, h1, d2, h2, ok := parseValidityToken(tok)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	vf, vt, err := ResolveValidityPeriod(d1, h1, d2, h2, anchorUTC)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	return vf, vt, true
}

func consumeTafGroupToken(
	tokens []string,
	idx int,
	taf *Taf,
	g *TafGroup,
	tracker *elementTracker,
) (int, bool) {
	tok := tokens[idx]
	nextTok := nextToken(tokens, idx)

	if tempExt, ok := parseTafTemperatureToken(tok, taf.ValidFromUTC); ok {
		taf.Temperatures = append(taf.Temperatures, tempExt)
		return 1, true
	}
	if isTafWindShearToken(tok) {
		g.Elements.WindShear = append(g.Elements.WindShear, tok)
		return 1, true
	}

	consumed, ok := consumeWeatherElement(tok, nextTok, &g.Elements, tracker, &taf.UnrecognizedTokens, true)
	if !ok {
		return 0, false
	}
	g.HasWind = tracker.hasWind || tracker.hasVarWind
	g.HasVisibility = tracker.hasAnyVis || g.Elements.CAVOK
	g.HasWeather = tracker.hasWeather || g.Elements.CAVOK
	g.HasClouds = tracker.hasClouds || g.Elements.CAVOK
	return consumed, true
}

func nextToken(tokens []string, idx int) string {
	if idx+1 < len(tokens) {
		return tokens[idx+1]
	}
	return ""
}

func appendUnique(list []string, item string) []string {
	for _, existing := range list {
		if existing == item {
			return list
		}
	}
	return append(list, item)
}
