package config

import (
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/rescale/rescale-int/internal/ipc"
	"github.com/rescale/rescale-int/internal/util/paths"
	"github.com/rescale/rescale-int/internal/validation"
)

// Config represents the application configuration for Rescale Interlink.
type Config struct {
	// Worker settings
	TarWorkers    int
	UploadWorkers int
	JobWorkers    int

	// Proxy settings
	ProxyMode     string // "no-proxy", "ntlm" when supported by build, "basic", "system"
	ProxyHost     string
	ProxyPort     int
	ProxyUser     string
	ProxyPassword string
	NoProxy       string // Comma-separated list of hosts to bypass proxy
	ProxyWarmup   bool

	// API settings
	APIKey     string
	APIBaseURL string

	// Rescale tenant URL (for v2/v3 API calls)
	TenantURL string

	// Tarball options
	ExcludePatterns   []string // Patterns to exclude from tarballs (e.g., *.log, *.tmp)
	IncludePatterns   []string // Include-only patterns (mutually exclusive with exclude)
	FlattenTar        bool     // Remove subdirectory structure in tarballs
	RunSubpath        string   // Subpath to traverse before finding run directories (e.g., "Simcodes/Powerflow")
	ValidationPattern string   // Pattern to validate runs (e.g., "*.avg.fnc"), opt-in feature (default: disabled)

	// Tar compression
	TarCompression string // "none" or "gzip" (normalized from legacy "gz")

	// Retry settings
	MaxRetries int // Maximum upload retry attempts (default: 1)

	// Upload conflict detection mode
	// CheckConflictsBeforeUpload controls how file upload conflicts are detected.
	//
	// When false (default - FAST MODE):
	//   - Upload files directly without checking if they exist first
	//   - Handle conflicts only if upload fails with "already exists" error
	//   - Makes 1 API call per file (RegisterFile only)
	//   - Faster: ~2.3 hours for 13,440 files
	//
	// When true (SAFE MODE - enabled with --check-conflicts, or with --sequential and
	// --merge-folder-conflicts):
	//   - Check if files exist before uploading
	//   - Present conflict options BEFORE starting upload
	//   - Makes 1-2 API calls per file (a cached folder listing + RegisterFile)
	//   - Slower: ~2.3-4.6 hours for 13,440 files depending on folder structure
	//   - More predictable: user sees all conflicts upfront
	CheckConflictsBeforeUpload bool

	// File browser sort preferences (persisted across sessions)
	SortField     string // "name", "size", "modified" (default: "name")
	SortAscending bool   // true = ascending, false = descending (default: true)

	// Detailed logging toggle for timing/metrics in Activity tab
	DetailedLogging bool

	// Organization code for org-scoped project assignment
	OrgCode string

	// FlattenJobDownload, when true, strips the leading "Input"/"Output" job
	// subfolder segment when downloading a job folder in the File Browser, so
	// files land directly under the job folder (matching the auto-download
	// layout) instead of under Input/ and Output/ subfolders. Default false
	// (preserve the existing Input/Output split for backward compatibility).
	FlattenJobDownload bool
}

