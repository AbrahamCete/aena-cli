package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/AbrahamCete/aena-cli/internal/aena"
	"github.com/AbrahamCete/aena-cli/internal/cli"
)

var version = ""

func resolveVersion() string {
	if v := strings.TrimSpace(version); v != "" {
		return v
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := strings.TrimSpace(bi.Main.Version); v != "" && v != "(devel)" {
			return v
		}
		var rev, ts string
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.time":
				ts = s.Value
			}
		}
		if len(rev) >= 12 {
			if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
				return fmt.Sprintf("v0.0.0-%s-%s", parsed.UTC().Format("20060102150405"), rev[:12])
			}
			return rev[:12]
		}
	}
	return "dev"
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var opts []aena.ClientOption
	if envURL := strings.TrimSpace(os.Getenv("AENA_BASE_URL")); envURL != "" {
		validated, err := aena.ValidateLoopbackBaseURL(envURL)
		if err != nil {
			b, _ := json.MarshalIndent(map[string]any{
				"error": map[string]any{
					"code":    "invalid_arguments",
					"message": err.Error(),
				},
			}, "", "  ")
			_, _ = fmt.Fprintln(os.Stderr, string(b))
			os.Exit(cli.ExitUsage)
		}
		opts = append(opts, aena.WithBaseURL(validated))
	}

	ver := resolveVersion()
	app := &cli.App{
		Version: ver,
		Client:  aena.NewClient(opts...),
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
	}
	os.Exit(app.Run(ctx, os.Args[1:]))
}
