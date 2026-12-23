// Package cli provides the command-line interface for rescale-int.
package cli

import (
	"context"
	"crypto/fips140"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/logging"
	"github.com/rescale/rescale-int/internal/progress"
	"github.com/rescale/rescale-int/internal/reporting"
	"github.com/rescale/rescale-int/internal/resources"
	"github.com/rescale/rescale-int/internal/startup"
	"github.com/rescale/rescale-int/internal/version"
)

var (
	// Global flags
	cfgFile    string
	apiKey     string
	tokenFile  string // Path to file containing API key
	apiBaseURL string
	verbose    bool
	debug      bool
	timing     bool

	// Thread control flags
	maxThreads  int
	noAutoScale bool

	// Global logger
	logger *logging.Logger

	// Global context for signal handling
	rootContext context.Context
	cancelFunc  context.CancelFunc
)

// Version and BuildTime are re-exported from the version package
// for backwards compatibility. The actual version is set via LDFLAGS
// targeting the internal/version package.
var (
	Version   = version.Version
	BuildTime = version.BuildTime
)

// FIPSStatus returns FIPS 140-3 compliance status string
func FIPSStatus() string {
	if fips140.Enabled() {
		return "[FIPS 140-3]"
	}
	return "[FIPS: disabled]"
}

// applyTimingFlag turns --timing into RESCALE_TIMING=1, which is what the
// transfer path's timing check reads. The variable is set rather than mirrored
// in memory so a subprocess (the rate limit coordinator, a daemon) inherits it,
// as it does when the user exports it themselves.
func applyTimingFlag(enabled bool) {
	if enabled {
		os.Setenv("RESCALE_TIMING", "1")
	}
}

