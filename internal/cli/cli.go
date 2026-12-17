package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/AbrahamCete/aena-cli/internal/aena"
)

const defaultCommandTimeout = 25 * time.Second

// App encapsulates CLI dependencies for testable execution.
type App struct {
	Version string
	Client  *aena.Client
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	RunMCP  func(ctx context.Context, client *aena.Client, in io.Reader, out io.Writer) error
}

// Run executes the CLI command and returns a stable exit code (0/1/2/3).
func (a *App) Run(ctx context.Context, args []string) int {
	if a.Client == nil {
		a.Client = aena.NewClient()
	}
	if a.Version == "" {
		a.Version = "dev"
	}

	if len(args) == 0 {
		if err := writeUsage(a.Stdout); err != nil {
			return writeError(a.Stderr, false, err)
		}
		return ExitOK
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "-h", "--help":
		if len(rest) > 0 {
			return writeError(a.Stderr, EffectiveHumanFlag(rest), &aena.ValidationError{Message: fmt.Sprintf("unexpected argument %q for %s", rest[0], cmd)})
		}
		if err := writeUsage(a.Stdout); err != nil {
			return writeError(a.Stderr, false, err)
		}
		return ExitOK
	case "help":
		return a.runHelp(rest)
	case "version", "--version":
		return a.runVersion(rest)
	case "airports":
		return a.runAirports(ctx, rest)
	case "departures":
		return a.runBoard(ctx, "departures", rest)
	case "arrivals":
		return a.runBoard(ctx, "arrivals", rest)
	case "flight":
		return a.runFlight(ctx, rest)
	case "status":
		return a.runStatus(ctx, rest)
	case "mcp":
		return a.runMCP(ctx, rest)
	default:
		return writeError(a.Stderr, EffectiveHumanFlag(args), &aena.ValidationError{Message: fmt.Sprintf("unknown command %q (run 'aena help' for usage)", cmd)})
	}
}

