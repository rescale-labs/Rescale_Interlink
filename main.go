// Rescale Interlink - Unified CLI and GUI Tool for Rescale platform
// FIPS 140-3 Compliant Build Required
//
// - No args + display available → GUI mode
// - No args + no display → CLI help
// - --gui → GUI mode; a CLI command beside it is refused
// - --cli → CLI mode (force): the rest of the command line is the CLI's
// - CLI subcommands/flags → CLI mode
//
// Build with: wails build (for all platforms)
package main

import (
	"embed"
	"fmt"
	"log"
	"os"
	"runtime"
	"slices"

	"github.com/rescale/rescale-int/internal/cli"
	"github.com/rescale/rescale-int/internal/cli/compat"
	"github.com/rescale/rescale-int/internal/config"
	intfips "github.com/rescale/rescale-int/internal/fips"
	"github.com/rescale/rescale-int/internal/launch"
	"github.com/rescale/rescale-int/internal/wailsapp"
)

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	// Linux-only environment mitigations. Must be set before GTK / WebKit
	// initialization so the underlying libraries pick them up on first use.
	if runtime.GOOS == "linux" {
		if os.Getenv("GTK_IM_MODULE") == "" {
			os.Setenv("GTK_IM_MODULE", "none")
		}
		// Disable GVFS remote-backend enumeration in the file chooser. Interlink
		// does not use GVFS remote paths; on some VDIs (notably RHEL 9) a broken
		// GVFS / D-Bus setup can crash the chooser during widget construction.
		// Opt out with RESCALE_ENABLE_GVFS=1 if a user relies on GVFS.
		if os.Getenv("RESCALE_ENABLE_GVFS") != "1" && os.Getenv("GIO_USE_VFS") == "" {
			os.Setenv("GIO_USE_VFS", "local")
		}
		// Force WebKitGTK off the DMA-BUF rendering path, which is known-broken
		// on RHEL 9 and contributes to GPU-related modal-dialog instability.
		// Opt out with RESCALE_GPU_ACCEL=1 if a user wants accelerated rendering.
		if os.Getenv("RESCALE_GPU_ACCEL") != "1" && os.Getenv("WEBKIT_DISABLE_DMABUF_RENDERER") == "" {
			os.Setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1")
		}
	}

	// Shared FIPS 140-3 compliance check (common to GUI and CLI binaries)
	intfips.Init("wails")

	// Warn if NTLM proxy is configured in FIPS mode —
	// NTLM uses non-FIPS algorithms (MD4/MD5) which may violate compliance for FRM platforms
	if intfips.Enabled {
		cfg, err := config.LoadConfigCSV(config.GetDefaultConfigPath())
		if err == nil && cfg != nil {
			if warning := cfg.ValidateNTLMForFIPS(); warning != "" {
				log.Printf("[WARN] NTLM proxy mode uses non-FIPS algorithms (MD4/MD5)")
				log.Printf("[WARN] For strict FIPS compliance, use 'basic' proxy mode")
			}
		}
	}
}

func main() {
	// Enable timing output (works with both GUI and CLI)
	if slices.Contains(os.Args, "--timing") {
		os.Setenv("RESCALE_TIMING", "1")
	}

	gui, args, err := launch.Mode(os.Args)
	os.Args = args // without --cli and --gui, when --cli chose the CLI

	// Compat mode detection (before GUI/CLI mode check)
	if compat.IsCompatMode(os.Args) {
		os.Args = compat.FilterCompatFlag(os.Args)
		err, exitCode := compat.ExecuteCompat()
		if err != nil {
			os.Exit(exitCode)
		}
		return
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if !gui {
		// CLI mode - use the proper CLI root command with all persistent flags
		if err := cli.Execute(); err != nil {
			os.Exit(1)
		}
		return
	}

	// GUI mode - launch Wails GUI
	wailsapp.Assets = assets
	if err := wailsapp.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
