package aena

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
)

const (
	tzMadrid = "Europe/Madrid"
	tzCanary = "Atlantic/Canary"

	delayedThresholdSeconds = 900 // exact 15 minutes (M5)

	coverageRollingSnapshot = "rolling_window_snapshot"
	countingUnitMarketing   = "marketing_flight_codes"

	rollingWindowWarning = "AENA Infovuelos is a rolling window (roughly 2 hours prior to query through up to 14 days ahead); counts reflect visible marketing flight codes at retrieval time, not complete daily physical aircraft movements"
)

var (
	locMadrid *time.Location
	locCanary *time.Location
)

func init() {
	var err error
	locMadrid, err = time.LoadLocation(tzMadrid)
	if err != nil {
		panic("failed to load Europe/Madrid timezone: " + err.Error())
	}
	locCanary, err = time.LoadLocation(tzCanary)
	if err != nil {
		panic("failed to load Atlantic/Canary timezone: " + err.Error())
	}
}

var validStatusSet = func() map[string]bool {
	m := make(map[string]bool, len(ValidNormalizedStatuses))
	for _, s := range ValidNormalizedStatuses {
		m[s] = true
	}
	return m
}()

// cleanAENAString scrubs whitespace and literal AENA "null" sentinels.
func cleanAENAString(s string) string {
	t := strings.TrimSpace(s)
	if t == "" || strings.EqualFold(t, "null") {
		return ""
	}
	return t
}

// Explicit IATA timezone fallback tables used ONLY when AENA omits oaci on an airport entry.
// Never silently guess Europe/Madrid for unknown airports or Canary Islands airports.
var canaryIATASet = map[string]bool{
	"ACE": true, // César Manrique-Lanzarote
	"FUE": true, // Fuerteventura
	"GMZ": true, // La Gomera
	"LPA": true, // Gran Canaria
	"SPC": true, // La Palma
	"TFN": true, // Tenerife Norte-Ciudad de La Laguna
	"TFS": true, // Tenerife Sur
	"VDE": true, // El Hierro
}

var madridIATASet = map[string]bool{
	"ABC": true, "AEI": true, "AGP": true, "ALC": true, "BCN": true, "BIO": true,
	"BJZ": true, "EAS": true, "GRO": true, "GRX": true, "HSK": true, "IBZ": true,
	"JCU": true, "LCG": true, "LEI": true, "LEN": true, "MAD": true, "MAH": true,
	"MCV": true, "MJV": true, "MLN": true, "ODB": true, "OVD": true, "PMI": true,
	"PNA": true, "QSA": true, "REU": true, "RGS": true, "RJ2": true, "RJL": true,
	"RMU": true, "SBO": true, "SCQ": true, "SDR": true, "SLM": true, "SVQ": true,
	"VGO": true, "VIT": true, "VLC": true, "VLL": true, "XRY": true, "ZAZ": true,
}

// AirportTimezone returns the authoritative IANA timezone for an AENA airport.
// All 8 Canary Islands airports use ICAO prefix "GC" (Atlantic/Canary);
// Peninsula, Balearics (LE*), Ceuta and Melilla (GE*) use Europe/Madrid.
// When ICAO is omitted, explicit IATA fallback tables are consulted; unknown airports
// or unrecognized ICAO prefixes return an UpstreamError instead of guessing Europe/Madrid.
func AirportTimezone(iata, icao string) (string, *time.Location, error) {
	cICAO := strings.ToUpper(cleanAENAString(icao))
	cIATA := strings.ToUpper(cleanAENAString(iata))
	if cICAO != "" {
		switch {
		case strings.HasPrefix(cICAO, "GC"):
			return tzCanary, locCanary, nil
		case strings.HasPrefix(cICAO, "LE"), strings.HasPrefix(cICAO, "GE"):
			return tzMadrid, locMadrid, nil
		default:
			return "", nil, &UpstreamError{Message: fmt.Sprintf("AENA airport %q has unrecognized ICAO code %q; cannot determine authoritative timezone", cIATA, cICAO)}
		}
	}
	if canaryIATASet[cIATA] {
		return tzCanary, locCanary, nil
	}
	if madridIATASet[cIATA] {
		return tzMadrid, locMadrid, nil
	}
	return "", nil, &UpstreamError{Message: fmt.Sprintf("AENA airport %q is missing ICAO code and is not in the known timezone table; refusing to assume Europe/Madrid", cIATA)}
}

// LocationForAirport returns the loaded IANA *time.Location for an Airport.
func LocationForAirport(ap Airport) (*time.Location, error) {
	switch ap.Timezone {
	case tzCanary:
		return locCanary, nil
	case tzMadrid:
		return locMadrid, nil
	}
	_, loc, err := AirportTimezone(ap.IATA, ap.ICAO)
	return loc, err
}

