# aena-cli

Zero-dependency Go CLI and read-only stdio MCP server for **AENA Infovuelos** (`www.aena.es`) — Spain's 50 AENA airports, live departures and arrivals boards (gates, check-in counters, baggage belts, halls, terminals, aircraft, delays, and normalized statuses), flight number lookup with IATA/ICAO alias, leading-zero, and suffix matching, and rolling-window operational snapshots of visible marketing flights.

No API key, no account, no cookies, no browser automation, and zero external Go dependencies. Release archives ship `CGO_ENABLED=0` standalone binaries with no external Go dependencies (statically linked on Linux; linked only to standard OS libraries on macOS and Windows) and embedded `time/tzdata`; local `go install` builds work out of the box and report their module version automatically.

## Quick start

```bash
go install github.com/AbrahamCete/aena-cli/cmd/aena@latest

# List Spain's 50 AENA airports (or all 8 Canary Islands airports by ICAO prefix GC)
aena airports --human
aena airports GC --human

# Live departures board for Madrid-Barajas (2-day rolling board by default, --limit 30)
aena departures MAD --human
aena departures MAD --to BCN --delayed-only --human

# Live arrivals at Gran Canaria (explicit Atlantic/Canary timezone)
aena arrivals LPA --limit 15 --human

# Look up a specific flight (IB339 == IB0339 == IBE339; IB415S == IB0415S; JU7473 == ASL7473)
aena flight MAD IB339 --human

# Rolling-window operational snapshot of visible marketing flights for today in local airport time
aena status MAD --human
```

All commands output structured **JSON** to `stdout` by default; pass `--human` for terminal-safe output sanitized against ANSI escapes, C1/ASCII control characters, and Unicode BiDi/line controls. JSON errors on `stderr` also `\uXXXX`-escape DEL, C1, BiDi, and Unicode line/paragraph controls while preserving decoded JSON values.

## Commands

| Command | Purpose | Key flags |
| --- | --- | --- |
| `aena airports [query]` | List Spain's 50 AENA airports with IATA, ICAO, and IANA timezone | `--search`, `--human`, `--timeout` |
| `aena departures <airport>` | Visible departure marketing flights (gates, check-in counters, delays) | `--to`, `--airline`, `--terminal`, `--status`, `--date`, `--from`, `--until`, `--delayed-only`, `--all-days`, `--limit 30`, `--human` |
| `aena arrivals <airport>` | Visible arrival marketing flights (baggage belts, halls, delays) | `--origin`, `--airline`, `--terminal`, `--status`, `--date`, `--from`, `--until`, `--delayed-only`, `--all-days`, `--limit 30`, `--human` |
| `aena flight <airport> <flight>` | Look up a specific marketing flight across departures and/or arrivals | `--type all\|departures\|arrivals`, `--date`, `--all-days`, `--human` |
| `aena status <airport>` | Rolling-window operational snapshot (measured delays >=15m, status delayed, cancelled/diverted, avg/max delay) | `--date YYYY-MM-DD`, `--human`, `--timeout` |
| `aena mcp` | Start the read-only stdio MCP server | — |
| `aena version` | Print CLI version | `--human` |

`<airport>` accepts an IATA code (e.g. `MAD`, `BCN`, `LPA`), ICAO code (`LEMD`, `GCLP`), or accent-insensitive city/name (NFC/NFD safe). Ambiguous cities (such as `madrid`, `tenerife`, `barcelona`, `murcia`, or `mallorca`) return exit code `3` with the exact matching candidates instead of guessing.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | Upstream, network, rate-limit (`403`/`429`), malformed response, or stdout write error (e.g. `ENOSPC`) |
| `2` | Invalid arguments, flags, calendar dates/times, `--timeout <= 0`, or invalid loopback mirror URL |
| `3` | Airport, flight, or out-of-horizon date not found, or ambiguous airport match |

Errors are emitted on `stderr` as structured JSON by default (or sanitized plain text with `--human`, including early `AENA_BASE_URL` errors). On Unix, writing to an already-closed stdout pipe follows standard Go/Unix `SIGPIPE` termination.

## MCP server (`aena mcp`)

`aena mcp` runs a strictly read-only JSON-RPC 2.0 MCP server over stdio (`2025-06-18` and `2024-11-05`). It requires `initialize` before `tools/list` and `tools/call` (preserving pre-init `ping` and tolerant readiness after `initialize`), enforces RFC 8259 JSON whitespace, recursive no-duplicate-key validation across the entire envelope and `params` (bounded depth 64), typed `_meta.progressToken` (`string | number`), strict UTF-8 and bounded exact integral validation (token <= 64 bytes, exponent within `[-30, +30]`), a 10 MiB per-line **input** frame cap including LF (draining oversized frames cleanly; note that `limit: 0` on full Madrid schedules can emit >20 MiB on stdout), bounded concurrency (4 running / 16 in-flight) with explicit timeout tool errors on server-side deadlines, strict `notifications/cancelled` parsing, a 5-second EOF drain grace (clients should keep stdin open until outstanding results arrive), and prompt shutdown on `SIGTERM` even if stdout is stalled.

```json
{
  "mcpServers": {
    "aena": {
      "command": "aena",
      "args": ["mcp"]
    }
  }
}
```

Exposed read-only tools (`readOnlyHint: true`, `destructiveHint: false`):

