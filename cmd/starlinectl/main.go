package main

import (
	"os"

	"starline/internal/apiclient"
)

func main() {
	opts := &cliOptions{
		out: os.Stdout,
		err: os.Stderr,
	}
	root := newRootCmd(opts)
	if err := root.Execute(); err != nil {
		code := apiclient.ReportErrorCompact(opts.err, opts.jsonOut, opts.compactJSON, err)
		os.Exit(code)
	}
}