func (a *App) runHelp(args []string) int {
	if len(args) == 0 {
		if err := writeUsage(a.Stdout); err != nil {
			return writeError(a.Stderr, false, err)
		}
		return ExitOK
	}
	if len(args) > 1 {
		return writeError(a.Stderr, EffectiveHumanFlag(args), &aena.ValidationError{Message: "help accepts at most one command name"})
	}
	if strings.HasPrefix(args[0], "-") {
		return writeError(a.Stderr, EffectiveHumanFlag(args), &aena.ValidationError{Message: fmt.Sprintf("unknown flag %q for help", args[0])})
	}
	text, ok := commandHelpText(args[0])
	if !ok {
		return writeError(a.Stderr, false, &aena.ValidationError{Message: fmt.Sprintf("unknown help topic %q", args[0])})
	}
	if _, err := io.WriteString(a.Stdout, text); err != nil {
		return writeError(a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runVersion(args []string) int {
	humanHint := EffectiveHumanFlag(args)
	fs := newFlagSet("version")
	var human bool
	fs.BoolVar(&human, "human", false, "human-readable output")
	pos, err := parseFlags(fs, args, map[string]bool{"--human": true, "-human": true}, nil)
	if err != nil {
		return writeError(a.Stderr, humanHint, err)
	}
	if len(pos) > 0 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: fmt.Sprintf("unexpected argument %q", pos[0])})
	}
	if human {
		if _, err := fmt.Fprintf(a.Stdout, "aena-cli %s\n", sanitizeText(a.Version)); err != nil {
			return writeError(a.Stderr, true, err)
		}
		return ExitOK
	}
	if err := writeJSON(a.Stdout, map[string]string{"name": "aena-cli", "version": a.Version}); err != nil {
		return writeError(a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runMCP(ctx context.Context, args []string) int {
	if len(args) > 0 {
		return writeError(a.Stderr, EffectiveHumanFlag(args), &aena.ValidationError{Message: fmt.Sprintf("mcp does not accept arguments (got %q)", args[0])})
	}
	if a.RunMCP == nil {
		return writeError(a.Stderr, false, fmt.Errorf("MCP server runner is not configured"))
	}
	if err := a.RunMCP(ctx, a.Client, a.Stdin, a.Stdout); err != nil {
		return writeError(a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runAirports(ctx context.Context, args []string) int {
	humanHint := EffectiveHumanFlag(args)
	fs := newFlagSet("airports")
	var (
		search  string
		human   bool
		timeout time.Duration
	)
	fs.StringVar(&search, "search", "", "filter by IATA, ICAO, city, or name")
	fs.BoolVar(&human, "human", false, "human-readable output")
	fs.DurationVar(&timeout, "timeout", defaultCommandTimeout, "request timeout")

	boolFlags := map[string]bool{"--human": true, "-human": true}
	valFlags := map[string]bool{"--search": true, "-search": true, "--timeout": true, "-timeout": true}
	pos, err := parseFlags(fs, args, boolFlags, valFlags)
	if err != nil {
		return writeError(a.Stderr, humanHint, err)
	}
	if timeout <= 0 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: "--timeout must be greater than 0"})
	}
	if err := rejectExplicitEmptyFlags(fs, map[string]bool{"search": true}); err != nil {
		return writeError(a.Stderr, human, err)
	}
	if len(pos) > 1 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: "airports accepts at most one positional query"})
	}
	if len(pos) == 1 {
		if search != "" {
			return writeError(a.Stderr, human, &aena.ValidationError{Message: "cannot specify both --search and a positional query"})
		}
		if strings.TrimSpace(pos[0]) == "" {
			return writeError(a.Stderr, human, &aena.ValidationError{Message: "airports search query must not be blank"})
		}
		search = pos[0]
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	aps, err := a.Client.Airports(reqCtx, search)
	if err != nil {
		return writeError(a.Stderr, human, err)
	}
	if aps == nil {
		aps = []aena.Airport{}
	}
	if human {
		if err := renderAirportsHuman(a.Stdout, aps); err != nil {
			return writeError(a.Stderr, true, err)
		}
		return ExitOK
	}
	if err := writeJSON(a.Stdout, map[string]any{"count": len(aps), "airports": aps}); err != nil {
		return writeError(a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runBoard(ctx context.Context, cmd string, args []string) int {
	humanHint := EffectiveHumanFlag(args)
	fs := newFlagSet(cmd)
	var (
		other       string
		airline     string
		terminal    string
		status      string
		dateStr     string
		fromTime    string
		untilTime   string
		delayedOnly bool
		allDays     bool
		limit       int
		human       bool
		timeout     time.Duration
	)
	otherFlag := "to"
	if cmd == "departures" {
		fs.StringVar(&other, "to", "", "filter by destination IATA or city")
	} else {
		otherFlag = "origin"
		fs.StringVar(&other, "origin", "", "filter by origin IATA or city")
	}
	fs.StringVar(&airline, "airline", "", "filter by airline IATA, ICAO, or name")
	fs.StringVar(&terminal, "terminal", "", "filter by terminal")
	fs.StringVar(&status, "status", "", "filter by normalized flight status")
	fs.StringVar(&dateStr, "date", "", "filter by local flight date YYYY-MM-DD")
	fs.StringVar(&fromTime, "from", "", "filter scheduled time >= HH:MM")
	fs.StringVar(&untilTime, "until", "", "filter scheduled time <= HH:MM")
	fs.BoolVar(&delayedOnly, "delayed-only", false, "only show delayed flights (measured >=15m or status delayed)")
	fs.BoolVar(&allDays, "all-days", false, "fetch full ~14-day schedule instead of 2-day board")
	fs.IntVar(&limit, "limit", 30, "maximum flights to return (0 for all)")
	fs.BoolVar(&human, "human", false, "human-readable output")
	fs.DurationVar(&timeout, "timeout", defaultCommandTimeout, "request timeout")

	boolFlags := map[string]bool{
		"--human": true, "-human": true,
		"--delayed-only": true, "-delayed-only": true,
		"--all-days": true, "-all-days": true,
	}
	valFlags := map[string]bool{
		"--airline": true, "-airline": true,
		"--terminal": true, "-terminal": true,
		"--status": true, "-status": true,
		"--date": true, "-date": true,
		"--from": true, "-from": true,
		"--until": true, "-until": true,
		"--limit": true, "-limit": true,
		"--timeout": true, "-timeout": true,
	}
	if cmd == "departures" {
		valFlags["--to"] = true
		valFlags["-to"] = true
	} else {
		valFlags["--origin"] = true
		valFlags["-origin"] = true
	}

	pos, err := parseFlags(fs, args, boolFlags, valFlags)
	if err != nil {
		return writeError(a.Stderr, humanHint, err)
	}
	if timeout <= 0 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: "--timeout must be greater than 0"})
	}
	if len(pos) != 1 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: fmt.Sprintf("%s requires exactly one <airport> argument", cmd)})
	}
	if err := rejectExplicitEmptyFlags(fs, map[string]bool{
		otherFlag: true, "airline": true, "terminal": true,
		"date": true, "from": true, "until": true, "status": true,
	}); err != nil {
		return writeError(a.Stderr, human, err)
	}
	if err := aena.ValidateAirportQuery(pos[0]); err != nil {
		return writeError(a.Stderr, human, err)
	}

	opts := aena.BoardOptions{
		OtherAirport: other,
		Airline:      airline,
		Terminal:     terminal,
		Status:       status,
		Date:         dateStr,
		FromTime:     fromTime,
		UntilTime:    untilTime,
		DelayedOnly:  delayedOnly,
		AllDays:      allDays,
		Limit:        limit,
	}
	if err := aena.ValidateBoardOptions(opts); err != nil {
		return writeError(a.Stderr, human, err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var board *aena.FlightBoard
	if cmd == "departures" {
		board, err = a.Client.Departures(reqCtx, pos[0], opts)
	} else {
		board, err = a.Client.Arrivals(reqCtx, pos[0], opts)
	}
	if err != nil {
		return writeError(a.Stderr, human, err)
	}
	if human {
		if err := renderBoardHuman(a.Stdout, board); err != nil {
			return writeError(a.Stderr, true, err)
		}
		return ExitOK
	}
	if err := writeJSON(a.Stdout, board); err != nil {
		return writeError(a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runFlight(ctx context.Context, args []string) int {
	humanHint := EffectiveHumanFlag(args)
	fs := newFlagSet("flight")
	var (
		flightType string
		dateStr    string
		allDays    bool
		human      bool
		timeout    time.Duration
	)
	fs.StringVar(&flightType, "type", "all", "search departures, arrivals, or all")
	fs.StringVar(&dateStr, "date", "", "filter by local flight date YYYY-MM-DD")
	fs.BoolVar(&allDays, "all-days", false, "search full ~14-day schedule instead of 2-day board")
	fs.BoolVar(&human, "human", false, "human-readable output")
	fs.DurationVar(&timeout, "timeout", defaultCommandTimeout, "request timeout")

	boolFlags := map[string]bool{
		"--human": true, "-human": true,
		"--all-days": true, "-all-days": true,
	}
	valFlags := map[string]bool{
		"--type": true, "-type": true,
		"--date": true, "-date": true,
		"--timeout": true, "-timeout": true,
	}
	pos, err := parseFlags(fs, args, boolFlags, valFlags)
	if err != nil {
		return writeError(a.Stderr, humanHint, err)
	}
	if timeout <= 0 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: "--timeout must be greater than 0"})
	}
	if len(pos) != 2 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: "flight requires exactly two arguments: <airport> <flight>"})
	}
	if err := rejectExplicitEmptyFlags(fs, map[string]bool{"type": true, "date": true}); err != nil {
		return writeError(a.Stderr, human, err)
	}
	if err := aena.ValidateAirportQuery(pos[0]); err != nil {
		return writeError(a.Stderr, human, err)
	}

	opts := aena.FlightQueryOptions{
		Type:    flightType,
		Date:    dateStr,
		AllDays: allDays,
	}
	if err := aena.ValidateFlightQueryOptions(pos[1], opts); err != nil {
		return writeError(a.Stderr, human, err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := a.Client.Flight(reqCtx, pos[0], pos[1], opts)
	if err != nil {
		return writeError(a.Stderr, human, err)
	}
	if human {
		if err := renderFlightSearchHuman(a.Stdout, res); err != nil {
			return writeError(a.Stderr, true, err)
		}
		return ExitOK
	}
	if err := writeJSON(a.Stdout, res); err != nil {
		return writeError(a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runStatus(ctx context.Context, args []string) int {
	humanHint := EffectiveHumanFlag(args)
	fs := newFlagSet("status")
	var (
		dateStr string
		human   bool
		timeout time.Duration
	)
	fs.StringVar(&dateStr, "date", "", "target local date YYYY-MM-DD (default today in airport timezone)")
	fs.BoolVar(&human, "human", false, "human-readable output")
	fs.DurationVar(&timeout, "timeout", defaultCommandTimeout, "request timeout")

	boolFlags := map[string]bool{"--human": true, "-human": true}
	valFlags := map[string]bool{"--date": true, "-date": true, "--timeout": true, "-timeout": true}
	pos, err := parseFlags(fs, args, boolFlags, valFlags)
	if err != nil {
		return writeError(a.Stderr, humanHint, err)
	}
	if timeout <= 0 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: "--timeout must be greater than 0"})
	}
	if len(pos) != 1 {
		return writeError(a.Stderr, human, &aena.ValidationError{Message: "status requires exactly one <airport> argument"})
	}
	if err := rejectExplicitEmptyFlags(fs, map[string]bool{"date": true}); err != nil {
		return writeError(a.Stderr, human, err)
	}
	if err := aena.ValidateAirportQuery(pos[0]); err != nil {
		return writeError(a.Stderr, human, err)
	}
	if dateStr != "" {
		if _, err := aena.ValidateDate(dateStr); err != nil {
			return writeError(a.Stderr, human, err)
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	st, err := a.Client.AirportStatus(reqCtx, pos[0], dateStr)
	if err != nil {
		return writeError(a.Stderr, human, err)
	}
	if human {
		if err := renderStatusHuman(a.Stdout, st); err != nil {
			return writeError(a.Stderr, true, err)
		}
		return ExitOK
	}
	if err := writeJSON(a.Stdout, st); err != nil {
		return writeError(a.Stderr, false, err)
	}
	return ExitOK
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func rejectExplicitEmptyFlags(fs *flag.FlagSet, names map[string]bool) error {
	var foundErr error
	fs.Visit(func(f *flag.Flag) {
		if foundErr != nil {
			return
		}
		if names[f.Name] && strings.TrimSpace(f.Value.String()) == "" {
			foundErr = &aena.ValidationError{Message: fmt.Sprintf("--%s must not be empty", f.Name)}
		}
	})
	return foundErr
}

// EffectiveHumanFlag mirrors Go's flag bool parsing (strconv.ParseBool, respecting "--")
// so parse-error and early-env-error formatting match success formatting identically (L2).
func EffectiveHumanFlag(args []string) bool {
	human := false
	for _, tok := range args {
		if tok == "--" {
			break
		}
		if tok == "--human" || tok == "-human" {
			human = true
			continue
		}
		if strings.HasPrefix(tok, "--human=") || strings.HasPrefix(tok, "-human=") {
			idx := strings.IndexByte(tok, '=')
			if v, err := strconv.ParseBool(tok[idx+1:]); err == nil {
				human = v
			}
		}
	}
	return human
}

// parseFlags allows flags and positional arguments in any order, strictly enforces "--",
// and rejects option-looking tokens after value-taking flags (M2).
func parseFlags(fs *flag.FlagSet, args []string, boolFlags, valFlags map[string]bool) ([]string, error) {
	var flagArgs []string
	var posArgs []string

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			posArgs = append(posArgs, tok)
			continue
		}
		if tok == "-h" || tok == "--help" {
			return nil, &aena.ValidationError{Message: fmt.Sprintf("run 'aena help %s' for command usage", fs.Name())}
		}
		if strings.Contains(tok, "=") {
			flagArgs = append(flagArgs, tok)
			continue
		}
		if boolFlags[tok] {
			flagArgs = append(flagArgs, tok)
			continue
		}
		if valFlags[tok] {
			if i+1 >= len(args) {
				return nil, &aena.ValidationError{Message: fmt.Sprintf("flag %s requires a value", tok)}
			}
			next := args[i+1]
			if next == "--" || (strings.HasPrefix(next, "-") && next != "-") {
				return nil, &aena.ValidationError{Message: fmt.Sprintf("flag %s requires a value (got option %q; pass %s=%s for a literal leading dash)", tok, next, tok, next)}
			}
			flagArgs = append(flagArgs, tok, next)
			i++
			continue
		}
		return nil, &aena.ValidationError{Message: fmt.Sprintf("unknown flag %q", tok)}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return nil, &aena.ValidationError{Message: err.Error()}
	}
	posArgs = append(posArgs, fs.Args()...)
	return posArgs, nil
}

func writeUsage(w io.Writer) error {
	const usage = `aena — Spain AENA Infovuelos CLI & read-only stdio MCP server

Usage:
  aena <command> [arguments] [flags]

Commands:
  airports [query]                List Spain's 50 AENA airports (with IATA, ICAO, timezone)
  departures <airport>            Live departures board (rolling 2-day board, --limit 30)
  arrivals <airport>              Live arrivals board (rolling 2-day board, --limit 30)
  flight <airport> <flight>       Look up a flight number (e.g. MAD IB339, MAD IB415S, MAD JU7473)
  status <airport>                Rolling-window operational snapshot of visible marketing flights
  mcp                             Run read-only JSON-RPC 2.0 MCP server over stdio
  version                         Print CLI version
  help [command]                  Show general or per-command help

Common flags:
  --human                         Terminal-safe human output (default: JSON)
  --timeout <duration>            Request timeout (default: 25s)

Exit codes:
  0  Success
  1  Upstream, network, rate-limit (403/429), malformed response, or stdout write error
  2  Invalid arguments, flags, dates/times, or invalid AENA_BASE_URL
  3  Airport, flight, or out-of-horizon date not found, or ambiguous airport match
`
	_, err := io.WriteString(w, usage)
	return err
}

func commandHelpText(cmd string) (string, bool) {
	switch cmd {
	case "airports":
		return "Usage: aena airports [query] [--search <text>] [--human] [--timeout 25s]\n" +
			"List Spain's 50 AENA airports with IATA, ICAO, city, and IANA timezone (Europe/Madrid or Atlantic/Canary).\n" +
			"Tip: use 'aena airports GC' to list all 8 Canary Islands airports.\n", true
	case "departures":
		return "Usage: aena departures <airport> [--to <iata|city>] [--airline <code|name>] [--terminal <t>]\n" +
			"       [--status <status>] [--date YYYY-MM-DD] [--from HH:MM] [--until HH:MM]\n" +
			"       [--delayed-only] [--all-days] [--limit 30] [--human] [--timeout 25s]\n" +
			"Window: today and tomorrow use AENA's compact 2-day board; --all-days or dates before today / after tomorrow query\n" +
			"the full ~14-day Infovuelos rolling schedule (not a historical archive). Default --limit 30 (0 = all).\n", true
	case "arrivals":
		return "Usage: aena arrivals <airport> [--origin <iata|city>] [--airline <code|name>] [--terminal <t>]\n" +
			"       [--status <status>] [--date YYYY-MM-DD] [--from HH:MM] [--until HH:MM]\n" +
			"       [--delayed-only] [--all-days] [--limit 30] [--human] [--timeout 25s]\n" +
			"Window: today and tomorrow use AENA's compact 2-day board; --all-days or dates before today / after tomorrow query\n" +
			"the full ~14-day Infovuelos rolling schedule (not a historical archive). Default --limit 30 (0 = all).\n", true
	case "flight":
		return "Usage: aena flight <airport> <flight> [--type all|departures|arrivals] [--date YYYY-MM-DD] [--all-days] [--human] [--timeout 25s]\n" +
			"Matches IATA/ICAO prefixes (including AENA-supplied aliases), ignores leading zeros, and preserves letter suffixes\n" +
			"(e.g. IB339 == IB0339 == IBE339, IB415S == IB0415S == IBE0415S).\n", true
	case "status":
		return "Usage: aena status <airport> [--date YYYY-MM-DD] [--human] [--timeout 25s]\n" +
			"Rolling-window operational snapshot of visible marketing flights on the target local date (default today).\n" +
			"Separates measured delays (>=15m / >=900s) from AENA delayed status and excludes cancelled/diverted from delay stats.\n", true
	case "mcp":
		return "Usage: aena mcp\nRun the strictly read-only JSON-RPC 2.0 MCP server over stdin/stdout.\n", true
	case "version":
		return "Usage: aena version [--human]\nPrint the CLI version.\n", true
	default:
		return "", false
	}
}
