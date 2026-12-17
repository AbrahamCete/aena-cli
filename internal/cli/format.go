package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/AbrahamCete/aena-cli/internal/aena"
)

// sanitizeText removes ANSI escape sequences (CSI/OSC/ESC), ASCII/C1 control chars,
// Unicode BiDi overrides/isolates/marks, and Unicode line/paragraph separators.
func sanitizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == 0x1b {
			if i+1 < len(runes) {
				next := runes[i+1]
				if next == '[' {
					i += 2
					for i < len(runes) && (runes[i] < 0x40 || runes[i] > 0x7e) {
						i++
					}
					continue
				}
				if next == ']' {
					i += 2
					for i < len(runes) {
						if runes[i] == 0x07 {
							break
						}
						if runes[i] == 0x1b && i+1 < len(runes) && runes[i+1] == '\\' {
							i++
							break
						}
						i++
					}
					continue
				}
				i++
			}
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			if r == '\t' || r == '\n' || r == '\r' {
				b.WriteByte(' ')
			}
			continue
		}
		if r == 0x061c || r == 0x200e || r == 0x200f ||
			(r >= 0x202a && r <= 0x202e) ||
			(r >= 0x2066 && r <= 0x2069) ||
			r == 0x2028 || r == 0x2029 {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func writeJSON(w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func fallbackDash(s string) string {
	c := sanitizeText(strings.TrimSpace(s))
	if c == "" {
		return "-"
	}
	return c
}

func formatDelay(d *int) string {
	if d == nil {
		return "-"
	}
	if *d == 0 {
		return "0m"
	}
	return fmt.Sprintf("%+dm", *d)
}

func renderAirportsHuman(w io.Writer, airports []aena.Airport) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "AENA Airports (%d)\n", len(airports))
	fmt.Fprintf(&buf, "%-4s  %-4s  %-15s  %-22s  %s\n", "IATA", "ICAO", "TIMEZONE", "CITY", "NAME")
	for _, ap := range airports {
		fmt.Fprintf(&buf, "%-4s  %-4s  %-15s  %-22s  %s\n",
			sanitizeText(ap.IATA),
			fallbackDash(ap.ICAO),
			sanitizeText(ap.Timezone),
			truncate(sanitizeText(ap.City), 22),
			sanitizeText(ap.Name),
		)
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func renderBoardHuman(w io.Writer, b *aena.FlightBoard) error {
	var buf bytes.Buffer
	title := "Departures"
	otherHeader := "DEST"
	locHeader := "GATE"
	if b.Direction == "arrival" {
		title = "Arrivals"
		otherHeader = "ORIGIN"
		locHeader = "BELT"
	}
	fmt.Fprintf(&buf, "%s — %s (%s / %s, %s) [%s, %s]\n",
		title, sanitizeText(b.Airport.Name), sanitizeText(b.Airport.IATA), sanitizeText(b.Airport.ICAO), sanitizeText(b.Airport.Timezone), sanitizeText(b.ScheduleWindow), sanitizeText(b.Coverage))
	fmt.Fprintf(&buf, "Showing %d of %d visible marketing flights", b.Count, b.TotalMatching)
	if b.FilterDate != "" {
		fmt.Fprintf(&buf, " (date %s)", sanitizeText(b.FilterDate))
	}
	if b.RetrievedAt != "" {
		fmt.Fprintf(&buf, " | retrieved %s", sanitizeText(b.RetrievedAt))
	}
	fmt.Fprintln(&buf)
	for _, warn := range b.Warnings {
		fmt.Fprintf(&buf, "Warning: %s\n", sanitizeText(warn))
	}
	if len(b.Flights) == 0 {
		fmt.Fprintln(&buf, "No flights match the current filters.")
		_, err := w.Write(buf.Bytes())
		return err
	}
	fmt.Fprintf(&buf, "%-10s  %-5s  %-5s  %6s  %-8s  %-18s  %-18s  %-4s  %-6s  %s\n",
		"DATE", "SCHED", "EST", "DELAY", "FLIGHT", "AIRLINE", otherHeader, "TERM", locHeader, "STATUS")
	for _, f := range b.Flights {
		other := strings.TrimSpace(sanitizeText(f.OtherAirportIATA) + " " + sanitizeText(f.OtherCity))
		locVal := f.Gate
		if b.Direction == "arrival" {
			locVal = f.BaggageBelt
		}
		statusTxt := sanitizeText(f.StatusLabel)
		if !f.KnownStatus && f.RawStatus != "" {
			statusTxt = fmt.Sprintf("unknown (%s)", sanitizeText(f.RawStatus))
		}
		if f.ConflictingEstimates || f.ConflictingStatuses || f.AmbiguousLocalTime {
			statusTxt += " *"
		}
		fmt.Fprintf(&buf, "%-10s  %-5s  %-5s  %6s  %-8s  %-18s  %-18s  %-4s  %-6s  %s\n",
			sanitizeText(f.Date),
			sanitizeText(f.ScheduledTime),
			fallbackDash(f.EstimatedTime),
			formatDelay(f.DelayMinutes),
			truncate(sanitizeText(f.FlightCode), 8),
			truncate(fallbackDash(f.AirlineName), 18),
			truncate(fallbackDash(other), 18),
			truncate(fallbackDash(f.Terminal), 4),
			truncate(fallbackDash(locVal), 6),
			statusTxt,
		)
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func renderFlightSearchHuman(w io.Writer, res *aena.FlightSearchResult) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Flight %s at %s (%s, %s) — %d match(es) [%s, %s]\n",
		sanitizeText(res.Query), sanitizeText(res.Airport.Name), sanitizeText(res.Airport.IATA), sanitizeText(res.Airport.Timezone), res.Count, sanitizeText(res.ScheduleWindow), sanitizeText(res.Coverage))
	for _, warn := range res.Warnings {
		fmt.Fprintf(&buf, "Warning: %s\n", sanitizeText(warn))
	}
	for i, f := range res.Flights {
		if i > 0 {
			fmt.Fprintln(&buf)
		}
		route := fmt.Sprintf("%s -> %s (%s)", sanitizeText(f.AirportIATA), fallbackDash(f.OtherAirportIATA), fallbackDash(f.OtherCity))
		if f.Direction == "arrival" {
			route = fmt.Sprintf("%s (%s) -> %s", fallbackDash(f.OtherAirportIATA), fallbackDash(f.OtherCity), sanitizeText(f.AirportIATA))
		}
		fmt.Fprintf(&buf, "Flight:     %s (%s) | %s\n", sanitizeText(f.FlightCode), fallbackDash(f.AirlineName), sanitizeText(f.Direction))
		if f.AirlineIATASource != "" && f.AirlineIATA != "" {
			fmt.Fprintf(&buf, "Alias:      IATA %s (from %s) | ICAO %s\n", sanitizeText(f.AirlineIATA), sanitizeText(f.AirlineIATASource), fallbackDash(f.AirlineICAO))
		}
		fmt.Fprintf(&buf, "Route:      %s\n", route)
		fmt.Fprintf(&buf, "Scheduled:  %s\n", sanitizeText(f.ScheduledAt))
		if f.EstimatedAt != "" {
			fmt.Fprintf(&buf, "Estimated:  %s (%s)\n", sanitizeText(f.EstimatedAt), formatDelay(f.DelayMinutes))
		}
		if len(f.AlternativeEstimatedAt) > 0 {
			fmt.Fprintf(&buf, "Alt Est.:   %s (conflicting duplicate AENA row)\n", sanitizeText(strings.Join(f.AlternativeEstimatedAt, ", ")))
		}
		statusLine := sanitizeText(f.StatusLabel)
		if f.RawStatus != "" {
			statusLine = fmt.Sprintf("%s [%s]", statusLine, sanitizeText(f.RawStatus))
		}
		fmt.Fprintf(&buf, "Status:     %s (%s)\n", sanitizeText(f.Status), statusLine)
		if len(f.AlternativeStatuses) > 0 {
			fmt.Fprintf(&buf, "Alt Status: %s (conflicting duplicate AENA row)\n", sanitizeText(strings.Join(f.AlternativeStatuses, ", ")))
		}
		if f.Terminal != "" || f.Aircraft != "" {
			fmt.Fprintf(&buf, "Terminal:   %s | Aircraft: %s\n", fallbackDash(f.Terminal), fallbackDash(f.Aircraft))
		}
		if f.Direction == "departure" {
			if f.Gate != "" || f.CheckinCounters != "" {
				gateStr := fallbackDash(f.Gate)
				if len(f.Gates) > 1 {
					gateStr = sanitizeText(strings.Join(f.Gates, ", "))
				}
				fmt.Fprintf(&buf, "Gate:       %s | Check-in: %s\n", gateStr, fallbackDash(f.CheckinCounters))
			}
		} else {
			if f.BaggageBelt != "" || f.Hall != "" {
				beltStr := fallbackDash(f.BaggageBelt)
				if len(f.BaggageBelts) > 1 {
					beltStr = sanitizeText(strings.Join(f.BaggageBelts, ", "))
				}
				hallStr := fallbackDash(f.Hall)
				if len(f.Halls) > 1 {
					hallStr = sanitizeText(strings.Join(f.Halls, ", "))
				}
				fmt.Fprintf(&buf, "Belt:       %s | Hall: %s\n", beltStr, hallStr)
			}
		}
		if len(f.QualityNotes) > 0 {
			fmt.Fprintf(&buf, "Notes:      %s\n", sanitizeText(strings.Join(f.QualityNotes, ", ")))
		}
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func renderStatusHuman(w io.Writer, st *aena.AirportStatus) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Airport Status (rolling snapshot) — %s (%s / %s, %s)\n",
		sanitizeText(st.Airport.Name), sanitizeText(st.Airport.IATA), sanitizeText(st.Airport.ICAO), sanitizeText(st.Airport.Timezone))
	fmt.Fprintf(&buf, "Date:        %s | Visible marketing flights: %d | Window: %s | Retrieved: %s\n",
		sanitizeText(st.Date), st.TotalFlights, sanitizeText(st.ScheduleWindow), sanitizeText(st.RetrievedAt))
	for _, warn := range st.Warnings {
		fmt.Fprintf(&buf, "Warning:     %s\n", sanitizeText(warn))
	}
	writeDirStats(&buf, "Departures", st.Departures)
	writeDirStats(&buf, "Arrivals", st.Arrivals)
	_, err := w.Write(buf.Bytes())
	return err
}

func writeDirStats(buf *bytes.Buffer, label string, s aena.DirectionStats) {
	avgStr := "n/a"
	if s.AvgDelayMinutes != nil {
		avgStr = fmt.Sprintf("%+.1fm", *s.AvgDelayMinutes)
	}
	maxStr := "n/a"
	if s.MaxDelayMinutes != nil {
		maxStr = fmt.Sprintf("%+dm", *s.MaxDelayMinutes)
	}
	conflictStr := ""
	if s.StatusConflictCount > 0 {
		conflictStr = fmt.Sprintf(" | status conflicts: %d", s.StatusConflictCount)
	}
	fmt.Fprintf(buf, "\n%s: %d visible | delayed >=15m: %d | status delayed: %d | cancelled: %d | diverted: %d%s | avg delay: %s | max delay: %s (n=%d)\n",
		label, s.Total, s.Delayed15MinCount, s.ReportedDelayedStatusCount, s.CancelledCount, s.DivertedCount, conflictStr, avgStr, maxStr, s.WithDelayData)
	if len(s.ByTerminal) > 0 {
		fmt.Fprintf(buf, "  Terminals: %s\n", formatCountMap(s.ByTerminal))
	}
	if len(s.ByStatus) > 0 {
		fmt.Fprintf(buf, "  Statuses:  %s\n", formatCountMap(s.ByStatus))
	}
}

func formatCountMap(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", sanitizeText(k), m[k]))
	}
	return strings.Join(parts, ", ")
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}