// NormalizeStatus maps an official AENA Infovuelos 3-letter status code to a stable
// normalized status and human label. Empty/absent codes return unspecified (known=false)
// and unmapped non-empty codes return unknown (known=false) honestly.
func NormalizeStatus(raw string) (status, label string, known bool) {
	code := strings.ToUpper(cleanAENAString(raw))
	switch code {
	case "":
		return "unspecified", "Unspecified", false
	case "INI", "SCH":
		return "scheduled", "Scheduled", true
	case "HOR":
		return "on_time", "On time", true
	case "RET":
		return "delayed", "Delayed", true
	case "BTR":
		return "boarding_soon", "Next boarding", true
	case "EMB":
		return "boarding", "Boarding", true
	case "ULL", "LSC":
		return "last_call", "Last call", true
	case "CER", "CLS":
		return "gate_closed", "Gate closed", true
	case "FLY":
		return "in_flight", "In flight", true
	case "FNL":
		return "approaching", "Approaching", true
	case "LND":
		return "landed", "Landed", true
	case "IBK", "OPE", "OPF":
		return "baggage_delivery", "Baggage delivery", true
	case "BOR":
		return "completed", "Completed", true
	case "CAN":
		return "cancelled", "Cancelled", true
	case "DES":
		return "diverted", "Diverted", true
	case "NPT":
		return "gate_changed", "New gate", true
	case "NPR":
		return "gate_changed", "New gate/route", true
	case "NSH":
		return "lounge_changed", "New lounge", true
	case "NSR":
		return "lounge_changed", "New lounge/route", true
	case "CON":
		return "confirmed", "Confirmed", true
	case "SCO":
		return "unconfirmed", "Not confirmed", true
	case "INF":
		return "info_updated", "New info", true
	default:
		return "unknown", code, false
	}
}

// ValidateDate validates an exact YYYY-MM-DD calendar date.
func ValidateDate(s string) (time.Time, error) {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return time.Time{}, &ValidationError{Message: fmt.Sprintf("invalid date %q: expected YYYY-MM-DD", s)}
	}
	for _, idx := range []int{0, 1, 2, 3, 5, 6, 8, 9} {
		if s[idx] < '0' || s[idx] > '9' {
			return time.Time{}, &ValidationError{Message: fmt.Sprintf("invalid date %q: expected YYYY-MM-DD", s)}
		}
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, &ValidationError{Message: fmt.Sprintf("invalid calendar date %q: expected YYYY-MM-DD", s)}
	}
	return t, nil
}

// ValidateClockTime strictly validates four ASCII digits and a colon (HH:MM, 00:00-23:59) (M3).
func ValidateClockTime(s string) (int, error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, &ValidationError{Message: fmt.Sprintf("invalid time %q: expected HH:MM (00:00-23:59)", s)}
	}
	for _, idx := range []int{0, 1, 3, 4} {
		if s[idx] < '0' || s[idx] > '9' {
			return 0, &ValidationError{Message: fmt.Sprintf("invalid time %q: expected HH:MM (00:00-23:59)", s)}
		}
	}
	hh := int(s[0]-'0')*10 + int(s[1]-'0')
	mm := int(s[3]-'0')*10 + int(s[4]-'0')
	if hh > 23 || mm > 59 {
		return 0, &ValidationError{Message: fmt.Sprintf("invalid time %q: expected HH:MM (00:00-23:59)", s)}
	}
	return hh*60 + mm, nil
}

// ValidateAirportQuery ensures an airport query has searchable alphanumeric content before I/O (M3).
func ValidateAirportQuery(q string) error {
	if strings.TrimSpace(q) == "" || foldText(q) == "" {
		return &ValidationError{Message: fmt.Sprintf("invalid airport query %q: must contain letters or digits", q)}
	}
	return nil
}

// ValidateBoardOptions validates all board query filters before any network I/O (M3).
func ValidateBoardOptions(opts BoardOptions) error {
	if opts.Limit < 0 || opts.Limit > 5000 {
		return &ValidationError{Message: fmt.Sprintf("invalid limit %d: must be between 0 and 5000", opts.Limit)}
	}
	if opts.OtherAirport != "" && foldText(opts.OtherAirport) == "" {
		return &ValidationError{Message: fmt.Sprintf("invalid airport/city filter %q: must contain letters or digits", opts.OtherAirport)}
	}
	if opts.Airline != "" && foldText(opts.Airline) == "" {
		return &ValidationError{Message: fmt.Sprintf("invalid airline filter %q: must contain letters or digits", opts.Airline)}
	}
	if opts.Terminal != "" && foldText(opts.Terminal) == "" {
		return &ValidationError{Message: fmt.Sprintf("invalid terminal filter %q: must contain letters or digits", opts.Terminal)}
	}
	if opts.Date != "" {
		if _, err := ValidateDate(opts.Date); err != nil {
			return err
		}
	}
	var fromMin, untilMin int
	hasFrom, hasUntil := false, false
	if opts.FromTime != "" {
		m, err := ValidateClockTime(opts.FromTime)
		if err != nil {
			return err
		}
		fromMin = m
		hasFrom = true
	}
	if opts.UntilTime != "" {
		m, err := ValidateClockTime(opts.UntilTime)
		if err != nil {
			return err
		}
		untilMin = m
		hasUntil = true
	}
	if hasFrom && hasUntil && fromMin > untilMin {
		return &ValidationError{Message: fmt.Sprintf("invalid time window: from (%s) is after until (%s)", opts.FromTime, opts.UntilTime)}
	}
	if opts.Status != "" {
		norm := strings.ToLower(strings.TrimSpace(opts.Status))
		if !validStatusSet[norm] {
			return &ValidationError{Message: fmt.Sprintf("invalid status %q: expected one of %s", opts.Status, strings.Join(ValidNormalizedStatuses, ", "))}
		}
	}
	return nil
}

// ValidateFlightQueryOptions validates flight lookup options before any network I/O (M3).
func ValidateFlightQueryOptions(flightQuery string, opts FlightQueryOptions) error {
	prefix, digits, suffix, rawClean := splitFlightQuery(flightQuery)
	if rawClean == "" || (prefix == "" && digits == "" && suffix == "") {
		return &ValidationError{Message: fmt.Sprintf("invalid flight query %q: must contain letters or digits", flightQuery)}
	}
	t := strings.ToLower(strings.TrimSpace(opts.Type))
	if t != "" && t != "all" && t != "departures" && t != "arrivals" {
		return &ValidationError{Message: fmt.Sprintf("invalid type %q: expected all, departures, or arrivals", opts.Type)}
	}
	if opts.Date != "" {
		if _, err := ValidateDate(opts.Date); err != nil {
			return err
		}
	}
	return nil
}

