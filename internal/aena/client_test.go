package aena

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sampleAirportsJSON = `[
  {"nombre":"Adolfo Suárez Madrid-Barajas","iata":"MAD","oaci":"LEMD","ciudad":"Madrid","carto":"true"},
  {"nombre":"Madrid-Cuatro Vientos","iata":"MCV","oaci":"LECU","ciudad":"Madrid","carto":"true"},
  {"nombre":"Gran Canaria","iata":"LPA","oaci":"GCLP","ciudad":"Gran Canaria","carto":"true"},
  {"nombre":"Málaga-Costa del Sol","iata":"AGP","oaci":"LEMG","ciudad":"Málaga","carto":"true"},
  {"nombre":"Logroño-Agoncillo (Helipuerto)","iata":"RJ2","oaci":"LELO","ciudad":"Logroño","carto":"false"}
]`

const sampleMADDeparturesJSON = `[
  {
    "numVuelo":"0339","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:20:00",
    "fechaEstimada":"17/12/2026","horaEstimada":"15:00:00","iataOtro":"MCO","estado":"CER",
    "tipoVuelo":"S","terminal":"T4","tipoAeronave":"A333","puertaPrimera":"S46","puertaSegunda":"S45",
    "mostradorDesde":"null","mostradorHasta":"null","ciudadIataOtro":"ORLANDO",
    "compania":"IBE","iataCompania":"IB","oaciCompania":"IBE","nombreCompania":"Iberia",
    "iatasCompaniaSecundarios":"null","oacisCompaniaSecundarios":"null"
  },
  {
    "numVuelo":"8345","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"11:15:00",
    "fechaEstimada":"null","horaEstimada":"null","iataOtro":"KRK","estado":"INI",
    "tipoVuelo":"S","terminal":"T1","tipoAeronave":"B38M","puertaPrimera":"","puertaSegunda":"",
    "mostradorDesde":"356","mostradorHasta":"362","ciudadIataOtro":"CRACOVIA",
    "compania":"RYR","iataCompania":"FR","oaciCompania":"RYR","nombreCompania":"Ryanair",
    "iatasCompaniaSecundarios":"null","oacisCompaniaSecundarios":"null"
  },
  {
    "numVuelo":"6761","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"15:05:00",
    "fechaEstimada":"17/12/2026","horaEstimada":"15:40:00","iataOtro":"LPA","estado":"CLS",
    "tipoVuelo":"S","terminal":"null","tipoAeronave":"B789","puertaPrimera":"D59","puertaSegunda":"null",
    "mostradorDesde":"null","mostradorHasta":"null","ciudadIataOtro":"GRAN CANARIA",
    "compania":"DAL","iataCompania":"DL","oaciCompania":"DAL","nombreCompania":"Delta",
    "iatasCompaniaSecundarios":"null","oacisCompaniaSecundarios":"null"
  },
  {
    "numVuelo":"9999","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"16:00:00",
    "fechaEstimada":"17/12/2026","horaEstimada":"16:00:00","iataOtro":"BCN","estado":"ZZZ",
    "tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","puertaPrimera":"J50","puertaSegunda":"null",
    "mostradorDesde":"801","mostradorHasta":"801","ciudadIataOtro":"BARCELONA",
    "compania":"IBE","iataCompania":"IB","oaciCompania":"IBE","nombreCompania":"Iberia"
  }
]`

const sampleMADArrivalsJSON = `[
  {
    "numVuelo":"5515","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"10:55:00",
    "fechaEstimada":"17/12/2026","horaEstimada":"17:56:00","iataOtro":"KRK","estado":"FLY",
    "tipoVuelo":"L","terminal":"T1","tipoAeronave":"B38M","cintaPrimera":"I212","cintaSegunda":"null",
    "salaPrimera":"I002","salaSegunda":"null","ciudadIataOtro":"CRACOVIA",
    "compania":"RYR","iataCompania":"FR","oaciCompania":"RYR","nombreCompania":"Ryanair"
  }
]`

const sampleLPADeparturesJSON = `[
  {
    "numVuelo":"731","iataAena":"LPA","fecha":"17/12/2026","horaProgramada":"14:30:00",
    "fechaEstimada":"17/12/2026","horaEstimada":"14:34:00","iataOtro":"ACE","estado":"CER",
    "tipoVuelo":"S","terminal":"1","tipoAeronave":"AT75","puertaPrimera":"A07","puertaSegunda":"null",
    "mostradorDesde":"116","mostradorHasta":"116","ciudadIataOtro":"LANZAROTE CÉSAR MANRIQUE",
    "compania":"CNF","iataCompania":"PM","oaciCompania":"CNF","nombreCompania":"Canaryfly"
  }
]`

