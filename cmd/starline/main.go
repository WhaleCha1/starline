package main

import (
	"os"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func init() {
	// Starline is a double-clickable Windows GUI app; disable Cobra's Explorer mousetrap
	// which otherwise intercepts double-clicks from Explorer/Desktop and exits silently.
	cobra.MousetrapHelpText = ""
}

func main() {
	opts := &cliOptions{
		out: os.Stdout,
		err: os.Stderr,
	}
	root := newRootCmd(opts, runServe)
	if err := root.Execute(); err != nil {
		code := apiclient.ReportError(opts.err, opts.jsonOut, err)
		os.Exit(code)
	}
}