// NewRootCmd creates the root command for CLI mode.
func NewRootCmd() *cobra.Command {
	rootCmd := &cobra.Command{
		Use:   "rescale-int",
		Short: "Rescale Interlink - CLI and GUI for Rescale platform",
		Long: `Rescale Interlink ` + Version + ` - Built: ` + BuildTime + ` ` + FIPSStatus() + `
Tool for interacting with the Rescale platform via CLI or GUI.

CLI Mode (default):
  Command-line interface for job submission, file management,
  and pipeline execution.

GUI Mode (--gui flag):
  Graphical interface with job monitoring.

Security:
  FIPS 140-3 compliant cryptography for FedRAMP Moderate.`,
		// Cobra would print the usage text after every failure; executeRoot
		// prints it after the ones it helps with.
		SilenceUsage: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			applyTimingFlag(timing)

			// Initialize logger
			logger = reporting.RedactedLogger(os.Stdout)
			if VerboseOutput() {
				logging.SetGlobalLevel(-1) // Debug level (zerolog.DebugLevel)
			}

			// The transfer path's diagnostics are shown only when asked for,
			// and like the notices go through the progress bars while those are
			// live: straight to the terminal they land inside mpb's frame and
			// shred the bars. The notices are always shown, since "waiting on
			// rate limit" is how the user learns why a transfer is crawling.
			// 'daemon run' puts its own log in place of both.
			terminal := progress.SinkWriter(os.Stderr)
			opts := startup.Options{
				Notice:         func(_, message string) { fmt.Fprintf(terminal, "%s\n", message) },
				ShareRateLimit: true,
			}
			if VerboseOutput() {
				opts.Log = terminal
			}
			startup.Init(opts)
		},
	}

	// Cobra prints a failed command's error itself, so it goes through the
	// same redaction as every other output.
	rootCmd.SetErr(reporting.RedactWriter(os.Stderr))

	// Global flags
	rootCmd.PersistentFlags().StringVarP(&cfgFile, "config", "c", "", "Configuration file path")
	rootCmd.PersistentFlags().StringVar(&apiKey, "api-key", "", "Rescale API key (overrides all other sources)")
	rootCmd.PersistentFlags().StringVar(&tokenFile, "token-file", "", "Path to file containing API key")
	rootCmd.PersistentFlags().StringVar(&apiBaseURL, "api-url", "", "Rescale API base URL (overrides config)")
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "Verbose output (shows debug messages)")
	rootCmd.PersistentFlags().BoolVar(&debug, "debug", false, "Enable debug output (same as --verbose)")
	rootCmd.PersistentFlags().BoolVar(&timing, "timing", false, "Print [TIMING] transfer diagnostics (same as RESCALE_TIMING=1)")

	// Thread control flags for multi-threaded transfers
	rootCmd.PersistentFlags().IntVar(&maxThreads, "max-threads", 0, "Maximum threads for transfers (0 = auto-detect, range: 1-32)")
	rootCmd.PersistentFlags().BoolVar(&noAutoScale, "no-auto-scale", false, "Disable automatic thread scaling")

	// Version command (includes FIPS status)
	rootCmd.Version = Version + " (" + BuildTime + ") " + FIPSStatus()

	// Customize completion command description
	completionCmd := &cobra.Command{
		Use:   "completion [bash|zsh|fish|powershell]",
		Short: "Enable tab-completion for rescale-int commands",
		Long: `Generate shell completion scripts to enable tab-completion for rescale-int.

Tab-completion lets you press Tab to:
  • Auto-complete command names (e.g., "rescale-int j<Tab>" → "jobs")
  • Auto-complete flag names (e.g., "rescale-int jobs download --<Tab>" → shows all flags)
  • See available subcommands

QUICK START:

  macOS with zsh (default on modern Macs):
    mkdir -p ~/.zsh/completions
    rescale-int completion zsh > ~/.zsh/completions/_rescale-int
    # Then add to ~/.zshrc: fpath=(~/.zsh/completions $fpath)
    # Restart terminal

  macOS with bash:
    rescale-int completion bash > $(brew --prefix)/etc/bash_completion.d/rescale-int
    # Restart terminal

  Linux with bash:
    rescale-int completion bash | sudo tee /etc/bash_completion.d/rescale-int
    # Restart terminal

For detailed instructions, use: rescale-int completion [shell] --help`,
	}
	rootCmd.AddCommand(completionCmd)

	// Add subcommands for each shell
	completionCmd.AddCommand(&cobra.Command{
		Use:   "bash",
		Short: "Generate bash completion script",
		Long: `Generate the autocompletion script for bash.

SETUP INSTRUCTIONS:

macOS:
  1. Install bash-completion (if not already installed):
       brew install bash-completion@2

  2. Generate completion script:
       rescale-int completion bash > $(brew --prefix)/etc/bash_completion.d/rescale-int

  3. Add to ~/.bash_profile (if not already there):
       [[ -r "$(brew --prefix)/etc/profile.d/bash_completion.sh" ]] && . "$(brew --prefix)/etc/profile.d/bash_completion.sh"

  4. Restart your terminal

Linux:
  1. Install bash-completion (if not already installed):
       # Ubuntu/Debian:
       sudo apt-get install bash-completion
       # RHEL/CentOS:
       sudo yum install bash-completion

  2. Generate completion script:
       rescale-int completion bash | sudo tee /etc/bash_completion.d/rescale-int

  3. Restart your terminal

QUICK TEST (temporary, current session only):
  source <(rescale-int completion bash)`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return rootCmd.Root().GenBashCompletion(cmd.OutOrStdout())
		},
	})

	completionCmd.AddCommand(&cobra.Command{
		Use:   "zsh",
		Short: "Generate zsh completion script",
		Long: `Generate the autocompletion script for zsh.

SETUP INSTRUCTIONS:

macOS (modern Macs use zsh by default):
  1. Create completions directory:
       mkdir -p ~/.zsh/completions

  2. Generate completion script:
       rescale-int completion zsh > ~/.zsh/completions/_rescale-int

  3. Add to ~/.zshrc (if not already there):
       fpath=(~/.zsh/completions $fpath)
       autoload -Uz compinit && compinit

  4. Restart your terminal (or run: source ~/.zshrc)

Linux:
  1. Generate completion script:
       rescale-int completion zsh > "${fpath[1]}/_rescale-int"

  2. Restart your terminal

QUICK TEST (temporary, current session only):
  source <(rescale-int completion zsh)`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return rootCmd.Root().GenZshCompletion(cmd.OutOrStdout())
		},
	})

	completionCmd.AddCommand(&cobra.Command{
		Use:   "fish",
		Short: "Generate fish completion script",
		Long: `Generate the autocompletion script for fish.

SETUP INSTRUCTIONS:

  1. Generate completion script:
       rescale-int completion fish > ~/.config/fish/completions/rescale-int.fish

  2. Restart your terminal

QUICK TEST (temporary, current session only):
  rescale-int completion fish | source`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return rootCmd.Root().GenFishCompletion(cmd.OutOrStdout(), true)
		},
	})

	completionCmd.AddCommand(&cobra.Command{
		Use:   "powershell",
		Short: "Generate PowerShell completion script",
		Long: `Generate the autocompletion script for PowerShell.

SETUP INSTRUCTIONS (Windows):

  1. Find your PowerShell profile location:
       $PROFILE

  2. Generate completion script:
       rescale-int completion powershell >> $PROFILE

  3. Restart PowerShell

QUICK TEST (temporary, current session only):
  rescale-int completion powershell | Out-String | Invoke-Expression`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return rootCmd.Root().GenPowerShellCompletion(cmd.OutOrStdout())
		},
	})

	// Disable default completion command (we're adding our own above)
	rootCmd.CompletionOptions.DisableDefaultCmd = true

	return rootCmd
}