func TestClientNormalizationBoardsFlightAndStatus(t *testing.T) {
	var sawFullSchedule atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("pagename") {
		case "AENA_InfoAeropuertos":
			_, _ = w.Write([]byte(sampleAirportsJSON))
		case "AENA_ConsultarVuelos":
			if q.Get("dosDias") == "" {
				sawFullSchedule.Store(true)
			}
			switch q.Get("airport") + ":" + q.Get("flightType") {
			case "MAD:S":
				_, _ = w.Write([]byte(sampleMADDeparturesJSON))
			case "MAD:L":
				_, _ = w.Write([]byte(sampleMADArrivalsJSON))
			case "LPA:S":
				_, _ = w.Write([]byte(sampleLPADeparturesJSON))
			default:
				_, _ = w.Write([]byte(`[]`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	fixedNow := func() time.Time {
		return time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)
	}
	client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0), WithNowFunc(fixedNow))
	ctx := context.Background()

	t.Run("airports filter and ambiguity resolution", func(t *testing.T) {
		aps, err := client.Airports(ctx, "malaga")
		if err != nil || len(aps) != 1 || aps[0].IATA != "AGP" || aps[0].Timezone != "Europe/Madrid" {
			t.Fatalf("unexpected malaga search: %v %+v", err, aps)
		}
		lpa, err := client.ResolveAirport(ctx, "GCLP")
		if err != nil || lpa.IATA != "LPA" || lpa.Timezone != "Atlantic/Canary" {
			t.Fatalf("expected LPA with Atlantic/Canary, got %v %+v", err, lpa)
		}
		_, err = client.ResolveAirport(ctx, "madrid")
		var amb *AmbiguousMatchError
		if !errors.As(err, &amb) || amb.TotalMatches != 2 {
			t.Fatalf("expected AmbiguousMatchError for madrid, got %v", err)
		}
	})

	t.Run("departures scrub literal null, compute delay, preserve unknown status honestly", func(t *testing.T) {
		board, err := client.Departures(ctx, "MAD", BoardOptions{})
		if err != nil {
			t.Fatalf("Departures failed: %v", err)
		}
		if board.ScheduleWindow != "2_days" || board.Count != 4 {
			t.Fatalf("unexpected board: window=%s count=%d", board.ScheduleWindow, board.Count)
		}
		// Sorted chronologically: 11:15 FR8345, 12:20 IB0339, 15:05 DL6761, 16:00 IB9999.
		fr := board.Flights[0]
		if fr.FlightCode != "FR8345" || fr.DelayMinutes != nil || fr.EstimatedAt != "" || fr.CheckinCounters != "356-362" || fr.Status != "scheduled" {
			t.Fatalf("unexpected FR8345 normalization: %+v", fr)
		}
		ib := board.Flights[1]
		if ib.FlightCode != "IB0339" || ib.DelayMinutes == nil || *ib.DelayMinutes != 160 || ib.CheckinCounters != "" || ib.Gate != "S46" || len(ib.Gates) != 2 || ib.Status != "gate_closed" {
			t.Fatalf("unexpected IB0339 normalization: %+v", ib)
		}
		if !strings.HasSuffix(ib.ScheduledAt, "+01:00") {
			t.Fatalf("expected Europe/Madrid +01:00 offset, got %s", ib.ScheduledAt)
		}
		dl := board.Flights[2]
		if dl.Terminal != "" || dl.Status != "gate_closed" || !dl.KnownStatus {
			t.Fatalf("expected literal null terminal scrubbed and CLS mapped to gate_closed: %+v", dl)
		}
		unk := board.Flights[3]
		if unk.Status != "unknown" || unk.KnownStatus || unk.RawStatus != "ZZZ" || unk.CheckinCounters != "801" {
			t.Fatalf("expected honest unknown status for ZZZ: %+v", unk)
		}
		if len(board.Warnings) == 0 {
			t.Fatalf("expected warning for unmapped status code")
		}
	})

	t.Run("Canary Islands timezone uses Atlantic/Canary (UTC+0 in winter)", func(t *testing.T) {
		board, err := client.Departures(ctx, "LPA", BoardOptions{})
		if err != nil || len(board.Flights) != 1 {
			t.Fatalf("LPA departures failed: %v %+v", err, board)
		}
		if !strings.HasSuffix(board.Flights[0].ScheduledAt, "Z") {
			t.Fatalf("expected Atlantic/Canary winter Z offset, got %s", board.Flights[0].ScheduledAt)
		}
	})

	t.Run("flight lookup normalizes leading zeros and IATA/ICAO prefixes", func(t *testing.T) {
		for _, q := range []string{"IB339", "ib0339", "IBE339", "IB 339", "339"} {
			res, err := client.Flight(ctx, "MAD", q, FlightQueryOptions{Type: "departures"})
			if err != nil || res.Count != 1 || res.Flights[0].FlightCode != "IB0339" {
				t.Fatalf("flight query %q failed: err=%v res=%+v", q, err, res)
			}
		}
	})

	t.Run("date beyond tomorrow triggers full schedule fetch automatically", func(t *testing.T) {
		sawFullSchedule.Store(false)
		board, err := client.Departures(ctx, "MAD", BoardOptions{Date: "2026-12-22"})
		if err != nil {
			t.Fatalf("future date departures failed: %v", err)
		}
		if !sawFullSchedule.Load() || board.ScheduleWindow != "full" {
			t.Fatalf("expected full schedule fetch for date > tomorrow")
		}
	})

	t.Run("airport status aggregates departures and arrivals accurately", func(t *testing.T) {
		st, err := client.AirportStatus(ctx, "MAD", "2026-12-17")
		if err != nil {
			t.Fatalf("AirportStatus failed: %v", err)
		}
		if st.Departures.Total != 4 || st.Arrivals.Total != 1 || st.TotalFlights != 5 {
			t.Fatalf("unexpected totals: %+v", st)
		}
		if st.Departures.Delayed15MinCount != 2 || st.Departures.WithDelayData != 3 || st.Departures.MaxDelayMinutes == nil || *st.Departures.MaxDelayMinutes != 160 {
			t.Fatalf("unexpected departure delay stats: %+v", st.Departures)
		}
		if st.Coverage != "rolling_window_snapshot" || st.CountingUnit != "marketing_flight_codes" || len(st.Warnings) == 0 {
			t.Fatalf("expected rolling snapshot metadata and warning: %+v", st)
		}
		if st.Arrivals.MaxDelayMinutes == nil || *st.Arrivals.MaxDelayMinutes != 421 {
			t.Fatalf("unexpected arrival delay stats: %+v", st.Arrivals)
		}
	})
}

func TestClientSecurityValidationAndResilience(t *testing.T) {
	t.Run("ValidateLoopbackBaseURL strict boundaries", func(t *testing.T) {
		for _, bad := range []string{
			"",
			"https://www.aena.es",
			"http://user:pass@127.0.0.1:8080",
			"http://127.0.0.1:8080?x=1",
			"http://127.0.0.1:8080?",
			"http://127.0.0.1:8080#",
			"http://127.0.0.1:/",
			"http://127.0.0.1:99999",
			"ftp://127.0.0.1:8080",
			"http://[::1%25eth0]:8080",
		} {
			if _, err := ValidateLoopbackBaseURL(bad); err == nil {
				t.Fatalf("expected error for invalid base URL %q", bad)
			}
		}
		for _, good := range []string{
			"http://127.0.0.1:8787",
			"http://localhost:8787/",
			"http://[::1]:8787",
		} {
			if _, err := ValidateLoopbackBaseURL(good); err != nil {
				t.Fatalf("expected valid loopback URL %q, got %v", good, err)
			}
		}
	})

	t.Run("pre-IO filter validation makes zero HTTP requests", func(t *testing.T) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0))

		cases := []BoardOptions{
			{Date: "2026-02-30"},
			{FromTime: "25:00"},
			{FromTime: "14:00", UntilTime: "12:00"},
			{Status: "not_a_status"},
			{Limit: -1},
		}
		for _, opts := range cases {
			_, err := client.Departures(context.Background(), "MAD", opts)
			var valErr *ValidationError
			if !errors.As(err, &valErr) {
				t.Fatalf("opts %+v expected ValidationError, got %v", opts, err)
			}
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 HTTP requests on invalid options, got %d", hits.Load())
		}
	})

	t.Run("429 no retry, malformed redirect no retry and no URL leak, Retry-After overflow safe", func(t *testing.T) {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			switch r.URL.Query().Get("mode") {
			case "429":
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
			case "badredir":
				w.Header().Set("Location", "/bad%ZZ?secret=canary123")
				w.WriteHeader(http.StatusFound)
			case "huge503":
				w.Header().Set("Retry-After", "9223372037")
				w.WriteHeader(http.StatusServiceUnavailable)
			case "text500":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(" HTTP/1.1 500 Internal Server Error"))
			}
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0))

		// 429 must not retry.
		calls.Store(0)
		_, err := client.getJSONArray(context.Background(), srv.URL+"/?mode=429", "test")
		var upErr *UpstreamError
		if !errors.As(err, &upErr) || !upErr.Blocked || calls.Load() != 1 {
			t.Fatalf("expected blocked single attempt on 429, err=%v calls=%d", err, calls.Load())
		}

		// Malformed redirect must not retry and must not leak canary123.
		calls.Store(0)
		_, err = client.getJSONArray(context.Background(), srv.URL+"/?mode=badredir", "test")
		if err == nil || strings.Contains(err.Error(), "canary123") || calls.Load() != 1 {
			t.Fatalf("malformed redirect leaked or retried: err=%v calls=%d", err, calls.Load())
		}

		// Huge Retry-After must not wrap into immediate retry.
		calls.Store(0)
		_, err = client.getJSONArray(context.Background(), srv.URL+"/?mode=huge503", "test")
		if err == nil || calls.Load() != 1 {
			t.Fatalf("huge Retry-After wrapped into retry: err=%v calls=%d", err, calls.Load())
		}

		// AENA HTTP 200 text error must fail cleanly.
		_, err = client.getJSONArray(context.Background(), srv.URL+"/?mode=text500", "test")
		if err == nil {
			t.Fatal("expected error for HTTP 200 text error payload")
		}
	})

	t.Run("cache deep copy under concurrent callers", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(sampleAirportsJSON))
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0))

		var wg sync.WaitGroup
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				aps, err := client.Airports(context.Background(), "")
				if err != nil || len(aps) == 0 {
					t.Errorf("Airports failed: %v", err)
					return
				}
				aps[0].Name = "MUTATED"
			}()
		}
		wg.Wait()
		aps, err := client.Airports(context.Background(), "")
		if err != nil || aps[0].Name == "MUTATED" {
			t.Fatalf("cache was mutated by caller: %+v", aps)
		}
	})

	t.Run("ParseExactJSONInt64 rejects float precision loss and underflow", func(t *testing.T) {
		if v, err := ParseExactJSONInt64([]byte("1.0")); err != nil || v != 1 {
			t.Fatalf("1.0 failed: %d %v", v, err)
		}
		if v, err := ParseExactJSONInt64([]byte("1e2")); err != nil || v != 100 {
			t.Fatalf("1e2 failed: %d %v", v, err)
		}
		for _, bad := range []string{"1e20", "500.0000000000000001", "-1e-500", "+1", `"1"`, "01", "1.", "1_0.0"} {
			if v, err := ParseExactJSONInt64([]byte(bad)); err == nil {
				t.Fatalf("expected error for %s, got %d", bad, v)
			}
		}
	})
}

