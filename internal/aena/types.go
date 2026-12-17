package aena

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

const sourceAENA = "AENA — Infovuelos (www.aena.es)"

// ValidNormalizedStatuses lists all canonical normalized flight statuses.
var ValidNormalizedStatuses = []string{
	"scheduled",
	"on_time",
	"delayed",
	"boarding_soon",
	"boarding",
	"last_call",
	"gate_closed",
	"in_flight",
	"approaching",
	"landed",
	"baggage_delivery",
	"completed",
	"cancelled",
	"diverted",
	"gate_changed",
	"lounge_changed",
	"confirmed",
	"unconfirmed",
	"info_updated",
	"unspecified",
	"unknown",
}

// Airport represents one Spanish airport in the official AENA network.
type Airport struct {
	IATA     string `json:"iata"`
	ICAO     string `json:"icao"`
	Name     string `json:"name"`
	City     string `json:"city"`
	Timezone string `json:"timezone"`
	HasMap   bool   `json:"has_map"`
}

// Flight represents one normalized departure or arrival marketing flight entry from AENA Infovuelos.
type Flight struct {
	FlightCode             string   `json:"flight_code"`
	AirlineIATA            string   `json:"airline_iata,omitempty"`
	AirlineIATASource      string   `json:"airline_iata_source,omitempty"`
	AirlineICAO            string   `json:"airline_icao,omitempty"`
	AirlineName            string   `json:"airline_name,omitempty"`
	FlightNumber           string   `json:"flight_number"`
	Direction              string   `json:"direction"`
	AirportIATA            string   `json:"airport_iata"`
	AirportName            string   `json:"airport_name"`
	Timezone               string   `json:"timezone"`
	OtherAirportIATA       string   `json:"other_airport_iata,omitempty"`
	OtherCity              string   `json:"other_city,omitempty"`
	Date                   string   `json:"date"`
	ScheduledTime          string   `json:"scheduled_time"`
	ScheduledAt            string   `json:"scheduled_at"`
	EstimatedDate          string   `json:"estimated_date,omitempty"`
	EstimatedTime          string   `json:"estimated_time,omitempty"`
	EstimatedAt            string   `json:"estimated_at,omitempty"`
	DelayMinutes           *int     `json:"delay_minutes,omitempty"`
	Status                 string   `json:"status"`
	StatusLabel            string   `json:"status_label"`
	RawStatus              string   `json:"raw_status,omitempty"`
	KnownStatus            bool     `json:"known_status"`
	Terminal               string   `json:"terminal,omitempty"`
	Aircraft               string   `json:"aircraft,omitempty"`
	Gate                   string   `json:"gate,omitempty"`
	Gates                  []string `json:"gates,omitempty"`
	CheckinCounters        string   `json:"checkin_counters,omitempty"`
	BaggageBelt            string   `json:"baggage_belt,omitempty"`
	BaggageBelts           []string `json:"baggage_belts,omitempty"`
	Hall                   string   `json:"hall,omitempty"`
	Halls                  []string `json:"halls,omitempty"`
	CodeshareIATAs         []string `json:"codeshare_iatas,omitempty"`
	CodeshareICAOs         []string `json:"codeshare_icaos,omitempty"`
	DuplicateRowsMerged    int      `json:"duplicate_rows_merged,omitempty"`
	ConflictingEstimates   bool     `json:"conflicting_estimates,omitempty"`
	AlternativeEstimatedAt []string `json:"alternative_estimated_at,omitempty"`
	ConflictingStatuses    bool     `json:"conflicting_statuses,omitempty"`
	AlternativeStatuses    []string `json:"alternative_statuses,omitempty"`
	AmbiguousLocalTime     bool     `json:"ambiguous_local_time,omitempty"`
	QualityNotes           []string `json:"quality_notes,omitempty"`

	// Unexported exact elapsed seconds for M5 (>= 900s threshold without rounding bias).
	delaySeconds    int64
	hasDelaySeconds bool
}

// FlightBoard is the normalized response for departures or arrivals.
type FlightBoard struct {
	Airport              Airport  `json:"airport"`
	Direction            string   `json:"direction"`
	Coverage             string   `json:"coverage"`
	CountingUnit         string   `json:"counting_unit"`
	ScheduleWindow       string   `json:"schedule_window"`
	RetrievedAt          string   `json:"retrieved_at"`
	FilterDate           string   `json:"filter_date,omitempty"`
	DuplicatesReconciled int      `json:"duplicates_reconciled,omitempty"`
	TotalMatching        int      `json:"total_matching"`
	Count                int      `json:"count"`
	Flights              []Flight `json:"flights"`
	Warnings             []string `json:"warnings,omitempty"`
	Source               string   `json:"source"`
}

