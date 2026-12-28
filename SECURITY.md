# Security Documentation - Rescale Interlink

**Version:** 4.9.9

## Overview

Rescale Interlink is designed with security as a core priority, especially for FedRAMP compliance. This document outlines the security architecture, FIPS 140-3 compliance requirements, and important security considerations for deployment.

---

## FIPS 140-3 Compliance

Rescale Interlink REQUIRES FIPS 140-3 compliant builds for production use. This is mandatory for FedRAMP environments.

### Build Requirements

All production builds must be compiled with:

```bash
# GUI binary
GOFIPS140=certified wails build -tags fips

# CLI binary (this is what `make build` runs)
make build
```

`GOFIPS140=certified` selects the latest Go Cryptographic Module version holding a CMVP
validation certificate. `GOFIPS140=latest` is **not** equivalent — it tracks the
toolchain-bundled module, which may not yet be CMVP-validated, and must not be used for
release builds.

### Runtime Verification

The application verifies FIPS compliance at startup. Non-FIPS builds will:
- Display a critical error message naming the correct rebuild command
- Exit with code 2

For development only, bypass with:
```bash
RESCALE_ALLOW_NON_FIPS=true ./rescale-int
```

**Warning:** Never use non-FIPS builds in production or with FedRAMP platforms.

### Build and Release Integrity

Release artifacts are produced by `.github/workflows/release.yml`, on a `v*` tag push or
a maintainer's manual run from any branch, with the following controls:

- **No release is replaced.** A first job stops a manual run whose version already has
  a tag or a release, draft or published, and on a tag push leaves an already published
  release untouched; the release job checks again before it creates the draft. Every run
  makes a draft, and a manual run's tag is created only when its draft is published.
- **Gated on verification.** A `verify` job runs before any build: the FIPS-tagged Go test suite
  (`make test`), `GOFIPS140=certified go vet -tags fips ./...`, and the frontend test,
  lint, and build. The Windows and macOS build jobs declare `needs: [verify]`, so a
  failing check blocks the release rather than shipping beside it.
- **Pinned, checksum-verified toolchain.** Go 1.26.12 is downloaded and checked against
  its published SHA-256 before install. Node.js is pinned to 24.21.0 in every job
  (checksum-verified in the Linux build), and the WebView2 runtime bundled into the MSI
  is pinned by version and SHA-256; the installer build stops if it was not bundled
  completely.
- **Deterministic dependency installs.** `npm ci` installs exactly what
  `package-lock.json` pins. This is also what `wails.json`'s `frontend:install` runs, so
  local and CI builds resolve the same tree.
- **Code signing.** Windows: the executable and the MSI are both signed via Azure
  Trusted Signing with RFC-3161 timestamps. macOS: the `.app` bundle is deep-signed and
  the standalone CLI is signed with the hardened runtime and a timestamp, signatures are
  verified in-job, then the bundle is submitted to `notarytool` and the notarization
  ticket is stapled.
- **Checksums and build paths.** Every release asset (macOS zip, Windows MSI and zip,
  Linux tarball) is published with a `.sha256` that `shasum -a 256 -c` accepts, and
  every binary is built with `-trimpath`, so it records no build-machine paths.
- **Linux AppImage self-check.** The Linux build runs in
  `.github/workflows/release-linux.yml`, in an `almalinux:8` container. Go, Node.js,
  patchelf and the AppImage tools it downloads are checked against pinned SHA-256 sums, and its system
  packages come from the AlmaLinux and EPEL repositories through `dnf`. Its packaging step bundles WebKit's helper
  executables into the AppDir with `$ORIGIN`-relative RPATHs, and `build/linux/verify-appimage.sh` then inspects the
  finished AppImage — deliberately the built image rather than the AppDir, so a missing
  RPATH cannot hide behind a matching host WebKit — and fails the release before the
  artifact ships if the helpers are missing, not executable, or resolve their WebKit/GTK
  dependencies from the host instead of the bundle, if a bundled library's startup code
  no longer points at executable code, or if the launched app's frontend never starts.
  Without this, WebKit forks the host's
  `WebKitWebProcess` from a compiled-in path and a mismatched build breaks its IPC.

### S3 FIPS Endpoints (ITAR Platforms)