func TestClientAuditRegressions(t *testing.T) {
	fixedNow := func() time.Time {
		return time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)
	}

	t.Run("H1 out-of-horizon date returns NotFoundError while empty in-horizon returns 0", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pagename") == "AENA_InfoAeropuertos" {
				_, _ = w.Write([]byte(sampleAirportsJSON))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0), WithNowFunc(fixedNow))

		for _, d := range []string{"2026-12-16", "2027-01-30"} {
			_, err := client.AirportStatus(context.Background(), "MAD", d)
			var nf *NotFoundError
			if !errors.As(err, &nf) {
				t.Fatalf("date %s expected NotFoundError, got %v", d, err)
			}
		}
		// Empty airport inside horizon (RJ2 today) returns 0 flights cleanly with rolling warning.
		st, err := client.AirportStatus(context.Background(), "RJ2", "2026-12-17")
		if err != nil || st.TotalFlights != 0 || st.Coverage != "rolling_window_snapshot" {
			t.Fatalf("RJ2 in-horizon empty status failed: err=%v st=%+v", err, st)
		}
	})

	t.Run("H2 overlapping marketing keys reconciled and conflicting estimates flagged", func(t *testing.T) {
		raw := `[
			{"numVuelo":"025","iataAena":"MAD","fecha":"19/12/2026","horaProgramada":"03:05:00","fechaEstimada":"19/12/2026","horaEstimada":"03:05:00","iataOtro":"VVI","estado":"","tipoVuelo":"S","terminal":"","tipoAeronave":"788","ciudadIataOtro":"SANTA CRUZ","compania":"AEA","iataCompania":"UX","oaciCompania":"AEA","nombreCompania":"Air Europa"},
			{"numVuelo":"025","iataAena":"MAD","fecha":"19/12/2026","horaProgramada":"03:05:00","fechaEstimada":"19/12/2026","horaEstimada":"03:05:00","iataOtro":"VVI","estado":"SCH","tipoVuelo":"S","terminal":"T1","tipoAeronave":"B788","ciudadIataOtro":"SANTA CRUZ","compania":"AEA","iataCompania":"UX","oaciCompania":"AEA","nombreCompania":"Air Europa"},
			{"numVuelo":"3133","iataAena":"MAD","fecha":"19/12/2026","horaProgramada":"08:50:00","fechaEstimada":"19/12/2026","horaEstimada":"08:55:00","iataOtro":"AGP","estado":"SCH","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","ciudadIataOtro":"MALAGA","compania":"VLG","iataCompania":"VY","oaciCompania":"VLG","nombreCompania":"Vueling"},
			{"numVuelo":"3133","iataAena":"MAD","fecha":"19/12/2026","horaProgramada":"08:50:00","fechaEstimada":"19/12/2026","horaEstimada":"08:50:00","iataOtro":"AGP","estado":"","tipoVuelo":"S","terminal":"T4","tipoAeronave":"320","ciudadIataOtro":"MALAGA","compania":"VLG","iataCompania":"VY","oaciCompania":"VLG","nombreCompania":"Vueling"}
		]`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pagename") == "AENA_InfoAeropuertos" {
				_, _ = w.Write([]byte(sampleAirportsJSON))
				return
			}
			_, _ = w.Write([]byte(raw))
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0), WithNowFunc(fixedNow))

		board, err := client.Departures(context.Background(), "MAD", BoardOptions{Date: "2026-12-19"})
		if err != nil {
			t.Fatalf("Departures failed: %v", err)
		}
		if board.Count != 2 || board.DuplicatesReconciled != 2 {
			t.Fatalf("expected 2 reconciled flights and 2 duplicates_reconciled, got count=%d dups=%d", board.Count, board.DuplicatesReconciled)
		}
		if board.Flights[0].Aircraft != "B788" || board.Flights[0].Terminal != "T1" || board.Flights[0].DuplicateRowsMerged != 1 {
			t.Fatalf("expected richer UX025 record selected: %+v", board.Flights[0])
		}
		if !board.Flights[1].ConflictingEstimates || len(board.Flights[1].AlternativeEstimatedAt) != 1 {
			t.Fatalf("expected conflicting estimate flagged on VY3133: %+v", board.Flights[1])
		}
	})

	t.Run("H3 recovered IATA alias from codigosCompania and M1 flight suffix normalization", func(t *testing.T) {
		raw := `[
			{"numVuelo":"7473","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"14:45:00","fechaEstimada":"17/12/2026","horaEstimada":"14:45:00","iataOtro":"VGO","estado":"SCH","tipoVuelo":"S","codigosCompania":"JU,ASL,JU,ASL,ASL,ASL","terminal":"T1","tipoAeronave":"A320","ciudadIataOtro":"VIGO","compania":"ASL","iataCompania":"","oaciCompania":"","nombreCompania":"Air Serbia"},
			{"numVuelo":"0415S","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"14:55:00","fechaEstimada":"17/12/2026","horaEstimada":"14:55:00","iataOtro":"BCN","estado":"SCH","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","ciudadIataOtro":"BARCELONA","compania":"IBE","iataCompania":"IB","oaciCompania":"IBE","nombreCompania":"Iberia"},
			{"numVuelo":"0415","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"14:55:00","fechaEstimada":"17/12/2026","horaEstimada":"14:55:00","iataOtro":"BCN","estado":"SCH","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","ciudadIataOtro":"BARCELONA","compania":"IBE","iataCompania":"IB","oaciCompania":"IBE","nombreCompania":"Iberia"}
		]`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pagename") == "AENA_InfoAeropuertos" {
				_, _ = w.Write([]byte(sampleAirportsJSON))
				return
			}
			_, _ = w.Write([]byte(raw))
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0), WithNowFunc(fixedNow))

		// H3: both JU7473 and ASL7473 match, plus --airline JU works!
		for _, q := range []string{"JU7473", "ASL7473"} {
			res, err := client.Flight(context.Background(), "MAD", q, FlightQueryOptions{Type: "departures"})
			if err != nil || res.Count != 1 || res.Flights[0].AirlineIATA != "JU" || res.Flights[0].AirlineIATASource != "codigos_compania" {
				t.Fatalf("H3 flight %q failed: err=%v res=%+v", q, err, res)
			}
		}
		b, err := client.Departures(context.Background(), "MAD", BoardOptions{Airline: "JU"})
		if err != nil || b.Count != 1 {
			t.Fatalf("H3 --airline JU failed: err=%v count=%d", err, b.Count)
		}

		// M1: IB415S, IB0415S, IBE0415S match ONLY IB0415S (never IB0415).
		for _, q := range []string{"IB415S", "IB0415S", "IBE0415S"} {
			res, err := client.Flight(context.Background(), "MAD", q, FlightQueryOptions{Type: "departures"})
			if err != nil || res.Count != 1 || res.Flights[0].FlightCode != "IB0415S" {
				t.Fatalf("M1 suffix query %q failed: err=%v res=%+v", q, err, res)
			}
		}
		resPlain, err := client.Flight(context.Background(), "MAD", "IB415", FlightQueryOptions{Type: "departures"})
		if err != nil || resPlain.Count != 1 || resPlain.Flights[0].FlightCode != "IB0415" {
			t.Fatalf("M1 plain IB415 matched suffix: err=%v res=%+v", err, resPlain)
		}
	})

	t.Run("M3 signed clock and punctuation-only queries fail pre-IO", func(t *testing.T) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0))

		for _, badTime := range []string{"+1:00", "01:-0", "-0:59", "01:+2"} {
			if _, err := ValidateClockTime(badTime); err == nil {
				t.Fatalf("expected error for signed clock %q", badTime)
			}
		}
		if _, err := client.Departures(context.Background(), "!!!", BoardOptions{}); err == nil {
			t.Fatal("expected ValidationError for punctuation-only airport")
		}
		if _, err := client.Flight(context.Background(), "MAD", "!!!", FlightQueryOptions{}); err == nil {
			t.Fatal("expected ValidationError for punctuation-only flight")
		}
		if _, err := client.Departures(context.Background(), "MAD", BoardOptions{OtherAirport: "???"}); err == nil {
			t.Fatal("expected ValidationError for punctuation-only OtherAirport")
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls for M3 invalid inputs, got %d", hits.Load())
		}
	})

	t.Run("M4 nonexistent DST gap rejected, autumn fold omits delay, M5 exact 900s and cancelled excluded from delay", func(t *testing.T) {
		raw := `[
			{"numVuelo":"100","iataAena":"MAD","fecha":"29/03/2026","horaProgramada":"02:30:00","fechaEstimada":"29/03/2026","horaEstimada":"03:40:00","iataOtro":"BCN","estado":"SCH","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
			{"numVuelo":"101","iataAena":"MAD","fecha":"25/10/2026","horaProgramada":"02:10:00","fechaEstimada":"25/10/2026","horaEstimada":"02:25:00","iataOtro":"BCN","estado":"SCH","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
			{"numVuelo":"102","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"12:14:30","iataOtro":"BCN","estado":"HOR","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
			{"numVuelo":"103","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"12:02:00","iataOtro":"BCN","estado":"RET","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
			{"numVuelo":"104","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"17:35:00","iataOtro":"BCN","estado":"CAN","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
		]`
		var parsed []rawFlight
		_ = decodeRawFlightsForTest(t, raw, &parsed)
		ap := Airport{IATA: "MAD", ICAO: "LEMD", Timezone: tzMadrid}
		flights, _, warnings, err := normalizeFlights(ap, "S", parsed)
		if err != nil {
			t.Fatalf("normalizeFlights failed: %v", err)
		}
		// IB100 (nonexistent 29/03 02:30) skipped -> 4 flights left.
		if len(flights) != 4 || len(warnings) == 0 {
			t.Fatalf("expected 4 flights (nonexistent DST gap skipped) and warnings, got %d %v", len(flights), warnings)
		}
		// IB101 (autumn fold 25/10 02:10) has AmbiguousLocalTime=true and DelayMinutes=nil.
		var foundFold bool
		for _, f := range flights {
			if f.FlightCode == "IB101" {
				foundFold = true
				if !f.AmbiguousLocalTime || f.DelayMinutes != nil {
					t.Fatalf("expected autumn fold IB101 to omit DelayMinutes: %+v", f)
				}
			}
		}
		if !foundFold {
			t.Fatal("IB101 not found")
		}
		// M5: on 2026-12-17: IB102 (+14m30s = 870s < 900s), IB103 (RET +2m), IB104 (CAN +335m excluded from delay stats).
		st := computeDirectionStats(flights, "2026-12-17")
		if st.Delayed15MinCount != 0 || st.ReportedDelayedStatusCount != 1 || st.CancelledCount != 1 || st.WithDelayData != 2 {
			t.Fatalf("M5 stats mismatch: %+v", st)
		}
	})

	t.Run("L1 Unicode localhost, unbracketed IPv6, cross-scheme redirect, NBSP body, L3 cache race, L7 NPR/NSR", func(t *testing.T) {
		for _, bad := range []string{"http://localho\u017ft:9090", "http://::1:8080"} {
			if _, err := ValidateLoopbackBaseURL(bad); err == nil {
				t.Fatalf("L1 expected rejection of %q", bad)
			}
		}

		// L1: HTTP -> HTTPS scheme redirect blocked on attempt 1 + NBSP-wrapped array rejected.
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			switch r.URL.Query().Get("mode") {
			case "upgrade":
				w.Header().Set("Location", "https://"+r.Host+"/target")
				w.WriteHeader(http.StatusFound)
			case "nbsp":
				_, _ = w.Write([]byte("\xc2\xa0[]"))
			}
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0))

		calls.Store(0)
		if _, err := client.getJSONArray(context.Background(), srv.URL+"/?mode=upgrade", "test"); err == nil || calls.Load() != 1 {
			t.Fatalf("L1 cross-scheme redirect should fail without retry: err=%v calls=%d", err, calls.Load())
		}
		if _, err := client.getJSONArray(context.Background(), srv.URL+"/?mode=nbsp", "test"); err == nil {
			t.Fatal("L1 NBSP-wrapped JSON array must be rejected")
		}

		// L3: earlier 200 still caches even when a later concurrent miss gets 429.
		req1Started := make(chan struct{})
		releaseReq1 := make(chan struct{})
		var reqCount atomic.Int64
		cacheSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := reqCount.Add(1)
			if n == 1 {
				close(req1Started)
				<-releaseReq1
				_, _ = w.Write([]byte(sampleAirportsJSON))
				return
			}
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		t.Cleanup(cacheSrv.Close)
		cacheClient := NewClient(WithBaseURL(cacheSrv.URL), WithHTTPClient(cacheSrv.Client()), WithRetryDelay(0))
		done1 := make(chan error, 1)
		go func() {
			_, err := cacheClient.Airports(context.Background(), "")
			done1 <- err
		}()
		<-req1Started
		if _, err := cacheClient.Airports(context.Background(), ""); err == nil {
			t.Fatal("expected 429 on req 2")
		}
		close(releaseReq1)
		if err := <-done1; err != nil {
			t.Fatalf("req 1 failed: %v", err)
		}
		// 3rd call must hit the cache (no 3rd HTTP request).
		if _, err := cacheClient.Airports(context.Background(), ""); err != nil || reqCount.Load() != 2 {
			t.Fatalf("L3 expected cache hit after earlier success, err=%v reqCount=%d", err, reqCount.Load())
		}

		// L7: NPR/NSR preserve /route nuance.
		if _, lbl, ok := NormalizeStatus("NPR"); !ok || lbl != "New gate/route" {
			t.Fatalf("L7 NPR label got %q", lbl)
		}
		if _, lbl, ok := NormalizeStatus("NSR"); !ok || lbl != "New lounge/route" {
			t.Fatalf("L7 NSR label got %q", lbl)
		}

		// M6: default HTTP client does not clamp caller-raised deadlines at 25s.
		defClient := NewClient()
		if defClient.httpClient.Timeout != 0 {
			t.Fatalf("M6 expected httpClient.Timeout==0 so caller ctx deadline governs, got %v", defClient.httpClient.Timeout)
		}
	})
}

