package aena

import (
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
	horizonMaxDays     = 14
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

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// ValidateLoopbackBaseURL strictly validates an AENA_BASE_URL override for local testing only (L1).
// Rejects non-loopback hosts, Unicode lookalikes (e.g. localhoſt), unbracketed IPv6 authorities,
// userinfo, queries, ForceQuery, fragments, and empty ports.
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
	if strings.HasSuffix(u.Host, ":") {
		return "", &ValidationError{Message: "AENA_BASE_URL must not contain an empty port"}
	}
	// Reject bare unbracketed IPv6 literals in authority (e.g. http://::1:8080).
	if strings.Count(u.Host, ":") > 1 && !strings.HasPrefix(u.Host, "[") {
		return "", &ValidationError{Message: "AENA_BASE_URL IPv6 addresses must be enclosed in brackets"}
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
	u.Scheme = strings.ToLower(u.Scheme)
	canonHost := strings.ToLower(host)
	if ip := net.ParseIP(host); ip != nil {
		canonHost = ip.String()
	}
	if port != "" {
		u.Host = net.JoinHostPort(canonHost, port)
	} else if strings.Contains(canonHost, ":") {
		u.Host = "[" + canonHost + "]"
	} else {
		u.Host = canonHost
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func isLoopbackHost(host string) bool {
	if equalFoldASCII(host, "localhost") {
		return true
	}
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

	cacheMu           sync.Mutex
	cachedCatalog     []Airport
	cacheExpiry       time.Time
	cacheGen          uint64
	cacheCommittedGen uint64
}

// NewClient constructs a hardened read-only AENA client.
// Request timeouts follow the caller's context deadline (falling back to 25s when unset) (M6).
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
		if u, err := url.Parse(c.baseURL); err == nil && isLoopbackHost(u.Hostname()) {
			tr.Proxy = nil
		}
		// Do not clamp ResponseHeaderTimeout or Client.Timeout below a caller-raised ctx deadline (M6).
		c.httpClient = &http.Client{
			Transport:     tr,
			CheckRedirect: makeRedirectChecker(c.baseURL),
		}
	} else {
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
	if equalFoldASCII(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// makeRedirectChecker enforces strict 3-tuple RFC 6454 origin parity (scheme, host, port) (L1).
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
		if !equalFoldASCII(orig.Scheme, req.URL.Scheme) {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream attempted cross-scheme redirect (blocked)"}}
		}
		if !equalFoldASCII(orig.Hostname(), req.URL.Hostname()) || canonicalPort(orig) != canonicalPort(req.URL) {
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
	if search != "" && foldText(search) == "" {
		return nil, &ValidationError{Message: fmt.Sprintf("invalid airport search %q: must contain letters or digits", search)}
	}
	all, err := c.allAirports(ctx)
	if err != nil {
		return nil, err
	}
	return FilterAirports(all, search), nil
}

// ResolveAirport resolves one airport from the AENA catalog by IATA, ICAO, city, or name.
func (c *Client) ResolveAirport(ctx context.Context, query string) (Airport, error) {
	if err := ValidateAirportQuery(query); err != nil {
		return Airport{}, err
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
	c.cacheGen++
	gen := c.cacheGen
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

	// L3: Track newest successfully committed generation so a later failed miss never prevents
	// caching an earlier valid response while preserving newest-wins ordering on concurrent successes.
	c.cacheMu.Lock()
	if gen > c.cacheCommittedGen {
		stored := make([]Airport, len(airports))
		copy(stored, airports)
		c.cachedCatalog = stored
		c.cacheExpiry = c.nowFunc().Add(catalogCacheTTL)
		c.cacheCommittedGen = gen
	}
	c.cacheMu.Unlock()

	out := make([]Airport, len(airports))
	copy(out, airports)
	return out, nil
}

func (c *Client) needsFullSchedule(loc *time.Location, dateStr string, allDays bool) bool {
	if allDays {
		return true
	}
	if dateStr == "" {
		return false
	}
	nowLocal := c.nowFunc().In(loc)
	today := nowLocal.Format("2006-01-02")
	tomorrow := nowLocal.AddDate(0, 0, 1).Format("2006-01-02")
	return dateStr < today || dateStr > tomorrow
}

func (c *Client) isOutsideHorizon(loc *time.Location, dateStr string) bool {
	if dateStr == "" {
		return false
	}
	nowLocal := c.nowFunc().In(loc)
	today := nowLocal.Format("2006-01-02")
	maxDate := nowLocal.AddDate(0, 0, horizonMaxDays).Format("2006-01-02")
	return dateStr < today || dateStr > maxDate
}

func (c *Client) fetchRawFlights(ctx context.Context, ap Airport, flightType string, fullSchedule bool) ([]Flight, int, []string, error) {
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
		return nil, 0, nil, err
	}
	var raw []rawFlight
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, nil, &UpstreamError{Message: fmt.Sprintf("AENA flights endpoint (%s) returned invalid JSON schema", label)}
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
	if err := ValidateAirportQuery(airportQuery); err != nil {
		return nil, err
	}
	if err := ValidateBoardOptions(opts); err != nil {
		return nil, err
	}
	ap, err := c.ResolveAirport(ctx, airportQuery)
	if err != nil {
		return nil, err
	}

	loc, err := LocationForAirport(ap)
	if err != nil {
		return nil, err
	}
	nowLocal := c.nowFunc().In(loc)
	today := nowLocal.Format("2006-01-02")

	full := c.needsFullSchedule(loc, opts.Date, opts.AllDays)
	window := "2_days"
	if full {
		window = "full"
	}

	flights, dups, warnings, err := c.fetchRawFlights(ctx, ap, flightType, full)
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

	// H1: Distinguish out-of-horizon empty dates from observed empty boards.
	if total == 0 && opts.Date != "" && c.isOutsideHorizon(loc, opts.Date) {
		return nil, &NotFoundError{Message: fmt.Sprintf("date %s is outside AENA Infovuelos rolling horizon (roughly now-2h through +%d days) and returned no %ss for %s (%s)",
			opts.Date, horizonMaxDays, direction, ap.Name, ap.IATA)}
	}

	if opts.Date == "" || opts.Date == today {
		warnings = append([]string{rollingWindowWarning}, warnings...)
	}

	return &FlightBoard{
		Airport:              ap,
		Direction:            direction,
		Coverage:             coverageRollingSnapshot,
		CountingUnit:         countingUnitMarketing,
		ScheduleWindow:       window,
		RetrievedAt:          nowLocal.Format(time.RFC3339),
		FilterDate:           opts.Date,
		DuplicatesReconciled: dups,
		TotalMatching:        total,
		Count:                len(filtered),
		Flights:              filtered,
		Warnings:             warnings,
		Source:               sourceAENA,
	}, nil
}

// Flight searches for a specific flight number at an AENA airport across departures and/or arrivals.
func (c *Client) Flight(ctx context.Context, airportQuery, flightQuery string, opts FlightQueryOptions) (*FlightSearchResult, error) {
	if err := ValidateAirportQuery(airportQuery); err != nil {
		return nil, err
	}
	if err := ValidateFlightQueryOptions(flightQuery, opts); err != nil {
		return nil, err
	}
	ap, err := c.ResolveAirport(ctx, airportQuery)
	if err != nil {
		return nil, err
	}

	loc, err := LocationForAirport(ap)
	if err != nil {
		return nil, err
	}
	nowLocal := c.nowFunc().In(loc)

	full := c.needsFullSchedule(loc, opts.Date, opts.AllDays)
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
		dups       int
		warnings   []string
	)
	switch mode {
	case "departures":
		f, d, w, err := c.fetchRawFlights(ctx, ap, "S", full)
		if err != nil {
			return nil, err
		}
		allFlights, dups, warnings = f, d, w
	case "arrivals":
		f, d, w, err := c.fetchRawFlights(ctx, ap, "L", full)
		if err != nil {
			return nil, err
		}
		allFlights, dups, warnings = f, d, w
	default:
		var wg sync.WaitGroup
		var depF, arrF []Flight
		var depD, arrD int
		var depW, arrW []string
		var depErr, arrErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			depF, depD, depW, depErr = c.fetchRawFlights(ctx, ap, "S", full)
		}()
		go func() {
			defer wg.Done()
			arrF, arrD, arrW, arrErr = c.fetchRawFlights(ctx, ap, "L", full)
		}()
		wg.Wait()
		if depErr != nil {
			return nil, depErr
		}
		if arrErr != nil {
			return nil, arrErr
		}
		allFlights = append(depF, arrF...)
		dups = depD + arrD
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
		Airport:              ap,
		Query:                strings.TrimSpace(flightQuery),
		Coverage:             coverageRollingSnapshot,
		CountingUnit:         countingUnitMarketing,
		ScheduleWindow:       window,
		RetrievedAt:          nowLocal.Format(time.RFC3339),
		FilterDate:           opts.Date,
		DuplicatesReconciled: dups,
		Count:                len(matched),
		Flights:              matched,
		Warnings:             warnings,
		Source:               sourceAENA,
	}, nil
}

// AirportStatus returns a rolling-window operational snapshot of visible marketing flights for one date.
func (c *Client) AirportStatus(ctx context.Context, airportQuery, dateStr string) (*AirportStatus, error) {
	if err := ValidateAirportQuery(airportQuery); err != nil {
		return nil, err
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

	loc, err := LocationForAirport(ap)
	if err != nil {
		return nil, err
	}
	nowLocal := c.nowFunc().In(loc)
	targetDate := dateStr
	if targetDate == "" {
		targetDate = nowLocal.Format("2006-01-02")
	}
	full := c.needsFullSchedule(loc, targetDate, false)
	window := "2_days"
	if full {
		window = "full"
	}

	var wg sync.WaitGroup
	var depF, arrF []Flight
	var depD, arrD int
	var depW, arrW []string
	var depErr, arrErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		depF, depD, depW, depErr = c.fetchRawFlights(ctx, ap, "S", full)
	}()
	go func() {
		defer wg.Done()
		arrF, arrD, arrW, arrErr = c.fetchRawFlights(ctx, ap, "L", full)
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
	total := depStats.Total + arrStats.Total

	// H1: Reject dates outside AENA's rolling horizon that returned zero flights instead of reporting an empty daily total.
	if total == 0 && c.isOutsideHorizon(loc, targetDate) {
		return nil, &NotFoundError{Message: fmt.Sprintf("date %s is outside AENA Infovuelos rolling horizon (roughly now-2h through +%d days) and returned no visible flights for %s (%s)",
			targetDate, horizonMaxDays, ap.Name, ap.IATA)}
	}

	warnings := []string{rollingWindowWarning}
	warnings = append(warnings, depW...)
	warnings = append(warnings, arrW...)

	return &AirportStatus{
		Airport:              ap,
		Date:                 targetDate,
		Coverage:             coverageRollingSnapshot,
		CountingUnit:         countingUnitMarketing,
		ScheduleWindow:       window,
		RetrievedAt:          nowLocal.Format(time.RFC3339),
		DuplicatesReconciled: depD + arrD,
		Departures:           depStats,
		Arrivals:             arrStats,
		TotalFlights:         total,
		Warnings:             warnings,
		Source:               sourceAENA,
	}, nil
}

func (c *Client) getJSONArray(ctx context.Context, endpoint, routeLabel string) ([]byte, error) {
	// M6: Respect caller's raised deadline; apply default 25s safety timeout only when caller set no deadline.
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultHTTPTimeout)
		defer cancel()
	}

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
		if isMalformedRedirectError(err) {
			return nil, -1, &nonRetryableError{err: &UpstreamError{Message: fmt.Sprintf("upstream returned malformed redirect target on %s", routeLabel)}}
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, 0, context.DeadlineExceeded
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

	// L1: Enforce strict RFC 8259 JSON whitespace (SP, TAB, CR, LF) rather than Unicode TrimSpace.
	trimmed := trimJSONWhitespace(body)
	if len(trimmed) == 0 || trimmed[0] != '[' || !json.Valid(trimmed) {
		return nil, -1, &nonRetryableError{err: &UpstreamError{Message: fmt.Sprintf("AENA response for %s was not a valid JSON array", routeLabel)}}
	}
	return trimmed, 0, nil
}

func trimJSONWhitespace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\r' || b[start] == '\n') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\r' || b[end-1] == '\n') {
		end--
	}
	return b[start:end]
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
func parseBoundedRetryAfter(val string, now time.Time) (time.Duration, bool) {
	if val == "" {
		return 0, true
	}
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