For ITAR platforms (`itar.rescale.com` and `itar.rescale-gov.com`), Interlink automatically routes S3 API traffic through AWS FIPS-validated endpoints. This is detected at runtime by `shouldUseFIPSEndpoint()` in `internal/cloud/providers/s3/client.go` and applied by `newSDKClient()`, which sets `EndpointOptions.UseFIPSEndpoint` to `aws.FIPSEndpointStateEnabled`.

- **Scope**: All S3 operations (upload, download, multipart, credential refresh)
- **Trigger**: Platform URL contains `itar.rescale-gov.com` or `itar.rescale.com`
- **Effect**: AWS SDK resolves to FIPS 140-2 validated S3 endpoints (e.g., `s3-fips.us-east-1.amazonaws.com`)
- **No user configuration required**: Enabled automatically based on the configured platform URL

This satisfies FedRAMP Moderate requirements for FIPS-validated data-in-transit to S3 storage.

The S3 client is built only from what the platform supplies: region, temporary
credentials, the HTTP client and the FIPS switch. AWS environment variables and shared
config or credentials files do not affect it, and CRC32 request checksums and response
validation are on.

---

## Proxy Authentication

### Supported Modes

| Mode | Description | FIPS Compliant |
|------|-------------|----------------|
| `no-proxy` | Direct connection | Yes |
| `system` | The proxy set in the `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` environment variables | Depends on system |
| `basic` | Basic authentication. TLS covers the traffic between Interlink and Rescale, storage included, inside the proxy tunnel | Yes |
| `ntlm` | NTLM authentication | **No** |

### NTLM and FIPS Compliance

NTLM proxy authentication (`proxy_mode=ntlm`) uses the Azure/go-ntlmssp library which requires MD4 and MD5 hashing algorithms. These algorithms are **not FIPS 140-3 approved**.

#### For FIPS-Tagged Builds

- Every release build is FIPS-tagged
- **NTLM proxy mode is disabled by build policy** on all platforms
- The NTLM transport implementation is excluded from FIPS-tagged builds
- Backend config validation and HTTP client setup reject `proxy_mode=ntlm`
- The GUI hides/disables NTLM when the running build reports that it is unavailable

#### For FedRAMP Environments (`rescale-gov.com`)

- **NTLM proxy mode is automatically disabled** in the GUI when a FedRAMP platform is selected
- If NTLM is configured when switching to a FedRAMP platform, it automatically switches to `basic`
- A warning is displayed explaining the restriction

### Recommendations

1. **Always prefer `basic` authentication** for maximum compatibility
2. If your proxy requires NTLM and you're using a FIPS-tagged or FedRAMP build:
   - Contact your IT team for proxy alternatives
   - Consider using a FIPS-compliant proxy gateway
3. A FIPS-tagged build rejects `proxy_mode=ntlm` before creating an API client

---

## Log Security

### Directory Permissions

All log directories are created with `0700` permissions (Unix) to restrict access to the owner only:

