package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/AbrahamCete/aena-cli/internal/aena"
)

const (
	ExitOK       = 0
	ExitUpstream = 1
	ExitUsage    = 2
	ExitNotFound = 3
)

type cliErrorEnvelope struct {
	Error cliErrorBody `json:"error"`
}

type cliErrorBody struct {
	Code         string                    `json:"code"`
	Message      string                    `json:"message"`
	StatusCode   int                       `json:"status_code,omitempty"`
	RetryAfter   string                    `json:"retry_after,omitempty"`
	TotalMatches int                       `json:"total_matches,omitempty"`
	Candidates   []aena.AmbiguousCandidate `json:"candidates,omitempty"`
}

func writeError(stderr io.Writer, human bool, err error) int {
	code, body := classifyError(err)
	if human {
		var buf bytes.Buffer
		fmt.Fprintf(&buf, "Error: %s\n", sanitizeText(body.Message))
		if len(body.Candidates) > 0 {
			fmt.Fprintln(&buf, "Candidates:")
			for _, c := range body.Candidates {
				fmt.Fprintf(&buf, "  %s  %-4s  %s (%s)\n", sanitizeText(c.IATA), sanitizeText(c.ICAO), sanitizeText(c.Name), sanitizeText(c.City))
			}
		}
		_, _ = stderr.Write(buf.Bytes())
		return code
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(cliErrorEnvelope{Error: body})
	_, _ = stderr.Write(buf.Bytes())
	return code
}

func classifyError(err error) (int, cliErrorBody) {
	if err == nil {
		return ExitOK, cliErrorBody{}
	}
	var valErr *aena.ValidationError
	if errors.As(err, &valErr) {
		return ExitUsage, cliErrorBody{Code: "invalid_arguments", Message: valErr.Message}
	}
	var ambErr *aena.AmbiguousMatchError
	if errors.As(err, &ambErr) {
		return ExitNotFound, cliErrorBody{
			Code:         "ambiguous_airport",
			Message:      ambErr.Error(),
			TotalMatches: ambErr.TotalMatches,
			Candidates:   ambErr.Candidates,
		}
	}
	var nfErr *aena.NotFoundError
	if errors.As(err, &nfErr) {
		return ExitNotFound, cliErrorBody{Code: "not_found", Message: nfErr.Message}
	}
	var upErr *aena.UpstreamError
	if errors.As(err, &upErr) {
		errCode := "upstream_error"
		if upErr.Blocked {
			errCode = "rate_limited"
		}
		return ExitUpstream, cliErrorBody{
			Code:       errCode,
			Message:    upErr.Error(),
			StatusCode: upErr.StatusCode,
			RetryAfter: upErr.RetryAfter,
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ExitUpstream, cliErrorBody{Code: "timeout", Message: "request timed out"}
	}
	if errors.Is(err, context.Canceled) {
		return ExitUpstream, cliErrorBody{Code: "canceled", Message: "request canceled"}
	}
	return ExitUpstream, cliErrorBody{Code: "error", Message: strings.TrimSpace(err.Error())}
}
