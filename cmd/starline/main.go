package main

import (
	"os"
)

func main() {
	opts := &cliOptions{
		out: os.Stdout,
		err: os.Stderr,
	}
	root := newRootCmd(opts, runServe)
	if err := root.Execute(); err != nil {
		code := reportCLIError(opts.err, opts.jsonOut, err)
		os.Exit(code)
	}
}