// LoadConfigCSV loads configuration from a CSV file
// CSV format: key,value pairs
func LoadConfigCSV(path string) (*Config, error) {
	cfg := &Config{
		TarWorkers:        4,
		UploadWorkers:     4,
		JobWorkers:        4,
		ProxyMode:         "no-proxy",
		APIBaseURL:        "https://platform.rescale.com",
		ValidationPattern: "", // validation is opt-in, disabled by default
		TarCompression:    "none",
		MaxRetries:        1,
		SortField:         "name",
		SortAscending:     true,
	}

	if path == "" {
		return cfg, nil
	}

	// Check if file exists
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return cfg, nil // Return defaults if config doesn't exist
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open config file: %w", err)
	}
	defer file.Close()

	reader := csv.NewReader(file)
	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("failed to read config CSV: %w", err)
	}

	// Parse key-value pairs
	for i, record := range records {
		if i == 0 {
			// Skip header row if it looks like a header
			if len(record) >= 2 && strings.ToLower(record[0]) == "key" {
				continue
			}
		}

		if len(record) < 2 {
			continue
		}

		key := strings.TrimSpace(strings.ToLower(record[0]))
		value := strings.TrimSpace(record[1])

		switch key {
		case "tar_workers":
			if v, err := strconv.Atoi(value); err == nil {
				cfg.TarWorkers = v
			}
		case "upload_workers":
			if v, err := strconv.Atoi(value); err == nil {
				cfg.UploadWorkers = v
			}
		case "job_workers":
			if v, err := strconv.Atoi(value); err == nil {
				cfg.JobWorkers = v
			}
		case "proxy_mode":
			cfg.ProxyMode = value
		case "proxy_host":
			cfg.ProxyHost = value
		case "proxy_port":
			if v, err := strconv.Atoi(value); err == nil {
				cfg.ProxyPort = v
			}
		case "proxy_user":
			cfg.ProxyUser = value
		case "proxy_password":
			// SECURITY: Ignore proxy_password from config files
			// Proxy passwords should be entered at runtime via secure prompt
			// This maintains backwards compatibility with old config files
			if value != "" {
				// Straight to stderr: a security notice the user must see, and the
				// CLI drops the standard logger's output unless asked for it.
				fmt.Fprintln(os.Stderr, "[WARN] proxy_password in config file is ignored for security - use secure prompt at runtime")
			}
		case "no_proxy":
			cfg.NoProxy = value
		case "proxy_warmup":
			cfg.ProxyWarmup = strings.ToLower(value) == "true" || value == "1"
		case "api_key":
			// SECURITY: Ignore api_key from config files
			// API keys should be provided via RESCALE_API_KEY env var or --token-file flag
			// This maintains backwards compatibility with old config files
			if value != "" {
				fmt.Fprintln(os.Stderr, "[WARN] api_key in config file is ignored for security - use RESCALE_API_KEY env var or --token-file flag")
			}
		case "api_base_url":
			cfg.APIBaseURL = value
			if value != "" {
				cfg.TenantURL = value
			}
		case "tenant_url":
			cfg.TenantURL = value
			if value != "" {
				cfg.APIBaseURL = value
			}
		case "exclude_pattern":
			// Parse semicolon-separated patterns
			if value != "" {
				cfg.ExcludePatterns = strings.Split(value, ";")
				for i := range cfg.ExcludePatterns {
					cfg.ExcludePatterns[i] = strings.TrimSpace(cfg.ExcludePatterns[i])
				}
			}
		case "include_pattern":
			// Parse semicolon-separated patterns
			if value != "" {
				cfg.IncludePatterns = strings.Split(value, ";")
				for i := range cfg.IncludePatterns {
					cfg.IncludePatterns[i] = strings.TrimSpace(cfg.IncludePatterns[i])
				}
			}
		case "flatten_tar":
			cfg.FlattenTar = strings.ToLower(value) == "true" || value == "1"
		case "run_subpath":
			cfg.RunSubpath = value
		case "validation_pattern":
			cfg.ValidationPattern = value
		case "tar_compression":
			cfg.TarCompression = value
		case "max_retries":
			if v, err := strconv.Atoi(value); err == nil {
				cfg.MaxRetries = v
			}
		case "sort_field":
			cfg.SortField = value
		case "sort_ascending":
			cfg.SortAscending = strings.ToLower(value) == "true" || value == "1"
		case "detailed_logging":
			cfg.DetailedLogging = strings.ToLower(value) == "true" || value == "1"
		case "org_code":
			cfg.OrgCode = value
		case "flatten_job_download":
			cfg.FlattenJobDownload = strings.ToLower(value) == "true" || value == "1"
		}
	}

	// Normalize: tenant_url is a legacy alias for api_base_url.
	// Ensure they stay in sync — if one is set and the other isn't, copy.
	if cfg.APIBaseURL == "" && cfg.TenantURL != "" {
		cfg.APIBaseURL = cfg.TenantURL
	}
	if cfg.TenantURL == "" && cfg.APIBaseURL != "" {
		cfg.TenantURL = cfg.APIBaseURL
	}

	// Validate mutual exclusivity of include/exclude patterns
	if len(cfg.IncludePatterns) > 0 && len(cfg.ExcludePatterns) > 0 {
		return nil, fmt.Errorf("include_pattern and exclude_pattern are mutually exclusive")
	}

	return cfg, nil
}

