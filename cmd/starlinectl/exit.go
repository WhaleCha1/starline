package main

import (
	"fmt"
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

func exitErr(code int, format string, args ...any) error {
	return &CLIError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

func wrapExitErr(code int, msg string, err error) error {
	return &CLIError{Code: code, Msg: msg, Err: err}
}

func validateArgsErr(msg string) error {
	return &CLIError{Code: ExitBadArgs, Msg: msg}
}

func isConfirmMessage(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "confirm") || strings.Contains(lower, "确认")
}
