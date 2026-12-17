package mcp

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

type failingOut struct{}

func (failingOut) Write([]byte) (int, error) {
	return 0, errors.New("broken pipe")
}

func newMCPTestServer(t *testing.T, slowCh <-chan struct{}, hits *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if slowCh != nil {
			select {
			case <-slowCh:
			case <-r.Context().Done():
				return
			}
		}
		q := r.URL.Query()
		switch q.Get("pagename") {
		case "AENA_InfoAeropuertos":
			_, _ = w.Write([]byte(`[
				{"nombre":"Adolfo Suárez Madrid-Barajas","iata":"MAD","oaci":"LEMD","ciudad":"Madrid","carto":"true"},
				{"nombre":"Gran Canaria","iata":"LPA","oaci":"GCLP","ciudad":"Gran Canaria","carto":"true"}
			]`))
		case "AENA_ConsultarVuelos":
			switch q.Get("airport") + ":" + q.Get("flightType") {
			case "MAD:S":
				_, _ = w.Write([]byte(`[
					{"numVuelo":"0339","iataAena":"MAD","fecha":"17/12/2026","horaProgramada":"12:20:00","fechaEstimada":"17/12/2026","horaEstimada":"15:00:00","iataOtro":"MCO","estado":"CER","tipoVuelo":"S","terminal":"T4","tipoAeronave":"A333","puertaPrimera":"S46","puertaSegunda":"S45","mostradorDesde":"null","mostradorHasta":"null","ciudadIataOtro":"ORLANDO","compania":"IBE","iataCompania":"IB","oaciCompania":"IBE","nombreCompania":"Iberia"}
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

const validInitFrame = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test-client","version":"1.0"}}}`

func TestMCPProtocolToolsAndHardening(t *testing.T) {
	srv := newMCPTestServer(t, nil, nil)
	client := aena.NewClient(
		aena.WithBaseURL(srv.URL),
		aena.WithHTTPClient(srv.Client()),
		aena.WithRetryDelay(0),
		aena.WithNowFunc(func() time.Time { return time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC) }),
	)

	input := strings.Join([]string{
		`{bad json`,
		"\xc2\xa0" + `{"jsonrpc":"2.0","id":90,"method":"ping"}`,
		"\x0b" + `{"jsonrpc":"2.0","id":91,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":99,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":100,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"no-ver"}}}`,
		`{"jsonrpc":"2.0","id":101,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"s":{},"s":{}},"clientInfo":{"name":"dup","version":"1.0"}}}`,
		validInitFrame,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{"cursor":null}}`,
		`{"jsonrpc":"2.0","id":4,"method":"ping","params":{"_meta":9}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"aena_list_airports","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","limit":1.0}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"aena_arrivals","arguments":{"airport":"MAD","limit":1e0}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"aena_flight","arguments":{"airport":"MAD","flight":"IB339"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"aena_airport_status","arguments":{"airport":"MAD","date":"2026-12-17"}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","limit":500.0000000000000001}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","limit":-1e-500}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"aena_departures","arguments":{"AIRPORT":"MAD"}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"aena_flight","arguments":{"airport":"MAD","flight":"ZZ999"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := ServeStdio(context.Background(), client, "0.1.0-test", strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 19 {
		t.Fatalf("expected 19 responses, got %d:\n%s", len(lines), out.String())
	}

	parseErrs := 0
	byID := map[int]map[string]any{}
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON response %q: %v", line, err)
		}
		if m["id"] == nil {
			if int(m["error"].(map[string]any)["code"].(float64)) == -32700 {
				parseErrs++
			}
			continue
		}
		byID[int(m["id"].(float64))] = m
	}

	if parseErrs != 3 {
		t.Fatalf("expected 3 -32700 parse errors (bad json + NBSP + VT), got %d", parseErrs)
	}
	if int(byID[99]["error"].(map[string]any)["code"].(float64)) != -32600 {
		t.Fatalf("pre-init tools/list must return -32600, got %+v", byID[99])
	}
	for _, id := range []int{100, 101, 3, 4, 10, 11, 12} {
		if int(byID[id]["error"].(map[string]any)["code"].(float64)) != -32602 {
			t.Fatalf("id=%d expected -32602, got %+v", id, byID[id])
		}
	}
	tools := byID[2]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("expected 5 tools, got %d", len(tools))
	}
	for _, id := range []int{5, 6, 7, 8, 9} {
		res := byID[id]["result"].(map[string]any)
		if isErr, _ := res["isError"].(bool); isErr {
			t.Fatalf("tool id=%d returned unexpected isError: %+v", id, res)
		}
	}
	if nf := byID[13]["result"].(map[string]any); nf["isError"] != true {
		t.Fatalf("not found flight expected isError=true, got %+v", nf)
	}
}

func TestMCPDeadlinesCancellationStalledStdoutAndPreIO(t *testing.T) {
	t.Run("pre-IO invalid date/empty strings make zero HTTP calls", func(t *testing.T) {
		var hits atomic.Int64
		srv := newMCPTestServer(t, nil, &hits)
		client := aena.NewClient(aena.WithBaseURL(srv.URL), aena.WithHTTPClient(srv.Client()), aena.WithRetryDelay(0))

		input := strings.Join([]string{
			validInitFrame,
			`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","date":""}}}`,
			`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","date":"2026-02-30"}}}`,
			`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","from":"+1:00"}}}`,
			`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","status":"SCHEDULED"}}}`,
			`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"aena_departures","arguments":{"airport":"MAD","to":"???"}}}`,
			`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"aena_flight","arguments":{"airport":"MAD","flight":"IB339","date":""}}}`,
			`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"aena_flight","arguments":{"airport":"MAD","flight":"!!!"}}}`,
			`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"aena_airport_status","arguments":{"airport":"MAD","date":"not-a-date"}}}`,
			`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"aena_list_airports","arguments":{},"_meta":{"progressToken":false}}}`,
			`{"jsonrpc":"2.0","id":19,"method":"ping","extension":[{"a":1,"a":2}]}`,
			`{"jsonrpc":"2.0","id":20,"method":"ping","params":{"_meta":{"progressToken":[]}}}`,
			`{"jsonrpc":"2.0","id":21,"method":"ping","params":{"_meta":{"progressToken":"tok-1"}}}`,
		}, "\n") + "\n"
		var out bytes.Buffer
		if err := ServeStdio(context.Background(), client, "0.1.0-test", strings.NewReader(input), &out); err != nil {
			t.Fatalf("ServeStdio failed: %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 HTTP requests on invalid MCP params/M7 checks, got %d", hits.Load())
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 13 {
			t.Fatalf("expected 13 responses, got %d:\n%s", len(lines), out.String())
		}
		var envDupCount int
		byID := map[int]map[string]any{}
		for _, line := range lines {
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("invalid JSON %q: %v", line, err)
			}
			if m["id"] == nil {
				if int(m["error"].(map[string]any)["code"].(float64)) == -32600 {
					envDupCount++
				}
				continue
			}
			byID[int(m["id"].(float64))] = m
		}
		if envDupCount != 1 {
			t.Fatalf("M7 expected 1 -32600 for duplicate key in envelope extension, got %d:\n%s", envDupCount, out.String())
		}
		for _, id := range []int{10, 11, 12, 13, 14, 15, 16, 17, 18, 20} {
			if int(byID[id]["error"].(map[string]any)["code"].(float64)) != -32602 {
				t.Fatalf("id=%d expected -32602, got %+v", id, byID[id])
			}
		}
		if byID[21]["error"] != nil || byID[21]["result"] == nil {
			t.Fatalf("M7 expected valid string progressToken (id=21) to succeed, got %+v", byID[21])
		}
	})

	t.Run("running and queued deadlines reply with timeout error instead of dropping", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		srv := newMCPTestServer(t, release, nil)
		client := aena.NewClient(aena.WithBaseURL(srv.URL), aena.WithHTTPClient(srv.Client()), aena.WithRetryDelay(0))

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- serveStdio(context.Background(), client, "0.1.0-test", inR, outW, serveOptions{
				toolTimeout:          90 * time.Millisecond,
				eofDrainTimeout:      time.Second,
				writeShutdownTimeout: 100 * time.Millisecond,
			})
			_ = outW.Close()
		}()

		dec := json.NewDecoder(outR)
		_, _ = inW.Write([]byte(validInitFrame + "\n"))
		var resp map[string]any
		if err := dec.Decode(&resp); err != nil {
			t.Fatalf("init decode failed: %v", err)
		}

		for _, id := range []string{`"t1"`, `"t2"`, `"t3"`, `"t4"`, `"t5"`} {
			_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"aena_list_airports","arguments":{}}}` + "\n"))
		}

		got := map[string]bool{}
		for range 5 {
			resp = nil
			if err := dec.Decode(&resp); err != nil {
				t.Fatalf("expected 5 timeout replies, got err after %v: %v", got, err)
			}
			idStr, _ := resp["id"].(string)
			res := resp["result"].(map[string]any)
			if res["isError"] != true {
				t.Fatalf("expected isError=true for %q, got %+v", idStr, resp)
			}
			got[idStr] = true
		}
		if len(got) != 5 {
			t.Fatalf("expected 5 distinct timeout replies, got %v", got)
		}
		_ = inW.Close()
		if err := <-done; err != nil {
			t.Fatalf("serveStdio failed: %v", err)
		}
	})

	t.Run("strict cancellation, active ID collision across methods, and stalled stdout cancel", func(t *testing.T) {
		release := make(chan struct{})
		srv := newMCPTestServer(t, release, nil)
		client := aena.NewClient(aena.WithBaseURL(srv.URL), aena.WithHTTPClient(srv.Client()), aena.WithRetryDelay(0))

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- ServeStdio(context.Background(), client, "0.1.0-test", inR, outW)
			_ = outW.Close()
		}()

		dec := json.NewDecoder(outR)
		_, _ = inW.Write([]byte(validInitFrame + "\n"))
		var resp map[string]any
		_ = dec.Decode(&resp)

		_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"aena_list_airports","arguments":{}}}` + "\n"))
		// Active ID collision on ping -> -32600.
		_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","id":"a","method":"ping"}` + "\n"))
		resp = nil
		_ = dec.Decode(&resp)
		if int(resp["error"].(map[string]any)["code"].(float64)) != -32600 {
			t.Fatalf("expected -32600 on active ID collision, got %+v", resp)
		}
		// Malformed cancellations must not cancel "a".
		_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"REQUESTID":"a"}}` + "\n"))
		_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"x","requestId":"a"}}` + "\n"))
		_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","id":200,"method":"ping"}` + "\n"))
		resp = nil
		_ = dec.Decode(&resp)
		if int(resp["id"].(float64)) != 200 {
			t.Fatalf("expected ping 200, got %+v", resp)
		}
		close(release)
		resp = nil
		if err := dec.Decode(&resp); err != nil || resp["id"] != "a" || resp["result"] == nil {
			t.Fatalf("expected 'a' to survive malformed cancellations, got err=%v resp=%+v", err, resp)
		}
		_ = inW.Close()
		if err := <-done; err != nil {
			t.Fatalf("ServeStdio failed: %v", err)
		}

		// Stalled stdout pipe honors context cancel promptly.
		inR2, inW2 := io.Pipe()
		outR2, outW2 := io.Pipe()
		t.Cleanup(func() {
			_ = inW2.Close()
			_ = outR2.Close()
		})
		ctx, cancel := context.WithCancel(context.Background())
		done2 := make(chan error, 1)
		go func() {
			done2 <- serveStdio(ctx, client, "0.1.0-test", inR2, outW2, serveOptions{
				toolTimeout:          time.Second,
				eofDrainTimeout:      time.Second,
				writeShutdownTimeout: 80 * time.Millisecond,
			})
		}()
		_, _ = inW2.Write([]byte(validInitFrame + "\n"))
		_, _ = inW2.Write([]byte(`{"jsonrpc":"2.0","id":"` + strings.Repeat("x", 262144) + `","method":"ping"}` + "\n"))
		time.Sleep(40 * time.Millisecond)
		cancel()
		select {
		case err := <-done2:
			if err != nil {
				t.Fatalf("expected nil on cancel with stalled stdout, got %v", err)
			}
		case <-time.After(600 * time.Millisecond):
			t.Fatal("ServeStdio hung on stalled stdout pipe")
		}

		// Write failure propagates error.
		if err := ServeStdio(context.Background(), client, "0.1.0-test", strings.NewReader(validInitFrame+"\n"), failingOut{}); err == nil {
			t.Fatal("expected error on stdout write failure")
		}
	})
}