// SaveConfigCSV saves configuration to a CSV file
// Secrets:
//
//	Persisted to disk (strict permissions):
//	  - API key → token file (owner-only ACL via WriteTokenFile).
//	Never persisted, prompted per-session:
//	  - Proxy password.
//
// Before adding a new field that holds a secret, decide which list it
// belongs in and document it here. Persisting a new secret is a security
// decision (threat-model change), not an implementation convenience.
//
// CSV format: key,value pairs
func SaveConfigCSV(cfg *Config, path string) error {
	// One save at a time: the app saves from several places, and two saves
	// under way together would meet at the one staging file.
	saveMu.Lock()
	defer saveMu.Unlock()
	if cfg != nil {
		if err := ValidateProxyModeForBuild(cfg.ProxyMode); err != nil {
			return err
		}
	}

	// Ensure parent directory exists (fixes Windows issue where directory may not exist)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	// Write all config fields
	// SECURITY: api_key and proxy_password are intentionally NOT saved to config files
	// API keys should be provided via RESCALE_API_KEY env var or --token-file flag
	// Proxy passwords should be entered at runtime via secure prompt

	// tenant_url is a legacy alias of api_base_url, and the load reads it last,
	// so it is written with api_base_url's value whenever that is set: the app's
	// region selector changes api_base_url alone.
	apiBaseURL := cfg.APIBaseURL
	tenantURL := cfg.TenantURL
	if apiBaseURL != "" {
		tenantURL = apiBaseURL
	}
	if apiBaseURL == "" && tenantURL != "" {
		apiBaseURL = tenantURL
	}

	records := [][]string{
		{"key", "value"},
		{"tar_workers", strconv.Itoa(cfg.TarWorkers)},
		{"upload_workers", strconv.Itoa(cfg.UploadWorkers)},
		{"job_workers", strconv.Itoa(cfg.JobWorkers)},
		{"proxy_mode", cfg.ProxyMode},
		{"proxy_host", cfg.ProxyHost},
		{"proxy_port", strconv.Itoa(cfg.ProxyPort)},
		{"proxy_user", cfg.ProxyUser},
		// proxy_password intentionally omitted for security
		{"no_proxy", cfg.NoProxy},
		{"proxy_warmup", strconv.FormatBool(cfg.ProxyWarmup)},
		// api_key intentionally omitted for security
		{"api_base_url", apiBaseURL},
		{"tenant_url", tenantURL},
		{"exclude_pattern", strings.Join(cfg.ExcludePatterns, ";")},
		{"include_pattern", strings.Join(cfg.IncludePatterns, ";")},
		{"flatten_tar", strconv.FormatBool(cfg.FlattenTar)},
		{"run_subpath", cfg.RunSubpath},
		{"validation_pattern", cfg.ValidationPattern},
		{"tar_compression", cfg.TarCompression},
		{"max_retries", strconv.Itoa(cfg.MaxRetries)},
		{"sort_field", cfg.SortField},
		{"sort_ascending", strconv.FormatBool(cfg.SortAscending)},
		{"detailed_logging", strconv.FormatBool(cfg.DetailedLogging)},
		{"org_code", cfg.OrgCode},
		{"flatten_job_download", strconv.FormatBool(cfg.FlattenJobDownload)},
	}

	// Write ALL values unconditionally. A previous filter skipped "0", "false",
	// and "" values, which silently reverted settings like sort_ascending=false,
	// max_retries=0, and cleared proxy settings to defaults on reload.
	if err := replaceCSV(path, records); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	return nil
}

// ErrReadOnlyFile is what a save matches when it refuses to replace a file made
// read-only.
var ErrReadOnlyFile = errors.New("is read-only")

// replaceCSV writes records to path; the caller holds saveMu.
//
// The file is replaced whole or not at all, so a save that fails keeps the
// earlier file instead of leaving part of the new one. Through a link the file
// it names is replaced, so the link stays. A new file gets the mode os.Create
// gives; an existing one keeps its own, so a save never widens who can read it.
func replaceCSV(path string, records [][]string) error {
	write := func(w io.Writer) error { return csv.NewWriter(w).WriteAll(records) }
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if target, err := filepath.EvalSymlinks(path); err == nil {
			path = target
		}
	}
	perm := os.FileMode(0o666)
	info, statErr := os.Stat(path)
	if statErr == nil {
		if writtenInPlace(info.Mode()) {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			return cmp.Or(write(f), f.Close())
		}
		perm = info.Mode().Perm()
		// A read-only file stays as its owner set it.
		if perm&0o200 == 0 {
			return fmt.Errorf("%s %w; make it writable, then save again", path, ErrReadOnlyFile)
		}
	}
	if err := paths.WriteFileAtomic(path, perm, false, write); err != nil {
		if errors.Is(err, paths.ErrStagingRefused) {
			return refusedSave{fmt.Errorf("%w; move it away, then save again", err)}
		}
		// Only making the new file fails with a path error of this kind.
		var staging *fs.PathError
		if errors.As(err, &staging) && errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("a save first writes a new file beside %s, so its folder must allow new files: %w", path, err)
		}
		return err
	}
	if statErr == nil {
		// The new file was created under the umask; the one it replaces had
		// this mode.
		_ = os.Chmod(path, perm)
	}
	return nil
}

