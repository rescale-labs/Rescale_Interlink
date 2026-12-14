package compat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/rescale/rescale-int/internal/models"
)

// setupCmdTest creates a command with a CompatContext already set, bypassing
// PersistentPreRunE auth. This isolates command-level validation tests from
// credential state on the test machine.
func setupCmdTest(cmd *cobra.Command) {
	cmd.SetContext(context.Background())
	SetCompatContext(cmd, &CompatContext{})
}

// isolateCredentials leaves a command no key to find: an empty home for every
// config location and no credential environment. A command that gets as far
// as resolving credentials fails there, before it could send a key anywhere.
func isolateCredentials(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(name, home)
	}
	for _, name := range []string{"RESCALE_API_KEY", "RESCALE_API_URL", "RESCALE_CONFIG_FILE"} {
		t.Setenv(name, "")
	}
}

func TestCompatCmdValidation(t *testing.T) {
	isolateCredentials(t) // the rows that "reach the API" stop at the missing key
	tests := []struct {
		name string
		// newCmd builds the command under test; setupCmdTest supplies a
		// CompatContext so PersistentPreRunE auth never runs.
		newCmd    func() *cobra.Command
		args      []string
		wantErr   string // error must mention this
		wantExact string // error message must equal this
		notWant   string // error must not mention this
	}{
		{name: "status requires job ID", newCmd: newStatusCmd, wantErr: "--job-id is required"},
		{name: "status -e reaches the API", newCmd: newStatusCmd, args: []string{"-e", "-j", "TEST123"}, notWant: "not yet implemented"},
		{name: "status --load-hours reaches the API", newCmd: newStatusCmd, args: []string{"--load-hours", "24", "-j", "TEST123"}, notWant: "not yet implemented"},

		{name: "list-info requires -c or -a", newCmd: newListInfoCmd, wantErr: "required"},
		{name: "list-info -c and -a are exclusive", newCmd: newListInfoCmd, args: []string{"-c", "-a"}, wantErr: "mutually exclusive"},
		{name: "list-info -d is deferred", newCmd: newListInfoCmd, args: []string{"-d"}, wantErr: "not yet implemented"},

		{name: "upload requires -f", newCmd: newUploadCmd, wantErr: "-f"},
		{name: "upload --copy-to-cfs is deferred", newCmd: newUploadCmd, args: []string{"--copy-to-cfs", "-f", "a.txt"}, wantErr: "not yet implemented"},
		{name: "upload -r reaches the API", newCmd: newUploadCmd, args: []string{"-r", "report.json", "-f", "a.txt"}, notWant: "not yet implemented"},
		{name: "upload -e reaches the API", newCmd: newUploadCmd, args: []string{"-e", "-f", "a.txt"}, notWant: "not yet implemented"},

		{name: "download-file requires an ID", newCmd: newDownloadFileCmd, wantErr: "required"},
		{name: "download-file -j and --file-id are exclusive", newCmd: newDownloadFileCmd, args: []string{"-j", "JOB1", "--file-id", "FILE1"}, wantErr: "mutually exclusive"},
		{name: "download-file --run-id reaches the API", newCmd: newDownloadFileCmd, args: []string{"-r", "RUN1", "-j", "JOB1"}, notWant: "not yet implemented"},
		// The -e -j rejection happens after GetAPIClient(), so without
		// credentials the auth error arrives first; either way it must fail.
		{name: "download-file -e -j fails", newCmd: newDownloadFileCmd, args: []string{"-e", "-j", "JOB1"}},
		{name: "download-file -e --file-id reaches the API", newCmd: newDownloadFileCmd, args: []string{"-e", "--file-id", "FILE1"}, notWant: "not yet implemented"},

		{name: "submit requires a script", newCmd: newSubmitCmd, wantErr: "script file required"},
		{name: "submit -e validates the script file", newCmd: newSubmitCmd, args: []string{"-e", "-i", "nonexistent_script.sh"}, notWant: "not yet implemented"},
		{name: "submit --p-cluster is accepted", newCmd: newSubmitCmd, args: []string{"--p-cluster", "CL1", "-i", "nonexistent_script.sh"}, notWant: "not yet implemented"},
		{name: "submit --waive-sla is accepted", newCmd: newSubmitCmd, args: []string{"--waive-sla", "-i", "nonexistent_script.sh"}, notWant: "not yet implemented"},

		{name: "list-files requires job ID", newCmd: newListFilesCmd, wantErr: "--job-id is required"},
		{name: "sync requires job ID", newCmd: newSyncCmd, wantExact: "--job-id is required"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := tt.newCmd()
			setupCmdTest(cmd)
			if err := cmd.Flags().Parse(tt.args); err != nil {
				t.Fatalf("flag parse: %v", err)
			}

			err := cmd.RunE(cmd, []string{})
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if tt.wantExact != "" && err.Error() != tt.wantExact {
				t.Errorf("error = %q, want exactly %q", err.Error(), tt.wantExact)
			}
			if tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want mention of %q", err, tt.wantErr)
			}
			if tt.notWant != "" && strings.Contains(err.Error(), tt.notWant) {
				t.Errorf("error = %v, should not mention %q", err, tt.notWant)
			}
		})
	}
}

