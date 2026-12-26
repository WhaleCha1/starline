package apiclient

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	ExitOK             = 0
	ExitRuntimeErr     = 1
	ExitBadArgs        = 2
	ExitUnreachable    = 3
	ExitConfirmRefused = 4
	ExitValidationFail = 5
	ExitTimeout        = 6
	ExitAuthFail       = 7
	ExitBusy           = 8
)

// CLIError represents a command failure mapped to a stable CLI exit code (0-8).
type CLIError struct {
	Code int
	Msg  string
	Err  error
}

func (e *CLIError) Error() string {
	if e.Msg != "" && e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Msg, e.Err)
	}
	if e.Msg != "" {
		return e.Msg
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit code %d", e.Code)
}

func (e *CLIError) Unwrap() error {
	return e.Err
}

func ExitErr(code int, format string, args ...any) error {
	return &CLIError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

func WrapExitErr(code int, msg string, err error) error {
	return &CLIError{Code: code, Msg: msg, Err: err}
}

func ValidateArgsErr(msg string) error {
	return &CLIError{Code: ExitBadArgs, Msg: msg}
}

func IsConfirmMessage(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "confirm") || strings.Contains(lower, "确认")
}

// ReportError formats err as JSON or human-readable text and returns the mapped exit code.
func ReportError(w io.Writer, jsonOut bool, err error) int {
	return ReportErrorCompact(w, jsonOut, false, err)
}

// ReportErrorCompact formats err as pretty/compact JSON or human-readable text and returns the mapped exit code.
func ReportErrorCompact(w io.Writer, jsonOut, compact bool, err error) int {
	code := ExitRuntimeErr
	msg := err.Error()
	var ce *CLIError
	if errors.As(err, &ce) {
		code = ce.Code
		msg = ce.Error()
	} else if strings.Contains(msg, "unknown command") ||
		strings.Contains(msg, "unknown flag") ||
		strings.Contains(msg, "accepts ") ||
		strings.Contains(msg, "requires ") {
		code = ExitBadArgs
	}
	if jsonOut {
		payload := map[string]any{
			"ok":        false,
			"exit_code": code,
			"error":     msg,
		}
		if compact {
			_ = PrintJSONCompact(w, payload)
		} else {
			_ = PrintJSON(w, payload)
		}
	} else {
		_, _ = fmt.Fprintf(w, "error (exit %d): %s\n", code, msg)
	}
	return code
}