| Platform | Log Location | Permissions |
|----------|-------------|-------------|
| Unix | `~/.config/rescale/logs/` | `drwx------` (0700) |
| Windows | `%LOCALAPPDATA%\Rescale\Interlink\logs\` | Inherits from `%LOCALAPPDATA%`, which is per-user owner-restricted by default. Unlike the token file, the log directory does not get an explicit DACL applied by Interlink. |

### Log Contents

Logs may contain:
- Operation timestamps
- Job and file identifiers
- Job, file and folder names, and local paths
- Error messages
- Rate limit, retry and other transfer notices
- Transfer progress

Interlink does not log the API key, the proxy password, encryption keys or file contents.
Storage access signatures, storage keys and `Authorization` values quoted in log lines and
error text are redacted, as described under [Redaction](#redaction).

### Best Practices

1. Regularly rotate and archive logs
2. Do not share log files without reviewing contents
3. Use the built-in log rotation (keeps 5 backups, 30-day retention)

---

## API Key Security

### Storage

API keys should be stored securely:

| Method | Recommended | Notes |
|--------|-------------|-------|
| Token file (Unix: `~/.config/rescale/token`; Windows: `%LOCALAPPDATA%\Rescale\Interlink\token`, with the legacy `%APPDATA%\Rescale\Interlink\token` still read) | Yes | 0600 on Unix; explicit DACL on Windows (owner + Administrators + SYSTEM, no inheritance) |
| Environment variable (`RESCALE_API_KEY`) | Yes | Read when Interlink starts. In the GUI, saving settings or starting auto-download writes the key in use to the token file |
| Config file (`config.csv`) | **No** | Keys are ignored from config.csv |

### Transmission

- API keys are transmitted only over HTTPS
- `config show` prints the key's length, not the key
- `config init` does not echo the key while you type it
- The GUI hides the key unless you turn on its show toggle
- **Auth scheme selected by key shape**: a key with three dot-separated segments whose first segment starts with `ey` uses `Authorization: Bearer <key>`; other keys use `Authorization: Token <key>`. The scheme is chosen for each request, from the key the API client was created with

---

## Platform URL Allowlist

Rescale Interlink restricts API communication to a fixed set of known Rescale platform URLs.
An address from `config.csv` (`api_base_url`), the `--api-url` flag, the compat-mode `-X/--api-base-url` flag or `RESCALE_API_URL` is refused unless it is one of them.

- **Allowlist enforcement**: `ValidatePlatformURL()` in `internal/config/platforms.go` checks URLs against 6 known Rescale platform hostnames
- **Strict origin validation**: HTTPS-only, no custom ports, no userinfo, no path/query/fragment components accepted
- **Primary enforcement point**: `api.NewClient()` — all client creation paths pass through here, including engine startup, GUI test-connection, PUR, CLI, and daemon
- **Defense-in-depth**: `config.Validate()` also checks the platform URL
- **CLI protection**: `config init` uses a numbered menu instead of free-text URL input
- **GUI**: The platform is chosen from a dropdown of these URLs

**Allowed platforms:**
- `https://platform.rescale.com` (North America)
- `https://kr.rescale.com` (Korea)
- `https://platform.rescale.jp` (Japan)
- `https://eu.rescale.com` (Europe)
- `https://itar.rescale.com` (US ITAR)
- `https://itar.rescale-gov.com` (US ITAR FRM)

---

## Update Checks

Rescale Interlink can check GitHub for newer releases on GUI startup. This makes a single
unauthenticated HTTPS request to `api.github.com`.

- **Disabled on FedRAMP platforms** (`rescale-gov.com` domains)
- **Environment variable kill switch**: Set `RESCALE_DISABLE_UPDATE_CHECK=1` to disable
- **No credentials sent**: Request is unauthenticated (GitHub public API)
- **Rate limited**: Results cached for 24 hours (errors cached 1 hour)
- **Trusted URLs only**: The "open in browser" action opens a hardcoded GitHub URL, not API-provided URLs
- **Proxy aware**: Respects configured proxy settings (without warmup side effects)

---

## IPC Security (Windows)

### Authorization Model

Each user's daemon listens on a named pipe of its own, `\\.\pipe\rescale-interlink-<SID>`,
named with that user's SID. Access is checked twice:

1. **Connection level**: the pipe admits only that user and LocalSystem, and is owned by
   the user. The daemon never joins a pipe that already exists, and the app, tray and
   CLI use a pipe only if the current user owns it. If another account holds the name,
   auto-download does not start, and the tray, the app and `daemon run` say so.
2. **Operation level**: modify operations also require the caller's SID to match the
   daemon owner's.

Without the user's SID the IPC server does not start and clients refuse; nothing falls
back to a pipe name shared between users. The rate-limit coordinator's pipe,
`\\.\pipe\rescale-ratelimit-coordinator-<SID>`, follows the same rules. On macOS and
Linux both sockets are in the user's `~/.config/rescale`, with mode `0600`, and without
a home folder neither starts.

### Modify Operations (Protected)

These require the caller's SID to match the SID of the user who started the daemon:
- `PauseUser`
- `ResumeUser`
- `TriggerScan`
- `ReloadConfig`
- `Shutdown`
- `CancelDaemonBatch`
- `CancelDaemonTransfer`
- `RetryFailedInDaemonBatch`

### Fail-Closed Authorization

If the daemon cannot capture the owner SID at startup, the IPC server does not start, so
`daemon run --ipc` stops with an error. A modify request whose caller SID cannot be
captured at the pipe layer is denied (`authorizeModifyRequest` in `internal/ipc/server_windows.go`).

---

## Encryption

### File Encryption

Interlink uses mandatory AES-256 encryption for all file transfers:
- AES-256-CBC with PKCS7 padding
- Random 256-bit keys and 128-bit IVs for each encryption operation
- Legacy uploads (v3.1.x) used per-part keys derived via HKDF-SHA256; current uploads use CBC chaining with a single key/IV pair