// TestCompatRootCmdExecute drives commands through the root command so
// PersistentPreRunE (auth) runs, which is what a real invocation does.
func TestCompatRootCmdExecute(t *testing.T) {
	isolateCredentials(t)
	tests := []struct {
		name    string
		args    []string
		wantErr bool
		errWant string
		wantOut string // a command that succeeds prints this
	}{
		// Auth may fail before the missing-flag check; either way it errors.
		{name: "stop without job ID", args: []string{"stop"}, wantErr: true},
		{name: "delete without job ID", args: []string{"delete"}, wantErr: true},
		{name: "status still looks up a key first", args: []string{"status", "-j", "TEST123"}, wantErr: true, errWant: "no API key provided"},
		{name: "check-for-update needs no API key", args: []string{"check-for-update"}},
		{name: "check-for-update -i is deferred", args: []string{"check-for-update", "-i"}, wantErr: true, errWant: "not yet implemented"},
		// Commands that need no account run with no key, and so offline.
		{name: "spub says it is not supported", args: []string{"spub"}, wantErr: true, errWant: "compat command 'spub' is not supported in Interlink"},
		{name: "completion needs no API key", args: []string{"completion", "zsh", "--no-descriptions"}, wantOut: "#compdef"},
		{name: "a shell's completion request needs no API key", args: []string{"__complete", "st"}, wantOut: "status"},
		{name: "help needs no API key", args: []string{"help", "status"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rootCmd, _ := NewCompatRootCmd()
			var out strings.Builder
			rootCmd.SetOut(&out)
			rootCmd.SetArgs(tt.args)

			err := rootCmd.Execute()
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if !strings.Contains(out.String(), tt.wantOut) {
					t.Errorf("output = %q, want it to contain %q", out.String(), tt.wantOut)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if err.Error() == "" {
				t.Error("expected a non-empty error message")
			}
			if tt.errWant != "" && !strings.Contains(err.Error(), tt.errWant) {
				t.Errorf("error = %v, want mention of %q", err, tt.errWant)
			}
		})
	}
}

func TestCompatCmdFlags(t *testing.T) {
	tests := []struct {
		cmdName       string
		newCmd        func() *cobra.Command
		flag          string
		wantShorthand string
		wantHidden    bool
	}{
		{cmdName: "status", newCmd: newStatusCmd, flag: "job-id", wantShorthand: "j"},
		{cmdName: "status", newCmd: newStatusCmd, flag: "extended-output", wantShorthand: "e"},
		{cmdName: "status", newCmd: newStatusCmd, flag: "load-hours"},
		{cmdName: "download-file", newCmd: newDownloadFileCmd, flag: "file-id"},
		{cmdName: "download-file", newCmd: newDownloadFileCmd, flag: "run-id", wantShorthand: "r"},
		{cmdName: "submit", newCmd: newSubmitCmd, flag: "p-cluster"},
		{cmdName: "submit", newCmd: newSubmitCmd, flag: "waive-sla"},
		{cmdName: "upload", newCmd: newUploadCmd, flag: "report", wantShorthand: "r"},
		{cmdName: "list-files", newCmd: newListFilesCmd, flag: "run-id", wantShorthand: "r"},
	}

	for _, tt := range tests {
		t.Run(tt.cmdName+"/"+tt.flag, func(t *testing.T) {
			flag := tt.newCmd().Flags().Lookup(tt.flag)
			if flag == nil {
				t.Fatalf("--%s not registered", tt.flag)
			}
			if flag.Shorthand != tt.wantShorthand {
				t.Errorf("--%s shorthand = %q, want %q", tt.flag, flag.Shorthand, tt.wantShorthand)
			}
			if flag.Hidden != tt.wantHidden {
				t.Errorf("--%s hidden = %v, want %v", tt.flag, flag.Hidden, tt.wantHidden)
			}
		})
	}
}

// TestCompatCmdShorthandMappings pins the shorthands rescale-cli users type, so
// a renamed long flag cannot silently steal a letter.
func TestCompatCmdShorthandMappings(t *testing.T) {
	tests := []struct {
		cmdName   string
		newCmd    func() *cobra.Command
		shorthand string
		wantFlag  string
	}{
		{cmdName: "submit", newCmd: newSubmitCmd, shorthand: "f", wantFlag: "file-matcher"},
		{cmdName: "submit", newCmd: newSubmitCmd, shorthand: "s", wantFlag: "search"},
		{cmdName: "submit", newCmd: newSubmitCmd, shorthand: "i", wantFlag: "input-file"},
		{cmdName: "upload", newCmd: newUploadCmd, shorthand: "f", wantFlag: "files"},
		{cmdName: "upload", newCmd: newUploadCmd, shorthand: "d", wantFlag: "directory-id"},
	}

	for _, tt := range tests {
		t.Run(tt.cmdName+"/-"+tt.shorthand, func(t *testing.T) {
			flag := tt.newCmd().Flags().ShorthandLookup(tt.shorthand)
			if flag == nil {
				t.Fatalf("-%s shorthand not registered", tt.shorthand)
			}
			if flag.Name != tt.wantFlag {
				t.Errorf("-%s maps to %q, want %q", tt.shorthand, flag.Name, tt.wantFlag)
			}
		})
	}
}

func TestAllCommandsRegistered(t *testing.T) {
	rootCmd, _ := NewCompatRootCmd()

	expectedCmds := []string{
		"status", "stop", "delete", "submit", "upload",
		"download-file", "sync", "list-info", "list-files",
		"check-for-update", "spub",
	}

	for _, name := range expectedCmds {
		found := false
		for _, cmd := range rootCmd.Commands() {
			if cmd.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected command %q not found", name)
		}
	}
}

// Only the commands that need no account skip authentication: every other one
// finds a key and authenticates first, as rescale-cli does.
func TestRootCmd_AuthSkipAnnotation(t *testing.T) {
	rootCmd, _ := NewCompatRootCmd()
	for _, cmd := range rootCmd.Commands() {
		want := cmd.Name() == "check-for-update" || cmd.Name() == "spub"
		if got := cmd.Annotations["skipAuth"] == "true"; got != want {
			t.Errorf("command %q skipAuth = %v, want %v", cmd.Name(), got, want)
		}
	}
}

func TestRootCmd_ProfileFlagRegistered(t *testing.T) {
	rootCmd, _ := NewCompatRootCmd()
	flag := rootCmd.PersistentFlags().Lookup("profile")
	if flag == nil {
		t.Fatal("--profile flag not registered")
	}
	if flag.Hidden {
		t.Error("--profile should not be hidden")
	}
}

func TestWriteUploadReport_File(t *testing.T) {
	tmpDir := t.TempDir()
	reportPath := filepath.Join(tmpDir, "report.json")

	// Create minimal test data
	cf := &models.CloudFile{
		ID:   "file123",
		Name: "test.txt",
	}
	err := writeUploadReport(reportPath, []*models.CloudFile{cf})
	if err != nil {
		t.Fatalf("writeUploadReport() error: %v", err)
	}

	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("failed to read report: %v", err)
	}

	content := string(data)
	if !strings.Contains(content, "file123") {
		t.Errorf("report should contain file ID, got: %s", content)
	}
	if !strings.Contains(content, "test.txt") {
		t.Errorf("report should contain filename, got: %s", content)
	}
}

func TestWriteUploadReport_Stdout(t *testing.T) {
	// Test -r - (stdout) — just verify it doesn't error with valid input
	cf := &models.CloudFile{
		ID:   "file123",
		Name: "test.txt",
	}
	// Redirect stdout for test
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	err := writeUploadReport("-", []*models.CloudFile{cf})

	w.Close()
	os.Stdout = oldStdout

	if err != nil {
		t.Fatalf("writeUploadReport(-) error: %v", err)
	}

	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	r.Close()
	output := string(buf[:n])

	if !strings.Contains(output, "file123") {
		t.Errorf("stdout report should contain file ID, got: %s", output)
	}
}