// refusedSave is a save refused for what stands where it stages its file. It
// matches validation.ErrRefusedTarget, the mark of a path the user can clear, so
// the refusal saves no error report.
type refusedSave struct{ error }

func (e refusedSave) Unwrap() error { return e.error }

func (refusedSave) Is(target error) bool { return target == validation.ErrRefusedTarget }

// writtenInPlace reports whether a save writes into what has this mode: a
// device or a pipe takes the data itself, where a file renamed over it would
// stand in its place. (A folder refuses the write.) Everything that holds data
// is replaced instead, so no old rows stay behind a shorter save: Windows
// reports some files, such as cloud-synced ones, as irregular.
func writtenInPlace(mode os.FileMode) bool { return !validation.IsFile(mode) }

// saveMu serializes SaveConfigCSV and SaveJobsCSV within this process.
var saveMu sync.Mutex

// sameKey reports whether every non-empty value is identical, i.e. the API key
// sources agree and there is nothing for the user to resolve.
func sameKey(values ...string) bool {
	first := ""
	for _, v := range values {
		if v == "" {
			continue
		}
		if first == "" {
			first = v
			continue
		}
		if v != first {
			return false
		}
	}
	return true
}

// MergeWithFlagsAndTokenFile merges config with flags, token file, and environment variables
// Priority (highest to lowest):
//  1. --api-key flag (command line)
//  2. RESCALE_API_KEY environment variable
//  3. --token-file flag (explicit token file path)
//  4. Default token file (GetDefaultTokenPath: ~/.config/rescale/token, on
//     Windows %LOCALAPPDATA%\Rescale\Interlink\token)
//
// Warning: If multiple sources are set, only the highest priority source is used.
func (c *Config) MergeWithFlagsAndTokenFile(apiKey, tokenFilePath, apiBaseURL string) {
	// Track API key sources for warning messages
	var apiKeySources []string

	// 0. Default token file (lowest priority - created by 'config init')
	var defaultTokenKey string
	if defaultTokenPath := GetDefaultTokenPath(); defaultTokenPath != "" {
		if tokenKey, err := ReadTokenFile(defaultTokenPath); err == nil && tokenKey != "" {
			defaultTokenKey = tokenKey
			apiKeySources = append(apiKeySources, fmt.Sprintf("default token file (%s)", defaultTokenPath))
		}
	}

	// 1. Explicit token file (--token-file flag)
	var explicitTokenKey string
	if tokenFilePath != "" {
		if tokenKey, err := ReadTokenFile(tokenFilePath); err == nil && tokenKey != "" {
			explicitTokenKey = tokenKey
			apiKeySources = append(apiKeySources, "--token-file flag")
		}
	}

	// 2. Environment variable
	envKey := os.Getenv("RESCALE_API_KEY")
	if envKey != "" {
		apiKeySources = append(apiKeySources, "RESCALE_API_KEY environment variable")
	}

	// 3. Command-line flag (highest priority)
	if apiKey != "" {
		apiKeySources = append(apiKeySources, "--api-key flag")
	}

	// Warn only when the sources actually disagree. 'config init' writes the
	// default token file and then tells the user to export RESCALE_API_KEY or
	// pass --token-file, so several sources holding the same key is the
	// documented setup, not a mistake worth three warning lines on every run.
	if len(apiKeySources) > 1 && !sameKey(defaultTokenKey, explicitTokenKey, envKey, apiKey) {
		fmt.Fprintf(os.Stderr,
			"[WARN] API key set from several sources with different values (%v); using %s "+
				"(precedence: --api-key > RESCALE_API_KEY > --token-file > default token file)\n",
			apiKeySources, apiKeySources[len(apiKeySources)-1])
	}

	// Apply API key in order of priority (lowest to highest, each overwriting the previous)
	if defaultTokenKey != "" {
		c.APIKey = defaultTokenKey
	}
	if explicitTokenKey != "" {
		c.APIKey = explicitTokenKey
	}
	if envKey != "" {
		c.APIKey = envKey
	}
	if apiKey != "" {
		c.APIKey = apiKey
	}

	// Environment URL overrides
	if envURL := os.Getenv("RESCALE_API_URL"); envURL != "" {
		c.APIBaseURL = envURL
		c.TenantURL = envURL
	}
	// In cmd, set HTTPS_PROXY=http://proxy:8080 && … keeps the space before the &&.
	if envProxy := strings.TrimSpace(os.Getenv("HTTPS_PROXY")); envProxy != "" && c.ProxyHost == "" {
		c.parseProxyURL(envProxy)
	}

	// Command-line flag (highest priority)
	if apiBaseURL != "" {
		c.APIBaseURL = apiBaseURL
		c.TenantURL = apiBaseURL
	}

	// Ensure HTTPS scheme
	if c.APIBaseURL != "" && !strings.HasPrefix(c.APIBaseURL, "http") {
		c.APIBaseURL = "https://" + c.APIBaseURL
	}
	if c.TenantURL != "" && !strings.HasPrefix(c.TenantURL, "http") {
		c.TenantURL = "https://" + c.TenantURL
	}
}

