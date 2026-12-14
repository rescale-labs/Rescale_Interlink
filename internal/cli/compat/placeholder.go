package compat

import (
	"fmt"

	"github.com/spf13/cobra"
)

// addPlaceholderCommands registers placeholder commands for rescale-cli
// commands that Interlink does not support. Each returns a descriptive error
// that goes through the standard error path (exit code 33), with no account
// needed to say so.
func addPlaceholderCommands(rootCmd *cobra.Command) {
	// SPUB (software publisher) placeholders
	spubCmd := &cobra.Command{
		Use:                "spub",
		Short:              "Software publisher commands (not available in compat mode)",
		Annotations:        map[string]string{"skipAuth": "true"},
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		Args:               cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return fmt.Errorf("compat command 'spub' is not supported in Interlink")
		},
	}
	spubPlaceholders := []string{
		"register", "upload", "validate", "list", "status",
	}
	for _, name := range spubPlaceholders {
		sub := &cobra.Command{
			Use:                name,
			Short:              fmt.Sprintf("Software publisher %s (not available in compat mode)", name),
			FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
			Args:               cobra.ArbitraryArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return fmt.Errorf("compat command 'spub %s' is not supported in Interlink", cmd.Name())
			},
		}
		spubCmd.AddCommand(sub)
	}
	rootCmd.AddCommand(spubCmd)
}