- `aena_list_airports` — List/filter Spain's 50 AENA airports
- `aena_departures` — Visible departure marketing flights for one AENA airport
- `aena_arrivals` — Visible arrival marketing flights for one AENA airport
- `aena_flight` — Look up a flight number (normalizing IATA/ICAO aliases, leading zeros, and suffixes)
- `aena_airport_status` — Rolling-window operational snapshot of visible marketing flights for one AENA airport

## Data source and honest limits

- **Upstream source & rolling window (not a daily archive)**: Undocumented internal web JSON `GET` endpoints served by **AENA** (`https://www.aena.es/sites/Satellite?pagename=AENA_InfoAeropuertos` and `AENA_ConsultarVuelos`); because they are undocumented internal site endpoints, they may change or stop responding without notice. AENA Infovuelos exposes a **rolling window** starting roughly 2 hours before consultation through up to 14 days ahead — it is **not** a complete retrospective archive of a full day's physical aircraft movements. Responses explicitly carry `coverage: "rolling_window_snapshot"`, `counting_unit: "marketing_flight_codes"`, `retrieved_at`, and a rolling-window warning; dates outside the rolling horizon with zero flights return exit `3` (`not_found`) instead of mimicking an empty day, and an empty upstream array `[]` emits an explicit warning because an empty schedule cannot be distinguished from an upstream anomaly.
- **Compact 2-day board vs full ~14-day schedule**: Today and tomorrow use AENA's compact 2-day board (`dosDias=si`). Passing `--all-days` or a `--date` before today or after tomorrow queries AENA's full ~14-day rolling schedule (capped safely at 64 MiB decompressed to accommodate large Madrid-Barajas schedules). Raising `--timeout` (e.g. `--timeout 60s`) lets one slow upstream request use the full requested budget instead of clamping at 25s.
- **Overlapping marketing rows, status conflicts & codeshares**: AENA returns separate rows per commercial marketing code (codeshares share time/gate under different flight codes) and occasionally emits overlapping rows for the same marketing key. `aena-cli` reconciles repeated identical marketing keys before filtering, limiting, or aggregating (exposing `duplicates_reconciled`, flagging conflicting estimated times via `conflicting_estimates` + `alternative_estimated_at`, and flagging conflicting non-empty statuses via `conflicting_statuses` + `alternative_statuses` + `status_conflict_count` where `cancelled` / `diverted` are never buried under richer non-cancelled rows) without collapsing distinct codeshares into physical movement counts.
- **Airline aliases & flight suffixes**: When AENA leaves primary `iataCompania` empty, `aena-cli` conservatively recovers a validated 2-character IATA alias from `codigosCompania` only when paired with the row's exact ICAO code (`airline_iata_source: "codigos_compania"`, enabling e.g. `JU7473` alongside `ASL7473`). Flight matching normalizes leading zeros while preserving letter suffixes (`IB415S` == `IB0415S` == `IBE0415S`, distinct from `IB415`).
- **Authoritative local timezones & DST safety**: Timestamps are parsed and emitted as RFC 3339 in the airport's official IANA timezone — `Atlantic/Canary` for all 8 Canary Islands airports (`GC*` ICAO prefix) and `Europe/Madrid` for Peninsula, Balearic Islands, Ceuta, and Melilla (`LE*`/`GE*`). When AENA omits `oaci`, an explicit IATA fallback table resolves Canary and Mainland/Balearic/Ceuta/Melilla airports accurately and refuses to guess `Europe/Madrid` for unknown airports. Nonexistent spring-forward DST wall times are rejected; autumn-fallback DST folds set `ambiguous_local_time: true` and omit `delay_minutes` instead of guessing an offset.
- **Delay & status semantics (no fabricated zeros or statuses)**: Literal `"null"` strings are scrubbed cleanly and absent estimates omit `estimated_at`/`delay_minutes`. In `status`, `delayed_15m_count` counts active (non-cancelled, non-diverted) flights with exact measured elapsed delay `>= 900s` (15 minutes), separately from `reported_delayed_status_count` (AENA `RET` status); `avg_delay_minutes` and `max_delay_minutes` aggregate signed delays (early flights stay negative) across active flights with unambiguous estimates. All 24 official AENA status codes plus live `CLS`/`LSC` are mapped (preserving `/route` labels on `NPR`/`NSR`). An empty `estado` is reported honestly as `status: "unspecified"` (`known_status: false`, never `scheduled`), any unmapped non-empty code is reported as `status: "unknown"` (`known_status: false`, `raw_status` preserved), and a non-empty payload omitting the `"estado"` key across all rows fails with an upstream schema-drift error.
- **Safety guards**: Enforces strict 3-tuple origin matching (`scheme`, `host`, `port`) on redirects (treating scheme/origin violations and malformed redirect targets as non-retryable without leaking raw URLs); classifies `403`/`429` at headers without retrying; honors bounded `503 Retry-After`; validates all date/time/filter/identifier inputs before any HTTP I/O; enforces strict RFC 8259 JSON whitespace on upstream bodies.
- **Loopback-only test override**: `AENA_BASE_URL` accepts only ASCII `localhost` or loopback IPs (`127.0.0.1`, bracketed `[::1]`) without credentials, queries, fragments, or empty ports, canonicalizes host casing, and disables environment proxies (`Proxy: nil`) on loopback transports solely for local mock testing.

## Development and verification

```bash
gofmt -l .
go vet ./...
go test -race -cover -count=1 ./...

# Opt-in live verification against www.aena.es
AENA_LIVE=1 go test -v -count=1 ./internal/aena -run TestClientLive
```

## License

MIT — see [LICENSE](LICENSE).