// Execute runs the CLI.
func Execute() error {
	// Create a context that can be cancelled by signals
	rootContext, cancelFunc = context.WithCancel(context.Background())

	// Set up signal handling for graceful cancellation
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	// Loop to handle multiple signals (e.g., user pressing Ctrl+C multiple times)
	go func() {
		for sig := range sigChan {
			fmt.Fprintf(os.Stderr, "\n\n🛑 Received signal %v, cancelling operations...\n", sig)
			fmt.Fprintf(os.Stderr, "   Please wait for cleanup to complete.\n\n")
			cancelFunc()
		}
	}()

	rootCmd := NewRootCmd()
	AddCommands(rootCmd)
	executedCmd, err := executeRoot(rootCmd)

	// Classify and auto-save report for blocking failures.
	// ExecuteC returns the actual subcommand that ran, so we get a meaningful operation
	// like "rescale-int folders upload-dir" instead of just "rescale-int".
	if err != nil {
		operation := ""
		if executedCmd != nil {
			operation = executedCmd.CommandPath()
		}
		reporting.HandleCLIError(err, "cli", operation)
	}

	// Clean up signal handler
	signal.Stop(sigChan)
	close(sigChan)

	return err
}

// executeRoot runs rootCmd and prints the failed command's usage text, which
// the root silences, where and as cobra would, but only after a refusal of what
// was typed: below any other failure it buries the error and tells the user
// they typed something wrong. Cobra does not print it for a command it could
// not find, which never ran (CalledAs is empty); it points to --help instead.
func executeRoot(rootCmd *cobra.Command) (*cobra.Command, error) {
	cmd, err := rootCmd.ExecuteC()
	if err != nil && cmd.CalledAs() != "" && reporting.IsCLIFlagError(err.Error()) {
		rootCmd.Println(cmd.UsageString())
	}
	return cmd, err
}

// AddCommands adds all subcommands to the root command.
func AddCommands(rootCmd *cobra.Command) {
	// Add command groups
	rootCmd.AddCommand(newPURCmd())
	rootCmd.AddCommand(newFilesCmd())
	rootCmd.AddCommand(newFoldersCmd())
	rootCmd.AddCommand(newJobsCmd())
	rootCmd.AddCommand(newHardwareCmd())
	rootCmd.AddCommand(newSoftwareCmd())
	rootCmd.AddCommand(newAutomationsCmd())
	rootCmd.AddCommand(newConfigCmd())
	rootCmd.AddCommand(newDaemonCmd())
	rootCmd.AddCommand(newServiceCmd())
	rootCmd.AddCommand(newCoordinatorCmd()) // internal: cross-process rate limit coordinator

	// Add shortcuts for convenience
	AddShortcuts(rootCmd)

	refuseStrayArguments(rootCmd)
}