// normalizeAirports validates and normalizes the AENA airport catalog.
func normalizeAirports(raw []rawAirport) ([]Airport, error) {
	if len(raw) == 0 {
		return nil, &UpstreamError{Message: "AENA airport catalog returned zero airports"}
	}
	seen := make(map[string]Airport, len(raw))
	out := make([]Airport, 0, len(raw))
	for _, r := range raw {
		iata := strings.ToUpper(cleanAENAString(r.IATA))
		icao := strings.ToUpper(cleanAENAString(r.OACI))
		name := cleanAENAString(r.Nombre)
		city := cleanAENAString(r.Ciudad)
		if iata == "" || name == "" {
			return nil, &UpstreamError{Message: "AENA airport catalog contained an entry missing iata or nombre"}
		}
		tz, _, err := AirportTimezone(iata, icao)
		if err != nil {
			return nil, err
		}
		ap := Airport{
			IATA:     iata,
			ICAO:     icao,
			Name:     name,
			City:     city,
			Timezone: tz,
			HasMap:   strings.EqualFold(cleanAENAString(r.Carto), "true"),
		}
		if prev, dup := seen[iata]; dup {
			if prev != ap {
				return nil, &UpstreamError{Message: fmt.Sprintf("AENA airport catalog returned conflicting duplicate entries for %s", iata)}
			}
			continue
		}
		seen[iata] = ap
		out = append(out, ap)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].IATA < out[j].IATA
	})
	return out, nil
}

// foldText normalizes strings for accent-insensitive Spanish matching (NFC/NFD safe).
func foldText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		switch r {
		case 'á', 'à', 'ä', 'â':
			b.WriteByte('a')
		case 'é', 'è', 'ë', 'ê':
			b.WriteByte('e')
		case 'í', 'ì', 'ï', 'î':
			b.WriteByte('i')
		case 'ó', 'ò', 'ö', 'ô':
			b.WriteByte('o')
		case 'ú', 'ù', 'ü', 'û':
			b.WriteByte('u')
		case 'ñ':
			b.WriteByte('n')
		case 'ç':
			b.WriteByte('c')
		default:
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// FilterAirports filters airports by accent-insensitive query against IATA, ICAO, name, or city.
func FilterAirports(airports []Airport, query string) []Airport {
	q := foldText(query)
	if q == "" {
		out := make([]Airport, len(airports))
		copy(out, airports)
		return out
	}
	var out []Airport
	for _, ap := range airports {
		if strings.Contains(foldText(ap.IATA), q) ||
			strings.Contains(foldText(ap.ICAO), q) ||
			strings.Contains(foldText(ap.Name), q) ||
			strings.Contains(foldText(ap.City), q) {
			out = append(out, ap)
		}
	}
	return out
}

// ResolveAirport resolves an airport by exact IATA, exact ICAO, exact folded name/city, or unique substring.
func ResolveAirport(airports []Airport, query string) (Airport, error) {
	if err := ValidateAirportQuery(query); err != nil {
		return Airport{}, err
	}
	trimmed := strings.TrimSpace(query)
	upper := strings.ToUpper(trimmed)
	for _, ap := range airports {
		if ap.IATA == upper {
			return ap, nil
		}
	}
	for _, ap := range airports {
		if ap.ICAO != "" && ap.ICAO == upper {
			return ap, nil
		}
	}
	folded := foldText(trimmed)

	var exactName []Airport
	for _, ap := range airports {
		if foldText(ap.Name) == folded {
			exactName = append(exactName, ap)
		}
	}
	if len(exactName) == 1 {
		return exactName[0], nil
	}
	if len(exactName) > 1 {
		return Airport{}, buildAmbiguousError(trimmed, exactName)
	}

	var exactCity []Airport
	for _, ap := range airports {
		if foldText(ap.City) == folded {
			exactCity = append(exactCity, ap)
		}
	}
	if len(exactCity) == 1 {
		return exactCity[0], nil
	}
	if len(exactCity) > 1 {
		return Airport{}, buildAmbiguousError(trimmed, exactCity)
	}

	matches := FilterAirports(airports, trimmed)
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return Airport{}, buildAmbiguousError(trimmed, matches)
	}
	return Airport{}, &NotFoundError{Message: fmt.Sprintf("airport %q not found in AENA network", trimmed)}
}

func buildAmbiguousError(query string, matches []Airport) *AmbiguousMatchError {
	capN := len(matches)
	if capN > 10 {
		capN = 10
	}
	cands := make([]AmbiguousCandidate, 0, capN)
	for _, ap := range matches[:capN] {
		cands = append(cands, AmbiguousCandidate{
			IATA: ap.IATA,
			ICAO: ap.ICAO,
			Name: ap.Name,
			City: ap.City,
		})
	}
	return &AmbiguousMatchError{
		Query:        query,
		TotalMatches: len(matches),
		Candidates:   cands,
	}
}