// reHostAndBadPort matches a host, an IPv6 one with its brackets, with one port
// after it, whatever that holds, and then nothing or a path.
var reHostAndBadPort = regexp.MustCompile(`^(\[[\da-fA-F:.]+\]|[\w\pL.-]+):[^:/?#]*(?:[/?#]|$)`)

// parseProxyURL takes the host and port from HTTPS_PROXY, a URL or host:port.
// System mode, which the address switches on, reads the variable itself.
func (c *Config) parseProxyURL(proxyURL string) {
	if !strings.Contains(proxyURL, "://") {
		proxyURL = "http://" + proxyURL
	}
	// An "@" behind the host means that the address was not read as intended,
	// as for a "/" or "#" before it that is not percent-encoded.
	u, err := url.Parse(proxyURL)
	misread := err != nil || strings.Contains(u.Opaque+u.Path+u.RawQuery+u.Fragment, "@")
	switch {
	case !misread:
		// An IPv6 address keeps its brackets: proxy_host is joined to the port as it is.
		c.ProxyHost = strings.TrimSuffix(u.Host, ":"+u.Port())
		if port, err := strconv.Atoi(u.Port()); err == nil {
			c.ProxyPort = port
		}
	case !strings.Contains(strings.ReplaceAll(proxyURL, "%40", "@"), "@"):
		// There is no login in it. Where only the port cannot be read the host is
		// known, and basic and ntlm mode go to it at the configured port.
		_, address, _ := strings.Cut(proxyURL, "://")
		if m := reHostAndBadPort.FindStringSubmatch(address); m != nil {
			c.ProxyHost = m[1]
		}
	}
	if (misread || c.ProxyHost != "") && c.ProxyMode == "no-proxy" {
		c.ProxyMode = "system"
	}
	if misread || c.ProxyHost == "" {
		// To stderr, not to the logger, whose output the CLI drops. The line does
		// not repeat the address.
		fmt.Fprintln(os.Stderr, "[WARN] HTTPS_PROXY could not be read as a proxy address, so connections may fail or go out without the proxy. "+
			"Write it as http://host:port, and percent-encode special characters in a login (%25 for %, %2F for /, %23 for #).")
	}
}

// Validate checks if the configuration is valid
func (c *Config) Validate() error {
	if c.APIKey == "" {
		return fmt.Errorf("API key is required (set via RESCALE_API_KEY env var or --token-file flag)")
	}
	if c.APIBaseURL == "" {
		return fmt.Errorf("API base URL is required")
	}
	if err := ValidateProxyModeForBuild(c.ProxyMode); err != nil {
		return err
	}
	// Defense-in-depth: also validate platform URL here for paths that
	// check config validity before creating a client.
	if err := ValidatePlatformURL(c.APIBaseURL); err != nil {
		return fmt.Errorf("invalid platform URL %q: %w", AddressForMessages(c.APIBaseURL), err)
	}
	if c.TarWorkers < 1 {
		return fmt.Errorf("tar_workers must be at least 1")
	}
	if c.UploadWorkers < 1 {
		return fmt.Errorf("upload_workers must be at least 1")
	}
	if c.JobWorkers < 1 {
		return fmt.Errorf("job_workers must be at least 1")
	}
	return nil
}

