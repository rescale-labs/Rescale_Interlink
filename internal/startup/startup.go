// Package startup sets up, before the first request to the platform, what the
// native CLI, compat mode, the app and the auto-download daemon have in common:
// where the standard logger writes, who shows the rate limit notices, whether
// the process shares its rate limit with the other Interlink processes, and how
// much memory it aims to stay within.
package startup

import (
	"io"
	"log"

	"github.com/rescale/rescale-int/internal/ratelimit"
	"github.com/rescale/rescale-int/internal/ratelimit/coordinator"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/resources"
)

// ensureCoordinator is a variable so a test need not start a coordinator.
var ensureCoordinator = coordinator.EnsureCoordinatorClient

// Options is what each front end decides for itself.
type Options struct {
	// Log takes the standard logger's lines, which are the transfer path's
	// diagnostics ([BATCH], [SLOT], [CRED], [TIMING]). Nil drops them.
	Log io.Writer

	// LogStamps is set when Log puts a time on each line itself, so the
	// standard logger's own date and time are left out.
	LogStamps bool

	// Notice shows a rate limit or API retry notice, whose level is "info" or
	// "warn". Nil shows none.
	Notice func(level, message string)

	// ShareRateLimit makes the process take its turns from the coordinator that
	// the Interlink processes of one account share. The first request connects
	// to it, or starts it as a process of its own. Without it the process
	// paces its requests alone.
	ShareRateLimit bool
}

// Init applies o to the whole process. Credentials are redacted from every line
// Log and Notice get. A later call replaces what an earlier one set, as 'daemon
// run' does with what the CLI around it set; only a shared rate limit stays.
func Init(o Options) {
	flags := log.LstdFlags
	if o.LogStamps {
		flags = 0
	}
	log.SetFlags(flags)
	if o.Log != nil {
		log.SetOutput(reporting.RedactWriter(o.Log))
	} else {
		log.SetOutput(io.Discard) // unwrapped, so the logger does not even format the line
	}

	if o.Notice != nil {
		ratelimit.SetGlobalNotifyFunc(func(level, message string) {
			o.Notice(level, reporting.RedactSecrets(message))
		})
	} else {
		ratelimit.SetGlobalNotifyFunc(nil)
	}

	if o.ShareRateLimit {
		ratelimit.GlobalStore().SetCoordinatorEnsurer(ensureCoordinator)
	}

	resources.LimitMemory()
}