// parseAENADateTime parses DD/MM/YYYY + HH:MM[:SS] strictly in loc, rejecting nonexistent
// DST spring-forward wall times and flagging ambiguous autumn-fallback folds (M4).
func parseAENADateTime(dateStr, timeStr string, loc *time.Location) (t time.Time, ok bool, ambiguous bool) {
	d := cleanAENAString(dateStr)
	tm := cleanAENAString(timeStr)
	if len(d) != 10 || d[2] != '/' || d[5] != '/' {
		return time.Time{}, false, false
	}
	day, errD := parseTwoDigits(d[0], d[1])
	mon, errM := parseTwoDigits(d[3], d[4])
	yr, errY := strconv.Atoi(d[6:10])
	if !errD || !errM || errY != nil || yr < 1970 || yr > 2100 || mon < 1 || mon > 12 || day < 1 || day > 31 {
		return time.Time{}, false, false
	}
	for _, c := range d[6:10] {
		if c < '0' || c > '9' {
			return time.Time{}, false, false
		}
	}

	var hh, mm, ss int
	switch len(tm) {
	case 8:
		if tm[2] != ':' || tm[5] != ':' {
			return time.Time{}, false, false
		}
		var ok1, ok2, ok3 bool
		hh, ok1 = parseTwoDigits(tm[0], tm[1])
		mm, ok2 = parseTwoDigits(tm[3], tm[4])
		ss, ok3 = parseTwoDigits(tm[6], tm[7])
		if !ok1 || !ok2 || !ok3 {
			return time.Time{}, false, false
		}
	case 5:
		if tm[2] != ':' {
			return time.Time{}, false, false
		}
		var ok1, ok2 bool
		hh, ok1 = parseTwoDigits(tm[0], tm[1])
		mm, ok2 = parseTwoDigits(tm[3], tm[4])
		if !ok1 || !ok2 {
			return time.Time{}, false, false
		}
	default:
		return time.Time{}, false, false
	}
	if hh > 23 || mm > 59 || ss > 59 {
		return time.Time{}, false, false
	}

	parsed := time.Date(yr, time.Month(mon), day, hh, mm, ss, 0, loc)
	// Reject nonexistent calendar dates (e.g. 31/02) and nonexistent DST spring-forward times (e.g. 29/03 02:30).
	if parsed.Year() != yr || int(parsed.Month()) != mon || parsed.Day() != day ||
		parsed.Hour() != hh || parsed.Minute() != mm || parsed.Second() != ss {
		return time.Time{}, false, false
	}
	return parsed, true, isAmbiguousLocalTime(parsed)
}

func parseTwoDigits(a, b byte) (int, bool) {
	if a < '0' || a > '9' || b < '0' || b > '9' {
		return 0, false
	}
	return int(a-'0')*10 + int(b-'0'), true
}

func isAmbiguousLocalTime(t time.Time) bool {
	y, m, d := t.Date()
	hh, mm, ss := t.Clock()
	for _, delta := range []time.Duration{-time.Hour, time.Hour} {
		other := t.Add(delta)
		oy, om, od := other.Date()
		oh, omm, os := other.Clock()
		if oy == y && om == m && od == d && oh == hh && omm == mm && os == ss {
			return true
		}
	}
	return false
}

func isTwoCharIATA(s string) bool {
	if len(s) != 2 {
		return false
	}
	hasLetter := false
	for i := 0; i < 2; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			hasLetter = true
		} else if c < '0' || c > '9' {
			return false
		}
	}
	return hasLetter
}

// recoverIATAFromCodigosCompania conservatively extracts a 2-char IATA designator from
// AENA's codigosCompania ("<IATA>,<ICAO>,...") ONLY when primary iataCompania is empty
// and position 2 matches the row's ICAO compania (H3).
func recoverIATAFromCodigosCompania(codigos, rowICAO string) string {
	if rowICAO == "" {
		return ""
	}
	c := cleanAENAString(codigos)
	if c == "" {
		return ""
	}
	parts := strings.Split(c, ",")
	if len(parts) < 2 {
		return ""
	}
	candIATA := strings.ToUpper(cleanAENAString(parts[0]))
	pairICAO := strings.ToUpper(cleanAENAString(parts[1]))
	if isTwoCharIATA(candIATA) && pairICAO == rowICAO {
		return candIATA
	}
	return ""
}

