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

	delayedThresholdMinutes = 15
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

// AirportTimezone returns the authoritative IANA timezone for an AENA airport.
// All 8 Canary Islands airports use ICAO prefix "GC" (Atlantic/Canary);
// Peninsula, Balearics (LE*), Ceuta and Melilla (GE*) use Europe/Madrid.
func AirportTimezone(icao string) (string, *time.Location) {
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(icao)), "GC") {
		return tzCanary, locCanary
	}
	return tzMadrid, locMadrid
}

// LocationForAirport returns the loaded IANA *time.Location for an Airport.
func LocationForAirport(ap Airport) *time.Location {
	if ap.Timezone == tzCanary || strings.HasPrefix(strings.ToUpper(ap.ICAO), "GC") {
		return locCanary
	}
	return locMadrid
}

// NormalizeStatus maps an official AENA Infovuelos 3-letter status code to a stable
// normalized status and human label. Unknown non-empty codes return known=false honestly.
func NormalizeStatus(raw string) (status, label string, known bool) {
	code := strings.ToUpper(cleanAENAString(raw))
	switch code {
	case "", "INI", "SCH":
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
	case "NPT", "NPR":
		return "gate_changed", "New gate", true
	case "NSH", "NSR":
		return "lounge_changed", "New lounge", true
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
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, &ValidationError{Message: fmt.Sprintf("invalid calendar date %q: expected YYYY-MM-DD", s)}
	}
	return t, nil
}

// ValidateClockTime validates an exact HH:MM 24-hour clock time and returns minutes since midnight.
func ValidateClockTime(s string) (int, error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, &ValidationError{Message: fmt.Sprintf("invalid time %q: expected HH:MM (00:00-23:59)", s)}
	}
	hh, errH := strconv.Atoi(s[:2])
	mm, errM := strconv.Atoi(s[3:])
	if errH != nil || errM != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, &ValidationError{Message: fmt.Sprintf("invalid time %q: expected HH:MM (00:00-23:59)", s)}
	}
	return hh*60 + mm, nil
}

