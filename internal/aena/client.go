package aena

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// DefaultBaseURL is the public AENA Infovuelos origin.
	DefaultBaseURL = "https://www.aena.es"

	defaultHTTPTimeout = 25 * time.Second
	defaultRetryDelay  = 400 * time.Millisecond
	maxRetryAfterSecs  = 5
	maxRetryAfterDelay = time.Duration(maxRetryAfterSecs) * time.Second
	maxRedirects       = 4
	maxResponseBytes   = 64 << 20 // 64 MiB decompressed cap (MAD full 14-day schedule is ~30 MiB)
	catalogCacheTTL    = 30 * time.Minute
	userAgent          = "aena-cli/0.1 (+https://github.com/AbrahamCete/aena-cli)"
)

type nonRetryableError struct {
	err error
}

func (e *nonRetryableError) Error() string { return e.err.Error() }
func (e *nonRetryableError) Unwrap() error { return e.err }

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithBaseURL overrides the upstream origin (loopback-only when coming from env).
func WithBaseURL(raw string) ClientOption {
	return func(c *Client) {
		c.baseURL = strings.TrimRight(strings.TrimSpace(raw), "/")
	}
}

// WithHTTPClient injects a custom *http.Client (tests/custom transport).
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithRetryDelay overrides the transient retry backoff (0 disables sleep in tests).
func WithRetryDelay(d time.Duration) ClientOption {
	return func(c *Client) {
		if d >= 0 {
			c.retryDelay = d
		}
	}
}

// WithNowFunc overrides the current clock for deterministic tests.
func WithNowFunc(fn func() time.Time) ClientOption {
	return func(c *Client) {
		if fn != nil {
			c.nowFunc = fn
		}
	}
}

// ValidateLoopbackBaseURL strictly validates an AENA_BASE_URL override for local testing only.
// Rejects non-loopback hosts, userinfo, queries, ForceQuery, fragments, and empty ports.
func ValidateLoopbackBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &ValidationError{Message: "AENA_BASE_URL must not be empty"}
	}
	if strings.Contains(trimmed, "#") {
		return "", &ValidationError{Message: "AENA_BASE_URL must not contain a fragment"}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", &ValidationError{Message: "AENA_BASE_URL is not a valid URL"}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", &ValidationError{Message: "AENA_BASE_URL must use http or https"}
	}
	if u.User != nil {
		return "", &ValidationError{Message: "AENA_BASE_URL must not include credentials"}
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "", &ValidationError{Message: "AENA_BASE_URL must not include query parameters"}
	}
	if u.Fragment != "" {
		return "", &ValidationError{Message: "AENA_BASE_URL must not include a fragment"}
	}
	if u.Host == "" {
		return "", &ValidationError{Message: "AENA_BASE_URL must include a loopback host"}
	}
	// Reject explicit empty port like "http://127.0.0.1:/".
	if strings.HasSuffix(u.Host, ":") {
		return "", &ValidationError{Message: "AENA_BASE_URL must not contain an empty port"}
	}
	host := u.Hostname()
	port := u.Port()
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return "", &ValidationError{Message: "AENA_BASE_URL has an invalid port"}
		}
	}
	if !isLoopbackHost(host) {
		return "", &ValidationError{Message: "AENA_BASE_URL is restricted to loopback hosts (localhost, 127.0.0.1, ::1)"}
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	// Reject IPv6 zone IDs.
	if strings.Contains(host, "%") {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Client is a read-only HTTP client for AENA Infovuelos.
type Client struct {
	baseURL    string
	httpClient *http.Client
	retryDelay time.Duration
	nowFunc    func() time.Time

	cacheMu       sync.Mutex
	cachedCatalog []Airport
	cacheExpiry   time.Time
	cacheGen      uint64
}

// NewClient constructs a hardened read-only AENA client.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		baseURL:    DefaultBaseURL,
		retryDelay: defaultRetryDelay,
		nowFunc:    time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.httpClient == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ResponseHeaderTimeout = defaultHTTPTimeout
		c.httpClient = &http.Client{
			Transport:     tr,
			Timeout:       defaultHTTPTimeout,
			CheckRedirect: makeRedirectChecker(c.baseURL),
		}
	} else {
		// Clone wrapper so we enforce our redirect policy without mutating caller's client.
		cloned := *c.httpClient
		cloned.CheckRedirect = makeRedirectChecker(c.baseURL)
		c.httpClient = &cloned
	}
	return c
}

func canonicalPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func makeRedirectChecker(baseRaw string) func(req *http.Request, via []*http.Request) error {
	baseU, _ := url.Parse(baseRaw)
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream exceeded redirect limit"}}
		}
		orig := baseU
		if orig == nil && len(via) > 0 {
			orig = via[0].URL
		}
		if orig == nil || req.URL == nil {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect target could not be verified"}}
		}
		if strings.EqualFold(orig.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream attempted HTTPS-to-HTTP downgrade redirect (blocked)"}}
		}
		if !strings.EqualFold(orig.Hostname(), req.URL.Hostname()) || canonicalPort(orig) != canonicalPort(req.URL) {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream attempted cross-origin redirect (blocked)"}}
		}
		if req.URL.User != nil {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect contained credentials (blocked)"}}
		}
		return nil
	}
}

// Airports returns the normalized catalog of all 50 Spanish AENA airports, optionally filtered.
func (c *Client) Airports(ctx context.Context, search string) ([]Airport, error) {
	all, err := c.allAirports(ctx)
	if err != nil {
		return nil, err
	}
	return FilterAirports(all, search), nil
}

// ResolveAirport resolves one airport from the AENA catalog by IATA, ICAO, city, or name.
func (c *Client) ResolveAirport(ctx context.Context, query string) (Airport, error) {
	if strings.TrimSpace(query) == "" {
		return Airport{}, &ValidationError{Message: "airport query must not be blank"}
	}
	all, err := c.allAirports(ctx)
	if err != nil {
		return Airport{}, err
	}
	return ResolveAirport(all, query)
}

func (c *Client) allAirports(ctx context.Context) ([]Airport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := c.nowFunc()
	c.cacheMu.Lock()
	if len(c.cachedCatalog) > 0 && now.Before(c.cacheExpiry) {
		cp := make([]Airport, len(c.cachedCatalog))
		copy(cp, c.cachedCatalog)
		c.cacheMu.Unlock()
		return cp, nil
	}
	gen := c.cacheGen + 1
	c.cacheGen = gen
	c.cacheMu.Unlock()

	endpoint := c.baseURL + "/sites/Satellite?pagename=AENA_InfoAeropuertos&l=es_ES"
	body, err := c.getJSONArray(ctx, endpoint, "airports_catalog")
	if err != nil {
		return nil, err
	}
	var raw []rawAirport
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, &UpstreamError{Message: "AENA airport catalog returned invalid JSON schema"}
	}
	airports, err := normalizeAirports(raw)
	if err != nil {
		return nil, err
	}

	c.cacheMu.Lock()
	if c.cacheGen == gen {
		stored := make([]Airport, len(airports))
		copy(stored, airports)
		c.cachedCatalog = stored
		c.cacheExpiry = c.nowFunc().Add(catalogCacheTTL)
	}
	c.cacheMu.Unlock()

	out := make([]Airport, len(airports))
	copy(out, airports)
	return out, nil
}

func (c *Client) needsFullSchedule(ap Airport, dateStr string, allDays bool) bool {
	if allDays {
		return true
	}
	if dateStr == "" {
		return false
	}
	loc := LocationForAirport(ap)
	nowLocal := c.nowFunc().In(loc)
	today := nowLocal.Format("2006-01-02")
	tomorrow := nowLocal.AddDate(0, 0, 1).Format("2006-01-02")
	return dateStr < today || dateStr > tomorrow
}