func TestMaintainerReviewRegressions(t *testing.T) {
	fixedNow := func() time.Time {
		return time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)
	}

	t.Run("empty estado is unspecified with known_status false, not Scheduled", func(t *testing.T) {
		cases := []struct {
			name       string
			raw        string
			wantStatus string
			wantLabel  string
			wantKnown  bool
		}{
			{name: "empty string", raw: "", wantStatus: "unspecified", wantLabel: "Unspecified", wantKnown: false},
			{name: "whitespace only", raw: "   ", wantStatus: "unspecified", wantLabel: "Unspecified", wantKnown: false},
			{name: "literal null", raw: "null", wantStatus: "unspecified", wantLabel: "Unspecified", wantKnown: false},
			{name: "SCH stays scheduled known", raw: "SCH", wantStatus: "scheduled", wantLabel: "Scheduled", wantKnown: true},
			{name: "INI stays scheduled known", raw: "INI", wantStatus: "scheduled", wantLabel: "Scheduled", wantKnown: true},
			{name: "unmapped code stays unknown", raw: "ZZZ", wantStatus: "unknown", wantLabel: "ZZZ", wantKnown: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st, lbl, known := NormalizeStatus(tc.raw)
				if st != tc.wantStatus || lbl != tc.wantLabel || known != tc.wantKnown {
					t.Fatalf("NormalizeStatus(%q) = (%q, %q, %v), want (%q, %q, %v)",
						tc.raw, st, lbl, known, tc.wantStatus, tc.wantLabel, tc.wantKnown)
				}
			})
		}

		// Filter validation accepts "unspecified".
		if err := ValidateBoardOptions(BoardOptions{Status: "unspecified"}); err != nil {
			t.Fatalf("expected status=unspecified to be valid, got %v", err)
		}

		// Batch with present empty estado succeeds with known_status=false and warning.
		rawEmptyEstado := `[
			{"numVuelo":"100","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"null","horaEstimada":"null","iataOtro":"BCN","estado":"","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
		]`
		var parsed []rawFlight
		if err := decodeRawFlightsForTest(t, rawEmptyEstado, &parsed); err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		ap := Airport{IATA: "MAD", ICAO: "LEMD", Name: "Madrid-Barajas", Timezone: tzMadrid}
		flights, _, warnings, err := normalizeFlights(ap, "S", parsed)
		if err != nil {
			t.Fatalf("normalizeFlights with empty estado failed: %v", err)
		}
		if len(flights) != 1 || flights[0].Status != "unspecified" || flights[0].StatusLabel != "Unspecified" || flights[0].KnownStatus {
			t.Fatalf("expected unspecified/known=false for empty estado, got %+v", flights)
		}
		joinedWarn := strings.Join(warnings, " | ")
		if !strings.Contains(joinedWarn, "unspecified") {
			t.Fatalf("expected unspecified status warning, got %v", warnings)
		}
	})

	t.Run("missing estado key across all rows returns UpstreamError (schema drift)", func(t *testing.T) {
		rawRenamed := `[
			{"numVuelo":"100","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","statusVuelo":"CAN","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
			{"numVuelo":"101","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"13:00:00","iataOtro":"BCN","statusVuelo":"HOR","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
		]`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pagename") == "AENA_InfoAeropuertos" {
				_, _ = w.Write([]byte(sampleAirportsJSON))
				return
			}
			_, _ = w.Write([]byte(rawRenamed))
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0), WithNowFunc(fixedNow))

		_, err := client.Departures(context.Background(), "MAD", BoardOptions{})
		var upErr *UpstreamError
		if !errors.As(err, &upErr) || !strings.Contains(err.Error(), "estado") {
			t.Fatalf("expected UpstreamError mentioning estado on missing key, got %v", err)
		}
		_, err = client.AirportStatus(context.Background(), "MAD", "2026-12-17")
		if !errors.As(err, &upErr) {
			t.Fatalf("expected AirportStatus UpstreamError on missing estado key, got %v", err)
		}
	})

	t.Run("conflicting duplicate statuses never bury CAN and surface conflicts", func(t *testing.T) {
		cases := []struct {
			name            string
			rawJSON         string
			wantStatus      string
			wantRawStatus   string
			wantConflict    bool
			wantAltContains string
			wantCancelled   int
			wantConflictCnt int
		}{
			{
				name: "sparse CAN vs rich HOR (HOR first) preserves cancelled and records conflict",
				rawJSON: `[
					{"numVuelo":"500","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"12:05:00","iataOtro":"BCN","estado":"HOR","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","puertaPrimera":"J50","mostradorDesde":"801","mostradorHasta":"810","compania":"IBE","iataCompania":"IB","nombreCompania":"Iberia"},
					{"numVuelo":"500","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"null","horaEstimada":"null","iataOtro":"BCN","estado":"CAN","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
				]`,
				wantStatus:      "cancelled",
				wantRawStatus:   "CAN",
				wantConflict:    true,
				wantAltContains: "on_time (HOR)",
				wantCancelled:   1,
				wantConflictCnt: 1,
			},
			{
				name: "sparse CAN vs rich HOR (CAN first) preserves cancelled and records conflict",
				rawJSON: `[
					{"numVuelo":"500","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"null","horaEstimada":"null","iataOtro":"BCN","estado":"CAN","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
					{"numVuelo":"500","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"12:05:00","iataOtro":"BCN","estado":"HOR","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","puertaPrimera":"J50","mostradorDesde":"801","mostradorHasta":"810","compania":"IBE","iataCompania":"IB","nombreCompania":"Iberia"}
				]`,
				wantStatus:      "cancelled",
				wantRawStatus:   "CAN",
				wantConflict:    true,
				wantAltContains: "on_time (HOR)",
				wantCancelled:   1,
				wantConflictCnt: 1,
			},
			{
				name: "sparse DES vs rich HOR preserves diverted and records conflict",
				rawJSON: `[
					{"numVuelo":"501","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"12:05:00","iataOtro":"BCN","estado":"HOR","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","puertaPrimera":"J50","compania":"IBE","iataCompania":"IB"},
					{"numVuelo":"501","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"DES","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
				]`,
				wantStatus:      "diverted",
				wantRawStatus:   "DES",
				wantConflict:    true,
				wantAltContains: "on_time (HOR)",
				wantCancelled:   0,
				wantConflictCnt: 1,
			},
			{
				name: "rich HOR vs sparse RET keeps HOR and records status conflict",
				rawJSON: `[
					{"numVuelo":"502","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"12:00:00","iataOtro":"BCN","estado":"HOR","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A320","puertaPrimera":"J50","compania":"IBE","iataCompania":"IB"},
					{"numVuelo":"502","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"RET","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
				]`,
				wantStatus:      "on_time",
				wantRawStatus:   "HOR",
				wantConflict:    true,
				wantAltContains: "delayed (RET)",
				wantCancelled:   0,
				wantConflictCnt: 1,
			},
			{
				name: "empty estado vs SCH fills SCH without false-positive conflict",
				rawJSON: `[
					{"numVuelo":"503","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
					{"numVuelo":"503","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"SCH","tipoVuelo":"S","terminal":"T4","compania":"IBE","iataCompania":"IB"}
				]`,
				wantStatus:      "scheduled",
				wantRawStatus:   "SCH",
				wantConflict:    false,
				wantCancelled:   0,
				wantConflictCnt: 0,
			},
			{
				name: "INI vs SCH normalize to same scheduled status without conflict",
				rawJSON: `[
					{"numVuelo":"504","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"INI","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"},
					{"numVuelo":"504","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"SCH","tipoVuelo":"S","terminal":"T4","compania":"IBE","iataCompania":"IB"}
				]`,
				wantStatus:      "scheduled",
				wantRawStatus:   "SCH",
				wantConflict:    false,
				wantCancelled:   0,
				wantConflictCnt: 0,
			},
			{
				name: "CAN vs DES prioritizes cancelled and records diverted alternative",
				rawJSON: `[
					{"numVuelo":"505","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","fechaEstimada":"17/12/2026","horaEstimada":"12:10:00","iataOtro":"BCN","estado":"DES","tipoVuelo":"S","terminal":"T4","puertaPrimera":"J50","compania":"IBE","iataCompania":"IB"},
					{"numVuelo":"505","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"CAN","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
				]`,
				wantStatus:      "cancelled",
				wantRawStatus:   "CAN",
				wantConflict:    true,
				wantAltContains: "diverted (DES)",
				wantCancelled:   1,
				wantConflictCnt: 1,
			},
			{
				name: "two distinct unmapped raw statuses record conflict",
				rawJSON: `[
					{"numVuelo":"506","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"XXX","tipoVuelo":"S","terminal":"T4","compania":"IBE","iataCompania":"IB"},
					{"numVuelo":"506","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:00:00","iataOtro":"BCN","estado":"ZZZ","tipoVuelo":"S","compania":"IBE","iataCompania":"IB"}
				]`,
				wantStatus:      "unknown",
				wantRawStatus:   "XXX",
				wantConflict:    true,
				wantAltContains: "unknown (ZZZ)",
				wantCancelled:   0,
				wantConflictCnt: 1,
			},
		}

		ap := Airport{IATA: "MAD", ICAO: "LEMD", Name: "Madrid-Barajas", Timezone: tzMadrid}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var parsed []rawFlight
				if err := decodeRawFlightsForTest(t, tc.rawJSON, &parsed); err != nil {
					t.Fatalf("decode failed: %v", err)
				}
				flights, dups, warnings, err := normalizeFlights(ap, "S", parsed)
				if err != nil {
					t.Fatalf("normalizeFlights failed: %v", err)
				}
				if len(flights) != 1 || dups != 1 {
					t.Fatalf("expected 1 reconciled flight and dups=1, got len=%d dups=%d", len(flights), dups)
				}
				f := flights[0]
				if f.Status != tc.wantStatus || f.RawStatus != tc.wantRawStatus {
					t.Fatalf("got status=%q(%q), want %q(%q)", f.Status, f.RawStatus, tc.wantStatus, tc.wantRawStatus)
				}
				if f.ConflictingStatuses != tc.wantConflict {
					t.Fatalf("got ConflictingStatuses=%v, want %v (flight=%+v)", f.ConflictingStatuses, tc.wantConflict, f)
				}
				if tc.wantConflict {
					if !strings.Contains(strings.Join(f.AlternativeStatuses, ","), tc.wantAltContains) {
						t.Fatalf("expected AlternativeStatuses to contain %q, got %v", tc.wantAltContains, f.AlternativeStatuses)
					}
					if !strings.Contains(strings.Join(f.QualityNotes, ","), "conflicting_duplicate_statuses") {
						t.Fatalf("expected QualityNotes to contain conflicting_duplicate_statuses, got %v", f.QualityNotes)
					}
					if !strings.Contains(strings.Join(warnings, " | "), "conflicting statuses") {
						t.Fatalf("expected board warning for conflicting statuses, got %v", warnings)
					}
				} else if len(f.AlternativeStatuses) != 0 {
					t.Fatalf("expected no AlternativeStatuses, got %v", f.AlternativeStatuses)
				}

				st := computeDirectionStats(flights, "2026-12-17")
				if st.CancelledCount != tc.wantCancelled || st.StatusConflictCount != tc.wantConflictCnt {
					t.Fatalf("stats mismatch: got cancelled=%d conflicts=%d, want %d/%d",
						st.CancelledCount, st.StatusConflictCount, tc.wantCancelled, tc.wantConflictCnt)
				}
			})
		}
	})

	t.Run("empty [] upstream board emits explicit warning on departures, arrivals, and status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pagename") == "AENA_InfoAeropuertos" {
				_, _ = w.Write([]byte(sampleAirportsJSON))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		}))
		t.Cleanup(srv.Close)
		client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetryDelay(0), WithNowFunc(fixedNow))

		board, err := client.Departures(context.Background(), "RJ2", BoardOptions{})
		if err != nil {
			t.Fatalf("Departures failed: %v", err)
		}
		if board.Count != 0 || !strings.Contains(strings.Join(board.Warnings, " | "), "empty departure list ([])") {
			t.Fatalf("expected empty list warning on board, got count=%d warnings=%v", board.Count, board.Warnings)
		}

		st, err := client.AirportStatus(context.Background(), "RJ2", "2026-12-17")
		if err != nil {
			t.Fatalf("AirportStatus failed: %v", err)
		}
		joined := strings.Join(st.Warnings, " | ")
		if !strings.Contains(joined, "empty departure list ([])") || !strings.Contains(joined, "empty arrival list ([])") {
			t.Fatalf("expected empty list warnings on status, got %v", st.Warnings)
		}
	})

	t.Run("missing oaci uses Canary IATA fallback and refuses to guess unknown airports", func(t *testing.T) {
		for _, canaryIATA := range []string{"LPA", "TFS", "TFN", "ACE", "FUE", "SPC", "GMZ", "VDE"} {
			tz, loc, err := AirportTimezone(canaryIATA, "")
			if err != nil || tz != tzCanary || loc == nil {
				t.Fatalf("Canary airport %s without oaci must resolve to Atlantic/Canary, got tz=%q loc=%v err=%v", canaryIATA, tz, loc, err)
			}
		}
		if tz, _, err := AirportTimezone("MAD", ""); err != nil || tz != tzMadrid {
			t.Fatalf("MAD without oaci should resolve to Europe/Madrid, got tz=%q err=%v", tz, err)
		}
		if _, _, err := AirportTimezone("XYZ", ""); err == nil {
			t.Fatal("unknown airport XYZ without oaci must return error instead of silently assuming Europe/Madrid")
		}
		if _, _, err := AirportTimezone("MAD", "XXYY"); err == nil {
			t.Fatal("unrecognized ICAO prefix XXYY must return error")
		}

		// Catalog with Canary airport missing oaci resolves Atlantic/Canary end-to-end.
		aps, err := normalizeAirports([]rawAirport{
			{IATA: "LPA", OACI: "", Nombre: "Gran Canaria", Ciudad: "Gran Canaria", Carto: "true"},
		})
		if err != nil || len(aps) != 1 || aps[0].Timezone != tzCanary {
			t.Fatalf("expected LPA without oaci to get Atlantic/Canary, got err=%v aps=%+v", err, aps)
		}
		// Catalog with unknown airport missing oaci returns UpstreamError.
		_, err = normalizeAirports([]rawAirport{
			{IATA: "XYZ", OACI: "", Nombre: "Mystery Field", Ciudad: "Nowhere", Carto: "false"},
		})
		var upErr *UpstreamError
		if !errors.As(err, &upErr) {
			t.Fatalf("expected UpstreamError for unknown airport missing oaci, got %v", err)
		}
	})

	t.Run("loopback transport disables environment proxy and canonicalizes host casing", func(t *testing.T) {
		got, err := ValidateLoopbackBaseURL("HTTP://LOCALHOST:8787/")
		if err != nil || got != "http://localhost:8787" {
			t.Fatalf("expected canonical http://localhost:8787, got %q err=%v", got, err)
		}
		got6, err := ValidateLoopbackBaseURL("http://[0:0:0:0:0:0:0:1]:8787/")
		if err != nil || got6 != "http://[::1]:8787" {
			t.Fatalf("expected canonical http://[::1]:8787, got %q err=%v", got6, err)
		}

		loopClient := NewClient(WithBaseURL("http://127.0.0.1:8787"))
		tr, ok := loopClient.httpClient.Transport.(*http.Transport)
		if !ok || tr.Proxy != nil {
			t.Fatalf("expected loopback client transport Proxy == nil, got %T (proxyNil=%v)", loopClient.httpClient.Transport, ok && tr.Proxy == nil)
		}

		pubClient := NewClient()
		pubTr, ok := pubClient.httpClient.Transport.(*http.Transport)
		if !ok || pubTr.Proxy == nil {
			t.Fatalf("expected public default client transport to preserve ProxyFromEnvironment")
		}
	})
}

