package clicmds

import (
	"io"
	"os"
	"time"

	"starline/internal/apiclient"
)

// Env binds a host CLI's persistent flags and output streams into the shared
// observability and control Cobra command builders.
type Env struct {
	Client      func() (*apiclient.Client, error)
	Window      *string
	DryRun      *bool
	Yes         *bool
	JSONOut     *bool
	CompactJSON *bool
	Timeout     *time.Duration
	Out         io.Writer
	Err         io.Writer

	// Compact selects starlinectl's concise human formatting, extra kernel/sysproxy
	// status queries, and flag surface instead of starline's verbose defaults.
	Compact bool
}

func (e *Env) window() string {
	if e != nil && e.Window != nil {
		return *e.Window
	}
	return ""
}

func (e *Env) dryRun() bool {
	return e != nil && e.DryRun != nil && *e.DryRun
}

func (e *Env) yes() bool {
	return e != nil && e.Yes != nil && *e.Yes
}

func (e *Env) isJSON() bool {
	return e != nil && e.JSONOut != nil && *e.JSONOut
}

func (e *Env) isCompactJSON() bool {
	return e != nil && e.CompactJSON != nil && *e.CompactJSON
}

func (e *Env) timeout() time.Duration {
	if e != nil && e.Timeout != nil {
		return *e.Timeout
	}
	return 15 * time.Second
}

func (e *Env) out() io.Writer {
	if e != nil && e.Out != nil {
		return e.Out
	}
	return os.Stdout
}

func (e *Env) errOut() io.Writer {
	if e != nil && e.Err != nil {
		return e.Err
	}
	return os.Stderr
}

func (e *Env) chainSep() string {
	if e != nil && e.Compact {
		return " > "
	}
	return " › "
}

func (e *Env) client() (*apiclient.Client, error) {
	return e.Client()
}

// WriteJSONOr prints raw JSON when JSON output is enabled, or calls human otherwise.
func (e *Env) WriteJSONOr(raw []byte, human func() error) error {
	if e.isJSON() {
		if e.isCompactJSON() {
			return apiclient.PrintRawJSONCompact(e.out(), raw)
		}
		return apiclient.PrintRawJSON(e.out(), raw)
	}
	return human()
}

// WriteObj marshals v as JSON when JSON output is enabled, or calls human otherwise.
func (e *Env) WriteObj(v any, human func() error) error {
	if e.isJSON() {
		if e.isCompactJSON() {
			return apiclient.PrintJSONCompact(e.out(), v)
		}
		return apiclient.PrintJSON(e.out(), v)
	}
	return human()
}

func pickStr(compact bool, compactVal, fullVal string) string {
	if compact {
		return compactVal
	}
	return fullVal
}