// IsFRMPlatform returns true if the URL is a FedRAMP-regulated platform.
// FRM platforms require strict FIPS 140-3 compliance.
// NTLM proxy mode uses non-FIPS algorithms (MD4/MD5) and must be disabled for these platforms.
// Uses proper URL hostname parsing instead of substring match to prevent spoofing
// (e.g., "evil-rescale-gov.com" or "rescale-gov.com.evil.com" must not match).
func IsFRMPlatform(urlStr string) bool {
	normalized := urlStr
	if !strings.Contains(normalized, "://") {
		normalized = "https://" + normalized
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "rescale-gov.com" || strings.HasSuffix(host, ".rescale-gov.com")
}

// ValidateNTLMForFIPS checks if NTLM proxy mode is appropriate for the current configuration.
func (c *Config) ValidateNTLMForFIPS() string {
	if !strings.EqualFold(c.ProxyMode, "ntlm") {
		return ""
	}
	if !NTLMProxySupported() {
		return ntlmProxyBuildWarning()
	}
	if IsFRMPlatform(c.APIBaseURL) {
		return "NTLM proxy mode uses non-FIPS algorithms (MD4/MD5) and is not compliant with FedRAMP requirements. Consider using 'basic' proxy mode."
	}
	return ""
}

// ConfigDir is the standard configuration directory name
const ConfigDir = "rescale"

// OldConfigDir is the previous directory name (for migration)
const OldConfigDir = "rescale-int"

// getConfigDir returns the platform-appropriate config directory.
//   - Windows: %LOCALAPPDATA%\Rescale\Interlink, so credentials do not
//     roam to other machines.
//   - Unix: ~/.config/rescale (XDG standard)
func getConfigDir() string {
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			return filepath.Join(localAppData, "Rescale", "Interlink")
		}
		// Fallback to USERPROFILE if LOCALAPPDATA not set.
		if userProfile := os.Getenv("USERPROFILE"); userProfile != "" {
			return filepath.Join(userProfile, "AppData", "Local", "Rescale", "Interlink")
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", ConfigDir)
	}
	return ""
}

// getOldConfigDirs returns legacy config directories for read-side fallback.
// Order: first-match-wins on read.
//   - Windows: %APPDATA%\Rescale\Interlink (Roaming, where earlier versions
//     kept it).
//   - Unix: ~/.config/rescale-int (pre-rename — only state/PID ever lived here).
func getOldConfigDirs() []string {
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return []string{filepath.Join(appData, "Rescale", "Interlink")}
		}
		if userProfile := os.Getenv("USERPROFILE"); userProfile != "" {
			return []string{filepath.Join(userProfile, "AppData", "Roaming", "Rescale", "Interlink")}
		}
		return nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		return []string{filepath.Join(home, ".config", OldConfigDir)}
	}
	return nil
}

// getOldConfigDir returns the first legacy dir; empty if none.
func getOldConfigDir() string {
	if dirs := getOldConfigDirs(); len(dirs) > 0 {
		return dirs[0]
	}
	return ""
}

// GetDefaultConfigPath returns the default config file path
// - Windows: %LOCALAPPDATA%\Rescale\Interlink\config.csv
// - Unix: ~/.config/rescale/config.csv (XDG standard)
// Falls back to an earlier version's location (getOldConfigDir) if only that exists
func GetDefaultConfigPath() string {
	configDir := getConfigDir()
	if configDir == "" {
		return "config.csv"
	}
	newPath := filepath.Join(configDir, "config.csv")

	if _, err := os.Stat(newPath); err == nil {
		return newPath
	}

	if oldDir := getOldConfigDir(); oldDir != "" {
		oldPath := filepath.Join(oldDir, "config.csv")
		if _, err := os.Stat(oldPath); err == nil {
			log.Printf("[INFO] Config found at old location: %s", oldPath)
			log.Printf("[INFO] Consider migrating to new location: %s", newPath)
			return oldPath
		}
	}

	// Neither exists - return new path (for new installations)
	return newPath
}

