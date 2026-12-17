# aena-cli

Zero-dependency Go CLI and read-only stdio MCP server for **AENA Infovuelos** (`www.aena.es`) — Spain's 50 AENA airports, live departures and arrivals boards (gates, check-in counters, baggage belts, halls, terminals, aircraft, delays, and normalized statuses), flight number lookup with codeshare and leading-zero matching, and daily airport operational delay summaries.

No API key, no account, no cookies, no browser automation, and zero external Go dependencies. Release archives ship `CGO_ENABLED=0` standalone binaries with no external Go dependencies (statically linked on Linux; linked only to standard OS libraries on macOS and Windows) and embedded `time/tzdata`; local `go install` builds work out of the box and report their module version automatically.

## Quick start

```bash
go install github.com/AbrahamCete/aena-cli/cmd/aena@latest

# List Spain's 50 AENA airports (or filter by name/city/IATA/ICAO)
aena airports --human
aena airports canarias --human

# Live departures board for Madrid-Barajas (2-day window by default, --limit 30)
aena departures MAD --human
aena departures MAD --to BCN --delayed-only --human

# Live arrivals at Gran Canaria (explicit Atlantic/Canary timezone)
aena arrivals LPA --limit 15 --human

# Look up a specific flight (IB339 == IB0339 == IBE339)
aena flight MAD IB339 --human

# Operational delay and status summary for today in the airport's local timezone
aena status MAD --human
```

All commands output structured **JSON** to `stdout` by default; pass `--human` for terminal-safe output sanitized against ANSI escapes, C1/ASCII control characters, and Unicode BiDi/line controls.

## Commands

| Command | Purpose | Key flags |
| --- | --- | --- |
| `aena airports [query]` | List Spain's 50 AENA airports with IATA, ICAO, and IANA timezone | `--search`, `--human`, `--timeout` |
| `aena departures <airport>` | Live departures board (gates, check-in counters, delays) | `--to`, `--airline`, `--terminal`, `--status`, `--date`, `--from`, `--until`, `--delayed-only`, `--all-days`, `--limit 30`, `--human` |
| `aena arrivals <airport>` | Live arrivals board (baggage belts, halls, delays) | `--origin`, `--airline`, `--terminal`, `--status`, `--date`, `--from`, `--until`, `--delayed-only`, `--all-days`, `--limit 30`, `--human` |
| `aena flight <airport> <flight>` | Look up a specific flight across departures and/or arrivals | `--type all\|departures\|arrivals`, `--date`, `--all-days`, `--human` |
| `aena status <airport>` | Daily operational summary (delays >=15m, cancelled, diverted, avg/max delay) | `--date YYYY-MM-DD`, `--human`, `--timeout` |
| `aena mcp` | Start the read-only stdio MCP server | — |
| `aena version` | Print CLI version | `--human` |

`<airport>` accepts an IATA code (e.g. `MAD`, `BCN`, `LPA`), ICAO code (`LEMD`, `GCLP`), or accent-insensitive city/name (NFC/NFD safe). Ambiguous cities (such as `madrid`, `tenerife`, `barcelona`, or `murcia`) return exit code `3` with the exact matching candidates instead of guessing.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | Upstream, network, rate-limit (`403`/`429`), malformed response, or stdout write error (e.g. `ENOSPC`) |
| `2` | Invalid arguments, flags, calendar dates/times, `--timeout <= 0`, or invalid loopback mirror URL |
| `3` | Airport or flight not found, or ambiguous airport match |

Errors are emitted on `stderr` as structured JSON by default (or sanitized plain text with `--human`). On Unix, writing to an already-closed stdout pipe follows standard Go/Unix `SIGPIPE` termination.

## MCP server (`aena mcp`)

`aena mcp` runs a strictly read-only JSON-RPC 2.0 MCP server over stdio (`2025-06-18` and `2024-11-05`). It requires `initialize` before `tools/list` and `tools/call` (preserving pre-init `ping` and tolerant readiness after `initialize`), enforces RFC 8259 JSON whitespace, exact case-sensitive non-duplicate keys, strict UTF-8 and integral validation, a 10 MiB per-line frame cap (draining oversized frames cleanly), bounded concurrency (4 running / 16 in-flight) with explicit timeout tool errors on server-side deadlines, strict `notifications/cancelled` parsing, and prompt shutdown on `SIGTERM` even if stdout is stalled.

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
- `aena_departures` — Live departures board for one AENA airport
- `aena_arrivals` — Live arrivals board for one AENA airport
- `aena_flight` — Look up a flight number (normalizing IATA/ICAO prefixes and leading zeros)
- `aena_airport_status` — Daily delay and status summary for one AENA airport

## Data source and honest limits

- **Upstream source**: Public keyless HTTP `GET` JSON endpoints served by **AENA** (`https://www.aena.es/sites/Satellite?pagename=AENA_InfoAeropuertos` and `AENA_ConsultarVuelos`).
- **Two-day vs full schedule**: By default, `departures`, `arrivals`, and `flight` query AENA's compact 2-day live board (`dosDias=si`). Passing `--all-days` or a `--date` beyond tomorrow automatically fetches AENA's full ~14-day schedule (capped safely at 64 MiB decompressed to accommodate large Madrid-Barajas schedules).
- **Authoritative local timezones**: Timestamps are parsed and emitted as RFC 3339 in the airport's official IANA timezone — `Atlantic/Canary` for all 8 Canary Islands airports (`GC*` ICAO prefix) and `Europe/Madrid` for Peninsula, Balearic Islands, Ceuta, and Melilla (`LE*`/`GE*`).
- **Codeshares & literal `"null"` scrubbing**: AENA returns one row per marketing flight code (codeshares appear as separate rows with matching gate/time) and uses literal `"null"` strings for missing terminals, gates, counters, or belts. `aena-cli` scrubs literal `"null"` values cleanly, omits `estimated_at`/`delay_minutes` when absent instead of fabricating `0`, and maps all 24 official AENA status codes plus live `CLS`/`LSC` while flagging any future unmapped code honestly as `status: "unknown"` (`known_status: false`, `raw_status` preserved).
- **Safety guards**: Blocks cross-origin and HTTPS→HTTP downgrade redirects (treating malformed redirect targets as non-retryable without leaking raw URLs); classifies `403`/`429` at headers without retrying; honors bounded `503 Retry-After`; validates all date/time/filter inputs before any HTTP I/O.
- **Loopback-only test override**: `AENA_BASE_URL` accepts only loopback hosts (`localhost` and loopback IPs such as `127.0.0.1` / `::1`) without credentials, queries, fragments, or empty ports, solely for local mock testing.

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