// ValidateBoardOptions validates all board query filters before any network I/O.
func ValidateBoardOptions(opts BoardOptions) error {
	if opts.Limit < 0 || opts.Limit > 5000 {
		return &ValidationError{Message: fmt.Sprintf("invalid limit %d: must be between 0 and 5000", opts.Limit)}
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

// ValidateFlightQueryOptions validates flight lookup options before any network I/O.
func ValidateFlightQueryOptions(flightQuery string, opts FlightQueryOptions) error {
	if strings.TrimSpace(flightQuery) == "" {
		return &ValidationError{Message: "flight number must not be blank"}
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
		tz, _ := AirportTimezone(icao)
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
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return Airport{}, &ValidationError{Message: "airport query must not be blank"}
	}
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
	if folded == "" {
		return Airport{}, &ValidationError{Message: "airport query must not be blank"}
	}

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

func parseAENADateTime(dateStr, timeStr string, loc *time.Location) (time.Time, bool) {
	d := cleanAENAString(dateStr)
	tm := cleanAENAString(timeStr)
	if d == "" || tm == "" {
		return time.Time{}, false
	}
	// AENA emits DD/MM/YYYY and HH:MM:SS (or occasionally HH:MM).
	layout := "02/01/2006 15:04:05"
	if len(tm) == 5 {
		layout = "02/01/2006 15:04"
	}
	parsed, err := time.ParseInLocation(layout, d+" "+tm, loc)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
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

// normalizeFlights validates and normalizes raw AENA flight rows for one airport and direction.
func normalizeFlights(ap Airport, expectedFlightType string, raw []rawFlight) ([]Flight, []string, error) {
	loc := LocationForAirport(ap)
	expectedDirection := "departure"
	if expectedFlightType == "L" {
		expectedDirection = "arrival"
	}

	out := make([]Flight, 0, len(raw))
	skippedInvalidTS := 0
	unknownStatusCount := 0
	mismatchedMeta := 0

	for _, r := range raw {
		// Verify returned row matches the requested airport and flight direction when populated.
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

		schedTime, okSched := parseAENADateTime(r.Fecha, r.HoraProgramada, loc)
		if !okSched {
			skippedInvalidTS++
			continue
		}

		flightNum := cleanAENAString(r.NumVuelo)
		airlineIATA := strings.ToUpper(cleanAENAString(r.IATACompania))
		airlineICAO := strings.ToUpper(cleanAENAString(r.OACICompania))
		if airlineICAO == "" {
			airlineICAO = strings.ToUpper(cleanAENAString(r.Compania))
		}
		airlineName := cleanAENAString(r.NombreCompania)

		flightCode := flightNum
		if airlineIATA != "" && flightNum != "" {
			flightCode = airlineIATA + flightNum
		} else if airlineICAO != "" && flightNum != "" {
			flightCode = airlineICAO + flightNum
		}

		rawStatus := strings.ToUpper(cleanAENAString(r.Estado))
		status, statusLabel, known := NormalizeStatus(rawStatus)
		if !known {
			unknownStatusCount++
		}

		f := Flight{
			FlightCode:       flightCode,
			AirlineIATA:      airlineIATA,
			AirlineICAO:      airlineICAO,
			AirlineName:      airlineName,
			FlightNumber:     flightNum,
			Direction:        expectedDirection,
			AirportIATA:      ap.IATA,
			AirportName:      ap.Name,
			Timezone:         ap.Timezone,
			OtherAirportIATA: strings.ToUpper(cleanAENAString(r.IATAOtro)),
			OtherCity:        cleanAENAString(r.CiudadIATAOtro),
			Date:             schedTime.Format("2006-01-02"),
			ScheduledTime:    schedTime.Format("15:04"),
			ScheduledAt:      schedTime.Format(time.RFC3339),
			Status:           status,
			StatusLabel:      statusLabel,
			RawStatus:        rawStatus,
			KnownStatus:      known,
			Terminal:         cleanAENAString(r.Terminal),
			Aircraft:         strings.ToUpper(cleanAENAString(r.TipoAeronave)),
			CodeshareIATAs:   splitCleanCSV(r.IATAsCompaniaSecundarios),
			CodeshareICAOs:   splitCleanCSV(r.OACIsCompaniaSecundarios),
		}

		if estTime, okEst := parseAENADateTime(r.FechaEstimada, r.HoraEstimada, loc); okEst {
			f.EstimatedDate = estTime.Format("2006-01-02")
			f.EstimatedTime = estTime.Format("15:04")
			f.EstimatedAt = estTime.Format(time.RFC3339)
			delay := int(math.Round(estTime.Sub(schedTime).Minutes()))
			f.DelayMinutes = &delay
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

		out = append(out, f)
	}

	if len(raw) > 0 && len(out) == 0 {
		return nil, nil, &UpstreamError{Message: fmt.Sprintf("AENA returned %d rows for %s (%s) but none matched expected metadata/timestamps", len(raw), ap.IATA, expectedDirection)}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ScheduledAt != out[j].ScheduledAt {
			return out[i].ScheduledAt < out[j].ScheduledAt
		}
		return out[i].FlightCode < out[j].FlightCode
	})

	var warnings []string
	if mismatchedMeta > 0 {
		warnings = append(warnings, fmt.Sprintf("ignored %d row(s) whose airport or direction contradicted query %s/%s", mismatchedMeta, ap.IATA, expectedFlightType))
	}
	if skippedInvalidTS > 0 {
		warnings = append(warnings, fmt.Sprintf("skipped %d row(s) with unparseable scheduled date/time", skippedInvalidTS))
	}
	if unknownStatusCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d flight(s) have unmapped AENA status codes (status=unknown, raw_status preserved)", unknownStatusCount))
	}

	return out, warnings, nil
}

func isFlightDelayed(f Flight) bool {
	if f.Status == "delayed" {
		return true
	}
	return f.DelayMinutes != nil && *f.DelayMinutes >= delayedThresholdMinutes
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
		if opts.DelayedOnly && !isFlightDelayed(f) {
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

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func splitFlightQuery(raw string) (prefix, num string) {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if s == "" {
		return "", ""
	}
	if isAllDigits(s) {
		return "", stripLeadingZeros(s)
	}
	// Standard airline designators:
	// - 3 letters (ICAO, e.g. IBE339, RYR8345)
	// - 2 letters (IATA, e.g. IB339, FR8345, UX1676)
	// - 2 alphanumeric chars with at least 1 letter (IATA like U2, V7, 2W, 3O)
	if len(s) >= 4 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z' && s[2] >= 'A' && s[2] <= 'Z' && isAllDigits(s[3:]) {
		return s[:3], stripLeadingZeros(s[3:])
	}
	if len(s) >= 3 && isAllDigits(s[2:]) && ((s[0] >= 'A' && s[0] <= 'Z') || (s[1] >= 'A' && s[1] <= 'Z')) {
		return s[:2], stripLeadingZeros(s[2:])
	}
	return "", s
}

// MatchesFlightQuery matches user flight queries like "IB339", "IB0339", "IBE339", "IB 339", or "339".
func MatchesFlightQuery(f Flight, query string) bool {
	prefix, num := splitFlightQuery(query)
	if num == "" {
		return false
	}
	fNum := stripLeadingZeros(f.FlightNumber)
	if prefix == "" {
		if isAllDigits(num) && isAllDigits(f.FlightNumber) {
			return fNum == num
		}
		return strings.EqualFold(f.FlightCode, num)
	}
	if isAllDigits(f.FlightNumber) && fNum == num {
		if f.AirlineIATA == prefix || f.AirlineICAO == prefix {
			return true
		}
	}
	return strings.EqualFold(f.FlightCode, prefix+num) && (f.AirlineIATA == prefix || f.AirlineICAO == prefix)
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
		if f.Terminal != "" {
			stats.ByTerminal[f.Terminal]++
		}
		if isFlightDelayed(f) {
			stats.DelayedCount++
		}
		if f.Status == "cancelled" {
			stats.CancelledCount++
		}
		if f.Status == "diverted" {
			stats.DivertedCount++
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
