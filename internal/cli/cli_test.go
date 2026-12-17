package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbrahamCete/aena-cli/internal/aena"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("no space left on device")
}

func newTestServer(t *testing.T, hits *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		q := r.URL.Query()
		switch q.Get("pagename") {
		case "AENA_InfoAeropuertos":
			_, _ = w.Write([]byte(`[
				{"nombre":"Adolfo Suárez \u001b[31m\u202eMadrid-Barajas\u202c\u001b[0m","iata":"MAD","oaci":"LEMD","ciudad":"Madrid","carto":"true"},
				{"nombre":"Madrid-Cuatro Vientos","iata":"MCV","oaci":"LECU","ciudad":"Madrid","carto":"true"},
				{"nombre":"Gran Canaria","iata":"LPA","oaci":"GCLP","ciudad":"Gran Canaria","carto":"true"}
			]`))
		case "AENA_ConsultarVuelos":
			switch q.Get("airport") + ":" + q.Get("flightType") {
			case "MAD:S":
				_, _ = w.Write([]byte(`[
					{"numVuelo":"0339","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:20:00","fechaEstimada":"17/12/2026","horaEstimada":"15:00:00","iataOtro":"MCO","estado":"CER","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A333","puertaPrimera":"S46","puertaSegunda":"S45","mostradorDesde":"null","mostradorHasta":"null","ciudadIataOtro":"ORLANDO","compania":"IBE","iataCompania":"IB","oaciCompania":"IBE","nombreCompania":"Iberia"},
					{"numVuelo":"8345","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"11:15:00","fechaEstimada":"17/12/2026","horaEstimada":"11:15:00","iataOtro":"KRK","estado":"HOR","tipoVuelo":"S","terminal":"T1","tipoAeronave":"B38M","puertaPrimera":"B10","puertaSegunda":"null","mostradorDesde":"356","mostradorHasta":"362","ciudadIataOtro":"CRACOVIA","compania":"RYR","iataCompania":"FR","oaciCompania":"RYR","nombreCompania":"Ryanair"}
				]`))
			case "MAD:L":
				_, _ = w.Write([]byte(`[
					{"numVuelo":"5515","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"10:55:00","fechaEstimada":"17/12/2026","horaEstimada":"17:56:00","iataOtro":"KRK","estado":"FLY","tipoVuelo":"L","terminal":"T1","tipoAeronave":"B38M","cintaPrimera":"I212","cintaSegunda":"null","salaPrimera":"I002","salaSegunda":"null","ciudadIataOtro":"CRACOVIA","compania":"RYR","iataCompania":"FR","oaciCompania":"RYR","nombreCompania":"Ryanair"}
				]`))
			default:
				_, _ = w.Write([]byte(`[]`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runTestCLI(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	client := aena.NewClient(
		aena.WithBaseURL(srv.URL),
		aena.WithHTTPClient(srv.Client()),
		aena.WithRetryDelay(0),
		aena.WithNowFunc(func() time.Time { return time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC) }),
	)
	app := &App{
		Version: "0.1.0-test",
		Client:  client,
		Stdin:   strings.NewReader(""),
		Stdout:  &stdout,
		Stderr:  &stderr,
		RunMCP: func(ctx context.Context, c *aena.Client, in io.Reader, out io.Writer) error {
			_, _ = io.WriteString(out, "mcp-ok\n")
			return nil
		},
	}
	code := app.Run(context.Background(), args)
	return code, stdout.String(), stderr.String()
}

func TestCLICommandsSanitizationAndValidation(t *testing.T) {
	var hits atomic.Int64
	srv := newTestServer(t, &hits)

	t.Run("airports, departures, arrivals, flight, status, mcp, version, help", func(t *testing.T) {
		code, out, errOut := runTestCLI(t, srv, "airports", "--human")
		if code != ExitOK || errOut != "" || !strings.Contains(out, "Atlantic/Canary") {
			t.Fatalf("airports --human failed: code=%d err=%q out=%q", code, errOut, out)
		}
		if strings.ContainsAny(out, "\x1b\u202e\u202c") {
			t.Fatalf("ANSI/BiDi leaked in human output: %q", out)
		}

		code, out, errOut = runTestCLI(t, srv, "departures", "MAD", "--delayed-only", "--human")
		if code != ExitOK || errOut != "" || !strings.Contains(out, "IB0339") || strings.Contains(out, "FR8345") {
			t.Fatalf("departures --delayed-only failed: code=%d err=%q out=%q", code, errOut, out)
		}

		code, out, errOut = runTestCLI(t, srv, "arrivals", "MAD")
		if code != ExitOK || errOut != "" {
			t.Fatalf("arrivals JSON failed: code=%d err=%q", code, errOut)
		}
		var board aena.FlightBoard
		if err := json.Unmarshal([]byte(out), &board); err != nil || board.Count != 1 || board.Flights[0].BaggageBelt != "I212" {
			t.Fatalf("unexpected arrivals JSON: err=%v out=%q", err, out)
		}

		code, out, errOut = runTestCLI(t, srv, "flight", "MAD", "IB339", "--human")
		if code != ExitOK || errOut != "" || !strings.Contains(out, "IB0339") || !strings.Contains(out, "S46, S45") {
			t.Fatalf("flight --human failed: code=%d err=%q out=%q", code, errOut, out)
		}

		code, out, errOut = runTestCLI(t, srv, "status", "MAD", "--human")
		if code != ExitOK || errOut != "" || !strings.Contains(out, "Total flights: 3") || !strings.Contains(out, "+160m") {
			t.Fatalf("status --human failed: code=%d err=%q out=%q", code, errOut, out)
		}

		code, out, errOut = runTestCLI(t, srv, "mcp")
		if code != ExitOK || errOut != "" || strings.TrimSpace(out) != "mcp-ok" {
			t.Fatalf("mcp failed: code=%d err=%q out=%q", code, errOut, out)
		}

		code, out, errOut = runTestCLI(t, srv, "version")
		if code != ExitOK || errOut != "" || !strings.Contains(out, "0.1.0-test") {
			t.Fatalf("version failed: code=%d err=%q out=%q", code, errOut, out)
		}

		code, out, errOut = runTestCLI(t, srv, "help", "departures")
		if code != ExitOK || errOut != "" || !strings.Contains(out, "--limit 30") {
			t.Fatalf("help departures failed: code=%d err=%q out=%q", code, errOut, out)
		}
	})

	t.Run("ambiguity returns exit 3 with structured candidates", func(t *testing.T) {
		code, _, errOut := runTestCLI(t, srv, "departures", "madrid")
		if code != ExitNotFound || !strings.Contains(errOut, `"ambiguous_airport"`) || !strings.Contains(errOut, `"MCV"`) {
			t.Fatalf("expected exit 3 ambiguity JSON, code=%d err=%q", code, errOut)
		}
	})

	t.Run("pre-IO strict flag/date validation makes zero HTTP calls", func(t *testing.T) {
		before := hits.Load()
		for _, tc := range [][]string{
			{"departures"},
			{"departures", "MAD", "extra"},
			{"departures", "MAD", "--date="},
			{"departures", "MAD", "--date", "2026-02-30"},
			{"departures", "MAD", "--from", "18:00", "--until", "10:00"},
			{"departures", "MAD", "--to", "--human"},
			{"departures", "MAD", "--timeout", "0s"},
			{"flight", "MAD"},
			{"flight", "MAD", "IB339", "--type="},
			{"status", "MAD", "--date="},
			{"help", "--bad"},
			{"help", "made-up"},
			{"unknown"},
		} {
			if code, _, _ := runTestCLI(t, srv, tc...); code != ExitUsage {
				t.Fatalf("args %v: got exit %d, want ExitUsage (2)", tc, code)
			}
		}
		if after := hits.Load(); after != before {
			t.Fatalf("expected 0 HTTP calls on validation errors, got %d", after-before)
		}
	})

	t.Run("human boolean parsing parity and stdout write error propagation", func(t *testing.T) {
		code, _, errOut := runTestCLI(t, srv, "version", "--human=TRUE", "--bad")
		if code != ExitUsage || strings.HasPrefix(strings.TrimSpace(errOut), "{") {
			t.Fatalf("expected human error for --human=TRUE --bad, code=%d err=%q", code, errOut)
		}
		code, _, errOut = runTestCLI(t, srv, "version", "--human", "--human=FALSE", "--bad")
		if code != ExitUsage || !strings.HasPrefix(strings.TrimSpace(errOut), "{") {
			t.Fatalf("expected JSON error for --human --human=FALSE --bad, code=%d err=%q", code, errOut)
		}

		var stderr bytes.Buffer
		app := &App{Version: "0.1.0-test", Stdin: strings.NewReader(""), Stdout: failingWriter{}, Stderr: &stderr}
		if code := app.Run(context.Background(), []string{"version"}); code != ExitUpstream || stderr.Len() == 0 {
			t.Fatalf("stdout write failure must return ExitUpstream (1), got %d", code)
		}
	})
}