// FlightSearchResult is the normalized response for looking up a specific flight number.
type FlightSearchResult struct {
	Airport              Airport  `json:"airport"`
	Query                string   `json:"query"`
	Coverage             string   `json:"coverage"`
	CountingUnit         string   `json:"counting_unit"`
	ScheduleWindow       string   `json:"schedule_window"`
	RetrievedAt          string   `json:"retrieved_at"`
	FilterDate           string   `json:"filter_date,omitempty"`
	DuplicatesReconciled int      `json:"duplicates_reconciled,omitempty"`
	Count                int      `json:"count"`
	Flights              []Flight `json:"flights"`
	Warnings             []string `json:"warnings,omitempty"`
	Source               string   `json:"source"`
}

// DirectionStats aggregates operational metrics for visible marketing flights on one date.
type DirectionStats struct {
	Total                      int            `json:"total"`
	WithDelayData              int            `json:"with_delay_data"`
	Delayed15MinCount          int            `json:"delayed_15m_count"`
	ReportedDelayedStatusCount int            `json:"reported_delayed_status_count"`
	CancelledCount             int            `json:"cancelled_count"`
	DivertedCount              int            `json:"diverted_count"`
	StatusConflictCount        int            `json:"status_conflict_count,omitempty"`
	AvgDelayMinutes            *float64       `json:"avg_delay_minutes,omitempty"`
	MaxDelayMinutes            *int           `json:"max_delay_minutes,omitempty"`
	ByStatus                   map[string]int `json:"by_status"`
	ByTerminal                 map[string]int `json:"by_terminal,omitempty"`
}

// AirportStatus is a rolling-window operational snapshot of visible marketing flights for one AENA airport.
type AirportStatus struct {
	Airport              Airport        `json:"airport"`
	Date                 string         `json:"date"`
	Coverage             string         `json:"coverage"`
	CountingUnit         string         `json:"counting_unit"`
	ScheduleWindow       string         `json:"schedule_window"`
	RetrievedAt          string         `json:"retrieved_at"`
	DuplicatesReconciled int            `json:"duplicates_reconciled,omitempty"`
	Departures           DirectionStats `json:"departures"`
	Arrivals             DirectionStats `json:"arrivals"`
	TotalFlights         int            `json:"total_flights"`
	Warnings             []string       `json:"warnings,omitempty"`
	Source               string         `json:"source"`
}

// BoardOptions controls filtering of departures or arrivals.
type BoardOptions struct {
	OtherAirport string
	Airline      string
	Terminal     string
	Status       string
	Date         string
	FromTime     string
	UntilTime    string
	DelayedOnly  bool
	AllDays      bool
	Limit        int
}

// FlightQueryOptions controls flight lookup across departures and/or arrivals.
type FlightQueryOptions struct {
	Type    string // "all", "departures", "arrivals"
	Date    string
	AllDays bool
}

// ValidationError signals invalid caller arguments (CLI exit 2, MCP -32602).
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// NotFoundError signals that an airport, flight, or out-of-horizon date was not found (CLI exit 3).
type NotFoundError struct {
	Message string
}

func (e *NotFoundError) Error() string { return e.Message }

// AmbiguousCandidate represents a matching airport when a query is ambiguous.
type AmbiguousCandidate struct {
	IATA string `json:"iata"`
	ICAO string `json:"icao"`
	Name string `json:"name"`
	City string `json:"city"`
}

// AmbiguousMatchError signals multiple airports matched a query (CLI exit 3).
type AmbiguousMatchError struct {
	Query        string
	TotalMatches int
	Candidates   []AmbiguousCandidate
}

func (e *AmbiguousMatchError) Error() string {
	var names []string
	for i, c := range e.Candidates {
		if i >= 5 {
			break
		}
		names = append(names, fmt.Sprintf("%s (%s)", c.Name, c.IATA))
	}
	if e.TotalMatches > len(names) {
		return fmt.Sprintf("ambiguous airport %q matched %d airports: %s (and %d more); specify IATA code",
			e.Query, e.TotalMatches, strings.Join(names, ", "), e.TotalMatches-len(names))
	}
	return fmt.Sprintf("ambiguous airport %q matched %d airports: %s; specify IATA code",
		e.Query, e.TotalMatches, strings.Join(names, ", "))
}

// UpstreamError signals network, HTTP, rate-limit, redirect, or malformed upstream failures (CLI exit 1).
type UpstreamError struct {
	StatusCode int
	Blocked    bool
	RetryAfter string
	Message    string
}