func uniqueCleanValues(vals ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range vals {
		c := cleanAENAString(v)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

func splitCleanCSV(s string) []string {
	c := cleanAENAString(s)
	if c == "" {
		return nil
	}
	parts := strings.Split(c, ",")
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		v := strings.ToUpper(cleanAENAString(p))
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func formatCheckinCounters(from, to string) string {
	f := cleanAENAString(from)
	t := cleanAENAString(to)
	if f == "" && t == "" {
		return ""
	}
	if f != "" && t != "" && f != t {
		return f + "-" + t
	}
	if f != "" {
		return f
	}
	return t
}

type marketingFlightKey struct {
	airport   string
	direction string
	date      string
	schedTime string
	otherIATA string
	code      string
}

func flightRichnessScore(f Flight) int {
	score := 0
	if f.RawStatus != "" {
		score += 40
	}
	if f.Status != "scheduled" && f.Status != "unknown" && f.Status != "unspecified" {
		score += 20
	}
	if f.EstimatedAt != "" {
		score += 15
	}
	if f.Terminal != "" {
		score += 10
	}
	if f.Gate != "" || f.BaggageBelt != "" {
		score += 10
	}
	if f.CheckinCounters != "" || f.Hall != "" {
		score += 8
	}
	if len(f.Aircraft) == 4 {
		score += 6 // Prefer 4-char ICAO aircraft code (e.g. B788) over 3-char IATA placeholder (788).
	} else if f.Aircraft != "" {
		score += 3
	}
	if f.AirlineName != "" {
		score += 4
	}
	return score
}

func formatStatusEntry(status, raw string) string {
	if raw == "" {
		return status
	}
	return fmt.Sprintf("%s (%s)", status, raw)
}

func statusConflictPrecedence(status string) int {
	switch status {
	case "cancelled":
		return 3
	case "diverted":
		return 2
	default:
		return 1
	}
}

func mergeFlightRecord(primary, secondary Flight) Flight {
	if primary.Terminal == "" {
		primary.Terminal = secondary.Terminal
	}
	if primary.Aircraft == "" || (len(primary.Aircraft) < 4 && len(secondary.Aircraft) == 4) {
		primary.Aircraft = secondary.Aircraft
	}
	if primary.Gate == "" {
		primary.Gate = secondary.Gate
		primary.Gates = secondary.Gates
	}
	if primary.CheckinCounters == "" {
		primary.CheckinCounters = secondary.CheckinCounters
	}
	if primary.BaggageBelt == "" {
		primary.BaggageBelt = secondary.BaggageBelt
		primary.BaggageBelts = secondary.BaggageBelts
	}
	if primary.Hall == "" {
		primary.Hall = secondary.Hall
		primary.Halls = secondary.Halls
	}
	if primary.AirlineIATA == "" && secondary.AirlineIATA != "" {
		primary.AirlineIATA = secondary.AirlineIATA
		primary.AirlineIATASource = secondary.AirlineIATASource
	}
	if primary.AirlineICAO == "" {
		primary.AirlineICAO = secondary.AirlineICAO
	}
	if primary.AirlineName == "" {
		primary.AirlineName = secondary.AirlineName
	}

	// Preserve any prior conflict metadata carried by secondary before merging current fields.
	if secondary.ConflictingStatuses {
		primary.ConflictingStatuses = true
		for _, alt := range secondary.AlternativeStatuses {
			primary.AlternativeStatuses = appendUniqueString(primary.AlternativeStatuses, alt)
		}
	}
	if secondary.ConflictingEstimates {
		primary.ConflictingEstimates = true
		for _, alt := range secondary.AlternativeEstimatedAt {
			primary.AlternativeEstimatedAt = appendUniqueString(primary.AlternativeEstimatedAt, alt)
		}
	}

	// Reconcile status: empty fills from non-empty without conflict; distinct non-empty statuses
	// always record a conflict, and cancelled/diverted are never buried beneath richer rows.
	if primary.RawStatus == "" && secondary.RawStatus != "" {
		primary.RawStatus = secondary.RawStatus
		primary.Status = secondary.Status
		primary.StatusLabel = secondary.StatusLabel
		primary.KnownStatus = secondary.KnownStatus
	} else if primary.RawStatus != "" && secondary.RawStatus != "" {
		sameStatus := primary.Status == secondary.Status && (primary.Status != "unknown" || primary.RawStatus == secondary.RawStatus)
		if !sameStatus {
			primary.ConflictingStatuses = true
			if statusConflictPrecedence(secondary.Status) > statusConflictPrecedence(primary.Status) {
				primary.AlternativeStatuses = appendUniqueString(primary.AlternativeStatuses, formatStatusEntry(primary.Status, primary.RawStatus))
				primary.RawStatus = secondary.RawStatus
				primary.Status = secondary.Status
				primary.StatusLabel = secondary.StatusLabel
				primary.KnownStatus = secondary.KnownStatus
			} else {
				primary.AlternativeStatuses = appendUniqueString(primary.AlternativeStatuses, formatStatusEntry(secondary.Status, secondary.RawStatus))
			}
			primary.QualityNotes = appendUniqueString(primary.QualityNotes, "conflicting_duplicate_statuses")
		}
	}

	if primary.EstimatedAt == "" && secondary.EstimatedAt != "" {
		primary.EstimatedDate = secondary.EstimatedDate
		primary.EstimatedTime = secondary.EstimatedTime
		primary.EstimatedAt = secondary.EstimatedAt
		primary.DelayMinutes = secondary.DelayMinutes
		primary.delaySeconds = secondary.delaySeconds
		primary.hasDelaySeconds = secondary.hasDelaySeconds
		primary.AmbiguousLocalTime = primary.AmbiguousLocalTime || secondary.AmbiguousLocalTime
	} else if primary.EstimatedAt != "" && secondary.EstimatedAt != "" && primary.EstimatedAt != secondary.EstimatedAt {
		primary.ConflictingEstimates = true
		primary.AlternativeEstimatedAt = appendUniqueString(primary.AlternativeEstimatedAt, secondary.EstimatedAt)
		primary.QualityNotes = appendUniqueString(primary.QualityNotes, "conflicting_duplicate_estimates")
	}

	for _, note := range secondary.QualityNotes {
		primary.QualityNotes = appendUniqueString(primary.QualityNotes, note)
	}
	primary.DuplicateRowsMerged += secondary.DuplicateRowsMerged + 1
	return primary
}

func appendUniqueString(slice []string, val string) []string {
	for _, s := range slice {
		if s == val {
			return slice
		}
	}
	return append(slice, val)
}

// normalizeFlights validates, normalizes, and reconciles overlapping marketing keys for one airport and direction.
func normalizeFlights(ap Airport, expectedFlightType string, raw []rawFlight) ([]Flight, int, []string, error) {
	loc, err := LocationForAirport(ap)
	if err != nil {
		return nil, 0, nil, err
	}
	expectedDirection := "departure"
	if expectedFlightType == "L" {
		expectedDirection = "arrival"
	}

	if len(raw) == 0 {
		return []Flight{}, 0, []string{
			fmt.Sprintf("AENA returned an empty %s list ([]) for %s (%s); cannot distinguish an airport with no scheduled flights from an upstream anomaly", expectedDirection, ap.Name, ap.IATA),
		}, nil
	}

	estadoPresentCount := 0
	for _, r := range raw {
		if r.Estado.Present {
			estadoPresentCount++
		}
	}
	if estadoPresentCount == 0 {
		return nil, 0, nil, &UpstreamError{Message: fmt.Sprintf("AENA flights payload for %s (%s) omitted the expected 'estado' field in all %d row(s) (possible upstream schema drift)", ap.IATA, expectedDirection, len(raw))}
	}

	dedupIdx := make(map[marketingFlightKey]int, len(raw))
	out := make([]Flight, 0, len(raw))
	skippedInvalidTS := 0
	invalidEstCount := 0
	ambiguousLocalCount := 0
	extremeNegativeDelayCount := 0
	mismatchedMeta := 0
	duplicatesReconciled := 0

	for _, r := range raw {
		rowAirport := strings.ToUpper(cleanAENAString(r.IATAAena))
		if rowAirport != "" && rowAirport != ap.IATA {
			mismatchedMeta++
			continue
		}
		rowType := strings.ToUpper(cleanAENAString(r.TipoVuelo))
		if rowType != "" && rowType != expectedFlightType {
			mismatchedMeta++
			continue
		}

		schedTime, okSched, schedAmb := parseAENADateTime(r.Fecha, r.HoraProgramada, loc)
		if !okSched {
			skippedInvalidTS++
			continue
		}

		flightNum := cleanAENAString(r.NumVuelo)
		airlineIATA := strings.ToUpper(cleanAENAString(r.IATACompania))
		airlineIATASource := ""
		airlineICAO := strings.ToUpper(cleanAENAString(r.OACICompania))
		if airlineICAO == "" {
			airlineICAO = strings.ToUpper(cleanAENAString(r.Compania))
		}
		airlineName := cleanAENAString(r.NombreCompania)

		// Preserve primary source identity for FlightCode; recover missing IATA alias conservatively from codigosCompania (H3).
		flightCode := flightNum
		if airlineIATA != "" && flightNum != "" {
			flightCode = airlineIATA + flightNum
		} else if airlineICAO != "" && flightNum != "" {
			flightCode = airlineICAO + flightNum
		}
		if airlineIATA == "" && airlineICAO != "" {
			if rec := recoverIATAFromCodigosCompania(r.CodigosCompania, airlineICAO); rec != "" {
				airlineIATA = rec
				airlineIATASource = "codigos_compania"
			}
		}

		rawStatus := strings.ToUpper(cleanAENAString(r.Estado.Value))
		status, statusLabel, known := NormalizeStatus(rawStatus)

		f := Flight{
			FlightCode:        flightCode,
			AirlineIATA:       airlineIATA,
			AirlineIATASource: airlineIATASource,
			AirlineICAO:       airlineICAO,
			AirlineName:       airlineName,
			FlightNumber:      flightNum,
			Direction:         expectedDirection,
			AirportIATA:       ap.IATA,
			AirportName:       ap.Name,
			Timezone:          ap.Timezone,
			OtherAirportIATA:  strings.ToUpper(cleanAENAString(r.IATAOtro)),
			OtherCity:         cleanAENAString(r.CiudadIATAOtro),
			Date:              schedTime.Format("2006-01-02"),
			ScheduledTime:     schedTime.Format("15:04"),
			ScheduledAt:       schedTime.Format(time.RFC3339),
			Status:            status,
			StatusLabel:       statusLabel,
			RawStatus:         rawStatus,
			KnownStatus:       known,
			Terminal:          cleanAENAString(r.Terminal),
			Aircraft:          strings.ToUpper(cleanAENAString(r.TipoAeronave)),
			CodeshareIATAs:    splitCleanCSV(r.IATAsCompaniaSecundarios),
			CodeshareICAOs:    splitCleanCSV(r.OACIsCompaniaSecundarios),
		}
		if schedAmb {
			f.AmbiguousLocalTime = true
			f.QualityNotes = appendUniqueString(f.QualityNotes, "ambiguous_dst_fold_scheduled")
			ambiguousLocalCount++
		}

		hasEstInput := cleanAENAString(r.FechaEstimada) != "" || cleanAENAString(r.HoraEstimada) != ""
		if hasEstInput {
			estTime, okEst, estAmb := parseAENADateTime(r.FechaEstimada, r.HoraEstimada, loc)
			if !okEst {
				invalidEstCount++
				f.QualityNotes = appendUniqueString(f.QualityNotes, "invalid_estimated_local_time_omitted")
			} else {
				f.EstimatedDate = estTime.Format("2006-01-02")
				f.EstimatedTime = estTime.Format("15:04")
				f.EstimatedAt = estTime.Format(time.RFC3339)
				if estAmb {
					f.AmbiguousLocalTime = true
					f.QualityNotes = appendUniqueString(f.QualityNotes, "ambiguous_dst_fold_estimated")
					if !schedAmb {
						ambiguousLocalCount++
					}
				}
				if !schedAmb && !estAmb {
					diff := estTime.Sub(schedTime)
					secs := int64(diff / time.Second)
					if diff < -12*time.Hour {
						// Flag obvious same-date midnight contradiction (M4) without silently shifting dates.
						extremeNegativeDelayCount++
						f.QualityNotes = appendUniqueString(f.QualityNotes, "estimated_before_scheduled_over_12h")
					}
					delay := int(math.Round(diff.Minutes()))
					f.DelayMinutes = &delay
					f.delaySeconds = secs
					f.hasDelaySeconds = true
				}
			}
		}

		if expectedDirection == "departure" {
			gates := uniqueCleanValues(r.PuertaPrimera, r.PuertaSegunda)
			if len(gates) > 0 {
				f.Gate = gates[0]
				if len(gates) > 1 {
					f.Gates = gates
				}
			}
			f.CheckinCounters = formatCheckinCounters(r.MostradorDesde, r.MostradorHasta)
		} else {
			belts := uniqueCleanValues(r.CintaPrimera, r.CintaSegunda)
			if len(belts) > 0 {
				f.BaggageBelt = belts[0]
				if len(belts) > 1 {
					f.BaggageBelts = belts
				}
			}
			halls := uniqueCleanValues(r.SalaPrimera, r.SalaSegunda)
			if len(halls) > 0 {
				f.Hall = halls[0]
				if len(halls) > 1 {
					f.Halls = halls
				}
			}
		}

		// H2: Reconcile repeated identical marketing flight keys before filtering/limiting/aggregating.
		key := marketingFlightKey{
			airport:   f.AirportIATA,
			direction: f.Direction,
			date:      f.Date,
			schedTime: f.ScheduledTime,
			otherIATA: f.OtherAirportIATA,
			code:      f.FlightCode,
		}
		if idx, exists := dedupIdx[key]; exists {
			existing := out[idx]
			if flightRichnessScore(f) > flightRichnessScore(existing) {
				out[idx] = mergeFlightRecord(f, existing)
			} else {
				out[idx] = mergeFlightRecord(existing, f)
			}
			duplicatesReconciled++
			continue
		}
		dedupIdx[key] = len(out)
		out = append(out, f)
	}

	if len(raw) > 0 && len(out) == 0 {
		return nil, 0, nil, &UpstreamError{Message: fmt.Sprintf("AENA returned %d rows for %s (%s) but none matched expected metadata/timestamps", len(raw), ap.IATA, expectedDirection)}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ScheduledAt != out[j].ScheduledAt {
			return out[i].ScheduledAt < out[j].ScheduledAt
		}
		return out[i].FlightCode < out[j].FlightCode
	})

	conflictingDupEstCount := 0
	conflictingDupStatusCount := 0
	unknownStatusCount := 0
	unspecifiedStatusCount := 0
	for _, f := range out {
		if f.ConflictingEstimates {
			conflictingDupEstCount++
		}
		if f.ConflictingStatuses {
			conflictingDupStatusCount++
		}
		if !f.KnownStatus {
			if f.Status == "unspecified" {
				unspecifiedStatusCount++
			} else {
				unknownStatusCount++
			}
		}
	}

	var warnings []string
	if duplicatesReconciled > 0 {
		warnings = append(warnings, fmt.Sprintf("reconciled %d overlapping duplicate marketing-flight row(s) from AENA", duplicatesReconciled))
	}
	if conflictingDupEstCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d reconciled flight(s) had conflicting estimated times across duplicate AENA rows (alternative_estimated_at preserved)", conflictingDupEstCount))
	}
	if conflictingDupStatusCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d reconciled flight(s) had conflicting statuses across duplicate AENA rows (conflicting_statuses/alternative_statuses preserved; cancellation takes precedence)", conflictingDupStatusCount))
	}
	if mismatchedMeta > 0 {
		warnings = append(warnings, fmt.Sprintf("ignored %d row(s) whose airport or direction contradicted query %s/%s", mismatchedMeta, ap.IATA, expectedFlightType))
	}
	if skippedInvalidTS > 0 {
		warnings = append(warnings, fmt.Sprintf("skipped %d row(s) with unparseable or nonexistent local scheduled date/time", skippedInvalidTS))
	}
	if invalidEstCount > 0 {
		warnings = append(warnings, fmt.Sprintf("omitted %d invalid or nonexistent local estimated time(s)", invalidEstCount))
	}
	if ambiguousLocalCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d flight(s) fell inside an ambiguous DST local-time fold (delay_minutes omitted)", ambiguousLocalCount))
	}
	if extremeNegativeDelayCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d flight(s) have estimated time more than 12h before scheduled time on supplied date (possible midnight date mismatch)", extremeNegativeDelayCount))
	}
	if unspecifiedStatusCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d flight(s) had an empty AENA status (status=unspecified, known_status=false)", unspecifiedStatusCount))
	}
	if unknownStatusCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d flight(s) have unmapped AENA status codes (status=unknown, raw_status preserved)", unknownStatusCount))
	}

	return out, duplicatesReconciled, warnings, nil
}

