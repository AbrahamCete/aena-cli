package aena

import (
	"context"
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
		if st.Departures.DelayedCount != 2 || st.Departures.WithDelayData != 3 || st.Departures.MaxDelayMinutes == nil || *st.Departures.MaxDelayMinutes != 160 {
			t.Fatalf("unexpected departure delay stats: %+v", st.Departures)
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
		for _, bad := range []string{"1e20", "500.0000000000000001", "-1e-500", "+1", `"1"`} {
			if v, err := ParseExactJSONInt64([]byte(bad)); err == nil {
				t.Fatalf("expected error for %s, got %d", bad, v)
			}
		}
	})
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
