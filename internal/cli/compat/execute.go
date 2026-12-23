package compat

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/startup"
)

// ExecuteCompat runs the compat-mode command tree.
// Returns (error, exitCode) where exitCode is 0 on success or 33 on error.
func ExecuteCompat() (error, int) {
	// Scripts read compat mode's output and count its processes and its time,
	// so it differs from the native CLI here. The transfer path's diagnostics
	// show only with RESCALE_DEBUG, rate limit and API retry waits do not, and
	// ShareRateLimit stays off: sharing would start the coordinator process and
	// wait for it. A compat command therefore paces its requests alone, beside
	// whatever the account's other Interlink processes send.
	var opts startup.Options
	if os.Getenv("RESCALE_DEBUG") != "" {
		opts.Log = os.Stderr
	}
	startup.Init(opts)

	rootCmd, cc := NewCompatRootCmd()

	// Signal handling — same pattern as cli.Execute()
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		for sig := range sigChan {
			if sig != nil {
				fmt.Fprintf(os.Stderr, "\nReceived signal %v, cancelling...\n", sig)
			}
		}
	}()

	// Normalize multi-char short flags and multi-value -f before Cobra parses
	rootCmd.SetArgs(NormalizeCompatArgs(os.Args[1:]))

	_, err := rootCmd.ExecuteC()

	// Clean up signal handler
	signal.Stop(sigChan)
	close(sigChan)

	if err != nil {
		if !cc.Quiet {
			// SLF4J one-liner only — no Interlink error report box in compat mode
			fmt.Fprintln(os.Stdout, FormatErrorMessage(reporting.RedactSecrets(err.Error())))
		}
		return err, ExitCodeCompatError
	}

	return nil, 0
}