func (c *Client) fetchRawFlights(ctx context.Context, ap Airport, flightType string, fullSchedule bool) ([]Flight, []string, error) {
	q := url.Values{}
	q.Set("pagename", "AENA_ConsultarVuelos")
	q.Set("airport", ap.IATA)
	q.Set("flightType", flightType)
	if !fullSchedule {
		q.Set("dosDias", "si")
	}
	endpoint := c.baseURL + "/sites/Satellite?" + q.Encode()
	label := fmt.Sprintf("flights_%s_%s", ap.IATA, flightType)

	body, err := c.getJSONArray(ctx, endpoint, label)
	if err != nil {
		return nil, nil, err
	}
	var raw []rawFlight
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, nil, &UpstreamError{Message: fmt.Sprintf("AENA flights endpoint (%s) returned invalid JSON schema", label)}
	}
	return normalizeFlights(ap, flightType, raw)
}

// Departures returns normalized departure flights for one AENA airport.
func (c *Client) Departures(ctx context.Context, airportQuery string, opts BoardOptions) (*FlightBoard, error) {
	return c.board(ctx, airportQuery, "S", opts)
}

// Arrivals returns normalized arrival flights for one AENA airport.
func (c *Client) Arrivals(ctx context.Context, airportQuery string, opts BoardOptions) (*FlightBoard, error) {
	return c.board(ctx, airportQuery, "L", opts)
}

func (c *Client) board(ctx context.Context, airportQuery, flightType string, opts BoardOptions) (*FlightBoard, error) {
	// Validate all filters strictly before any HTTP I/O.
	if strings.TrimSpace(airportQuery) == "" {
		return nil, &ValidationError{Message: "airport query must not be blank"}
	}
	if err := ValidateBoardOptions(opts); err != nil {
		return nil, err
	}
	ap, err := c.ResolveAirport(ctx, airportQuery)
	if err != nil {
		return nil, err
	}

	full := c.needsFullSchedule(ap, opts.Date, opts.AllDays)
	window := "2_days"
	if full {
		window = "full"
	}

	flights, warnings, err := c.fetchRawFlights(ctx, ap, flightType, full)
	if err != nil {
		return nil, err
	}
	total, filtered := filterFlights(flights, opts)
	direction := "departure"
	if flightType == "L" {
		direction = "arrival"
	}
	if filtered == nil {
		filtered = []Flight{}
	}

	return &FlightBoard{
		Airport:        ap,
		Direction:      direction,
		ScheduleWindow: window,
		FilterDate:     opts.Date,
		TotalMatching:  total,
		Count:          len(filtered),
		Flights:        filtered,
		Warnings:       warnings,
		Source:         sourceAENA,
	}, nil
}

// Flight searches for a specific flight number at an AENA airport across departures and/or arrivals.
func (c *Client) Flight(ctx context.Context, airportQuery, flightQuery string, opts FlightQueryOptions) (*FlightSearchResult, error) {
	if strings.TrimSpace(airportQuery) == "" {
		return nil, &ValidationError{Message: "airport query must not be blank"}
	}
	if err := ValidateFlightQueryOptions(flightQuery, opts); err != nil {
		return nil, err
	}
	ap, err := c.ResolveAirport(ctx, airportQuery)
	if err != nil {
		return nil, err
	}

	full := c.needsFullSchedule(ap, opts.Date, opts.AllDays)
	window := "2_days"
	if full {
		window = "full"
	}

	mode := strings.ToLower(strings.TrimSpace(opts.Type))
	if mode == "" {
		mode = "all"
	}

	var (
		allFlights []Flight
		warnings   []string
	)
	switch mode {
	case "departures":
		f, w, err := c.fetchRawFlights(ctx, ap, "S", full)
		if err != nil {
			return nil, err
		}
		allFlights, warnings = f, w
	case "arrivals":
		f, w, err := c.fetchRawFlights(ctx, ap, "L", full)
		if err != nil {
			return nil, err
		}
		allFlights, warnings = f, w
	default:
		var wg sync.WaitGroup
		var depF, arrF []Flight
		var depW, arrW []string
		var depErr, arrErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			depF, depW, depErr = c.fetchRawFlights(ctx, ap, "S", full)
		}()
		go func() {
			defer wg.Done()
			arrF, arrW, arrErr = c.fetchRawFlights(ctx, ap, "L", full)
		}()
		wg.Wait()
		if depErr != nil {
			return nil, depErr
		}
		if arrErr != nil {
			return nil, arrErr
		}
		allFlights = append(depF, arrF...)
		warnings = append(depW, arrW...)
	}

	var matched []Flight
	for _, f := range allFlights {
		if opts.Date != "" && f.Date != opts.Date {
			continue
		}
		if MatchesFlightQuery(f, flightQuery) {
			matched = append(matched, f)
		}
	}
	if len(matched) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("flight %q not found at %s (%s) in %s schedule", strings.TrimSpace(flightQuery), ap.Name, ap.IATA, window)}
	}

	return &FlightSearchResult{
		Airport:        ap,
		Query:          strings.TrimSpace(flightQuery),
		ScheduleWindow: window,
		FilterDate:     opts.Date,
		Count:          len(matched),
		Flights:        matched,
		Warnings:       warnings,
		Source:         sourceAENA,
	}, nil
}