func isFlightMeasuredDelayed15m(f Flight) bool {
	if f.Status == "cancelled" || f.Status == "diverted" {
		return false
	}
	return f.hasDelaySeconds && f.delaySeconds >= delayedThresholdSeconds
}

func isFlightDelayedForFilter(f Flight) bool {
	if f.Status == "delayed" {
		return true
	}
	return isFlightMeasuredDelayed15m(f)
}

// filterFlights applies all BoardOptions filters cleanly and returns (matchingTotal, sliced).
func filterFlights(flights []Flight, opts BoardOptions) (int, []Flight) {
	otherFold := foldText(opts.OtherAirport)
	otherUpper := strings.ToUpper(strings.TrimSpace(opts.OtherAirport))
	airlineFold := foldText(opts.Airline)
	airlineUpper := strings.ToUpper(strings.TrimSpace(opts.Airline))
	termUpper := strings.ToUpper(strings.TrimSpace(opts.Terminal))
	statusNorm := strings.ToLower(strings.TrimSpace(opts.Status))

	hasFrom, hasUntil := opts.FromTime != "", opts.UntilTime != ""
	var fromMin, untilMin int
	if hasFrom {
		fromMin, _ = ValidateClockTime(opts.FromTime)
	}
	if hasUntil {
		untilMin, _ = ValidateClockTime(opts.UntilTime)
	}

	matched := make([]Flight, 0, len(flights))
	for _, f := range flights {
		if opts.Date != "" && f.Date != opts.Date {
			continue
		}
		if hasFrom || hasUntil {
			m, err := ValidateClockTime(f.ScheduledTime)
			if err != nil {
				continue
			}
			if hasFrom && m < fromMin {
				continue
			}
			if hasUntil && m > untilMin {
				continue
			}
		}
		if otherFold != "" {
			if f.OtherAirportIATA != otherUpper && !strings.Contains(foldText(f.OtherCity), otherFold) {
				continue
			}
		}
		if airlineFold != "" {
			if f.AirlineIATA != airlineUpper && f.AirlineICAO != airlineUpper && !strings.Contains(foldText(f.AirlineName), airlineFold) {
				continue
			}
		}
		if termUpper != "" && !strings.EqualFold(f.Terminal, termUpper) {
			continue
		}
		if statusNorm != "" && f.Status != statusNorm {
			continue
		}
		if opts.DelayedOnly && !isFlightDelayedForFilter(f) {
			continue
		}
		matched = append(matched, f)
	}

	total := len(matched)
	if opts.Limit > 0 && len(matched) > opts.Limit {
		matched = matched[:opts.Limit]
	}
	return total, matched
}