// GetDefaultTokenPath returns the default token file path
// - Windows: %LOCALAPPDATA%\Rescale\Interlink\token
// - Unix: ~/.config/rescale/token (XDG standard)
// Falls back to an earlier version's location (getOldConfigDir) if only that exists
// This is where 'config init' saves the API key
func GetDefaultTokenPath() string {
	configDir := getConfigDir()
	if configDir == "" {
		return ""
	}
	newPath := filepath.Join(configDir, "token")

	if _, err := os.Stat(newPath); err == nil {
		return newPath
	}

	if oldDir := getOldConfigDir(); oldDir != "" {
		oldPath := filepath.Join(oldDir, "token")
		if _, err := os.Stat(oldPath); err == nil {
			return oldPath
		}
	}

	// Neither exists - return new path (for new installations)
	return newPath
}

// tokenModeMeaningful is false on Windows, where Go reports every writable file
// as 0666: who can read a file there is up to its ACL, so the mode check would
// warn on every read, with Unix advice. A variable so a test can stand in for
// Windows.
var tokenModeMeaningful = runtime.GOOS != "windows"

// ReadTokenFile reads an API token from a file
// The file should contain only the API token (whitespace is trimmed)
// Returns empty string if file cannot be read
// Warns if file permissions are too open (not 0600 on Unix systems)
func ReadTokenFile(path string) (string, error) {
	// Check file permissions before reading
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("failed to stat token file: %w", err)
	}

	// On Unix systems, warn if permissions are too open
	// Token files should be readable only by owner (0600 or stricter)
	mode := info.Mode().Perm()
	if tokenModeMeaningful && mode&0077 != 0 {
		// File is readable by group or others - security warning
		fmt.Fprintf(os.Stderr, "Warning: Token file %s has insecure permissions %04o. Consider using 'chmod 600 %s'\n", path, mode, path)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("failed to read token file: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", fmt.Errorf("token file is empty")
	}
	return token, nil
}

// WriteTokenFile writes an API token to a file with secure permissions (0600)
// The token is written as-is (trimmed of leading/trailing whitespace)
func WriteTokenFile(path, token string) error {
	return writeTokenFile(path, token, os.O_TRUNC)
}

// CreateTokenFile is WriteTokenFile for a token file that must not exist yet.
// The create is exclusive, so a file or link that appeared after the caller
// looked is not replaced; the error then matches fs.ErrExist.
func CreateTokenFile(path, token string) error {
	return writeTokenFile(path, token, os.O_EXCL)
}

func writeTokenFile(path, token string, flag int) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("cannot write empty token")
	}

	// Ensure parent directory exists
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create token directory: %w", err)
	}

	// Write token with secure permissions (0600 = owner read/write only).
	// On Windows, 0600 is honored via a coarser ACL — applyTokenFileACL
	// below tightens it to the explicit (owner, Administrators, SYSTEM)
	// model.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|flag, 0600)
	if err == nil {
		_, err = f.WriteString(token + "\n")
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return fmt.Errorf("failed to write token file: %w", err)
	}

	// The 0600 mode applies only when the file is created; if the
	// token file already existed with looser permissions (e.g. 0644), the
	// overwrite preserves that mode. Explicitly chmod to repair it. On Windows
	// the meaningful protection is the ACL applied below, so a chmod error
	// there is non-fatal.
	if err := os.Chmod(path, 0600); err != nil && runtime.GOOS != "windows" {
		return fmt.Errorf("failed to set token file permissions: %w", err)
	}

	// Best-effort explicit-ACL tightening on Windows. A failure here does
	// NOT block the write: the file keeps Go's default permissions.
	sid, sidErr := ipc.CurrentUserSID()
	if sidErr != nil {
		// Straight to stderr, like the other token-security warnings: the CLI
		// drops the standard logger's output unless asked for it, and silence
		// here means an API token can sit with default permissions unnoticed.
		fmt.Fprintf(os.Stderr, "[WARN] could not capture current user SID for token ACL: %v\n", sidErr)
		return nil
	}
	if sid == "" {
		// Non-Windows: no-op by design.
		return nil
	}
	if aclErr := applyTokenFileACL(path, sid); aclErr != nil {
		fmt.Fprintf(os.Stderr, "[WARN] could not apply explicit ACL to token file %s: %v\n", path, aclErr)
	}

	return nil
}