// AirportStatus returns an operational summary (departures & arrivals delays/statuses) for one date.
func (c *Client) AirportStatus(ctx context.Context, airportQuery, dateStr string) (*AirportStatus, error) {
	if strings.TrimSpace(airportQuery) == "" {
		return nil, &ValidationError{Message: "airport query must not be blank"}
	}
	if dateStr != "" {
		if _, err := ValidateDate(dateStr); err != nil {
			return nil, err
		}
	}
	ap, err := c.ResolveAirport(ctx, airportQuery)
	if err != nil {
		return nil, err
	}

	loc := LocationForAirport(ap)
	nowLocal := c.nowFunc().In(loc)
	targetDate := dateStr
	if targetDate == "" {
		targetDate = nowLocal.Format("2006-01-02")
	}
	full := c.needsFullSchedule(ap, targetDate, false)

	var wg sync.WaitGroup
	var depF, arrF []Flight
	var depW, arrW []string
	var depErr, arrErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		depF, depW, depErr = c.fetchRawFlights(ctx, ap, "S", full)
	}()
	go func() {
		defer wg.Done()
		arrF, arrW, arrErr = c.fetchRawFlights(ctx, ap, "L", full)
	}()
	wg.Wait()
	if depErr != nil {
		return nil, depErr
	}
	if arrErr != nil {
		return nil, arrErr
	}

	depStats := computeDirectionStats(depF, targetDate)
	arrStats := computeDirectionStats(arrF, targetDate)
	warnings := append(depW, arrW...)

	return &AirportStatus{
		Airport:      ap,
		Date:         targetDate,
		GeneratedAt:  nowLocal.Format(time.RFC3339),
		Departures:   depStats,
		Arrivals:     arrStats,
		TotalFlights: depStats.Total + arrStats.Total,
		Warnings:     warnings,
		Source:       sourceAENA,
	}, nil
}

func (c *Client) getJSONArray(ctx context.Context, endpoint, routeLabel string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body, retryWait, err := c.doSingleGET(ctx, endpoint, routeLabel)
		if err == nil {
			return body, nil
		}
		lastErr = err

		var nr *nonRetryableError
		if errors.As(err, &nr) {
			return nil, nr.err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt == 0 {
			wait := retryWait
			if wait < 0 {
				return nil, err
			}
			if wait == 0 {
				wait = c.retryDelay
			}
			if wait > 0 {
				if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= wait {
					return nil, err
				}
				timer := time.NewTimer(wait)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				}
			}
		}
	}
	return nil, lastErr
}