// refuseStrayArguments gives every command below cmd that sets no Args the
// refusal noArguments makes, since cobra lets such a command pass over what it
// does not read. A command that reads arguments has to say so with Args. An
// argument to a group is a subcommand's name; see refuseUnknownSubcommand. A
// group that runs by itself ('service') answers for its arguments itself.
func refuseStrayArguments(cmd *cobra.Command) {
	for _, sub := range cmd.Commands() {
		if sub.HasSubCommands() {
			if !sub.Runnable() {
				refuseUnknownSubcommand(sub)
			}
			refuseStrayArguments(sub)
		} else if sub.Args == nil {
			sub.Args = noArguments(fmt.Sprintf("see '%s --help' for them, and quote a value that contains spaces", sub.CommandPath()))
		}
	}
}

// refuseUnknownSubcommand makes group refuse a word that names none of its
// subcommands. Cobra does that for the root command only: any other group
// prints its help and succeeds, and a script never learns of its typo.
func refuseUnknownSubcommand(group *cobra.Command) {
	unknown := func(word string) error {
		group.SuggestionsMinimumDistance = 2 // cobra's own for the root command
		msg := fmt.Sprintf("unknown command %q for %q", word, group.CommandPath())
		if near := group.SuggestionsFor(word); len(near) > 0 {
			msg += "\n\nDid you mean this?\n\t" + strings.Join(near, "\n\t") + "\n"
		}
		return reporting.UsageError(errors.New(msg))
	}

	// Cobra reads a command's Args only if the command runs. The group's usage
	// text is written as if it did not, since on its own it does nothing. The
	// commands below the group inherit both functions set here.
	group.Args = func(_ *cobra.Command, args []string) error {
		if words := withoutEmpty(args); len(words) > 0 {
			return unknown(words[0])
		}
		return nil
	}
	group.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	usage := group.UsageFunc()
	group.SetUsageFunc(func(cmd *cobra.Command) error {
		if cmd == group {
			run := group.RunE
			group.RunE = nil
			defer func() { group.RunE = run }()
		}
		return usage(cmd)
	})

	// The mistyped subcommand's flags are unknown to the group, and are read
	// first: the word before them is what is wrong.
	flagError := group.FlagErrorFunc()
	group.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		if words := withoutEmpty(group.Flags().Args()); cmd == group && len(words) > 0 {
			return unknown(words[0])
		}
		return flagError(cmd, err)
	})
}

// noArguments refuses a command line that carries an argument the command
// does not read, with advice on how to give what it was meant for. A flag
// takes one value, so a second name after a space is such an argument: the
// shell makes several of an unquoted pattern.
func noArguments(advice string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		args = withoutEmpty(args)
		if len(args) == 0 {
			return nil
		}
		if args[0] == "true" || args[0] == "false" {
			return reporting.UsageError(fmt.Errorf("unexpected argument %q: a flag that is on or off takes its value only after '=', as in --overwrite=%s",
				args[0], args[0]))
		}
		return reporting.UsageError(fmt.Errorf("unexpected argument %q: the command reads only flags; %s", args[0], advice))
	}
}

// withoutEmpty returns the arguments of args that say something. An empty one
// is what a script's unset variable leaves ("$EXTRA"), and is not refused.
func withoutEmpty(args []string) []string {
	return slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "" })
}

// VerboseOutput reports whether the user asked for debug output, via --verbose,
// --debug, or RESCALE_DEBUG. It decides whether the standard logger's transfer
// diagnostics are shown at all.
func VerboseOutput() bool {
	return verbose || debug || os.Getenv("RESCALE_DEBUG") != ""
}

// GetLogger returns the global CLI logger.
func GetLogger() *logging.Logger {
	if logger == nil {
		logger = reporting.RedactedLogger(os.Stdout)
	}
	return logger
}

// GetContext returns the global CLI context with signal handling.
// This context will be cancelled when the user presses Ctrl+C.
func GetContext() context.Context {
	if rootContext == nil {
		// Fallback to background context if called before Execute()
		return context.Background()
	}
	return rootContext
}

// CreateResourceManager creates a resource manager from global flags
func CreateResourceManager() *resources.Manager {
	// Validate maxThreads
	if maxThreads < 0 || maxThreads > 32 {
		fmt.Fprintf(os.Stderr, "Warning: --max-threads must be between 0 and 32, using auto-detect\n")
		maxThreads = 0
	}

	// Create resource manager config
	config := resources.Config{
		MaxThreads: maxThreads,
		AutoScale:  !noAutoScale,
	}

	return resources.NewManager(config)
}