func (e *UpstreamError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Blocked {
		return fmt.Sprintf("upstream rate-limited or blocked request (HTTP %d)", e.StatusCode)
	}
	return fmt.Sprintf("upstream error (HTTP %d)", e.StatusCode)
}

// Raw AENA JSON payloads.
type rawAirport struct {
	Nombre string `json:"nombre"`
	IATA   string `json:"iata"`
	OACI   string `json:"oaci"`
	Ciudad string `json:"ciudad"`
	Carto  string `json:"carto"`
}

// rawFieldString tracks both the string value and whether the JSON key was present in the payload.
type rawFieldString struct {
	Value   string
	Present bool
}

func (s *rawFieldString) UnmarshalJSON(b []byte) error {
	s.Present = true
	trimmed := bytes.TrimSpace(b)
	if bytes.Equal(trimmed, []byte("null")) {
		s.Value = ""
		return nil
	}
	return json.Unmarshal(trimmed, &s.Value)
}

type rawFlight struct {
	NumVuelo                 string         `json:"numVuelo"`
	IATAAena                 string         `json:"iataAena"`
	Fecha                    string         `json:"fecha"`
	HoraProgramada           string         `json:"horaProgramada"`
	FechaEstimada            string         `json:"fechaEstimada"`
	HoraEstimada             string         `json:"horaEstimada"`
	IATAOtro                 string         `json:"iataOtro"`
	Estado                   rawFieldString `json:"estado"`
	TipoVuelo                string         `json:"tipoVuelo"`
	CodigosCompania          string         `json:"codigosCompania"`
	Terminal                 string         `json:"terminal"`
	TipoAeronave             string         `json:"tipoAeronave"`
	PuertaPrimera            string         `json:"puertaPrimera"`
	PuertaSegunda            string         `json:"puertaSegunda"`
	MostradorDesde           string         `json:"mostradorDesde"`
	MostradorHasta           string         `json:"mostradorHasta"`
	CintaPrimera             string         `json:"cintaPrimera"`
	CintaSegunda             string         `json:"cintaSegunda"`
	SalaPrimera              string         `json:"salaPrimera"`
	SalaSegunda              string         `json:"salaSegunda"`
	CiudadIATAOtro           string         `json:"ciudadIataOtro"`
	Compania                 string         `json:"compania"`
	IATACompania             string         `json:"iataCompania"`
	OACICompania             string         `json:"oaciCompania"`
	NombreCompania           string         `json:"nombreCompania"`
	IATAsCompaniaSecundarios string         `json:"iatasCompaniaSecundarios"`
	OACIsCompaniaSecundarios string         `json:"oacisCompaniaSecundarios"`
}

// ParseExactJSONInt64 validates strict RFC 8259 JSON number grammar and parses an exact
// int64 without float64 precision loss, underflow-to-zero, or overflow wrap (L4).
// Resource bounds: token length <= 64 bytes and decimal exponent within [-30, +30].
func ParseExactJSONInt64(trimmed []byte) (int64, error) {
	if len(trimmed) == 0 || len(trimmed) > 64 {
		return 0, fmt.Errorf("invalid integer token")
	}
	if !isStrictJSONNumber(trimmed) {
		return 0, fmt.Errorf("expected valid JSON number")
	}
	if !bytes.ContainsAny(trimmed, ".eE") {
		v, err := strconv.ParseInt(string(trimmed), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("integer out of range")
		}
		return v, nil
	}
	s := string(trimmed)
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		exp, err := strconv.Atoi(s[idx+1:])
		if err != nil || exp > 30 || exp < -30 {
			return 0, fmt.Errorf("integer exponent out of supported range")
		}
	}
	rat, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, fmt.Errorf("invalid numeric token")
	}
	if !rat.IsInt() {
		return 0, fmt.Errorf("number is not an integer")
	}
	num := rat.Num()
	if !num.IsInt64() {
		return 0, fmt.Errorf("integer out of int64 range")
	}
	return num.Int64(), nil
}

// isStrictJSONNumber checks RFC 8259 §6 number grammar (rejects leading zeros like 01,
// trailing dots like 1., leading '+', and underscores like 1_0.0).
func isStrictJSONNumber(b []byte) bool {
	i := 0
	n := len(b)
	if i < n && b[i] == '-' {
		i++
	}
	if i >= n {
		return false
	}
	if b[i] == '0' {
		i++
	} else if b[i] >= '1' && b[i] <= '9' {
		i++
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < n && b[i] == '.' {
		i++
		if i >= n || b[i] < '0' || b[i] > '9' {
			return false
		}
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	if i < n && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < n && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if i >= n || b[i] < '0' || b[i] > '9' {
			return false
		}
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	return i == n
}