func (c *Client) doSingleGET(ctx context.Context, endpoint, routeLabel string) ([]byte, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, -1, &nonRetryableError{err: &UpstreamError{Message: fmt.Sprintf("failed to build request for %s", routeLabel)}}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, -1, ctx.Err()
		}
		var nr *nonRetryableError
		if errors.As(err, &nr) {
			return nil, -1, nr
		}
		// Classify malformed redirect Location errors as non-retryable without leaking raw URL text.
		if isMalformedRedirectError(err) {
			return nil, -1, &nonRetryableError{err: &UpstreamError{Message: fmt.Sprintf("upstream returned malformed redirect target on %s", routeLabel)}}
		}
		return nil, 0, &UpstreamError{Message: fmt.Sprintf("network error fetching %s", routeLabel)}
	}
	defer resp.Body.Close()

	// Classify 403/429 immediately at headers without reading body or retrying.
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		ra := strings.TrimSpace(resp.Header.Get("Retry-After"))
		return nil, -1, &nonRetryableError{err: &UpstreamError{
			StatusCode: resp.StatusCode,
			Blocked:    true,
			RetryAfter: ra,
			Message:    fmt.Sprintf("AENA blocked or rate-limited %s (HTTP %d)", routeLabel, resp.StatusCode),
		}}
	}

	if resp.StatusCode == http.StatusServiceUnavailable {
		ra := strings.TrimSpace(resp.Header.Get("Retry-After"))
		wait, ok := parseBoundedRetryAfter(ra, c.nowFunc())
		if !ok {
			return nil, -1, &nonRetryableError{err: &UpstreamError{
				StatusCode: resp.StatusCode,
				RetryAfter: ra,
				Message:    fmt.Sprintf("AENA service unavailable on %s (HTTP 503)", routeLabel),
			}}
		}
		return nil, wait, &UpstreamError{
			StatusCode: resp.StatusCode,
			RetryAfter: ra,
			Message:    fmt.Sprintf("AENA service unavailable on %s (HTTP 503)", routeLabel),
		}
	}

	if resp.StatusCode == http.StatusInternalServerError || resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout {
		return nil, 0, &UpstreamError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("AENA upstream server error on %s (HTTP %d)", routeLabel, resp.StatusCode),
		}
	}

	if resp.StatusCode != http.StatusOK {
		return nil, -1, &nonRetryableError{err: &UpstreamError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("AENA returned unexpected HTTP %d on %s", resp.StatusCode, routeLabel),
		}}
	}

	limited := io.LimitReader(resp.Body, maxResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		if ctx.Err() != nil {
			return nil, -1, ctx.Err()
		}
		return nil, 0, &UpstreamError{Message: fmt.Sprintf("interrupted response reading %s", routeLabel)}
	}
	if len(body) > maxResponseBytes {
		return nil, -1, &nonRetryableError{err: &UpstreamError{Message: fmt.Sprintf("AENA response for %s exceeded %d-byte safety limit", routeLabel, maxResponseBytes)}}
	}
	if !utf8.Valid(body) {
		return nil, -1, &nonRetryableError{err: &UpstreamError{Message: fmt.Sprintf("AENA response for %s contained invalid UTF-8", routeLabel)}}
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '[' || !json.Valid(trimmed) {
		return nil, -1, &nonRetryableError{err: &UpstreamError{Message: fmt.Sprintf("AENA response for %s was not a valid JSON array", routeLabel)}}
	}
	return trimmed, 0, nil
}

func isMalformedRedirectError(err error) bool {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		msg := strings.ToLower(urlErr.Err.Error())
		if strings.Contains(msg, "location") || strings.Contains(msg, "invalid url escape") || strings.Contains(msg, "missing protocol scheme") || strings.Contains(msg, "invalid port") {
			return true
		}
	}
	return false
}

// parseBoundedRetryAfter parses RFC 9110 Retry-After (unsigned delay-seconds or HTTP-date).
// Returns (0, true) when header is absent, (delay, true) when <= 5s, and (-1, false) when
// invalid or exceeding the 5-second cap (preventing integer overflow before multiplying).
func parseBoundedRetryAfter(val string, now time.Time) (time.Duration, bool) {
	if val == "" {
		return 0, true
	}
	// Strictly unsigned ASCII digits only for delay-seconds (RFC 9110 §10.2.3).
	allDigits := true
	for i := 0; i < len(val); i++ {
		if val[i] < '0' || val[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		secs, err := strconv.ParseUint(val, 10, 64)
		if err != nil || secs > maxRetryAfterSecs {
			return -1, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(val); err == nil {
		d := t.Sub(now)
		if d < 0 {
			return 0, true
		}
		if d > maxRetryAfterDelay {
			return -1, false
		}
		return d, true
	}
	return -1, false
}