func stripLeadingZeros(digits string) string {
	trimmed := strings.TrimLeft(digits, "0")
	if trimmed == "" {
		return "0"
	}
	return trimmed
}

// parseDigitsAndSuffix splits a flight number tail like "0415S" into ("415", "S")
// or "0339" into ("339", ""). Returns ok=false if there are no leading digits (M1).
func parseDigitsAndSuffix(s string) (digits, suffix string, ok bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return "", "", false
	}
	tail := s[i:]
	for j := 0; j < len(tail); j++ {
		if tail[j] < 'A' || tail[j] > 'Z' {
			return "", "", false
		}
	}
	return stripLeadingZeros(s[:i]), tail, true
}

// splitFlightQuery parses a user flight query into (airlinePrefix, normalizedDigits, suffix, rawClean) (M1).
// Supports IATA 2-char (IB, FR, U2, 2W), ICAO 3-letter (IBE, RYR, ASL), leading zeros, and trailing letter suffixes (IB415S == IB0415S == IBE0415S).
func splitFlightQuery(raw string) (prefix, digits, suffix, rawClean string) {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if s == "" {
		return "", "", "", ""
	}
	if d, suf, ok := parseDigitsAndSuffix(s); ok {
		return "", d, suf, s
	}
	if len(s) >= 4 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z' && s[2] >= 'A' && s[2] <= 'Z' {
		if d, suf, ok := parseDigitsAndSuffix(s[3:]); ok {
			return s[:3], d, suf, s
		}
	}
	if len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[1] >= 'A' && s[1] <= 'Z')) {
		if d, suf, ok := parseDigitsAndSuffix(s[2:]); ok {
			return s[:2], d, suf, s
		}
	}
	return "", "", "", s
}