func decodeRawFlightsForTest(t *testing.T, raw string, dst *[]rawFlight) error {
	t.Helper()
	return json.Unmarshal([]byte(raw), dst)
}

func TestClientLive(t *testing.T) {
	if os.Getenv("AENA_LIVE") != "1" {
		t.Skip("set AENA_LIVE=1 to run live integration tests against www.aena.es")
	}
	client := NewClient()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	aps, err := client.Airports(ctx, "")
	if err != nil {
		t.Fatalf("live Airports failed: %v", err)
	}
	if len(aps) < 40 {
		t.Fatalf("expected >=40 AENA airports, got %d", len(aps))
	}

	lpa, err := client.Departures(ctx, "LPA", BoardOptions{Limit: 10})
	if err != nil {
		t.Fatalf("live LPA Departures failed: %v", err)
	}
	if lpa.Airport.Timezone != "Atlantic/Canary" || lpa.Count == 0 {
		t.Fatalf("unexpected live LPA departures: %+v", lpa)
	}

	st, err := client.AirportStatus(ctx, "MAD", "")
	if err != nil {
		t.Fatalf("live MAD AirportStatus failed: %v", err)
	}
	if st.TotalFlights == 0 {
		t.Fatalf("expected >0 live flights at MAD today, got %+v", st)
	}
	t.Logf("live verified: %d airports, MAD today %d flights (dep=%d arr=%d), LPA tz=%s",
		len(aps), st.TotalFlights, st.Departures.Total, st.Arrivals.Total, lpa.Airport.Timezone)
}