Integrity is a separate step. An upload registers the source file's SHA-512 with Rescale,
and a download compares the decrypted file's SHA-512 with it. A mismatch fails the download
and moves the file aside to `<file>.corrupt`, or deletes it if it cannot be moved.
`--skip-checksum` turns that failure into a warning and keeps the file; the file-size check
still applies. A file registered without a SHA-512 is not compared, and a warning says so
when it is registered with other checksums.

Resume files and upload locks, which Interlink keeps beside a transfer's file, and the state
files of the daemon and of PUR are created with `0600` permissions on macOS and Linux; see
[File Permissions Security](ARCHITECTURE.md#file-permissions-security).

### TLS

All API and storage communication uses TLS 1.2+ with FIPS-approved cipher suites when FIPS mode is active.

---

## API Key Resolution Priority

Rescale Interlink resolves API credentials through a priority chain that differs between native and compat modes.

### Native CLI

1. `--api-key` command-line flag (highest priority)
2. `RESCALE_API_KEY` environment variable
3. `--token-file`
4. Default token file (lowest priority)

**Source:** `internal/config/csv_config.go` (`MergeWithFlagsAndTokenFile`)

### Auto-download Start check and pre-flight (GUI and tray)

1. Default token file (Unix: `~/.config/rescale/token`, then an earlier version's `~/.config/rescale-int/token`; Windows: `%LOCALAPPDATA%\Rescale\Interlink\token`, then the legacy `%APPDATA%\Rescale\Interlink\token`)
2. `api_key` in an older version's `apiconfig` INI file (legacy; `%APPDATA%\Rescale\Interlink\apiconfig` on Windows, `~/.config/rescale/apiconfig` elsewhere)
3. `RESCALE_API_KEY` environment variable (lowest priority)

This decides only whether a key is there before Start; the daemon itself then reads its
key as the native CLI does, `RESCALE_API_KEY` before the token file, and its platform
address too, `RESCALE_API_URL` before `config.csv`. The app uses the token file before
`RESCALE_API_KEY` and does not read `RESCALE_API_URL`, so where these variables are set
auto-download can work with another account than the one the app shows.

**Source:** `internal/config/apikey.go`

### Compat Mode (rescale-cli compatibility)

1. `-p/--api-token` flag (highest priority)
2. `RESCALE_API_KEY` environment variable
3. `apiconfig` INI profile (`--profile` section, or `[default]`)

**Source:** `internal/cli/compat/compat.go`

### Base URL Resolution (compat mode)

1. `-X/--api-base-url` flag
2. `RESCALE_API_URL` environment variable
3. Profile URL from apiconfig, when neither `-p` nor `RESCALE_API_KEY` gives the key
4. Default: `https://platform.rescale.com`

---

## Error Reporting Privacy Model

The `internal/reporting/` package provides safe serious-error reporting. Reports are meant for failures the user cannot settle, such as a server error. Some mistakes are not recognized as such and also save one, for example an unreadable `config.csv`. A report stays on this computer until you share it.

### What Gets Reported

Only errors where the user cannot self-diagnose are reportable:
- **Server errors** (HTTP 5xx) — the server broke
- **Unclassified internal errors** — something unexpected happened

The following are **not reportable** (users can fix these themselves, or nothing broke):
- Errors classified as authentication failures, including a proxy refusing its credentials
- Network/DNS errors
- Timeout errors
- Disk space errors
- Errors classified as client errors (bad input, such as a wrong ID or bad parameters)
- Local filesystem refusals (permissions, missing path, read-only volume, a link or
  anything else that is not a file where a download or a CSV save would write)
- A source file that changed during its upload
- User cancellation, and daemon-stopped
- Rate limit responses (429)

**Source:** `internal/reporting/classifier.go` — `IsReportable()` and
`ClassifyErrorClass()`

Two further filters run ahead of `IsReportable()` on the CLI and daemon path, in
`internal/reporting/cli_helper.go`:

- **Usage errors** — a missing required flag, an unknown flag, conflicting flags, a
  refusal to prompt without a terminal, a user abort, an output file that already
  exists, a word that is no subcommand of its group, a jobs CSV that cannot be used or in
  which `pur plan` finds errors, a PUR state file that is missing, is not a state file or
  does not match the jobs CSV, a file name from the platform that cannot be used for a local
  file, a refused `daemon run`, a `daemon stop` that timed out or could not reach the daemon,
  asking for the rate limit coordinator's status when none runs, or a pre-flight validation
  failure ("no valid files to upload").
  These are user mistakes or local conditions, not system failures. An error marked as a
  usage error is also refused by `IsReportable()` itself, so the GUI does not offer a report
  for one either (for example "No files found in the selected paths").
- **Aggregate roll-ups** — the batch summary a command returns after it has already
  reported each failure item by item (`N upload failure(s), listed in the summary`,
  `N of M job(s) failed`, and similar). Reporting the roll-up as well would duplicate
  diagnostics that carry no additional detail.

When a report *is* generated, the diagnostic summary is printed to stderr first and
unconditionally. Whether the report file could also be written is secondary: a save
failure is a debug-only note rather than a warning that competes with the real failure.

### Redaction

Error text is redacted on its way to the terminal, the GUI, the logs, the daemon's
records and error reports. So are the standard logger's diagnostics and the rate limit, API
retry and storage retry notices, wherever they are shown: on the terminal, in the Activity
tab and in auto-download's log. The first layer (`RedactSecrets`) removes
credentials and keeps the surrounding text:
- Signed-URL parameters (Azure SAS `sig`, `se`, `sp`, `sv` and the like; S3 `X-Amz-*`),
  plain or HTML-, percent- or JSON-escaped → `name=REDACTED`
- Storage and AWS keys (`AccountKey=`, `accessKey`, `secretKey`, `sessionToken`, also as
  JSON fields) → `REDACTED`
- `Authorization` and `Proxy-Authorization` values of any scheme, and bearer and token
  credentials on a line or in a field of their own, plain or JSON-escaped → the scheme is
  kept, the value becomes `REDACTED`
- AWS access key IDs (`AKIA…`) → `[REDACTED_AWS_KEY]`

Reports then apply these rules as well:
- Hex tokens of **20 or more** characters → `[REDACTED]`
- URL query parameters → `?[REDACTED]`
- Email addresses → `[EMAIL]`
- A value assigned with `=` to `bearer`, `token`, `key` or `authorization`, or a credential-length run of non-space characters after them and `:` or a space → the keyword is preserved and the value becomes `[REDACTED]` (e.g., `token=<value>` → `token=[REDACTED]`)
- Home directory prefixes (`/Users/<name>`, `/home/<name>`, `C:\Users\<name>`) → `[HOME]`

A report made in the GUI also includes a **timeline snapshot** of the last 20 events. State-change entries name the job as `job-N`, and a transfer entry keeps only the last component of a file path. Log and error messages in it are redacted as above. A batch-progress entry carries the batch's name as the Transfers tab shows it.

**Source:** `internal/reporting/redactor.go`

### Report Delivery

- **GUI:** Modal dialog with "Copy to Clipboard" and "Save Report" options. Duplicate suppression while modal is open.
- **CLI/Daemon:** Auto-saved to the report directory with path printed to stderr.
- **Retention:** The report directory keeps the newest 500 files and deletes the rest on
  each write. Pruning is best-effort, so it can never fail the report it just wrote. This
  bounds a failure that repeats, such as a job the daemon tries again
  (`internal/reporting/transport.go`).
- GUI reports include workspace name, workspace ID, and platform URL for support context.
- The error message in a report is redacted as described above. A note you add in the GUI is
  included as you typed it. Read a report before you share it.

---

## Sleep Prevention

During file transfers, Rescale Interlink prevents the operating system from sleeping or suspending, which would interrupt active transfers.

### Cross-Platform Implementation

| Platform | Mechanism |
|----------|-----------|
| macOS | `IOPMAssertionCreateWithName` (IOKit, via CGO) |
| Windows | `SetThreadExecutionState` |
| Linux | `systemd-inhibit` |

### Integration

Sleep prevention is ref-counted in the rate limiter store (`internal/ratelimit/store.go`). An assertion is acquired when a transfer batch starts and released when the batch completes, covering all transfer paths (CLI, GUI, and daemon).

Each platform's release function is idempotent (safe to call multiple times) via `sync.Once`.

**Source:** `internal/platform/sleep.go`, `internal/platform/sleep_darwin.go`, `internal/platform/sleep_linux.go`, `internal/platform/sleep_windows.go`

---

## Reporting Security Issues

If you discover a security vulnerability, please report it to:
- Email: security@rescale.com
- Include "Interlink Security" in the subject line
- Provide steps to reproduce if possible

Do not disclose security issues publicly until a fix is available.