// MatchesFlightQuery matches flight queries like "IB339", "IB0339", "IBE339", "IB415S", "IBE0415S", "JU7473", or "339" (H3, M1).
func MatchesFlightQuery(f Flight, query string) bool {
	prefix, qDigits, qSuffix, rawClean := splitFlightQuery(query)
	if rawClean == "" {
		return false
	}
	fDigits, fSuffix, fParsed := parseDigitsAndSuffix(strings.ToUpper(f.FlightNumber))
	if qDigits != "" && fParsed {
		if fDigits == qDigits && fSuffix == qSuffix {
			if prefix == "" {
				return true
			}
			if f.AirlineIATA == prefix || f.AirlineICAO == prefix {
				return true
			}
		}
		return false
	}
	return strings.EqualFold(f.FlightCode, rawClean)
}

func computeDirectionStats(flights []Flight, date string) DirectionStats {
	stats := DirectionStats{
		ByStatus:   map[string]int{},
		ByTerminal: map[string]int{},
	}
	var sumDelay int64
	var maxDelay int
	for _, f := range flights {
		if f.Date != date {
			continue
		}
		stats.Total++
		stats.ByStatus[f.Status]++
		if f.ConflictingStatuses {
			stats.StatusConflictCount++
		}
		if f.Terminal != "" {
			stats.ByTerminal[f.Terminal]++
		}
		if f.Status == "cancelled" {
			stats.CancelledCount++
			continue
		}
		if f.Status == "diverted" {
			stats.DivertedCount++
			continue
		}
		if f.Status == "delayed" {
			stats.ReportedDelayedStatusCount++
		}
		if isFlightMeasuredDelayed15m(f) {
			stats.Delayed15MinCount++
		}
		if f.DelayMinutes != nil {
			d := *f.DelayMinutes
			if stats.WithDelayData == 0 || d > maxDelay {
				maxDelay = d
			}
			sumDelay += int64(d)
			stats.WithDelayData++
		}
	}
	if len(stats.ByTerminal) == 0 {
		stats.ByTerminal = nil
	}
	if stats.WithDelayData > 0 {
		avg := math.Round((float64(sumDelay)/float64(stats.WithDelayData))*10.0) / 10.0
		stats.AvgDelayMinutes = &avg
		mx := maxDelay
		stats.MaxDelayMinutes = &mx
	}
	return stats
}
