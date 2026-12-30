# Rescale Interlink CLI Guide

Complete command-line interface reference for `rescale-int` v4.9.9.

**Version:** 4.9.9
**Cryptography:** FIPS 140-3. At startup the binary checks that Go's FIPS 140-3
module is active; one built without it refuses to start and exits `2`.

For a comprehensive list of all features, see [FEATURE_SUMMARY.md](FEATURE_SUMMARY.md).

## Table of Contents

- [System Requirements](#system-requirements)
- [Installation](#installation)
- [Configuration](#configuration)
- [Global Flags](#global-flags)
- [Exit Codes](#exit-codes)
- [Output, Retries, and Rate Limits](#output-retries-and-rate-limits)
- [Quick Start](#quick-start)
- [Command Reference](#command-reference)
  - [Config Commands](#config-commands)
  - [File Commands](#file-commands)
  - [Folder Commands](#folder-commands)
  - [Job Commands](#job-commands)
  - [Daemon Commands](#daemon-commands)
  - [Service Commands (Windows only)](#service-commands-windows-only)
  - [Hardware Commands](#hardware-commands)
  - [Software Commands](#software-commands)
  - [Automations Commands](#automations-commands)
  - [PUR (Parallel Upload and Run) Commands](#pur-parallel-upload-and-run-commands)
  - [Shortcuts](#shortcuts)
  - [Internal Commands](#internal-commands)
- [Shell Completion](#shell-completion)
- [Compatibility Mode](#compatibility-mode)
- [Examples](#examples)
- [Performance Tips](#performance-tips)
- [Troubleshooting](#troubleshooting)
- [Support](#support)
- [Version](#version-1)

## System Requirements

**Operating System:**
- **macOS**: 12 (Monterey) or later. The published archive is an Apple Silicon
  (`aarch64`) build; an Intel build can be produced from a checkout with
  `make build-darwin-amd64`
- **Windows**: Windows 10 or later (64-bit)
- **Linux**: `x86_64`, built as `linux/amd64`

The Linux distribution floors below describe where the `linux/amd64` build is
supported. The release build fails if a shipped binary needs a GLIBC newer than
2.28; the binary itself makes no check at startup.

- GLIBC 2.28+
- RHEL/CentOS/Rocky/Alma 8+
- Ubuntu 20.04+
- Debian 10+
- CentOS/RHEL 7 and older are not supported (end-of-life, GLIBC too old)

If you see an error like `GLIBC_2.28 not found`, your Linux distribution is too old and not supported.

## Installation

Download the archive for your platform from the releases page. A release is built
to carry these assets, where `<tag>` is the release tag (for example `v4.9.9`):

- **macOS (Apple Silicon)**: `rescale-interlink-<tag>-macos_aarch64.zip`
- **Windows**: `rescale-interlink-<tag>-win_amd64.zip` (portable) or
  `rescale-interlink-<tag>-win_amd64.msi` (installer)
- **Linux**: `rescale-interlink-<tag>-linux-amd64.tar.gz`

Each asset has a `.sha256` beside it: check a download with `shasum -a 256 -c <asset>.sha256` on macOS and `sha256sum -c <asset>.sha256` on Linux; on Windows, compare the file's `Get-FileHash <asset>` value with the one in that file.

Unpack the archive. The CLI binary inside is named `rescale-int` (`rescale-int.exe`
on Windows); each archive also carries the GUI application alongside it.

To build the Linux CLI from a checkout instead (the module requires Go 1.26.12 or
newer):

```bash
make build-linux-amd64
```

This writes `bin/<version>/linux-amd64/rescale-int`. `<version>` is the version string
including its leading `v`, so for v4.9.9 the binary is at
`bin/v4.9.9/linux-amd64/rescale-int`. `make package` writes
`dist/rescale-int-<version>-linux-amd64.tar.gz`, but it also packages macOS and
Windows, so it fails unless those binaries have been built too; take the binary
from the path above.

Make the binary executable (macOS/Linux):
```bash
chmod +x rescale-int
sudo mv rescale-int /usr/local/bin/
```

## Configuration

### Interactive Setup

Run the interactive configuration wizard:

```bash
rescale-int config init
```

This will prompt you for:
- API key (required)
- Rescale platform, from a numbered list (default: North America,
  https://platform.rescale.com)
- Worker settings (tar, upload, job workers)
- Proxy configuration (optional)

**Note:** Worker and tar settings are also configurable from the GUI PUR tab's Pipeline Settings section. Settings in config.csv are shared between CLI and GUI modes.

Configuration is saved to `~/.config/rescale/config.csv` on macOS and Linux, and
to `%LOCALAPPDATA%\Rescale\Interlink\config.csv` on Windows. The API key goes to
a `token` file beside it, not into `config.csv`.

`config.csv` is saved whole or not at all, by `config init` and by the app: the settings
are written to a file beside it, which takes its place once it is complete, so a save
that fails reports its error and leaves the earlier settings as they were. On macOS and
Linux an existing file keeps its permissions; one that is a link stays a link. A read-only file is not
replaced: the save fails with `failed to write config file: <path> is read-only; make it
writable, then save again`.

**Note:** If the new location holds no `config.csv`, an existing one at the old
location is detected and used automatically — `~/.config/rescale-int/` on
macOS and Linux, `%APPDATA%\Rescale\Interlink\` (Roaming) on Windows. A message
suggesting the new location is written to the diagnostic log, so it is visible
only with `--verbose` or `--debug`.

### Manual Configuration

Create a CSV file with key-value pairs:

```csv
key,value
api_base_url,https://platform.rescale.com
tar_workers,4
upload_workers,4
job_workers,4
proxy_mode,no-proxy
```

**Note:** API keys and proxy passwords are NOT stored in config files for
security reasons. An `api_key` or `proxy_password` row left in an old config file
is ignored, and the CLI prints a warning to stderr naming the row and what to use
instead.

**Note:** `api_base_url` (and the `--api-url` flag) accept only these six Rescale
platform origins:

| URL | Region |
|-----|--------|
| `https://platform.rescale.com` | North America |
| `https://kr.rescale.com` | Korea |
| `https://platform.rescale.jp` | Japan |
| `https://eu.rescale.com` | Europe |
| `https://itar.rescale.com` | US ITAR |
| `https://itar.rescale-gov.com` | US ITAR FRM |

The match is on scheme and host only. A value with no scheme has `https://`
prepended and a trailing `/` is ignored, so `platform.rescale.com` and
`https://platform.rescale.com/` both resolve to the North America entry. An
`http://` scheme, a port, userinfo, a path, a query, or a fragment is rejected,
each with a one-line reason (`platform URL must use HTTPS (got "http")`,
`platform URL must not specify a port`, and so on); an unrecognized host is
rejected with the list of valid platforms. This is deliberate: it stops a
mistyped or injected URL from sending your API key somewhere that is not
Rescale.

### API Key Configuration

**Option 1: Environment Variable**
```bash
export RESCALE_API_KEY="your-api-key"
```

**Option 2: Token File (recommended for scripts)**
```bash
# Create token file with restricted permissions
mkdir -p ~/.config/rescale
echo "your-api-key" > ~/.config/rescale/token
chmod 600 ~/.config/rescale/token

# Use token file
rescale-int --token-file ~/.config/rescale/token <command>
```

The file holds the raw token and nothing else; surrounding whitespace is
trimmed. On macOS and Linux, permissions looser than `0600` produce a warning on
stderr but do not stop the read. A `--token-file` that is missing, unreadable or empty is skipped
silently rather than failing the command, so a lower-priority source — the
default token file — can still supply a key. Run `rescale-int config test` if
you need to know which key a setup actually resolves to.

**Option 3: Command-Line Flag (not recommended)**
```bash
rescale-int --api-key "your-api-key" <command>
```

### Priority Order

Configuration values are merged with this priority:
1. `--api-key` command-line flag (highest)
2. `RESCALE_API_KEY` environment variable
3. `--token-file` flag
4. Default token file (`~/.config/rescale/token`, or
   `%LOCALAPPDATA%\Rescale\Interlink\token` on Windows)
5. Configuration file (non-credential settings only)
6. Default values (lowest)

If several of these are set to *different* values, the CLI prints one warning
naming the sources it found and the one it used.

### Proxy Configuration

For enterprise environments requiring proxy access, configure proxy settings in your config file:

```csv
key,value
proxy_mode,basic
proxy_host,proxy.company.com
proxy_port,8080
proxy_user,username
```

**Supported Proxy Modes:**
- `no-proxy` - Direct connection (default)
- `system` - Use system proxy settings (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` environment variables, in either case — Go's own environment proxy selection reads the lowercase spellings too)
- `basic` - HTTP Basic authentication
- `ntlm` - NTLM authentication for corporate proxies, available only in builds that support NTLM

**Notes:**
- Proxy passwords are prompted at runtime for security (not stored in config files)
- FIPS-tagged builds reject `proxy_mode=ntlm` because NTLM requires non-FIPS MD4/MD5 algorithms
- All traffic (API calls + S3/Azure storage) routes through the configured proxy
- The `no_proxy` config key supplies bypass rules (comma-separated hostnames,
  wildcards, CIDRs) and is wired to the HTTP transport in `basic` and `ntlm`
  modes; it is also configurable from the GUI Setup tab. In `system` mode the
  bypass rules come from the environment's `NO_PROXY` instead, because that mode
  chooses the proxy from the environment, as Go's own `ProxyFromEnvironment` does.
  In `config.csv`, put a list that holds commas in quotes, as in
  `no_proxy,"localhost,10.0.0.0/8"`: without them the file cannot be read
- `proxy_port` defaults to `8080` when a host is configured without one
- Setting `HTTPS_PROXY` while no `proxy_host` is configured fills in the host and
  port from that address, and switches `proxy_mode` from `no-proxy` to `system`.
  `config show` displays them, and `basic` and `ntlm` mode connect to them. The
  address is a URL or `host:port`, with or without a login; an IPv6 address goes in
  brackets, as in `http://[2001:db8::1]:3128`. A user name or password in it is not
  taken into the configuration: `system` mode reads the variable itself and uses
  them, and the other two modes take the user name from `proxy_user`. Percent-encode
  special characters in the password (`%25` for `%`, `%2F` for `/`, `%23` for `#`).
  Spaces around the address are ignored. Where the address cannot be read, a line on
  standard error says so, and connections may fail or go out without the proxy.
  `proxy_host` then stays empty, unless the address holds no login and only its port cannot
  be read: `basic` and `ntlm` mode then connect to its host at the configured `proxy_port`
- `basic` and `ntlm` fall back to a direct connection when `proxy_host` is empty, with a
  warning in the diagnostic log (visible with `--verbose`)
- A configured `proxy_user` with no password makes non-interactive commands fail
  with `proxy authentication required but no password provided and not running in
  interactive terminal`. There is no flag that supplies the password, so
  unattended runs, auto-download in the background among them, need a proxy that does
  not require one, or `system` mode, where the proxy URL in the environment carries
  whatever the proxy needs.
  `config init` prompts only for proxy mode, host and port — set `proxy_user` in
  `config.csv` or from the GUI
- `config test` is not a check of that: it loads, merges and validates the
  configuration directly rather than going through the path that prompts for the
  password, so it can reach the network with incomplete proxy credentials and
  report a failure an ordinary command would have refused up front
- These settings apply to the native CLI only. [Compatibility mode](#compatibility-mode)
  builds its own configuration from the API key and base URL alone: it reads no
  proxy settings from `config.csv` and does no environment merging, so compat
  traffic always goes direct

### Advanced Configuration Options

Additional configuration options for specialized use cases:

| Key | Description | Default |
|-----|-------------|---------|
| `tar_workers` | Number of concurrent tar operations | 4 |
| `upload_workers` | Number of concurrent upload workers | 4 |
| `job_workers` | Number of concurrent job submission workers | 4 |
| `exclude_pattern` | Patterns to exclude from tarballs (semicolon-separated, e.g., `*.log;*.tmp`) | (none) |
| `include_pattern` | Include-only patterns. Setting both this and `exclude_pattern` makes the file fail to load, rather than one silently taking precedence | (none) |
| `flatten_tar` | Remove subdirectory structure in tarballs (`true`/`false`) | false |
| `run_subpath` | Scan prefix of the GUI's PUR tab: subpath to navigate into before scanning for run directories (e.g., `Simcodes/Powerflow`). `pur make-dirs-csv` does not read it; give it `--run-subpath` | (none) |
| `validation_pattern` | The PUR tab's pattern to validate runs (e.g., `*.avg.fnc`), opt-in. `pur make-dirs-csv` takes `--validation-pattern` instead | (none) |
| `tar_compression` | Compression type: `none` or `gzip`. Only the exact value `none` disables compression; anything else (including the legacy `gz`) produces a gzip archive. The GUI displays legacy `gz` as `gzip`, and saving from the GUI writes that normalized `gzip` back to `config.csv`; editing the file by hand leaves whatever you typed. `--tar-compression` is not validated, so a typo silently means gzip | none |
| `max_retries` | How many *attempts* a PUR upload worker makes at a whole archive, not how many retries it adds: the default of `1` means one attempt and no retry, and a value below 1 is treated as 1. A second attempt is made only when the first failure looks like a proxy or connection timeout — its text contains `timeout`, `SocketTimeoutException`, `connection reset` or `EOF`. Separate from the storage and API retry layers described under [Output, Retries, and Rate Limits](#output-retries-and-rate-limits), which run inside each attempt | 1 |
| `proxy_warmup` | Send a warm-up request through the proxy when a client is created, and fail if it does not succeed (`true`/`false`). In `basic` and `ntlm` mode only when a proxy user and password are set. In `basic` mode a warm-up before credential calls runs whatever this says, and a failure there is only logged | false |
| `tenant_url` | Legacy alias for `api_base_url`. A save writes the same address to both. When a file gives the two different addresses, the one on the later line is used; in a saved file that is `tenant_url`, so when you change the platform by hand, change both lines | (none) |
| `org_code` | Organization code used for org-scoped project assignment | (none) |
| `detailed_logging` | GUI toggle for timing and metrics diagnostics. The CLI reads the key but does not act on it — pass `--timing` (or set `RESCALE_TIMING=1`) for the same output from a CLI run | false |
| `sort_field` | GUI file-browser sort column | `name` |
| `sort_ascending` | GUI file-browser sort direction (`true`/`false`) | true |
| `flatten_job_download` | GUI File Browser: download a job folder without the `Input`/`Output` split, so files land directly under the job folder as auto-download lays them out (`true`/`false`). It applies to any downloaded folder whose first-level subfolder is named `Input` or `Output`; deeper subfolders keep their names, and an `Input` or `Output` folder inside the split is not moved up. When two files would land on the same local file (`Input/model.inp` and `Output/model.inp`), the Output file is downloaded and the Input file shows as a failed row naming it; a file that is not moved keeps its place over one that is | false |

`tar_workers`, `upload_workers` and `job_workers` must each be at least 1.
`rescale-int config test` checks that and reports `tar_workers must be at least
1`. `pur run`, `pur resume` and `pur submit-existing` check it too, after any
`--tar-workers` / `--upload-workers` / `--job-workers` override has been applied,
so they judge the value the pipeline would actually be built with. A `0` or
negative count stops the command before any archive is built, with the key and
the value named, and writes no error report:

```
Error: tar_workers must be at least 1 (got 0)
```

Loading the file still does not apply the check, so commands that build no
pipeline — `config show` among them — read a bad value without complaint. Note
also that a zero or negative value passed on the command line is *ignored* rather
than rejected: the flag handlers apply an override only when it is greater than
zero, so `--tar-workers 0` leaves the configured count in place and the run
proceeds on that.

Keys not listed here are ignored. `api_key` and `proxy_password` are read and
discarded with a warning, as described above.

A `config.csv` the loader rejects outright — the include/exclude combination
above, or a malformed CSV — is left out of an ordinary command. The failure is
noted in the diagnostic log (visible with `--verbose`) and the command goes on with
an empty configuration plus whatever the flags and environment supply. The platform
URL is empty too, so unless `--api-url` or `RESCALE_API_URL` gives one, the command
fails with `API base URL is empty — check configuration (config.csv api_base_url)`.
With one, every other setting in the file is silently absent, the proxy among them,
and the worker counts are 0, which the `pur` commands above refuse. `config test` and
`config show` report what is wrong with the file.

**Note:** In the GUI, worker and tar settings are configured via the **PUR tab's Pipeline Settings** section (visible in both the scan step and the jobs-validated step). Tar options are also available in the **SingleJob tab** when using directory input mode. The `run_subpath` and `validation_pattern` are configured on the **PUR tab** scan step and persist to `config.csv` automatically. Fill in only one of **Include Patterns** and **Exclude Patterns** there, separated by commas without spaces: the app saves both, and a `config.csv` that holds both does not load.

### Environment Variables

| Variable | Effect |
|---|---|
| `RESCALE_API_KEY` | API key. Priority as listed above |
| `RESCALE_API_URL` | Overrides `api_base_url`; `--api-url` still wins. Validated against the same six platform origins |
| `RESCALE_DEBUG` | Any non-empty value enables verbose output, like `--verbose`. A few API and proxy diagnostics test this variable directly and so are not reached by `--verbose` alone |
| `RESCALE_TIMING` | `1` enables the `[TIMING]` diagnostics. The native `--timing` flag sets this variable and is equivalent; in compatibility mode the variable is the only way |
| `RESCALE_ALLOW_NON_FIPS` | `true` downgrades the FIPS startup refusal to a warning. Development only |
| `RESCALE_CONFIG_FILE` | Path to the `apiconfig` INI file used by compatibility mode |
| `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` | Read when `proxy_mode` is `system`. `HTTPS_PROXY` also fills in the proxy host and port when no `proxy_host` is configured, and switches `no-proxy` to `system` |
| `EDITOR` | Editor launched by `daemon config edit` |
| `GOMEMLIMIT` | The Go runtime's soft memory limit, such as `6GiB`; `off` removes it. Without it Interlink sets the budget its transfers are planned with: about 3 GB on macOS and Linux, and on Windows the physical memory that is free when it starts, at least 512 MB. A process that needs more than the limit still gets it, and spends more processor time |
| `DEBUG_HTTP`, `DEBUG_RETRY`, `DISABLE_HTTP2`, `FORCE_HTTP2` | `true` on any of these switches on a storage-client diagnostic or forces an HTTP/2 decision. Troubleshooting aids, not part of normal operation |

S3 transfers use only the settings and credentials the Rescale platform supplies:
AWS environment variables (such as `AWS_CA_BUNDLE`, `AWS_ENDPOINT_URL` or
`AWS_PROFILE`) and AWS shared config and credentials files have no effect on them.

## Global Flags

These flags are available on all commands:

### Debug and Logging

**`--verbose, -v`** - Enable verbose/debug output
```bash
rescale-int files upload myfile.txt --verbose
rescale-int pur run --config config.csv --jobs-csv jobs.csv --state state.csv -v
```

**`--debug`** - Enable debug output (same as `--verbose`)
```bash
rescale-int files upload myfile.txt --debug
```

When debug mode is enabled:
- Shows detailed operation logs
- Displays the transfer path's `[BATCH]`, `[SLOT]` and `[CRED]` diagnostics
- Useful for diagnosing upload/download issues

At default verbosity those diagnostics are suppressed entirely. When you ask for
them they are written through the progress display rather than around it, so they
appear as whole lines above the progress bars instead of tearing them. Setting
`RESCALE_DEBUG` to any non-empty value enables verbose output the same way; a few
API and proxy diagnostics read that variable directly, so they appear with
`RESCALE_DEBUG` but not with `--verbose` alone.

**`--timing`** - Print `[TIMING]` transfer diagnostics. These are on a switch of
their own: `--verbose` and `--debug` do not turn them on. The flag is equivalent
to setting `RESCALE_TIMING=1` — it sets that variable for the process, so a
subprocess Interlink starts (the rate limit coordinator, a background daemon)
inherits it as it would an exported one. It is a persistent flag on the root
command, so it is accepted anywhere on any native command line.
```bash
rescale-int files upload large_file.dat --timing
RESCALE_TIMING=1 rescale-int files upload large_file.dat
```

The flag belongs to the native command tree. Compatibility mode does not register
it, so `rescale-int --compat --timing <command>` still fails with
`unknown flag: --timing` and exit `33` — use `RESCALE_TIMING=1` there.

### Performance Tuning

**`--max-threads N`** - Set maximum concurrent threads (0 = auto-detect, range: 1-32).
A value outside 0-32 prints a warning and falls back to auto-detect; it is not an error.
```bash
rescale-int files upload large_file.dat --max-threads 10
```

**`--no-auto-scale`** - Disable automatic thread scaling
```bash
rescale-int files upload large_file.dat --no-auto-scale --max-threads 4
```

### Configuration Overrides

**`--config, -c PATH`** - Use specific configuration file
```bash
rescale-int pur run --config myconfig.csv --jobs-csv jobs.csv --state state.csv
```

**`--api-key KEY`** - Override API key from all other sources
```bash
rescale-int files list --api-key your-api-key-here
```

**`--token-file PATH`** - Read API key from file
```bash
rescale-int files list --token-file ~/.config/rescale/token
```

**`--api-url URL`** - Override API base URL. Only the six approved Rescale
platform origins are accepted (see [Manual Configuration](#manual-configuration));
any other URL is rejected.
```bash
rescale-int files list --api-url https://platform.rescale.com
```

### Version

**`--version`** - Print the version and exit. Available on the root command only.
```bash
rescale-int --version
```

### GUI Mode

`rescale-int` is the CLI-only binary. It rejects `--gui` with

```
Error: --gui is not available in the CLI-only binary.
Use rescale-int-gui for the graphical interface.
```

and exits `1`. The app's own program, `rescale-int-gui`, opens the window when started
with `--gui` or, where there is a display, with no arguments, and runs a CLI command
otherwise. With `--gui` it runs no command: one given beside it is ignored. `--cli` makes
it run the CLI in any case: `rescale-int-gui --cli jobs list`. Both flags are read only
before a `--`; what follows it is an argument, such as a file's name.

To get debug output in the GUI, set `RESCALE_DEBUG` before launching it:
```bash
export RESCALE_DEBUG=1
./rescale-int-gui
```

## Exit Codes

Native CLI commands use these exit codes:

| Code | Meaning |
|-----:|---------|
| `0` | The command did what it was asked to do |
| `1` | The command failed, or completed with failures |
| `2` | The binary was not built with FIPS 140-3 support (startup refusal) |

Code `1` covers partial failures, not just outright errors. A batch command that
transfers some files and fails others exits non-zero, so scripts and CI see the
failure:

- `files upload`, `files download`, and `jobs download` fail when any file in the batch
  failed, including a file whose name was refused (see
  [jobs download](#jobs-download)), and when you cancel them. Files you chose to skip
  are reported separately and are not failures. A cancel ends with `Error: upload
  cancelled: N file(s) not started: context canceled` (or `download cancelled`), without
  the count when every file had started; when a file had already failed or been refused, the error is `upload
  cancelled after an earlier failure:` (or `download cancelled …`) followed by that
  failure.
- `folders upload-dir` fails when a file could not be uploaded, the remote file it
  replaces could not be deleted, a remote folder could not be created, a local folder
  could not be read, or the folder you upload is gone when the scan starts or ends, and
  when you cancel it before every file was uploaded. A cancel ends as `files upload`'s
  does, without the count while the command is still looking for files or creating folders;
  after an earlier failure the error is `upload cancelled after an earlier failure: N upload failure(s),
  listed in the summary`, where N leaves out the files the cancel cut off. A cancel while the upload's
  own folder is looked up or created, or with `--sequential` its subfolders, ends with
  that step's error.
- `folders download-dir` fails when any file failed, including a file conflict it
  could not resolve, and when you cancel it. After a failure its error gives the number
  of failed files and names the first with its reason (see
  [folders download-dir](#folders-download-dir)).
- `pur run` and `pur resume` fail when any job in the pipeline failed, and when you
  cancel them: a cancelled run exits `1` with `Error: run cancelled: context canceled`,
  or with the error of the step the cancel cut off; see [`pur run`](#pur-run) for how a
  cancelled run ends.
- `jobs watch -j` fails when the job it was watching ends as anything other than
  `Completed` — `Failed`, `Stopped`, `Force Stopped` and `Terminated` all exit
  non-zero, because none of them produced the result the job was asked for. It also
  fails when five status checks in a row fail.
  `jobs watch --newer-than` does not classify that way: it exits `0` once every
  job it discovered is terminal, whatever those statuses are, and also when the
  reference job has no newer jobs at all. In both modes a failed download pass is
  reported as a warning, and the command exits `1` when a job's last download pass
  failed or was cancelled (`job <id>: last download pass failed: …`).
  `jobs tail` only reports and exits `0` on every terminal status. Interrupting
  either command with Ctrl+C ends it as a cancellation and exits `1`, with no
  diagnostic report written.
- `jobs submit --end-to-end` exits `0` once the job is created and submitted. A
  job that then ends as `Failed`, or monitoring that stops early, is printed
  but does not change the exit code — the job is still on the platform.
  Check the outcome with `jobs get` or `jobs watch -j`. With `--download`, a completed
  job whose results do not download exits `1`.
- `daemon run --once` exits `1` with the scan's error when its scan failed: the jobs
  or the workspace folders could not be listed, including a listing that the scan's
  time budget cut short. It also exits `1` when it cannot write its state file. It
  exits `0` when the scan worked, whether or not it found jobs; when the budget ran out
  while the jobs were being checked (a partial scan: the jobs left unchecked wait for
  the next poll); and when only a job's download failed, which shows in the log, in
  `daemon status` and in `daemon list --failed`.
- `daemon stop` exits `1` when the daemon is still running 10 seconds after the
  shutdown request, and when a daemon found by its PID file does not answer over IPC
  and `--force` is not given.
- A word that is not a subcommand of its group, such as `jobs downlaod`, exits `1`. A
  group run alone, such as `rescale-int jobs`, prints its help and exits `0`, and so does
  one run with an empty word, such as an unset script variable leaves.
- Choosing **Abort** at a conflict or error prompt stops the batch and exits non-zero.
  Remaining files are not transferred. The exception is `files download` and its shortcut
  `download`: there **Abort** leaves out only the file it was asked about, the others still
  download, and the command exits `1`.
- A prompt that cannot run — no terminal, so the read fails immediately — is
  recorded as a failure rather than silently skipping the file. Pass the flag that
  answers the question (`--overwrite`, `--skip`, `--merge`, `--confirm`, or
  `--continue-on-error`) when running non-interactively. Duplicate handling is the
  exception: `files upload` does not fail without one of the duplicate-handling
  flags, it warns and proceeds with checking disabled (see below).

Destructive confirmations (`files delete`, `folders delete`, `jobs delete`,
`jobs stop`) fail and name `--confirm` when there is no terminal to prompt on. An
explicit "no" at an interactive prompt still cancels quietly with exit code `0`.

Compat mode uses rescale-cli's convention instead: `0` on success, `33` on error.
See [Compatibility Mode](#compatibility-mode).

## Output, Retries, and Rate Limits

### Retries are visible and bounded

Transient storage and API failures are retried automatically, by two separate
layers that report themselves differently.

**Storage transfers** print a one-line notice naming the operation, the retry
number, the cause class, and the next backoff:

```
⟳ Retrying PutObject (attempt 3/10, network): dial tcp: i/o timeout — waiting 600ms
```

The first retry is routine and is not reported; reporting starts with the second,
so the first line you see is `attempt 2/10`. The number before the slash is the
retry; the number after it is the total number of tries allowed. A storage
operation is tried at most 10 times in all — up to nine retries — so `attempt
9/10` is the last line it can print. Notices go through the progress display, so
they land above the bars rather than through them.

The waits are not uniform. The **first** network or server retry does not wait at
all; from the second, the wait is a random value between zero and
`200ms × 2^(retry − 1)`, capped at 15 seconds. So the upper bound doubles each
time — 400ms at retry 2, 3.2 seconds at retry 5, and the 15-second cap from retry
8 — while the actual wait, being drawn from that range, is usually shorter. A
**refused** retry (the storage service refused the request: any HTTP 403, or an
expired or rejected credential) is different again: it pauses a fixed one second
and refreshes the credentials rather than backing off. If every try is refused,
the error reads `refused after 10 attempts with fresh credentials:` followed by
the service's answer.

Where they appear is not uniform. Ordinary transfer commands render them beside
the progress bars as above. `pur run`, `pur resume` and `pur submit-existing`
route the same notices through the pipeline's own logger, which is discarded at
default verbosity — add `--verbose` to see storage retries during a PUR batch.
Auto-download writes them to its log, each on one line. For one kind of request on one
file it logs the first retry in each minute, and the next such line ends with how many
were left out: `(59 more left out since the last such line)`. If no such line follows, the
count gets a line of its own, `retries left out since the last one logged: 29`, when the
daemon ends or when it logs another retry ten minutes or more later.

**API calls** report every retry, including the first, in a different shape —
`Retrying POST https://platform.rescale.com/api/v3/jobs/ (status: 429) in 2s (9 attempt(s) left)` — counting down the
attempts left rather than up. A call is retried at most 10 times after the first
attempt (11 tries in all) and each backoff is capped at 30 seconds. A backoff of
5 seconds or more is announced by the longer rate-limit notice described below
instead.

Not everything is retried. A 4xx response other than 429 is returned to the
caller unchanged, and so is a 5xx on a job creation or submission `POST`: those
requests are not idempotent, so retrying one could create the job twice. The
server's own error is reported instead. After a `502`, `503` or `504` on a job
creation, look for a job of that name on the platform before you create it again:
the answer can come from a gateway that stopped waiting while the platform went on.
PUR records such a job as failed, and the next `pur run` or `pur resume` with that
state file creates it again. A proxy that refuses its credentials
(answering `407 Proxy Authentication Required`) is not retried either: the call
fails at once. So does a transfer when the local disk is full or refuses to read or
write a file; only a network drive that reports a timeout is tried again.

Every retried operation has its own 90-second wall-clock budget. A storage
transfer starts counting at its first failure, so a range or part that breaks
after a long transfer still gets its retry; a first attempt that ran out of
time was stalled, and its time counts. An API call starts counting at its first
request. The two layers report running out of it differently:

- **Storage transfers.** `retries exhausted after 1m28s (limit 1m30s, 6
  attempt(s)):` then the failing operation's own error.
- **API calls.** `retry budget (1m30s) spent after 1m52s elapsed:` then the
  status and up to 200 bytes of the server's own response.

The budget is checked between attempts, so it cannot cut short an attempt already
in flight: one slow attempt can push the elapsed time it reports well past 90
seconds. This bounds a single stalled call, not a whole multi-part transfer.

Each part of an upload in the default streaming mode also has a deadline of its own,
retries included: 10 minutes, or longer for a part too large to cross the link at
32 KiB/s in that time, which is about 17 minutes for a 32MiB part and 34 for a 64MiB
one. A part that runs out of time fails that file's upload, which a rerun can resume.
Parts sent at the same time share the uplink, so on a slow one upload fewer files at
once (`--max-concurrent 1`). Each attempt at a download range has 10 minutes.

A create request that reaches the platform but never answers is a case neither
layer can retry safely. It is reported as `job may have been created: "<name>"`
with the instruction to check the platform for a job of that name before creating
it again. This applies to `jobs submit` as much as to PUR; PUR additionally
records the job so a later resume will not recreate it on its own (see
[`pur run`](#pur-run)). A create that never got a connection, for example because a
proxy refused it, is not such a case: it is reported as failed, with the cause.

### Rate limit notices

Interlink rate-limits itself with a token bucket shared across processes by a
coordinator. Four separate mechanisms produce output, and they mean different
things:

- **A long retry backoff.** When a *retry* is about to sleep 5 seconds or more, the
  CLI names the operation and the wait, for example
  `Waiting 12s before retrying POST /api/v3/jobs/ (HTTP 429)`. A server-supplied
  `Retry-After` longer than the client's 30-second cap is reported as
  asked-for-versus-applied. This is the retry layer talking, not the limiter.
- **Waiting on the limiter.** When the limiter itself throttles a call, it reports
  how much of the API budget is in use and how long the call waited, for example
  `Rate limiting: 74% of API capacity, waited 1.8s`. This one is gated mainly on
  utilization rather than on the length of the wait: it starts once utilization
  reaches 60%, stops once it falls below 50%, and repeats at most once every 10
  seconds. Waits under 100ms never report at all. Short waits at low utilization
  are normal and stay silent.
- **A pause the platform asked for.** After the platform refuses a call with HTTP 429,
  later calls of that kind can wait until the pause is over and say so, for example
  `Rate limited (cooldown): waiting ~12.0s for server-requested cooldown...`.
- **Degraded mode.** If the coordinator is unreachable, each scope falls back to an
  emergency cap and says so once per transition, for example
  `Rate limit coordinator unavailable — user API calls capped at 0.25 req/s until it
  reconnects`. A matching notice is printed when it reconnects.

These notices deliberately bypass the standard logger so they survive at default
verbosity — a transfer that is crawling because the server is refusing calls should
say so. `daemon run` re-points them at its own logger — every invocation, not only
`--background` — so in a daemon they land wherever the rest of its log goes,
rather than on stderr: the in-memory IPC log buffer always, the console when the
daemon runs in the foreground, and a file only when `--log-file` names one.
`--log-file` is empty by default, so a daemon started without it writes no log
file at all. Auto-download started from the Interlink app or the tray is given
`--log-file` with `daemon.log` in the log folder (`~/.config/rescale/logs`, or
`%LOCALAPPDATA%\Rescale\Interlink\logs` on Windows). If that file cannot be opened for
writing, it runs without one.

## Quick Start

### 1. Configure API credentials
```bash
rescale-int config init
```

### 2. Test connection
```bash
rescale-int config test
```

### 3. Upload a file
```bash
rescale-int upload input.txt
```

### 4. List your jobs
```bash
rescale-int ls
```

### 5. Run a job pipeline
```bash
rescale-int pur run --jobs-csv jobs.csv --state state.csv
```

## Command Reference

A command that takes arguments, such as file names or IDs, shows them in its usage line.
Every other command reads only flags, and refuses anything else on its command line before
it does anything, with exit code `1` and no error report:

```
Error: unexpected argument "XyzBb": the command reads only flags; to delete several jobs, repeat --job-id
```

A flag takes one value, so a second value after a space, as in `jobs delete -j GgHhI XyzBb`,
is such an argument; where a flag can carry several values, the message says how to give
them. Quote a value that contains spaces, and quote a pattern (`--filter "*.dat"`), which
your shell would otherwise replace with the names it matches. Write the value of an on/off
flag with `=` (`--overwrite=false`); a `true` or `false` after a space is refused with that
advice. An empty argument, such as a script's `"$EXTRA"` with nothing in it, is ignored.

A command group, such as `jobs` or `daemon config`, refuses a word that is none of its
subcommands with exit code `1` and no error report, suggests the nearest one where there
is one, and prints its usage text:

```
Error: unknown command "downlaod" for "rescale-int jobs"

Did you mean this?
	download
```

Run alone, or with an empty word, such a group prints its help and exits `0`.

### Config Commands

#### config init
Initialize configuration interactively

```bash
rescale-int config init [--force]
```

**Flags:**
- `-f, --force` - Overwrite existing configuration

Every answer comes from the terminal, so a run with no terminal fails rather than
hanging on an unanswerable prompt.

**`config init` writes to the global `-c/--config` file when you give one**, with
or without `--force`, and to the default configuration path otherwise (`config
path` shows it). The API key it collects goes to a file named `token` in the same
directory, not into `config.csv`, and is not echoed while you type it. It refuses
a `--config` path that is a directory, is named `token`, or is the token file
through a link. Without `--force` it leaves an existing configuration or token
file alone. It creates the configuration directory with mode `0700`.

The default token lookup does not follow `--config`: it reads
`~/.config/rescale/token`, or `%LOCALAPPDATA%\Rescale\Interlink\token` on
Windows, and when that does not exist the legacy `~/.config/rescale-int/token`,
or `%APPDATA%\Rescale\Interlink\token` on Windows. After `config init --config`,
the next steps it prints therefore pass `--config` and `--token-file`. They are
written for a POSIX shell, with paths in single quotes: in Windows `cmd.exe` use
double quotes instead, and in PowerShell set `$env:RESCALE_API_KEY` rather than
running the `export` line.

**Example:**
```bash
rescale-int config init
# Force overwrite
rescale-int config init -f
```

#### config show
Display current configuration

```bash
rescale-int config show
```

Shows merged configuration from file, environment, and flags.

#### config test
Test API connection

```bash
rescale-int config test
```

Verifies:
- Configuration is valid
- API credentials work
- Network connectivity
- Returns user information

A configuration it refuses, such as a missing key, a platform URL Interlink does not
accept or a worker count below 1, ends with `Error: invalid configuration: <reason>`
and exit `1`, and writes no error report.

#### config path
Show configuration file path

```bash
rescale-int config path
```

Displays the path to the config file and whether it exists.

### File Commands

#### files upload
Upload files to Rescale

```bash
rescale-int files upload <file> [file...] [flags]
```

**Features:**
- Automatic encryption (AES-256-CBC) before upload
- Multi-part upload for every file in the default streaming mode, regardless of
  size. (`--pre-encrypt` is the exception: an encrypted file under 100MiB goes up
  in a single request.) Part size starts from the file size — 16MiB below
  100MiB, 32MiB from 100MiB to 1GiB, 48MiB from 1GiB to 5GiB, and 64MiB above
  that — and is then adjusted in both directions: a Windows machine short of free
  memory gets smaller parts, down to a floor of 16MiB, and a file large enough that 64MiB
  parts would exceed the backend's part ceiling — 10,000 parts on S3, 50,000
  blocks on Azure — gets proportionally larger ones. The part-count floor wins
  over the memory limit, because a part size that fits memory but not the part
  count fails partway through a transfer that has already moved
- Automatic retry of individual parts on transient network errors, and resume of
  an upload that died outright — see the note on interrupted uploads below
- Progress bars with transfer speed and ETA
- Support for both S3 and Azure storage backends
- Duplicate detection with configurable handling modes
- An exclusive per-file upload lock: one transfer of a file at a time keeps its
  resume record, and another runs as a separate upload without resume (see **Upload
  locks** below)
- Symbolic links are followed; a named pipe, device or socket is refused with
  `cannot upload <path>: not a regular file`

**Flags:**
- `-d, --folder-id string` - Target folder ID
- `-m, --max-concurrent int` - Maximum concurrent uploads, 1-20 (default 5). Actual concurrency adapts to file size within this cap
- `--tags string` - Comma-separated tags to apply to each uploaded file (e.g. `"simulation,cfd,v2"`)
- `--check-duplicates` - Check for existing files before uploading (prompts for each duplicate)
- `--no-check-duplicates` - Skip duplicate checking (fast mode, may create duplicates)
- `--skip-duplicates` - Check and automatically skip files that already exist
- `--allow-duplicates` - Check but upload anyway (explicitly allows duplicates). The upload adds a second file of the same name; it replaces nothing
- `--dry-run` - Preview what would be uploaded and exit without uploading anything, in every duplicate mode — see the note below
- `--pre-encrypt` - Use legacy pre-encryption mode: the whole file is encrypted to a temporary copy first, in the system's temporary folder or, when that cannot be written, beside the file, and that copy is uploaded. Its own help gives the reason as compatibility with older Rescale clients

**File patterns:** the command expands `*`, `?` and `[...]` itself, so a quoted pattern
works too, and a pattern that matches nothing is an error. It leaves out the files
Interlink keeps beside an upload's source when that source is there:
`<file>.upload.resume` (and `<file>.upload.resume.tmp`, the record while it is being
written) and `<file>.upload.lock`. Each one left out is named on stderr:

```
⚠️  Skipped data.bin.upload.resume: it is the resume or lock file Interlink keeps for the file beside it
```

A pattern whose only matches are such files fails with `no files match pattern: <pattern>
(its only matches are resume and lock files Interlink keeps for the files beside them;
give a pattern that matches the files themselves)`. One of these files is uploaded when
you name it yourself, and that includes each name your shell puts in place of an unquoted
pattern. A name that holds `*`, `?`, `[` or `]` is read as a pattern unless a file of exactly that
name is there.
`jobs submit --files` and compat mode's `upload` and `submit` treat patterns the same way.

Every path is checked before anything is uploaded. One that does not exist fails the
command with `file not found: <path>`, and a folder with `'<path>' is a directory, not a
file. Use 'folders upload-dir' to upload directories`. Neither writes an error report.

**Duplicate Detection Modes:**
- **Interactive mode (no flags)**: Prompts for duplicate handling mode at start
- **Non-interactive mode**: Defaults to no-check with warning; `--skip-duplicates` and `--allow-duplicates` check without asking. `--check-duplicates` has to ask, so it fails when a file already exists, and nothing is uploaded

With `--check-duplicates`, or when you choose to check at that prompt, the question about
each duplicate offers to skip it or to upload it anyway, once or for all the duplicates
that follow, or to abort, which ends the command before anything is uploaded. **Upload
anyway** keeps both files: it adds a second one of the same name. No choice replaces the
file already on Rescale.

The four duplicate flags are mutually exclusive: passing more than one fails with
an error naming all four.

The duplicate check compares filenames against the contents of the destination
folder — the folder given by `-d/--folder-id`, or My Library's root when none is
given. It is not proof that the same content does not exist elsewhere in your
account.

**`--dry-run` never uploads.** Every duplicate mode answers the flag before any
transfer starts, so a preview moves no bytes — including the two cases that skip
the duplicate check: `--no-check-duplicates`, and a run with no terminal (CI,
input from a pipe, a cron job), which falls back to no-check after printing `⚠️  Warning:
Duplicate checking disabled (non-interactive mode). Use --check-duplicates to
enable.` (without a terminal, use `--skip-duplicates` or `--allow-duplicates`
instead). A no-check dry run makes no API call at all; the checking modes still
list the destination folder first, because that is what decides which files the
preview would skip. The paths are validated in every mode, so a missing file
still fails the command.

The preview names the destination and each file with its size, then summarizes:

```
🔍 DRY-RUN MODE - Analyzing what would happen...

📁 Destination: root (My Library)

✓ Would upload: /data/run_1/payload.dat (3.34 MB)
✓ Would upload: /data/run_1/notes.txt (0.00 MB)

============================================================
📊 Dry-Run Summary
============================================================

📄 Files:
  Would upload:     2

💾 Total data to upload: 3.34 MB

🔧 Duplicate mode: NO-CHECK (no duplicate checking)
============================================================

✅ Dry-run complete. No files were uploaded.
   Remove --dry-run to perform the actual upload.
```

With `-d/--folder-id` the destination line reads `📁 Destination: folder ID <id>`
instead, and in a checking mode a `Would skip: N (duplicates)` line is added to
the counts. Unattended, pair `--dry-run` with `--skip-duplicates` or
`--allow-duplicates` if you want the duplicate check without a prompt.

**Examples:**
```bash
# Upload single file (automatically encrypted)
rescale-int files upload input.txt

# Upload multiple files
rescale-int files upload data1.csv data2.csv results.tar.gz

# Upload to specific folder
rescale-int files upload model.tar.gz -d abc123

# Upload with duplicate checking (skip existing files)
rescale-int files upload *.dat --skip-duplicates

# Upload with duplicate checking (prompt for each conflict)
rescale-int files upload *.dat --check-duplicates

# Upload without duplicate checking (fast mode)
rescale-int files upload *.dat --no-check-duplicates

# Preview what would be uploaded, without uploading anything
rescale-int files upload *.dat --dry-run

# The same preview with the duplicate check on, so it also reports what it
# would skip
rescale-int files upload *.dat --dry-run --check-duplicates

# Upload large file - multi-part, with part size scaled to the file
rescale-int files upload large_dataset.tar.gz
```

**Note:** Files are encrypted locally using AES-256-CBC before upload. Decryption happens automatically on download. See [FEATURE_SUMMARY.md](FEATURE_SUMMARY.md#encryption) for encryption details.

**Note on interrupted uploads:** A multi-part upload resumes. Individual parts
are retried automatically when the network hiccups, and an upload that dies
outright — Interlink killed, machine rebooted, transfer cancelled — continues
from where it stopped when you rerun the same command, provided it got far
enough to leave a usable checkpoint and the parts it had already sent are still
on the backend. Four cases fall outside that: a transfer interrupted before its
first part completed, a small `--pre-encrypt` upload that went in a single
request, an interruption after the backend upload finished but before the
file was registered with Rescale, and, on macOS, an upload cut off by a restart
or crash of the computer. Each of those starts over. In the last case the lock
file left behind is what prevents the resume: delete it before you rerun the
command, and the upload continues (see **Upload locks** below).

Both encryption modes keep a record beside the source file, named
`<file>.upload.resume`, and the parts already accepted stay on the backend:

- **Streaming (the default).** The record holds the contiguous run of parts the
  backend has accepted, together with the encryption chain position at that
  boundary. It is rewritten at most every 10 seconds while parts complete, and
  once more when the upload succeeds, fails or is cancelled, so after a crash the
  parts accepted since the last rewrite are sent again. The next attempt
  continues from the last recorded part and produces exactly the object an
  uninterrupted upload would have produced.
- **`--pre-encrypt`.** The upload resumes from the encrypted copy it already
  wrote, in whatever order the parts completed. A resume is planned against the
  part size it was interrupted with, so a retry that runs alongside other
  transfers continues with fewer workers rather than starting over.

A rerun starts a fresh upload instead, and says which of these it found, when the
saved record no longer describes the object it is about to register. Both modes
reject a record whose source file has changed size or modification time, that is
more than seven days old (the age at which Interlink stops trusting a
checkpoint), whose destination storage differs, that names a different file, or
that belongs to the other encryption mode. Each mode then adds its own:

- **Streaming** additionally needs completed parts that form an unbroken run from
  the start, and encryption material that is present and the right length. AES-CBC
  is chained from the beginning of the stream, so a gap in the run describes a
  different upload than the saved chain position does.
- **`--pre-encrypt`** has no such ordering rule — the parts of an
  already-encrypted file can be resumed in any order — but the encrypted copy
  must still exist and be exactly the size the record says.

The accounts of one platform can share the same S3 storage, and the record does not tell
them apart. An upload of the same file with another account therefore does not start fresh
in the default mode: it fails with `failed to check the interrupted upload of <name>: …`,
and running the same command again does not help. Delete `<file>.upload.resume` beside the
file and run the command again.

"Names a different file" is the *normalized source path*, compared literally.
`files upload` turns each argument and each glob match into a cleaned absolute
path before the transfer, so `file`, `./file`, the equivalent absolute path, and
a relative path from another directory that resolves to the same location all
carry the same identity and all resume. What is not resolved is symlinks and
mount aliases: reaching the same bytes through a symlink, or through a second
mount of the same filesystem, produces a different pathname and starts over.

When an upload fails with a resume record on disk, the command says so. A single
file prints

```
💡 Re-running the same command can resume this upload using its completed parts if the file is unchanged, the interrupted upload is less than 7 days old, and its saved resume data is still usable.
```

and `folders upload-dir` prints the same sentence for each such file, prefixed
with `💡 <filename> left a resume record.` The line appears only when a record
actually exists.

When a record is retired this way, the stale record and any scratch ciphertext
are deleted and the orphaned backend upload is aborted, all on a best-effort
basis: a record too damaged to parse is passed over silently, a record whose
destination is on another backend is deliberately not aborted against the current
one, and an abort that fails leaves the parts to the backend's own expiry.

**A file that changes while it uploads is not registered.** Its upload fails with
`<file> changed during the upload` and what changed, for example `it grew past its
planned 4 parts; upload it again once nothing is writing to it`. A file that is gone when
its turn comes fails too. Either way only that file fails: the rest of the batch uploads,
and the command exits `1`.

If the source directory cannot hold the lock and resume files — it is read-only or
full — the upload runs anyway; the notice saying so goes to the diagnostic log, so
it is visible only with `--verbose` or `--debug`. Such an attempt writes no state,
so it cannot be resumed and it holds no cross-process lock either. `--pre-encrypt`
still needs somewhere to write the encrypted copy.

**Upload locks.** Before an upload starts, Interlink takes an exclusive
`<file>.upload.lock` beside the source file. The transfer that holds it keeps the
file's resume record. When the lock cannot be taken, because another transfer of the
file holds it or Interlink cannot tell whether one does, the upload runs anyway as a
separate, fresh upload that keeps no resume record, and says so:

```
Uploading model.dat without resume, because its upload lock could not be taken: <reason>. If no other upload of model.dat is running, delete /data/model.dat.upload.lock so that later uploads of it can resume.
```

Such an upload cannot be resumed, and it leaves the lock, the resume record and the
encrypted copy of the other transfer as they are. `files upload`, `folders upload-dir`
and `jobs submit --files` print the notice with their progress bars; compat mode and PUR
batches print it on standard error.

A lock left by a crashed transfer on this same machine is reclaimed on the next upload
attempt once Interlink can prove its owner's process is gone. A lock is never cleared
automatically when Interlink cannot establish that: uploads of that file then run
without resume until you delete it. The reason in the notice is usually one of these:

- **Another transfer on this machine.** `upload of <file> is locked by another process
  (PID N) since T; its lock is <file>.upload.lock`, or, for a second transfer inside
  one process, `upload of <file> is already in progress in this process`.
- **Another machine, or a release older than this one.** `upload of <file> is
  locked by PID N on host H as user U since T; if that upload is not running,
  delete <file>.upload.lock to release it`. A process id recorded elsewhere means
  nothing here, so the decision is left to you. After upgrading, a lock left by an
  earlier release needs this one manual delete before uploads of that file can
  resume — and on macOS, so does a lock left by a crash before a reboot.
- **An owner this system will not answer about.** `... and this system will not
  say whether that process is still running (...)`. A process of another login
  does not give this reason: it counts as running, and gives the first one above.
- **A record naming no owner.** `upload of <file> is locked by a record that names
  no owner, written T; if no upload of that file is running, delete
  <file>.upload.lock to release it`.
- **A reclamation that did not finish.** `the upload lock of <file> is being
  reclaimed by another transfer; if none is running, delete
  <file>.upload.lock.stale-<hex> to release it`. That claim file is normally held
  for microseconds; one left behind by a transfer that died mid-reclamation is
  named in the message and is safe to delete.
- **A lock that cannot be read**, such as another user's in a shared folder. `cannot
  inspect the existing upload lock of <file>: …`.

What counts as "this machine" is decided per platform, and it is worth knowing
which case you are in before deleting a lock:

- **Linux** combines the machine identifier (`/etc/machine-id`, falling back to
  `/var/lib/dbus/machine-id`) with the exact value of the `/proc/self/ns/pid`
  link. Two containers with PID namespaces of their own are therefore separate
  domains — but two that *share* a PID namespace read the same link and are one.
  Likewise, two Linux systems restored from an image that ships a fixed,
  already-committed `/etc/machine-id` are one domain whenever their namespace
  links also read alike, and so cannot protect a shared source file against each
  other.
- **macOS** uses the current boot session (`kern.bootsessionuuid`), not a machine
  identifier. Two Macs cloned from one image are therefore separate domains — but
  a lock left by a crash before a reboot is not reclaimed afterwards and needs the
  one manual delete described above.
- **Windows** uses the installation's `MachineGuid`, since processes are numbered
  machine-wide. Two Windows systems imaged from one installation share it. A live
  process belonging to another login answers "access denied" there, which
  Interlink takes as a running process, so it gives the first reason above.

#### files download
Download files from Rescale

```bash
rescale-int files download <file-id> [file-id...] [flags]
```

**Features:**
- Automatic decryption after download
- Concurrent transfer for large files, in units that depend on how the object was
  stored: a current-format object is fetched and decrypted a stored part at a
  time, at whatever part size the upload recorded in the object's metadata —
  usually one of the 16MiB–64MiB bands below, but larger for a file big enough
  that the backend's part ceiling forced bigger parts. A legacy object over 100MB
  is fetched in 32MB chunks over HTTP Range instead, and a smaller one with a single
  request
- Progress bars during the download itself. In the current format decryption is
  inline, so the same bar covers it; the legacy path's separate decryption step
  has no progress indication of its own (see the note below)
- Resume capability for interrupted downloads of legacy objects, recorded in a
  sidecar beside the encrypted copy (`<file>.encrypted.download.resume`)
- Whole-file decryption — the legacy path and `--pre-encrypt` — reads in 16KB
  chunks so a large file does not have to fit in memory
- Skip and overwrite handling for files already on disk

**Flags:**
- `-o, --outdir string` - Output **directory**, created if missing (default: current directory). The remote filename is used inside it; this is not a way to rename the file — `jobs download --file-id ... --output` is the flag that takes a file path
- `-m, --max-concurrent int` - Maximum concurrent downloads, 1-20 (default 5). Actual concurrency adapts to file size within this cap
- `-w, --overwrite` - Overwrite existing files without prompting
- `-S, --skip` - Skip existing files of the same size without prompting
- `-r, --resume` - Answer "continue" for every file that already exists, without prompting. The file on disk is removed and downloaded again, also when it is complete; see the note below. To finish an interrupted download of several files, use `--skip`
- `--skip-checksum` - Do not fail on a checksum mismatch (not recommended). Verification still runs and a mismatch is reported as a warning; the file is kept instead of being moved aside. The file-size check is unaffected and still fails

**Examples:**
```bash
# Download single file (automatically decrypted)
rescale-int files download abc123 -o ./results

# Download multiple files
rescale-int files download abc123 def456 ghi789 -o ./downloads

# Download a large file
rescale-int files download large-file-id -o ./results

# Rerun an interrupted download; --resume answers the "file exists" prompt with
# "continue" instead of asking
rescale-int files download abc123 -o ./results --resume
```

**Note on Resume:** `--resume` is an answer to a prompt, not a transfer mode. The
prompt is raised by the presence of the *final destination file*, and that is the
only thing that raises it: a run interrupted before any plaintext was written
leaves only `<file>.encrypted` and its sidecar, meets no prompt at all, and
continues on its own from whatever the sidecar records. `--resume` answers
"continue" up front so a command that does meet the prompt can run unattended.
The file that raised the prompt is removed first, also when it is complete or you
edited it, and downloaded again. To finish a download of several files that was cut
short, use `--skip`: it keeps each file that has its full size and downloads the rest.

What "continue" can actually reuse depends on how the file was stored. The format
is read from the object's own metadata: `formatversion=1` marks per-part HKDF
streaming and `streamingformat=cbc` the current CBC streaming format. An object
carrying neither is the legacy whole-file format — including an object with no
such metadata at all.

- **Legacy encrypted files** are fetched into `<file>.encrypted` first, and the
  chunk driver keeps a JSON sidecar beside *that* file —
  `<file>.encrypted.download.resume` — recording which chunks finished, so a
  rerun re-requests only the missing ones over HTTP Range. This applies only to
  the concurrent chunked path — the file must be over 100MB *and* have been
  allocated more than one thread, which in practice means 500MB and up.
  Granularity is the 32MB chunk, not the exact byte: a chunk interrupted halfway
  is fetched again in full. A stored record is discarded, along with the partial
  file, when it no longer describes this download: a different chunk size or
  total size, an object whose ETag has changed, or a record more than seven days
  old. A legacy file of 100MB or less
  comes in one request: when the connection drops while it is arriving, the request
  is sent again and the file is written again from its first byte, so the progress
  shown for it can step back. A file of your own called `<file>.encrypted` in that folder is
  overwritten, and removed once `<file>` is written.
- **Files in the current CBC-streaming format** — anything a default streaming
  upload produced; `--pre-encrypt` writes the legacy format instead — restart
  from zero. This path keeps no resume state, so there is nothing to continue from,
  and a failed attempt deletes its partial output rather than leaving it to be
  mistaken for a finished file.

Either way decryption starts from the beginning. In the current format it happens
inline as parts arrive. The legacy path is the one with a visible pause: it writes
the whole ciphertext to `<file>.encrypted` first, then decrypts to the final file
as a separate step, with the progress bars showing no movement in between. That
step is announced only with `--timing` (or `RESCALE_TIMING=1`), which prints the
transfer layer's `Decrypting ...` line, along with the format detected and the
download method chosen for each file.

Two edges are worth knowing before answering "continue" on a legacy download. The
prompt's resume branch reads the record the legacy chunk driver keeps beside
`<file>.encrypted`. With a valid record it prints `↻ Resuming download for <name>
from <p>% (<n>/<m> bytes)...` and the download continues from it; with one that is
too old or no longer matches, it prints `Resume state invalid for <name> (reason:
<why>). Starting fresh download...` and discards that record. It also removes the
partial `<file>.encrypted` when the record identifies that same file. A download that
fails and keeps its record says so: `💡 Resume state saved for <name>. To resume this
download, run the same command again.`, or for `folders download-dir`, `To resume,
run the download again with --merge.` And a destination whose
name collides with an existing *directory* is not prompted about for that reason:
the file is redirected to `<name>.file`, with `⚠️  File '<name>' conflicts with
directory, downloading as '<name>.file'`. Redirection is not an exemption from
conflict handling, though — the alternate destination is then checked like any
other, so an existing `<name>.file` prompts, or is skipped or overwritten
according to the flags.

**When something on the network changes the Range header.** A request for part of a file
carries a `Range` header, which the request's signature covers, so S3 refuses a request
whose `Range` header a proxy or security software removed or rewrote on the way. When
S3's answer shows that this header is the only thing that changed, a legacy file over
100MB is fetched once more as a single request without a range, with a notice, which
auto-download writes to its log:

```
S3 refused the ranged request because the range header was changed on the way; downloading results.dat in one request instead (ask your network team to let the Range header through unchanged)
```

That download keeps no resume record. It is given up after ten minutes in which no data
arrives, and in any case after ten minutes for each 32MB of
the file. If it fails too, the partial file is removed and the error is S3's refusal of
the ranges, to which `files download`, `jobs download` and `folders download-dir` add a
line starting `Changed on the way:` that says what S3 received and one starting
`Downloading it in one request instead failed too:` that says why.

The single request is not used, and the download ends with that refusal, for:

- a file in the current CBC-streaming format, which is always fetched in ranges;
- a file of which S3 has already answered a range in this download, or whose resume
  record holds finished chunks or, in a download with one thread, cannot be read;
- a request in which anything else changed as well.

`--overwrite`, `--skip` and `--resume` are mutually exclusive here too: passing
more than one fails with `only one of --overwrite, --skip, or --resume can be
specified`. `folders download-dir` has the same rule over its own trio,
`--overwrite`, `--skip` and `--merge`.

**A download that finishes wrong is moved aside.** A file whose SHA-512 does not
match, or whose length is not the size the API reported, is renamed to
`<file>.corrupt` and the command fails naming what became of it; deletion is the
fallback when the rename fails, and if neither works the error says the bad file
is still in place and must be deleted before retrying. This matters because the
CLI's "already downloaded" tests — `--skip` and `jobs watch` — compare sizes, so
a full-length bad file left in place would be taken for a finished download.
Three cases behave differently: an expected size of zero (the API reported none)
disables the size comparison, a file whose checksums include no SHA-512 (in any
spelling, such as `sha512` or `SHA-512`) cannot be checksum-verified and is reported
with `Warning: <file> was not verified: its checksums (…) include no SHA-512` when
the platform lists other checksums, and a download that produced **zero bytes** against a positive
expected size is not quarantined at all — it fails with `download failed: file is
empty (0 bytes) - possible write error or filesystem issue` and the empty file
stays where it is.

**Skipping an existing file** compares its size against the expected size rather
than testing for existence. A file of the wrong length is removed and downloaded
again, with `⚠️  Existing file ... is N bytes, expected M — re-downloading`; a
file of the right length is skipped without reading it, so a same-size but
corrupted file is not detected. Where the expected size is unknown or zero, existence
is all there is to go on. The auto-download daemon is the exception: where the API
reports a SHA-512 it hashes the existing file before adopting it, and re-fetches
one that is the right length but fails its checksum. Each such verification is
remembered for the rest of that daemon's run, keyed by path, size, modification
time and expected checksum, so the file is not re-hashed on every poll.
`files download` and `jobs download` name each file they skip:
`⊘ Skipping existing file: <name>`.

**Links at the destination are left alone.** Before it overwrites, skips or
resumes, and again before it puts the finished file in place, a download refuses
to write through a symbolic link or special file at its destination or its
`.partial` path: `refusing to download to <path>: it is a symbolic link`.

**What a failed download says.** When the transfer of a file fails, the error names the file
with its ID, its job where it has one and its storage, then the step that failed, the cause
and what to try:

```
Error: download failed for "results.dat" (file AbCdEf, job GgHhI, storage: S3Storage)
  Step: downloading from storage
  Cause: the download broke off after 1048576 bytes: unexpected EOF
  Try: rerun with --debug for details, or verify you have access to this job
```

The cause is the storage service's own answer where it gave one. For a file that comes in
one request it says how much had arrived when the download broke off, and for a local file
the system refused to open or write it names that file. Lines below the cause say what was
tried or done afterwards, such as where a file that failed its checksum was moved. Each
failed transfer also prints a line of its own; `files download` and `jobs download` end
with the first failure of the batch. A file refused before its transfer, for its name, for
an ID that does not exist or for a link at its destination, has that refusal as its error.

#### files list
List files

```bash
rescale-int files list [flags]
```

**Flags:**
- `-n, --limit int` - Maximum number of files to list (`0` = all; default 20)
- `--include string` - Include only files matching these glob patterns (comma-separated, e.g. `"*.dat,*.log"`)
- `-x, --exclude string` - Exclude files matching these glob patterns (comma-separated, e.g. `"debug*,temp*"`)
- `-s, --search string` - Include only files whose name contains every one of these terms (comma-separated, case-insensitive)
- `--filter string` - Deprecated single-pattern form of `--include`; prints a deprecation notice, takes one pattern, and is overridden by `--include` when both are given

`--limit` is the number of matching files listed: the command reads the library
page by page until that many files have passed the filters, so the filters cover
the whole library. `0`, or a negative number, lists every file, up to 1,000,000.
`--search` is run by the platform, and the CLI then checks each name it returns. A
listing that checked every file and filtered some out prints `Filtered: N of M
files match filters`, where M is the number of files it read (with `--search`, the
files the search returned). A listing that stopped at `--limit` ends with
`(Stopped at --limit N. Use --limit to change, 0 for all)`; it does not say whether
more files match.

**Example:**
```bash
rescale-int files list --limit 50
rescale-int files list --limit 500 --include "*.csv" --exclude "*backup*"
```

#### files delete
Move files to the Trash (recoverable) or, with `--permanent`, delete them irreversibly. IDs are passed via repeated `-i/--fileid` flags (not positional arguments). By default files go to Trash, matching the web UI; recover them from the GUI Trash view.

```bash
rescale-int files delete -i <file-id> [-i <file-id>...] [-y] [--permanent]
```

**Flags:**
- `-i, --fileid stringArray` - File ID to delete; repeat the flag for multiple files (required)
- `-y, --confirm` - Skip confirmation prompt
- `--permanent` - Permanently delete instead of moving to Trash (irreversible)

Positional arguments are rejected, so every ID must carry its own `-i/--fileid`:
`files delete --fileid A B C` fails rather than deleting `A` and discarding the
rest.

**Example:**
```bash
# Move to Trash (recoverable)
rescale-int files delete -i abc123 -i def456
# Permanent delete
rescale-int files delete -i abc123 --permanent
rescale-int files delete -i abc123 --confirm
```

Note: moving to Trash first confirms the file exists, then looks up its parent folder
automatically. An ID that does not exist fails immediately with a 404 rather than
scanning your library for it. If a file exists but cannot be located under your library
(e.g. it lives in a job folder), use `--permanent` to delete it by ID. Either failure
stops the batch at that file — IDs listed after it are not processed.

#### files tags

Manage file-level tags. Tags are arbitrary strings attached to a file's metadata, useful for organization, filtering, and downstream automation.

```bash
rescale-int files tags list <file-id>
rescale-int files tags add <file-id> <tag> [tag...]
rescale-int files tags remove <file-id> <tag> [tag...]
rescale-int files tags set <file-id> [tag...]
```

**Subcommands:**
- `list` — List the current tags on a file
- `add` — Add one or more tags (existing tags preserved)
- `remove` — Remove specific tags
- `set` — Replace all tags with the supplied list (pass no tags to clear)

**Examples:**
```bash
rescale-int files tags list abc123
rescale-int files tags add abc123 production validated
rescale-int files tags remove abc123 draft
# Replaces all existing tags
rescale-int files tags set abc123 final v2
# Clears all tags
rescale-int files tags set abc123
```

### Folder Commands

#### folders create
Create a new folder. The folder name is supplied via `-n/--name` (not as a positional argument).

```bash
rescale-int folders create -n <name> [--parent-id ID]
```

**Flags:**
- `-n, --name string` - Folder name (required)
- `--parent-id string` - Parent folder ID (optional; omit for root)

A name that a folder in the parent already holds, including a folder in Trash, which
listings do not show, is refused with `Error: failed to create folder: a folder of that
name already exists in this location, possibly in Trash (restore it or delete it
permanently from Trash in the Rescale web UI, or use another name)`. Other refusals,
such as an invalid name, keep the platform's own text.

**Examples:**
```bash
# Create root-level folder
rescale-int folders create --name "My Simulations"

# Create subfolder
rescale-int folders create --name "CFD Cases" --parent-id abc123
```

#### folders list
List folder contents

```bash
rescale-int folders list [--folder-id ID]
```

**Flags:**
- `--folder-id string` - Folder ID (default: My Library)

**Examples:**
```bash
# List My Library
rescale-int folders list

# List folder contents
rescale-int folders list --folder-id abc123
```

#### folders upload-dir
Upload entire directory to a folder

The folder on Rescale gets the last name of the path you give: `./data/` becomes `data`, and
a symbolic link keeps its own name. An empty path, or one that ends in no name (`.`, `..`,
`link/..`, or the top of a drive such as `/` or `C:\`), is refused before anything is sent:
give the folder by a path that ends in its name, such as `../my_project`.

```bash
rescale-int folders upload-dir <directory> [flags]
```

**Flags:**
- `--parent-id string` - Parent folder ID (default: My Library root)
- `--max-concurrent int` - Maximum concurrent file uploads, 1-20. Left unset, the cap is raised to 20 so adaptive concurrency can scale up for small files; set it explicitly to pin a fixed cap
- `--folder-concurrency int` - Maximum concurrent folder-creation API calls (default 15, range 1-30)
- `--include-hidden` - Include hidden files (starting with .)
- `--tags string` - Comma-separated tags to apply to each uploaded file (e.g. `"simulation,cfd,v2"`)
- `--sequential` - Use sequential mode (create all folders, then upload all files)
- `--continue-on-error` - Continue uploading on errors without prompting. Only `--sequential` asks: the default mode records each file that fails and goes on
- `-S, --skip-folder-conflicts` - Skip folders that already exist on Rescale
- `-m, --merge-folder-conflicts` - Merge into existing folders (skip existing files)
- `--check-conflicts` - Check for existing files before upload (slower but shows conflicts upfront). It matters with `--sequential`: there a file that exists is uploaded again beside the first, unless this flag or `-m` is given or **Merge (for all)** is the answer for the root folder. The default mode always checks first
- `--skip-existing` - Hidden, deprecated alias for `--merge-folder-conflicts`. Still parses, and prints no deprecation warning of its own; it participates in the exclusivity check below, whose error names all three

**Conflict Handling Modes:**
- **Skip** (`-S`): Skip subfolders that already exist on Rescale. The root folder cannot be skipped — if it already exists, the upload is cancelled with an error
- **Merge** (`-m`): Use existing folders and skip files that already exist
- **Interactive mode (no flags)**: Prompts for conflict handling mode when a folder exists and, where files are checked, for each file that exists, one question at a time. **Merge (for all)** as the answer for the root folder skips existing files without a question, as `-m` does. An answer "for all" is the last question of its kind, and **Abort** is the last of all; the summary then lists every file that failed, with its reason
- **Overwriting a file** uploads yours first and then deletes the one on Rescale for good: it does not go to Trash. When yours cannot be read or its upload fails, the one on Rescale is kept and the file is listed as failed. When yours is uploaded and the platform does not confirm that the other is deleted, both may be there: the file's line says `uploaded, but the platform did not confirm that the remote file it replaces (ID …) is deleted, so both may be there:` with the reason, and the command exits `1`. The other is deleted only when the platform's answer to the upload names a new file. Where the remote folder holds two files of that name, one of them is replaced and the other stays. Only with `--sequential` and without `--check-conflicts`, when the platform refuses the upload because of its name (a refusal for another reason does not count, whatever the file is called), is the one on Rescale deleted first; when the upload then fails, the file's line ends with `(the existing remote file is already deleted, so upload this one again)`
- **Non-interactive**: With no terminal to prompt on, an upload into a folder that already exists fails and names `--skip-folder-conflicts` / `--merge-folder-conflicts`; one that creates its folder needs neither

Only one of `--skip-folder-conflicts`, `--merge-folder-conflicts` and
`--skip-existing` may be given; passing two fails with an error naming all three.

A folder in Trash keeps its name taken, but the conflict check cannot see it. When the
upload cannot create a folder for that reason, it fails with `Error: failed to create
root folder: a folder of that name already exists in this location, possibly in Trash
(…)`, or, for a subfolder, with `failed to create folder <name>: a folder of that
name …`.

When the platform does not accept a folder's name, the upload fails with `failed to
create folder <name>: the platform does not accept this folder name, so the files in
<path> were not uploaded and the upload is not complete: rename the folder, then upload
again` (`failed to create root folder: …` for the folder given itself). By default the
files already found for folders already created are still uploaded; with `--sequential`
nothing is.

**Symbolic links:** a link is followed wherever it points. A link that leads back into the
folder being uploaded or into a folder containing it, a broken link, and on Windows a
link to a folder are skipped, each with a line such as
`Skipped link <path>: it leads back into a folder that contains it`, and counted in the
summary (`Entries skipped: N`), which also counts a skipped system folder.

**Folders that cannot be read:** a local folder Interlink may not read is listed among the
failed files with the reason, `cannot read this folder, so files in it are not uploaded:
… (make it readable, then upload again)`. The rest is uploaded, and the command exits `1`
without an error report. A file in a folder that can be listed but not entered fails by its
own name. A hidden folder counts only with `--include-hidden`.

A folder the system keeps for itself on a volume is no failure when it, or a folder in it,
cannot be read. It is skipped with `Skipped folder <path>: it belongs to the system and
cannot be read`, and the exit code is that of the rest of the upload. Such folders are
`lost+found`, `System Volume Information`, `$RECYCLE.BIN` and, with `--include-hidden`,
`.Trashes`, `.Spotlight-V100`, `.fseventsd`, `.DocumentRevisions-V100` and
`.TemporaryItems`.

**Resume and lock files:** the files Interlink keeps beside a file whose upload was
interrupted (`<file>.upload.resume`, `<file>.upload.resume.tmp` and
`<file>.upload.lock`) are left out too, with `Skipped <path>: it is the resume or lock
file Interlink keeps for the file beside it`, and are part of the same count. Rerunning
an interrupted folder upload with `--merge-folder-conflicts` therefore skips the files
already on Rescale and resumes the interrupted ones. One of these names with no such file
beside it is uploaded like any other file.

**Performance Note:** Files upload concurrently with connection reuse. Folder creation runs concurrently too (`--folder-concurrency`, default 15).

`--help` reports `--max-concurrent`'s default as `5`, which is the flag's declared
value; `upload-dir` and `download-dir` raise it to 20 when you do not set it, so
adaptive concurrency can scale up for a directory of small files. Setting the flag
explicitly pins the cap to what you asked for.

**Examples:**
```bash
# Upload directory to My Library root
rescale-int folders upload-dir ./simulation_data

# Upload to specific parent folder
rescale-int folders upload-dir ./project --parent-id abc123

# Upload and merge into existing folder (skip existing files)
rescale-int folders upload-dir ./project --merge-folder-conflicts

# Upload and abort if folder already exists
rescale-int folders upload-dir ./project --skip-folder-conflicts

# Upload with high concurrency
rescale-int folders upload-dir ./project --max-concurrent 10

# Include hidden files
rescale-int folders upload-dir ./project --include-hidden

# Example: Folder caching in action
# First run: 1 API call to resolve folder
# Later lookups in the same run: served from the in-memory cache, no API call
# (the cache lives for one operation and is gone when the process exits)
```

#### folders download-dir
Download entire folder recursively from Rescale

```bash
rescale-int folders download-dir <folder-id> [flags]
```

The folder's contents go into a folder named after its ID under `--outdir`:
`folders download-dir abc123 -o ./downloads` fills `./downloads/abc123`.

**Features:**
- Recursive folder structure download
- The remote tree is listed up to eight folders at a time, with a running
  `Scanning: N folders, M files (X MB)...` count, and its files are queued in path
  order
- Concurrent file downloads for improved performance
- Conflict handling for existing local files/folders
- Dry-run mode for previewing downloads
- Checksum verification after download

**Flags:**
- `-o, --outdir string` - Output directory for downloaded files (default: current directory)
- `--max-concurrent int` - Maximum concurrent downloads, 1-20. Left unset, the cap is raised to 20 so adaptive concurrency can scale up for small files; set it explicitly to pin a fixed cap
- `-S, --skip` - Skip the download if its folder already exists, without prompting
- `-w, --overwrite` - Overwrite existing files without prompting
- `-m, --merge` - Merge into existing folders: keep an existing file of the same size, replace one of another size
- `--dry-run` - Preview what would be downloaded without actually downloading
- `--continue-on-error` - Continue downloading other files if one fails
- `--skip-checksum` - Do not fail on a checksum mismatch (not recommended); verification still runs and a mismatch becomes a warning. The file-size check is unaffected

**Conflict Handling Modes:**
- **Skip** (`-S`): Skip the entire folder if it already exists locally
- **Overwrite** (`-w`): Download into existing folders, overwrite existing files
- **Merge** (`-m`): Download into existing folders, keep an existing file that has the size of the one on Rescale, and replace one of another size, such as one you edited
- **Interactive mode (no flags)**: At a terminal, asks at the start how to handle conflicts, also when the destination is new or empty and with `--dry-run`. Skip for a subfolder leaves out everything that is in it, and its files count under `Files skipped`. Where several remote folders of one name share the local folder, the question is asked once and the answer goes for all of them. Skip for a file still replaces a local file of another size, as Merge does
- **Non-interactive mode**: with no terminal to prompt on, a destination that already
  holds files needs `--skip`, `--overwrite` or `--merge`; a new or empty destination is
  downloaded as with `--merge`, and `--dry-run` needs none

Files that would land on one local path, for their names or, on macOS and Windows, for
names that differ only in letter case, each get their file ID in the name, as in
[jobs download](#jobs-download). A notice on standard error says so, `--dry-run` counts
by the same names, and a later `--merge` finds the files under them.

`--dry-run` decides about each file as the download would, from what is on this computer
when it runs. With `--merge`, a local file of another size counts under
`Would overwrite: … (already exist with another size)`, and a file the download would
refuse, for its name or for a link in its place, under `Would fail`. The preview itself
exits `0`, unless the output path is a file: that is refused with `cannot download into
<path>: it is a file, not a folder; give another output folder with --outdir`, as in a
download.

`--overwrite` replaces an existing file even when its size already matches. A
file conflict that cannot be resolved counts as a failed file and prints its
cause, and a name from the platform that this computer cannot use is refused
for that file, or for that folder and everything in it (see
[jobs download](#jobs-download)). Without `--continue-on-error` the first failure
stops the download, except a refused name, which stops nothing else; Abort at a
prompt always stops it. Once the download has stopped no file is removed. A file
the stop cut off says `not downloaded: the download stopped`; it and the files that
never started are counted under `Not downloaded:` in the summary, which then adds the line
`Stopped:            before every file was downloaded`, as after Ctrl-C.
A conflict prompt that is already waiting for your answer does not notice that
another file's failure has stopped the download; answer it to finish.

The command exits `1` when any file failed or the download was cancelled. A cancel ends
with `Error: download cancelled: context canceled`, or with `failed to scan remote folder:
…` while the folder is still being listed. Otherwise the error gives the number of failed
files and names the first with its reason, worded as for [files download](#files-download):

```
Error: some files failed to download: 2 failed, the first: download failed for "b.dat" (file AbCdEf, storage: S3Storage)
  Step: downloading from storage
  Cause: …
  Try: rerun with --debug for details, or verify you have access to this file
```

**Examples:**
```bash
# Download folder to current directory
rescale-int folders download-dir abc123

# Download to specific directory
rescale-int folders download-dir abc123 -o ./downloads

# Download with merge (keep existing files of the same size)
rescale-int folders download-dir abc123 --merge -o ./data

# Download with overwrite (replace existing files)
rescale-int folders download-dir abc123 --overwrite -o ./data

# Preview what would be downloaded
rescale-int folders download-dir abc123 --dry-run --merge -o ./data

# Download with skip (abort if folder exists)
rescale-int folders download-dir abc123 --skip -o ./data

# Download with high concurrency
rescale-int folders download-dir abc123 --max-concurrent 10 --merge -o ./data

# Continue downloading even if some files fail
rescale-int folders download-dir abc123 --continue-on-error --merge
```

#### folders delete
Move a folder to the Trash (recoverable) or, with `--permanent`, delete it irreversibly. The folder ID is supplied via `--folder-id` (not a positional argument). By default the folder goes to Trash, matching the web UI.

```bash
rescale-int folders delete --folder-id <folder-id> [--confirm] [--permanent]
```

**Flags:**
- `--folder-id string` - Folder ID to delete (required)
- `--confirm` - Skip confirmation prompt
- `--permanent` - Permanently delete instead of moving to Trash (irreversible)

**Example:**
```bash
# Move to Trash (recoverable)
rescale-int folders delete --folder-id abc123
# Permanent delete
rescale-int folders delete --folder-id abc123 --permanent
rescale-int folders delete --folder-id abc123 --confirm
```

### Job Commands

#### jobs list
List jobs

```bash
rescale-int jobs list [flags]
```

**Flags:**
- `-n, --limit int` - Maximum number of jobs to display (`0` shows all; default `0`)

**Examples:**
```bash
# List all jobs
rescale-int jobs list

# Show only the first 50
rescale-int jobs list --limit 50
```

`--limit` truncates the display, not the request: the whole job list is fetched
either way, and a truncated listing ends with `(Showing N of M jobs. Use --limit
to change)`. The list is fetched 200 jobs a request. A list longer than 1000 such
requests (200,000 jobs) fails with `failed to list jobs: jobs listing incomplete
after 1000 pages (N listed)` rather than showing part of it.

Each job prints as a block:

```
Job #1:
  ID: GgHhI
  Name: cfd-run-1
  Status: Completed
  Created: 2026-09-01T12:00:00Z
  Owner: you@example.com
  Status Reason: ...        # only when the status carries one
```

There is no status flag. Filter client-side with `grep`/`awk` against that block,
as in [Scripting Examples](#scripting-examples).

#### jobs get
Get job details

```bash
rescale-int jobs get -j <job-id>
```

**Flags:**
- `-j, --job-id string` - Job ID (required; `--id` is accepted as an alias)

**Example:**
```bash
rescale-int jobs get -j GgHhI
```

`--job-id` and `--id` write the same value, so passing both is rejected rather than
silently acting on whichever came last. This applies to `jobs get`, `jobs delete`,
and `jobs download`.

#### jobs stop
Stop a running job

```bash
rescale-int jobs stop -j <job-id>
```

**Flags:**
- `-j, --job-id string` - Job ID (required)
- `-y, --confirm` - Skip confirmation prompt

**Example:**
```bash
rescale-int jobs stop -j GgHhI
# Skip confirmation
rescale-int jobs stop -j GgHhI -y
```

#### jobs tail
Follow a job's status transitions

```bash
rescale-int jobs tail -j <job-id> [flags]
```

Polls the job's status history and prints the newest entry whenever it differs
from the one printed before. It reports the job's current status at each poll,
not a complete history: a transition that happens and is superseded between two
polls is never printed. It does not stream the job's log or console output —
use `jobs listfiles` and `jobs download` for the job's own output files.

**Flags:**
- `-j, --job-id string` - Job ID (required)
- `-i, --interval int` - Polling interval in seconds, minimum 1 (default: 10). A value below 1 is refused before the API client is built, with `--interval must be at least 1 second (got 0)`

**Note:** `jobs tail` stops on its own at any of the five terminal statuses —
`Completed`, `Failed`, `Stopped`, `Force Stopped`, `Terminated` — printing
`Job reached terminal state: <status>` and exiting `0`. A job that is already
finished when you start tailing it is reported and exits at once rather than
waiting for a transition that will never come. `jobs watch` treats the same five
as terminal but exits non-zero for any of them except `Completed`.

**Note:** Ctrl+C ends `jobs tail`. The signal cancels the shared context, and the
polling loop waits on that context alongside its ticker, so it returns at once
with the cancellation rather than continuing — the same ending as an interrupted
`jobs watch`, exiting `1` with no diagnostic report written.

Other API failures are a different matter. When the first status request fails, the
command ends with `failed to get job statuses: …` and exits `1`. After that the loop
reports each failure and keeps polling, so a run that loses its credentials prints one
failure per interval rather than stopping.

**Examples:**
```bash
# Follow status changes with default 10-second polling
rescale-int jobs tail -j GgHhI

# Monitor job with 5-second polling interval
rescale-int jobs tail -j GgHhI -i 5

# Using long flags
rescale-int jobs tail --job-id GgHhI --interval 30
```

#### jobs listfiles
List files in a job

```bash
rescale-int jobs listfiles -j <job-id>
```

**Flags:**
- `-j, --job-id string` - Job ID (required)

The files are fetched 1000 a request, so a job with tens of thousands of files lists
in a few dozen requests; `jobs download` lists a job's files the same way. A job with
more than 1,000,000 files fails with `failed to list job files: job files listing
incomplete after 1000 pages (N listed)` rather than listing part of them.

**Example:**
```bash
rescale-int jobs listfiles -j GgHhI
```

#### jobs download
Download job output files

```bash
rescale-int jobs download -j <job-id> [flags]
```

**Modes:**
1. **Batch download** (no `--file-id`): Download all job output files
2. **Single file** (with `--file-id`): Download specific file

**Flags:**
- `-j, --job-id string` - Job ID (required) (alias: `--id`)
- `--file-id string` - Specific file ID to download (optional). Giving it selects single-file mode
- `-o, --output string` - Output file path (single-file mode only; refused without `--file-id`)
- `-w, --overwrite` - Overwrite existing files
- `-S, --skip` - Skip existing files of the same size
- `-r, --resume` - Continue interrupted downloads. A file already on disk is removed and downloaded again, also when it is complete. To finish an interrupted job download, use `--skip` or no conflict flag: complete files are kept and the rest downloaded
- `--skip-checksum` - Do not fail on a checksum mismatch (not recommended); verification still runs and a mismatch becomes a warning. The file-size check is unaffected

Whole-job mode only — each of these is refused with `--file-id`, and so is an
`--output` that names a directory:

- `-d, --outdir string` - Output directory for all of a job's files
- `-m, --max-concurrent int` - Maximum concurrent downloads, 1-20 (default 5). Actual concurrency adapts to file size within this cap
- `-s, --search string` - Include only files whose name contains every one of these terms (comma-separated, case-insensitive)
- `-x, --exclude string` - Exclude files matching these glob patterns (comma-separated)
- `--filter string` - Include only files matching these glob patterns; comma-separated. Matched against the filename
- `--path-filter string` - Include only files matching these path patterns. Matched against the file's path within the job, and supports `**` for recursive matching (e.g. `"run_1/*.dat"`, `"**/results/*.csv"`). Each part between slashes also matches a name that is literally the same, so `"case [1]/**"` reaches a folder named `case [1]`

`--overwrite`, `--skip` and `--resume` are mutually exclusive in both modes:
passing more than one fails with `only one of --overwrite, --skip, or --resume can
be specified`. Single-file mode fetches the one file to `--output` (or
`./<remote name>` when `--output` is not given) through the same download path as
a whole job, so the three flags and `--skip-checksum` mean the same thing there.

**Neither mode prompts.** With no conflict flag a download behaves as `--skip`: a
file already on disk at the full expected size is left alone and announced with
`⊘ Skipping existing file: <name>`, and one of the wrong size is removed and
fetched again. This is deliberate — job downloads also run unattended from
`jobs watch` and the end-to-end workflow — and it differs from `files download`,
which does prompt in the same situation.

**Names from the platform are checked.** A job's outputs are laid out under
`--outdir` by each file's path within the job. A file whose name or path component
is empty or only dots, or contains a control character or a backslash, is refused with
its quoted name and the reason; the rest of the batch downloads and the command exits
`1`. On Windows the same goes for a name Windows cannot hold: one with a colon or any of
`< > " | ? *`, one that ends in a dot or a space, and a reserved device name such as
`CON` or `aux.dat`. On macOS and Linux those files download under their own names, as
WRF's `wrfout_d01_2026-12-12_00:00:00` does. A download also refuses to write through a
symbolic link or special file at its destination.

Files of one download that land on one destination are told apart by inserting the file
ID before the extension — `results.dat` becomes `results_AbCdEf.dat` — and the command
reports `⚠️  Found N files with duplicate names. File IDs will be appended to ensure
unique downloads.` On macOS and Windows, names that differ only in letter case, such as
`Results.dat` and `results.dat`, count as one destination, and each file keeps its own
spelling. Where another file of the download is already named `results_AbCdEf.dat`, the
ID is inserted once more. The names therefore depend on which files of one name are on
Rescale at the time: when a second `results.dat` appears there later, the next download
fetches both under names that hold their IDs, and the `results.dat` saved earlier stays
beside them. `files download`, `folders download-dir`, the app and auto-download check
names and tell files apart the same way; `folders download-dir` prints the notice on
standard error, and auto-download writes it to its log.

**Examples:**
```bash
# Download all job files to current directory
rescale-int jobs download -j GgHhI

# Download all job files to specific directory
rescale-int jobs download -j GgHhI -d ./results

# Download specific file
rescale-int jobs download -j GgHhI --file-id xyz789 -o result.tar.gz
```

#### jobs watch
Watch a job and incrementally download output files

```bash
rescale-int jobs watch -j <job-id> [flags]
rescale-int jobs watch --newer-than <ref-job-id> [flags]
```

Monitor a running job's status and incrementally download output files as they become available. Exits when the job reaches a terminal state (Completed, Failed, Stopped, Force Stopped, Terminated).

**Two modes:**
- **Single-job** (`-j`): Watch one job, downloading files into the output directory. Supports file filtering.
- **Newer-than** (`--newer-than`): Watch the jobs created no earlier than a reference job. Downloads each job's files into per-job subdirectories (`OUTDIR/job_ID/`). Re-discovers newly-created jobs each polling tick, for as long as it keeps running — it exits as soon as every job it knows about is terminal, and immediately if the reference job has no newer jobs at all, so it is not a standing listener for jobs created later. The reference job itself is excluded by ID; a job created in the same second passes the filter, as does one whose creation date is missing or unparseable. A job that was saved but never submitted never ends, so with one among the newer jobs the command does not return: stop it with Ctrl+C, or watch the jobs one by one with `-j`.

**Flags:**
- `-j, --job-id string` - Job ID to watch (mutually exclusive with `--newer-than`)
- `-n, --newer-than string` - Reference job ID — watch all jobs created after this one
- `-i, --interval int` - Polling interval in seconds (default 30, minimum 5)
- `-d, --outdir string` - Output directory (default `.`)
- `--filter string` - Include globs, comma-separated (single-job mode only)
- `-x, --exclude string` - Exclude globs, comma-separated (single-job mode only)
- `-s, --search string` - Search terms, comma-separated (single-job mode only)
- `-m, --max-concurrent int` - Maximum concurrent downloads, 1-20 (default 5)

**Examples:**
```bash
# Watch a single job and download output files
rescale-int jobs watch -j XxYyZz -d ./results

# Watch with faster polling (every 10 seconds)
rescale-int jobs watch -j XxYyZz -i 10

# Watch and download only specific file types
rescale-int jobs watch -j XxYyZz --filter "*.dat,*.log"

# Exclude large files
rescale-int jobs watch -j XxYyZz -x "*.tar.gz,*.zip"

# Watch all jobs newer than a reference job
rescale-int jobs watch --newer-than OlDjOb -d ./results
```

Downloads use skip-existing semantics — a file already in the output directory at
its expected size is not fetched again, and one of the wrong size is removed and
fetched again. Files that land on one destination are told apart as in
[jobs download](#jobs-download): when a second file of the same name appears during the watch,
both are fetched under names that hold their IDs, and the copy already saved under the
plain name stays. Press Ctrl+C to stop watching.

In single-job mode (`-j`), `jobs watch` exits `0` only when the job ends as
`Completed`. `Failed`, `Stopped`, `Force Stopped` and `Terminated` are terminal
too, but none of them produced the result the job was asked for, so each exits
non-zero with `job reached terminal status: <status>`. It also gives up, and exits `1`,
when five status checks in a row fail: `watch aborted after 5 consecutive status check
failures: …`. A mistyped job ID therefore ends the command only after the fifth check,
about two minutes at the default interval.

`--newer-than` does not work that way. It exits `0` once every job it discovered
has reached a terminal status, whatever those statuses are, and also when no job
newer than the reference exists. In both modes a download pass that fails is
logged as a warning, and when a job's last pass failed or was cancelled the
command exits `1` with `job <id>: last download pass failed: …`.

#### jobs delete
Delete jobs

```bash
rescale-int jobs delete -j <job-id> [-j <job-id>...] [-y]
```

**Flags:**
- `-j, --job-id stringArray` - Job ID to delete (repeat the flag for multiple jobs) (alias: `--id`)
- `-y, --confirm` - Skip confirmation prompt

**Examples:**
```bash
# Delete single job (with confirmation)
rescale-int jobs delete --job-id GgHhI

# Delete multiple jobs (short form)
rescale-int jobs delete -j GgHhI -j XyzBb -j AbcCc

# Delete without confirmation
rescale-int jobs delete --job-id GgHhI --confirm
```

#### jobs submit
Create and/or submit jobs from JSON, SGE script, or existing job ID

```bash
rescale-int jobs submit --job-file <file> [--create]
rescale-int jobs submit --script <file> [--submit]
rescale-int jobs submit --job-id <id>
```

**Flags:**
- `-f, --job-file string` - Path to job specification JSON file
- `-s, --script string` - Path to SGE-style script with `#RESCALE_*` metadata
- `-j, --job-id string` - Existing job ID to submit (use with `--submit` only)
- `--files strings` - Input files to upload (comma-separated, supports glob patterns as [`files upload`](#files-upload) does). Quote a pattern, `--files "*.dat"`: a second name after a space, as the shell makes of an unquoted one, is not part of the flag, and the command stops with `unexpected argument "<name>": the command reads only flags; to give several files, use --files a.dat,b.dat or repeat --files, and quote a pattern (--files "*.dat")`. They are attached after the input files the job file (`inputFiles`) or the script (`#RESCALE_EXISTING_FILES`) already names
- `--create` - Create job only (don't submit)
- `--submit` - Create and submit job (default behavior)
- `-E, --end-to-end` - Full workflow: upload, create, submit, then monitor until the job finishes. Results are downloaded only if `--download` is also given
- `--download` - Auto-download results after job completes, into `job_<id>_results/` in the current directory (requires `--end-to-end`)
- `--no-tar` - Accepted, and has no effect: `--files` are uploaded individually and no archive is created either way
- `-m, --max-concurrent int` - Maximum concurrent file uploads, 1-20 (default 5)
- `--automation strings` - Automation ID(s) to attach (comma-separated or repeated)

**SGE script directives** (`--script`, and compat mode's `submit`): `#RESCALE_NAME`,
`#RESCALE_COMMAND`, `#RESCALE_ANALYSIS`, `#RESCALE_ANALYSIS_VERSION`, `#RESCALE_CORES`,
`#RESCALE_CORES_PER_SLOT`, `#RESCALE_SLOTS`, `#RESCALE_WALLTIME`, `#RESCALE_TAGS`,
`#RESCALE_PROJECT_ID`, `#RESCALE_INBOUND_SSH_CIDR`, `#RESCALE_PUBLIC_KEY`,
`#RESCALE_USER_DEFINED_LICENSE_SETTINGS`, `#RESCALE_AUTOMATION`,
`#RESCALE_ENV_<NAME>`, and `#USE_RESCALE_LICENSE`, and rescale-cli's
`#RESCALE_CORE_TYPE` (a core type's code or name; a value that is neither is sent as
written), `#RESCALE_EXISTING_FILES` (comma-separated IDs of files already on Rescale,
attached to be decompressed on the cluster, ahead of any file the command uploads),
`#RESCALE_LOW_PRIORITY`, `#RESCALE_PRIORITY` (`ON_DEMAND` or `INSTANT`) and
`#RESCALE_AUTO_TERMINATE_CLUSTER`. `#RESCALE_PRIORITY=ON_DEMAND` sets low priority and
`#RESCALE_PRIORITY=INSTANT` clears it; the `=` form takes precedence over
`#RESCALE_LOW_PRIORITY`. With space-form priority directives, a later
`#RESCALE_LOW_PRIORITY` can change the setting. The qsub forms `#$ -l key=value`,
`#$ -N NAME` (quotes around the name are dropped), and `#$ -pe <environment> N`, for any
parallel environment, are read as fallbacks — `#RESCALE_*` directives take precedence.
If `#RESCALE_COMMAND` is absent the script body is used as the command.

A directive can be written with a space, `#RESCALE_NAME job1`, or as rescale-cli writes
it, `#RESCALE_NAME=job1`, and may be indented. The two spellings mean the same, except
for three directives, where the `=` spelling means what it means in rescale-cli:

| Directive | With a space | With `=` |
|---|---|---|
| `#RESCALE_CORES` | the core type: `#RESCALE_CORES emerald` | the number of cores: `#RESCALE_CORES=8` (rescale-cli names the core type with `#RESCALE_CORE_TYPE=`) |
| `#RESCALE_PROJECT_ID` | the project's ID | the name of one of your projects, whose ID is looked up before anything is uploaded |
| `#USE_RESCALE_LICENSE` | `true` or `false`, in any case | turns the Rescale license on, as the directive on its own does |

In the `=` spelling, one double quote is dropped from each end of a value. Of a
directive given twice, the first line counts, except that `#RESCALE_CORES=` takes the
first line that holds a count, a second `#RESCALE_ANALYSIS=` or
`#RESCALE_ANALYSIS_VERSION=` is refused, and `#RESCALE_TAGS` and `#RESCALE_AUTOMATION`
add up in either spelling. Mixing spellings does not reset the first-`=` rule. A later
space-form scalar value can replace an earlier value, but another `=` occurrence is
still subject to the repetition rules above. Existing-file lists accumulate across
accepted lines. An empty value sets nothing, with these exceptions:
`#RESCALE_ENV_<NAME>=` sets an empty variable, `#USE_RESCALE_LICENSE=` turns the license
on, and an empty `#RESCALE_ANALYSIS=`, `#RESCALE_PRIORITY=` or
`#RESCALE_INBOUND_SSH_CIDR=` is refused. Quoted whitespace is not universally empty:
`RESCALE_SLOTS` and `RESCALE_CORES_PER_SLOT` reject it. An environment variable given
twice gets both values, joined with `:`, and its name runs to the line's last `=`; for a
value that holds `=`, use the space spelling, `#RESCALE_ENV_JAVA_OPTS -Dx=1`.

A directive Interlink cannot carry out, and a value that does not fit, are refused with
the line, before anything is uploaded or created. The message starts `failed to parse
SGE script: `, or `failed to parse script: ` in compat mode, followed by, for example:

- `RESCALE_CORE_TYPE_SET at line 2: Interlink cannot submit to a core type set; give one core type with #RESCALE_CORE_TYPE=`
- `RESCALE_ONDEMAND_LICENSE at line 2: Interlink cannot send an on-demand license seller; delete the line`
- `RESCALE_START_JOB_ON_HOUR at line 2: Interlink cannot set when the job starts; delete the line to use your profile's setting`
- `RESCALE_ANALYSIS at line 3: given before, at line 2, and Interlink's job runs one analysis`
- `invalid RESCALE_PRIORITY at line 2: Interlink can set ON_DEMAND or INSTANT, not "RESERVED"`
- `RESCALE_INBOUND_SSH_CIDR at line 2: it has no value, which rescale-cli sends as an empty setting and Interlink cannot; delete the line to use your profile's setting`
- `invalid RESCALE_CORES at line 2: "eight" is not a whole number above zero`, and the same for `RESCALE_CORES_PER_SLOT`, `RESCALE_SLOTS` and `RESCALE_WALLTIME` in either spelling. The leading digits are read, so `#RESCALE_WALLTIME 24 # hours` is 24
- `invalid USE_RESCALE_LICENSE at line 2: want true or false, not "yes"`. With `=`, an empty value turns the license on. Nonempty values `true`, `yes`, `on`, `t` and `y` are accepted case-insensitively; other values are refused: `invalid USE_RESCALE_LICENSE at line 2: rescale-cli turns the license on whatever follows "="; delete the line to leave it off`
- `invalid RESCALE_ENV_ at line 2: the variable has no name`; a name that would hold `=` is refused too
- `RESCALE_PROJECT_ID at line 2: you have no project named "Nope" (#RESCALE_PROJECT_ID= takes a project's name, #RESCALE_PROJECT_ID <id> its ID)`

`#RESCALE_AUTO_TERMINATE_CLUSTER` sends no setting. A nonblank value produces the
warning `RESCALE_AUTO_TERMINATE_CLUSTER at line N is ignored: the platform no longer
reads this setting`; an empty value produces none. Compat quiet mode (`-q`) suppresses
the warning. A `#RESCALE_` name Interlink does not know is ignored.

`#RESCALE_USER_DEFINED_LICENSE_SETTINGS` takes the API's object as JSON, with one or
more feature sets, each listing its features, and sends it as that object, for example
`{"featureSets":[{"name":"USER_SPECIFIED_0","features":[{"name":"ansys_hpc","count":8}]}]}`.
Every feature needs a name and a count above zero. A value that is not that object
(not JSON, cut short, a key the object does not have, text after it, or no feature
sets) is refused as `invalid RESCALE_USER_DEFINED_LICENSE_SETTINGS at line N: <reason>;
write it as {…}`, and so is an empty value in the space spelling; with `=`, an empty
value sets nothing. A feature without a name or a count above zero, or a set without
features, is refused before anything is uploaded, for example `invalid
RESCALE_USER_DEFINED_LICENSE_SETTINGS at line N: license feature "ansys_hpc" needs a
licenses-per-job count greater than zero`. The job template in the app holds one
feature set with one feature, so loading a script with any other shape into it is
refused. So is loading a script with a `#RESCALE_ENV_<NAME>` line, a
`#RESCALE_PROJECT_ID=` line, which names a project, or a `#USE_RESCALE_LICENSE` line that
turns the license on, which the app cannot carry out; `jobs submit --script` can.

For `jobs submit --script`, six values are required, and a script that leaves one
unset is rejected naming the directive that would have supplied it: `RESCALE_NAME`,
`RESCALE_COMMAND`, `RESCALE_ANALYSIS`, `RESCALE_CORES` (the core type, or rescale-cli's
`RESCALE_CORE_TYPE=`), `RESCALE_CORES_PER_SLOT` (must be > 0; or rescale-cli's
`RESCALE_CORES=`) and `RESCALE_WALLTIME` (must be > 0). The check is on the values,
not on the literal directives, so the fallbacks can satisfy it: `#$ -N` or
`#$ -l rescale_name=` supplies the name, `#$ -l rescale_code=`,
`rescale_coretype=`, `rescale_cores=` and `rescale_walltime=` the rest, and the
script body stands in for `#RESCALE_COMMAND`.

`#RESCALE_WALLTIME` is in **hours**. A value above 336 (two weeks) is rejected
with a message saying so, because it is almost always seconds by mistake — 3600,
7200 and 86400 all land there.

**SSH access to the running job:** A job specification can request inbound SSH.
Three fields carry it, and all three reach the Rescale API:

| JSON key (`--job-file`) | SGE directive (`--script`) | Meaning |
|---|---|---|
| `cidrRule` | `#RESCALE_INBOUND_SSH_CIDR` | CIDR range allowed to connect |
| `publicKey` | `#RESCALE_PUBLIC_KEY` | Public key authorized for the job user |
| `sshPort` | (JSON only) | Inbound SSH port |

All three are omitted from the request when unset, so a specification that does not
use them adds nothing to the payload.

The platform accepts a public key of type `ecdsa-sha2-nistp256`, `ecdsa-sha2-nistp384`,
`ecdsa-sha2-nistp521`, `ssh-dss` or `ssh-rsa`, followed by the key. A job file's
`publicKey` or a script's `#RESCALE_PUBLIC_KEY` of another type, or with nothing after
its type, is refused before any request, the `--files` uploads included, and writes no
error report. A job file gets `Error: <file>: public key type "ssh-ed25519" is not one
the platform accepts; use one of ecdsa-sha2-nistp256, ecdsa-sha2-nistp384,
ecdsa-sha2-nistp521, ssh-dss, ssh-rsa`; a script gets `failed to parse SGE script:
invalid RESCALE_PUBLIC_KEY:` followed by the same reason (compat mode's `submit`, which
signs in first, says `failed to parse script: …`).

**Unknown keys in `--job-file`:** Top-level JSON keys that Interlink does not model
are not sent to Rescale. They are named in a warning and the submit continues, so
a typo'd or unsupported field is visible instead of vanishing silently.

**Job tags:** Tags come from the `Tags` column of a jobs CSV, the `#RESCALE_TAGS`
directive of an SGE script, or the `tags` list of a `--job-file`. In a CSV and a script
tags are **comma-separated** (e.g. `simulation, cfd, v2`); surrounding whitespace is
trimmed. A space alone is not a separator — `cfd run` is a single tag named
`cfd run`.

PUR, `jobs submit` and compat mode's `submit` put them on the job the same way: once the
job is created, and before it is submitted, each tag is added with a request of its own.
A tag that cannot be added does not stop the job. `jobs submit` then prints a warning
with a line for each such tag:

```
⚠️  Job GgHhI was created, but these tags were not added; add them on the Rescale platform:
tag "cfd": …
```

Compat `submit` prints its warning on standard error, so its standard output does not
change; PUR logs one, which shows with `--verbose`.

**A create request whose answer never arrived** is reported as
`job may have been created: "<name>"`, with the instruction to look for a job of
that name before running the command again. There is no idempotency key on job
creation, so a blind retry can produce a duplicate.

**Examples:**
```bash
# Submit job from JSON spec
rescale-int jobs submit --job-file job_spec.json

# Create job without submitting (create-only mode)
rescale-int jobs submit --job-file job_spec.json --create

# Submit job with automations attached
rescale-int jobs submit --job-file job_spec.json --automation aB1cD2 --automation eF3gH4
```

### Daemon Commands

Background service for automatically downloading completed jobs.

The daemon reads settings from `daemon.conf` by default. CLI flags override config file values. See [daemon config](#daemon-config) commands below.

#### daemon run

Start the daemon to poll for completed jobs and download their output files.

```bash
rescale-int daemon run [flags]
```

**Config File:** `~/.config/rescale/daemon.conf` (macOS/Linux) or `%APPDATA%\Rescale\Interlink\daemon.conf` (Windows — Roaming, unlike `config.csv` and the state file, which live under Local)

The daemon automatically loads settings from the config file. CLI flags override config file values, allowing you to test different settings without modifying the config file. `daemon run` does not consult `daemon.conf`'s `enabled` setting, which is the GUI's **Enable Auto-Download** switch; switching that off in the app stops a running daemon, as **Stop Auto-Download** does. A `download_folder` in `daemon.conf` must be an absolute path: `daemon run` refuses a relative one, or one starting with `~`, with `download_folder in daemon.conf must be an absolute path, got "results"; choose a folder in the Interlink app or run 'rescale-int daemon config set download_folder <absolute path>'`. A relative `--download-dir` is taken from the folder you run the command in.

**Flags:**
- `-d, --download-dir string` - Directory to download job outputs to (default: value from `daemon.conf` `download_folder`, falling back to the platform default at `~/Downloads/rescale-jobs` on Unix or `%USERPROFILE%\Downloads\rescale-jobs` on Windows)
- `--poll-interval string` - How often to check for completed jobs, as a Go duration (default "5m"). Must be between 30 seconds and 24 hours; anything outside that fails with `poll interval must be at least 30 seconds` / `at most 24 hours`. Each wait is longer by a random amount of up to a tenth of the interval, 30 seconds at most, so clients started together do not poll in step
- `--name-prefix string` - Only download jobs with names starting with this prefix
- `--name-contains string` - Only download jobs with names containing this string
- `--exclude stringArray` - Exclude jobs with names starting with these prefixes
- `--max-concurrent int` - Maximum concurrent file downloads per job, 1-20 (default 5). A value out of range, from the flag or from `max_concurrent` in `daemon.conf`, is refused before the daemon starts
- `--state-file string` - Path to daemon state file (default `~/.config/rescale/daemon-state.json` on macOS/Linux, `%LOCALAPPDATA%\Rescale\Interlink\state\daemon-state.json` on Windows)
- `--use-job-id` - Name output directories `job_<id>` instead of the (sanitized) job name. When using the job name (the default), the job ID is written to a `.jobid` file inside each job folder; if a same-named folder already exists for a different job, the job ID is appended (`<name>_<id>`), and a folder an earlier version named `<name>_<first six characters of the ID>` is reused
- `--once` - Run once and exit (useful for cron jobs)
- `--log-file string` - Path to a log file, written in addition to the terminal output (none by default). The `File downloaded` line of each file goes to standard error only. A path that names a directory, whose folder cannot be created or that cannot be opened for writing is refused. Each line of the file is the time, the level, the stage and the message, followed by the entry's fields, sorted, as `key=value` (for example `job_id=…`)
- `--background` - Run in background mode (macOS/Linux only; on Windows it fails and says to start auto-download from the Interlink app, or to run `daemon run` without `--background`)
- `--ipc` - Enable IPC server for GUI/CLI control

`--background` re-launches the process with the same arguments, less `--background`,
so global flags such as `--token-file`, `--config` and `--api-url`, and `--once`, reach
the background daemon, which reads `daemon.conf` for itself. Give it the API key in the
token file, which `config init` saves, or in `RESCALE_API_KEY`.

Files of one job that would land on one local path each get their file ID in the name, as in
[jobs download](#jobs-download), and a line in the log says so. The names are the same at
every attempt, so a later one finds the files it already has.

Only one daemon per user runs at a time. Every mode, foreground and `--once` included,
first claims the PID file (`~/.config/rescale/daemon.pid`, or
`%LOCALAPPDATA%\Rescale\Interlink\daemon.pid` on Windows) under an
operating-system lock on `daemon.pid.lock` beside it, before any other startup
work. A second launch refuses with `daemon is already running (PID N). If PID N is not a
rescale-int process, delete <PID file>` (on Windows, `cannot start daemon: Auto-download
is already running (PID N).`, followed by how to end a daemon an earlier version started
and the same advice about the PID file), changes nothing and writes no error report.
Because every mode writes the PID file, `daemon status` sees a foreground daemon too.
The file is removed when the daemon exits on its own, and a PID file whose process is not a running `daemon run` is
ignored, so a file left by a forced stop does not block a start once its process ID
names another program: `daemon status` and `daemon stop` then print `No running daemon
detected.` A daemon started from a renamed copy of `rescale-int`, through a link, or
with options between `daemon` and `run` holds the file like any other. Where how the
process was started cannot be read, as for another user's process, the file still
holds and a start is refused. A file a forced stop left behind can therefore hold a
start back once its process ID names such a process. The message names the ID and the
file: check that the process is not `rescale-int`, then delete the file. Saves of the
state file take the same kind of lock, on `daemon-state.json.lock`.

**Examples:**
```bash
# Start daemon using daemon.conf settings
rescale-int daemon run

# Start daemon with IPC for GUI control
rescale-int daemon run --background --ipc

# Override download-dir from config file
rescale-int daemon run --download-dir ./override

# With job name filtering (overrides config)
rescale-int daemon run --name-prefix "MyProject"
rescale-int daemon run --name-contains "simulation"
rescale-int daemon run --exclude "Debug" --exclude "Test"

# Configure poll interval (overrides config)
rescale-int daemon run --poll-interval 2m

# Run once and exit (for cron jobs)
rescale-int daemon run --once
```

#### daemon stop

Send a clean shutdown request to a running daemon over IPC.

```bash
rescale-int daemon stop
# Force-terminate if graceful shutdown is unavailable
rescale-int daemon stop --force
```

Requires the daemon to have been started with `--ipc`. After sending the shutdown
request it waits up to 10 seconds for the daemon's process to exit and prints
`Daemon stopped successfully.` If the process is still running then, it exits
`1` with `daemon (PID N) did not exit within 10s of the shutdown request; check
with 'rescale-int daemon status'`, and writes no error report. When no PID file
names the process it prints that the exit cannot be confirmed and exits `0`. If
no daemon is running it prints
"No running daemon detected." and exits `0`. If a daemon process exists but IPC is not
responding and `--force` is not given, it is not stopped: the command prints `Daemon
process found (PID N) but IPC not responding.` and `It was started without --ipc, or
it is not answering.`, and exits `1` with `daemon (PID N) was not stopped. Use
'rescale-int daemon stop --force' or 'kill N' to terminate it. If PID N is not a
rescale-int process, delete <PID file>`, and writes no error report. On Windows the error
names `daemon stop --force` and ending the `rescale-int` process in Task Manager, which
also ends a daemon an earlier version of Interlink started, and gives the same advice
about the PID file. While a service from an earlier version is running, `daemon stop`
and `daemon status` print `A Windows service from an earlier version is running; restart Windows, or
run 'rescale-int service uninstall' as administrator.`, and `daemon stop` still stops
your own daemon.

**Flags:**
- `--force` — if the daemon is not reachable over IPC (e.g. started without `--ipc`), refuses the shutdown or does not exit in time, terminate the process directly using its recorded PID, and wait for it to exit. The process is ended only if it is your own Interlink daemon, started as `rescale-int daemon run` (or, on macOS and Linux, `rescale-int-gui daemon run`), so a daemon run from a renamed copy, or with options between `daemon` and `run`, is not ended; on macOS and Linux it is sent SIGTERM first, and SIGKILL if that has not ended it. A process whose owner or start cannot be read is not ended either: the error is `cannot tell whether PID N is this user's daemon (…), so it was not ended. If PID N is not a rescale-int process, delete <PID file>`.

#### daemon config

Manage daemon configuration file (`daemon.conf`).

##### daemon config show

Display current daemon configuration.

```bash
rescale-int daemon config show
```

Shows all settings from the config file with current values.

If the file does not exist yet, the defaults are shown and labelled as such. The
shipped defaults are `enabled = false`, `poll_interval_minutes = 5`,
`use_job_name_dir = true`, `max_concurrent = 5`, `lookback_days = 7`,
`auto_download_tag = autodownload`, and all three notification settings on.

**Example output** (a configured file, not the defaults):
```
Config file: /Users/you/.config/rescale/daemon.conf

[daemon]
enabled = true
download_folder = /Users/you/Downloads/rescale-jobs
poll_interval_minutes = 5
use_job_name_dir = true
max_concurrent = 5
lookback_days = 7
include_workspace_folders = false
flatten_folder_structure = false

[filters]
name_prefix =
name_contains =
exclude = test,debug

[eligibility]
auto_download_tag = autodownload

# Note: Mode (Enabled/Conditional/Disabled) is set per-job via the
# 'Auto Download' custom field in Rescale workspace, not here.
# Started tag (hardcoded, cross-client lock): autodownload:started:<client>:<time>
# Downloaded tag (hardcoded): autodownload:done

[notifications]
enabled = true
show_download_complete = true
show_download_failed = true
```

Eligibility is configured by a single key, `auto_download_tag`. `correctness_tag`
is still accepted as a deprecated alias for it; `auto_download_value` and
`downloaded_tag` are not settable and print a note explaining where their
behaviour moved to.

##### daemon config path

Show the path to the daemon configuration file.

```bash
rescale-int daemon config path
```

The path is printed resolved, not abbreviated:

```bash
rescale-int daemon config path
# Output: /Users/you/.config/rescale/daemon.conf
```

##### daemon config edit

Open the daemon configuration file in your default editor. If the file does not
exist yet, it is created with the defaults first.

```bash
rescale-int daemon config edit
```

Uses the `$EDITOR` environment variable. With `$EDITOR` unset it looks for `vim`,
then `vi`, then `nano` on macOS and Linux and fails with
`no editor found; set $EDITOR environment variable` if none of them is on `PATH`;
on Windows it uses `notepad`.

##### daemon config set

Set a configuration value. Keys are bare names (no `section.` prefix).

```bash
rescale-int daemon config set <key> <value>
```

**Available keys:**
- `enabled` - Enable/disable daemon (true/false)
- `download_folder` - Absolute path of the download directory. `~` and `~/…` expand to your home folder; any other path that is not absolute, such as `~name` or `results`, is refused with `download_folder must be an absolute path, got "results"`. On Windows, give a folder on a drive (`D:\rescale-jobs`), not the drive itself (`D:\`), and no `\` at the end
- `poll_interval_minutes` - Poll interval in minutes (1-1440)
- `use_job_name_dir` - Name subdirectories after the sanitized job name (true/false). The job ID is stored in a `.jobid` file inside each folder. When false, folders are named `job_<id>`
- `max_concurrent` - Max concurrent downloads (1-20); anything else is refused with `max_concurrent must be between 1 and 20, got 21`
- `lookback_days` - How many days back to check for jobs (1-365)
- `include_workspace_folders` - Also scan jobs in workspace shared folders (true/false, default false)
- `flatten_folder_structure` - Download workspace-folder jobs into the download folder instead of mirroring the folder tree (true/false, default false)
- `name_prefix` - Job name prefix filter
- `name_contains` - Job name contains filter
- `exclude` - Comma-separated prefixes: a job whose name starts with one of them is left out. All three name filters ignore letter case
- `auto_download_tag` - Job tag that opts a job into auto-download
- `notifications_enabled` - Enable notifications (true/false)
- `show_download_complete` - Notify on successful download (true/false)
- `show_download_failed` - Notify on failed download (true/false)

A true/false setting takes `true`/`false`, `yes`/`no`, `on`/`off` or `1`/`0`, in any
case; anything else is refused with `<key> must be true or false, got "<value>"`. The
confirmation shows the value as stored: `Set include_workspace_folders = true` for
`True`, the resolved absolute path for `download_folder`, and the number read for a
numeric setting. `correctness_tag`
is accepted as a deprecated alias for `auto_download_tag`. `mode`,
`auto_download_value` and `downloaded_tag` are not settable: each prints a note
saying that the mode lives on the per-job custom field instead. Any other key is
refused with `unknown setting "<key>"; 'rescale-int daemon config set --help' lists them`.
A refused key or value exits `1` and writes no error report.

**Examples:**
```bash
# Set download folder
rescale-int daemon config set download_folder ~/Downloads/rescale-jobs

# Set poll interval to 10 minutes
rescale-int daemon config set poll_interval_minutes 10

# Leave out jobs whose names start with one of these (no wildcards)
rescale-int daemon config set exclude "test,debug,scratch"

# Enable the daemon
rescale-int daemon config set enabled true
```

##### daemon config init

Create a fresh `daemon.conf` with default values. Not interactive. Refuses to
overwrite an existing file — use `daemon config edit` or `daemon config set` to modify
one in place.

```bash
rescale-int daemon config init
```

Prints the created path and the defaults it wrote (download folder, poll interval, max
concurrent, and whether auto-download is enabled — it is off by default). The GUI
reads `enabled` and presents it as **Enable Auto-Download**; `daemon run` starts
regardless.

##### daemon config validate

Validate that your Rescale workspace is configured for auto-download.

```bash
rescale-int daemon config validate
```

This command checks if the required "Auto Download" custom field exists in your workspace. Where custom fields are turned off for the workspace, it prints `Custom Fields Enabled: false`, `'Auto Download' Field: false` and a warning, but still ends with `✓ Workspace is configured for auto-download (with warnings).` and exits `0`. No job is downloaded until the field exists, so read those two lines, not the exit code alone.

**Example output:**
```
Validating auto-download workspace configuration...

Custom Fields Enabled: true
'Auto Download' Field: true
  - Type: select
  - Section: Context
  - Values: [Enabled Conditional Disabled]
'Auto Download Path' Field: false (optional)

✓ Workspace is properly configured for auto-download.
```

**Setting up your workspace for auto-download:**

1. Go to Rescale Platform → Workspace Settings → Custom Fields
2. Create a new Job custom field:
   - **Name**: `Auto Download` (exact spelling required)
   - **Type**: Select (Option List) — `daemon config validate` reports an error for any other type
   - **Options**: all three of `Enabled`, `Conditional`, `Disabled`. All three are required on the field. `daemon config validate` reports an error for each one missing and exits non-zero, so a field carrying only `Enabled` and `Disabled` does not pass. Extra options are reported as warnings
3. Set the field per job: `Enabled` opts the job into auto-download, `Disabled` (or unset) skips it. A job set to `Conditional` is downloaded only if it also carries the tag named by `auto_download_tag` in `daemon.conf` (default `autodownload`; an empty value also takes the default). Individual jobs need not use `Conditional`, but the option still has to exist on the field.

The three values are matched case-insensitively, but the words themselves are fixed and
cannot be changed in Interlink. A job whose field is unset, or set to anything the daemon
does not recognize, is skipped — including near-misses such as `Enable` and `Disable`.
Neither produces a per-job skip line, but an unrecognized value does log
`Unrecognized Auto Download value` with the value it saw, which is how a typo on
the field shows up at all; an unset field is skipped in silence.

**Why a completed job was not downloaded.** Any one of these accounts for it. The
first three are applied while the job list is being scanned; the next two are the
per-job tag and field checks that follow, so a job dropped during the scan never
reaches them; the sixth is the daemon's own record of failed attempts, and the
seventh another client's claim:

1. It was created longer ago than `lookback_days` plus 30 days. This is a
   creation-date pre-filter meant as an optimization on the listing, but it is
   applied to every job, so a long-running job created before that cutoff is
   dropped even though it completed today. With the default `lookback_days` of 7
   the cutoff is 37 days back.
2. Its name is excluded by `name_prefix`, `name_contains` or `exclude`.
3. It completed longer ago than `lookback_days` (7 by default). This window is
   measured on completion time. A job whose completion time cannot be read is
   *kept* rather than dropped, since it already passed the creation pre-filter. A
   job whose completion-time lookup runs out of scan time is deferred. The daemon
   caches that result for one hour, then retries the lookup when a later poll
   reaches the job.
4. The job already carries the `autodownload:done` tag, or `autoDownloaded:true`,
   which earlier versions applied. This is authoritative
   over the daemon's own record, so removing it on the platform lets the daemon
   consider the job again — provided the job still passes the filters above, and
   bearing in mind that files already on disk and verified are skipped rather
   than fetched again. Any client's tag counts, also that of a colleague's
   auto-download that includes workspace folders.
5. Its `Auto Download` field is `Disabled` or unset, or `Conditional` without the
   tag named by `auto_download_tag`, which is `autodownload` when the key is
   empty or missing.
6. A previous download attempt failed and the job is waiting out its backoff: the
   daemon tries a failed job again after 5, 10, 20 and then 30 minutes. After five
   failed attempts it stops and holds the job until `daemon retry` releases it.
   `daemon list --failed` shows each job's next attempt. A download cut short
   because the daemon was stopping does not count as an attempt. An attempt fails
   when any file the job lists cannot be downloaded, including a file whose name this
   computer cannot use (`1 of 2 files could not be downloaded: …`). When a transfer
   failed, the job's record and the log give the counts and name the first file that
   failed with its reason: `1 failed + 0 cancelled of 3 files; first failure: b.dat: …`.
   Cancelling an auto-download in the app counts as a failed attempt, so it is tried again
   after the same waits. To keep a job from being downloaded, set its `Auto Download` field
   to `Disabled`.
7. Another client is downloading it: the job carries another client's
   `autodownload:started:<client>:<time>` tag that still holds it. The daemon logs
   which tag holds the job and until when, and `daemon status` counts such jobs.

One more suppression sits ahead of all of these and is not a reason to
investigate: a job whose files are already on disk but whose `autodownload:done`
tag has not yet been accepted by the platform is skipped silently until that tag
call succeeds, so the retry pass cannot download it twice.

An optional `Auto Download Path` custom field on the job redirects that job's
output, within limits. A relative value is resolved beneath the configured
download directory; an absolute one is taken as given. Either way the result must
stay inside the download directory once symlinks are resolved — a value that
escapes it is refused with a warning and the job falls back to the ordinary
download directory. The per-job subdirectory (job name, or job ID with
`--use-job-id`) is still appended underneath whichever base was chosen.

#### Auto-Start on Login

On **Windows with the MSI installer**, the installer registers the system tray app (`rescale-int-tray.exe`) under `HKCU\...\Run`, and when you sign in the tray starts auto-download if it is enabled in `daemon.conf`, waiting up to a minute for a download folder on a mapped drive to appear. The daemon runs as you, so it can reach your mapped network drives. You can also start, stop, pause and resume it and trigger a scan from the Setup tab; the tray can start, pause and resume it and trigger a scan.

Pausing takes effect inside a poll as well as between polls. The job being checked or downloaded finishes, a listing of jobs under way runs to its end, and no other job is started. No poll starts while auto-download is paused. The jobs left wait for the first poll after a resume. Restarting auto-download ends a pause; in the app, saving a change to the auto-download settings restarts it when nothing is downloading.

On **Mac and Linux**, configure auto-start using the system's init system. Interlink does not ship a built-in provisioning flow for launchd or systemd-user; the instructions below are for users who want to wire this up themselves:

<details>
<summary><b>macOS (launchd)</b></summary>

Create `~/Library/LaunchAgents/com.rescale.interlink.daemon.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.rescale.interlink.daemon</string>
    <key>ProgramArguments</key>
    <array>
        <string>/usr/local/bin/rescale-int</string>
        <string>daemon</string>
        <string>run</string>
        <string>--download-dir</string>
        <string>/Users/USERNAME/Downloads/rescale-jobs</string>
        <string>--ipc</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <dict>
        <key>SuccessfulExit</key>
        <false/>
    </dict>
    <key>StandardOutPath</key>
    <string>/Users/USERNAME/Library/Logs/rescale-interlink.log</string>
    <key>StandardErrorPath</key>
    <string>/Users/USERNAME/Library/Logs/rescale-interlink.error.log</string>
</dict>
</plist>
```

**Note:** Do NOT use `--background` with launchd. Launchd expects the process to stay in the foreground;
`--background` forks and exits, causing launchd to think the daemon crashed.
With the `KeepAlive` setting above, launchd starts auto-download again after a failure, but
not after you stop it. A file that has `<true/>` there instead starts it again each time,
also after **Stop Auto-Download** or `daemon stop`; change it, then unload and load the file.

**Commands:**
```bash
# Replace USERNAME with your actual username in the plist file

# Install (enable auto-start)
launchctl load ~/Library/LaunchAgents/com.rescale.interlink.daemon.plist

# Uninstall (disable auto-start)
launchctl unload ~/Library/LaunchAgents/com.rescale.interlink.daemon.plist

# Check status
launchctl list | grep rescale
```
</details>

<details>
<summary><b>Linux (systemd)</b></summary>

Create `~/.config/systemd/user/rescale-interlink.service`:

```ini
[Unit]
Description=Rescale Interlink Auto-Download Daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/rescale-int daemon run --download-dir %h/Downloads/rescale-jobs --ipc
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
```

**Note:** Do NOT use `--background` with systemd. Systemd expects `Type=simple` services to stay in the foreground;
`--background` forks and exits, causing systemd to think the daemon crashed.

**Commands:**
```bash
# Install (enable auto-start)
systemctl --user daemon-reload
systemctl --user enable rescale-interlink
systemctl --user start rescale-interlink

# Check status
systemctl --user status rescale-interlink

# View logs
journalctl --user -u rescale-interlink -f

# Disable auto-start
systemctl --user disable rescale-interlink
```
</details>

#### daemon status

Show daemon state and statistics. There are two views, chosen by whether a running
daemon answers over IPC.

```bash
rescale-int daemon status [flags]
```

**Flags:**
- `--state-file string` - Path to daemon state file (default `~/.config/rescale/daemon-state.json` on macOS/Linux, `%LOCALAPPDATA%\Rescale\Interlink\state\daemon-state.json` on Windows)

**Live view** (a daemon is running with `--ipc`):
- Running / paused state, version, uptime
- Active downloads
- Last scan time, with how long ago it was
- **Last error**, with its age and an actionable hint — a scan that failed on an expired
  key, a dead network, or proxy trouble is named here rather than showing only a
  last-scan timestamp that stops advancing. The error is cleared by the next scan that
  completes
- Per-user detail (download folder, jobs downloaded, jobs the last scan left to other
  clients downloading them, workspace folders it skipped, jobs it left out as older
  than the lookback window, and jobs it left unchecked for the next scan when its
  time ran out or auto-download was paused) where the daemon reports it

**State-file view** (no daemon answering):
- Whether a daemon process was found at all, and whether it is likely missing `--ipc`
- Last poll time
- Number of downloaded jobs and failed downloads, and how many jobs the last poll
  left to other clients downloading them, how many workspace folders it skipped, how
  many jobs it left out as older than the lookback window, and how many it left
  unchecked for the next poll
- Recent download history, and failed downloads with their error text, which for a
  failed transfer names the first file and its reason

"Whether a daemon process was found" is decided by the PID file, which every
`daemon run` writes. When a process holds the PID file but does not answer, the command
prints `If PID N is not a rescale-int process, delete <PID file>.`, and on Windows also
the advice in [`daemon stop`](#daemon-stop) about a daemon an earlier version started.

**Example:**
```bash
rescale-int daemon status
```

#### daemon list

List downloaded or failed jobs.

```bash
rescale-int daemon list [flags]
```

**Flags:**
- `--state-file string` - Path to daemon state file (default `~/.config/rescale/daemon-state.json` on macOS/Linux, `%LOCALAPPDATA%\Rescale\Interlink\state\daemon-state.json` on Windows)
- `--failed` - Show failed downloads instead of successful ones, each with its error, which for a failed transfer names the first file and its reason, and its `Next attempt:`
- `--limit int` - Limit number of entries shown (0 = all)

**Examples:**
```bash
# List downloaded jobs
rescale-int daemon list

# List failed downloads
rescale-int daemon list --failed

# Limit to 10 most recent
rescale-int daemon list --limit 10
```

**This is not permanent history.** A running daemon prunes its state on every
save: a record whose download timestamp is older than `lookback_days` plus a
30-day buffer is dropped, because no scan can select that job again. Records
still waiting for their `autodownload:done` tag to be applied are kept
regardless of age. With the default `lookback_days` of 7, `daemon list` therefore
reaches back 37 days, not forever.

**A state file that will not parse is set aside, not reported.** If the JSON is
malformed, `daemon run` renames it to `<state-file>.corrupt.<unix-timestamp>` on a
best-effort basis and carries on with empty state, and `daemon list` and `daemon
status` read it as empty — no error, no warning at the command line. So an
unexplained empty `daemon list` is worth checking against the state directory for a
`.corrupt.*` file.

#### daemon retry

Mark failed jobs for retry on the next poll cycle.

```bash
rescale-int daemon retry [flags]
```

**Flags:**
- `--state-file string` - Path to daemon state file (default `~/.config/rescale/daemon-state.json` on macOS/Linux, `%LOCALAPPDATA%\Rescale\Interlink\state\daemon-state.json` on Windows)
- `--all` - Retry all failed jobs
- `-j, --job-id stringArray` - Job ID to retry (can be specified multiple times)

**Examples:**
```bash
# Retry all failed jobs
rescale-int daemon retry --all

# Retry specific job
rescale-int daemon retry --job-id XxYyZz
```

It prints `Marked for retry: <name> (<id>)` for each job it marked, and
`Not a failed download: <id>` for each ID given that is not a failed download,
then how many jobs it marked; when it marked none, `No failed downloads to retry.`
Without `--all` or `--job-id` it is refused, and writes no error report.

`daemon retry` works whether or not a daemon is running. It rewrites the state
file under the state file's lock, and a running daemon takes the release in the
next time it saves its state.

When no daemon is running, `daemon retry` also takes off the
`autodownload:started:<client>:<time>` tags this client left on the jobs named,
or with `--all` on every job, so other clients may download them; it names each
job whose tag it took off. A running daemon takes its own off at every poll. A job
whose `autodownload:done` tag is still to be applied keeps its started tag.

---

### Service Commands (Windows only)

Auto-download does not run as a Windows service: it runs in your own session, started
by the tray app or the Interlink app (see [Auto-Start on Login](#auto-start-on-login)),
so it can reach your mapped network drives. A service installed by an earlier version
removes itself the next time Windows starts it, and uninstalling Interlink also tries to
remove it. To remove it at once, run this hidden command from an elevated
(Administrator) prompt; it does nothing when there is no service. It is the only
`service` command: `service install`, `start`, `stop`, `status` and
`install-and-start` exit `1` on every system with `Error: service mode was removed:
auto-download now runs from the Interlink app or with 'rescale-int daemon run'; only
'rescale-int service uninstall' remains, which removes a Windows service from an
earlier version`.

```bash
rescale-int service uninstall
```

---

### Hardware Commands

Commands for discovering available hardware types (core types) on the Rescale platform.

#### hardware list
List available hardware types (core types). By default, only active hardware types are shown.

```bash
rescale-int hardware list [flags]
```

**Flags:**
- `-s, --search string` - Search for hardware by code or name
- `-J, --json` - Output as JSON
- `-a, --all` - Include inactive/deprecated hardware types

**Examples:**
```bash
# List active hardware types (default)
rescale-int hardware list

# Include inactive/deprecated hardware types
rescale-int hardware list -a

# Search for specific hardware
rescale-int hardware list -s emerald

# Get JSON output
rescale-int hardware list -J
```

Active hardware is shown by default; use `-a/--all` to include inactive types.

### Software Commands

Commands for discovering available software applications (analyses) on the Rescale platform.

#### software list
List available software applications (analyses)

```bash
rescale-int software list [flags]
```

**Flags:**
- `-s, --search string` - Search for software by code, name, or description
- `-J, --json` - Output as JSON
- `-V, --versions` - Show available versions for each software: the first five, and how many more there are. `--json` lists every version, with or without this flag

**Examples:**
```bash
# List all software
rescale-int software list

# Search for specific software
rescale-int software list --search openfoam

# Get JSON output, every version included
rescale-int software list --json
```

### Automations Commands

Commands for discovering available automations on the Rescale platform. Automations are pre-configured scripts that run before (pre) or after (post) job execution.

#### automations list
List available automations

```bash
rescale-int automations list [flags]
```

**Flags:**
- `-J, --json` - Output as JSON

**Examples:**
```bash
# List all automations (table format)
rescale-int automations list

# Get JSON output
rescale-int automations list --json
```

An error answer from the platform, such as 401 or 403, fails the command with the status
and the platform's text: `failed to list automations: list automations failed: status
403: …`. An answer of 404 means there are none to list: the command prints `No
automations found`, or `[]` with `--json`, and exits `0`.

#### automations get
Get details about a specific automation

```bash
rescale-int automations get --id <automation-id> [flags]
```

**Flags:**
- `--id string` - Automation ID (required)
- `-J, --json` - Output as JSON

**Examples:**
```bash
# Get automation details
rescale-int automations get --id JjKkL

# Get JSON output
rescale-int automations get --id JjKkL --json
```

An ID that is not among your automations fails with `failed to get automation: automation
not found: <id>`, and an error answer from the platform fails as for `automations list`.

### PUR (Parallel Upload and Run) Commands

PUR (Parallel Upload and Run) provides batch job submission with pipeline management.

#### The jobs CSV

`pur make-dirs-csv`, `pur scan-files` and `pur doe` write this CSV, and
`pur plan`, `pur run`, `pur resume` and `pur submit-existing --jobs-csv` read it:
one row per job, with a header row naming the columns. Column names are matched
case-insensitively. A column with any other name is ignored without a message, and if a
name appears twice, the last column counts: a column named `SubmitMode` instead of
`Submit`, for example, leaves every job to be submitted. `pur run` submits an empty
`WalltimeHours` as 1 hour; `pur plan` reports it. A byte order mark at the start of the file, as Excel's "CSV UTF-8"
writes, is ignored. (`pur submit-existing --ids` reads no CSV, and
`pur scan-files` without both `--template` and `--output` only prints a summary.)

The CSV is saved whole or not at all, by these commands and by the app: the rows are
written to `<output>.tmp` beside it, which takes its place once it is complete, so a
save that fails, on a full disk for example, reports its error and leaves an earlier CSV
as it was. You must therefore be able to create files in the folder; where you cannot,
the save fails and says `a save first writes a new file beside <output>, so its folder
must allow new files`. A file already named `<output>.tmp`, such as one left by a save
that was killed, is removed first. A link or a folder of that name is left alone, and
the save fails with `refusing to stage "<output>": "<output>.tmp" is a link or not a
regular file; move it away, then save again`. On macOS and Linux an existing CSV keeps
its permissions. When `<output>` is a link to a CSV, that CSV is replaced and the link
stays; a link to a file that does not exist is itself replaced by the new CSV. A
read-only CSV is not replaced, even with `--overwrite`: the save fails with `failed to
save jobs CSV: failed to write jobs CSV: <path> is read-only; make it writable, then
save again`.

**Required columns** — these headers must be present, though a cell may be empty:

| Column | Meaning |
|---|---|
| `Directory` | Local directory this job's archive is made from. Empty for a job that supplies `LocalInputFiles`, `InputFiles` or `ExtraInputFileIDs` instead. `pur make-dirs-csv` and `pur scan-files` write it as an absolute path, so the CSV works from any folder. If you write an absolute path yourself, give the folder itself, not a symbolic link to it: only the link would be archived, and the job would start without its files |
| `JobName` | Name of the job on Rescale. Keep it unique in the batch: it is the label progress lines and skip messages are reported under, and `pur scan-files` refuses to generate two rows with the same rendered name |
| `AnalysisCode` | Rescale analysis code, e.g. `openfoam` |
| `Command` | Command the job runs. Loading the CSV turns each run of spaces or tabs in it into one space |
| `CoreType` | Rescale core type code, e.g. `emerald` |
| `CoresPerSlot` | Cores per slot (integer) |
| `WalltimeHours` | Walltime in hours |
| `Slots` | Number of slots (integer) |
| `LicenseSettings` | License **environment variables**, as a JSON object — each key/value pair becomes an environment variable on the job. When non-empty it must parse as a non-empty JSON object, checked when the file is loaded. This is not the user-defined license feature payload; that comes from `LicenseFeatureName`/`LicensesPerJob` below |

**Optional columns:**

| Column | Meaning |
|---|---|
| `AnalysisVersion` | Analysis version. Version names are resolved to version codes at submit time |
| `ExtraInputFileIDs` | IDs of files already on Rescale, **comma**-separated. Required by `pur submit-existing --jobs-csv`. These are always requested with decompression on the cluster |
| `InputFiles` | File IDs, `;`-separated. Read **only** for a job that builds no archive of its own — one with neither `Directory` nor `LocalInputFiles`. Where an archive is built, the job's primary input is that archive's file ID and this column is ignored |
| `LocalInputFiles` | Local paths that together form this job's archive, `;`-separated (written by `pur scan-files`, as absolute paths) |
| `TarSubpath` | Subdirectory inside `Directory` to archive instead of the whole directory |
| `Tags` | Job tags, **comma**-separated |
| `Automations` | Automation IDs, `;`-separated |
| `ProjectID`, `OrgCode` | Project and organization the job is charged to |
| `OnDemandLicenseSeller` | On-demand license seller |
| `LicenseFeatureName`, `LicensesPerJob` | User-defined license feature and how many seats the job takes. `LicensesPerJob` is an integer and fails the load as `row N: invalid LicensesPerJob: <value>` if it is not one. The two columns go together: a name with no positive count, or a non-zero count with no name, is refused with a message naming which half is missing. `pur run`, `pur resume` and `pur submit-existing` refuse such a row as the CSV loads, including `--dry-run` for `pur run` and `pur resume`, before anything is archived, uploaded or created: `job N (<name>): license feature "<feature>" needs a licenses-per-job count greater than zero`, or `job N (<name>): licenses per job is set to <n> but no license feature name was given`. A run the app starts from the PUR tab, also right after **Load Jobs File**, or from Single Job refuses such a job with the same text before anything is archived or uploaded. Together they produce a single `featureSets` entry, `USER_SPECIFIED_0`, in the job request |
| `CIDRRule`, `PublicKey`, `SSHPort` | Inbound SSH access. `CIDRRule` and `PublicKey` are passed through verbatim; `SSHPort` must parse as an integer, and a row that fails fails the load with `row N: invalid SSHPort: <value>`. A `PublicKey` must be of a type the platform accepts (`ecdsa-sha2-nistp256`, `ecdsa-sha2-nistp384`, `ecdsa-sha2-nistp521`, `ssh-dss` or `ssh-rsa`) with the key after its type; `pur run`, `pur resume` and `pur submit-existing` refuse any other as the CSV loads, and a run the app starts refuses it, as for the license pair: `job N (<name>): public key type "<type>" is not one the platform accepts; use one of …` |
| `NoDecompress`, `IsLowPriority` | Booleans; `true`, `yes` or `1` mean true, anything else false |
| `Submit` | Whether the created job is also submitted. `yes`, `true`, `submit` or `create_and_submit` submit it; `no`, `false`, `create_only` or `draft` create it and stop. Empty or absent means submit. Matching ignores case and surrounding spaces. Anything else is rejected — see below |

An unrecognized `Submit` value stops the command before any work is done.
`pur run`, `pur resume` and `pur submit-existing` refuse it, naming the row and
the value:

```
Error: job 1 (run_1): Invalid submit mode: unrecognized submitMode: "maybe"
```

`pur plan` reports the same problem in its per-job form —
`- Invalid submit mode: unrecognized submitMode: "maybe"` under that job's line,
then `validation failed: one or more jobs have errors`.

For `pur run` and `pur resume` the check runs while the inputs are being loaded,
ahead of the `--dry-run` branch and ahead of the pipeline, so nothing is archived,
uploaded or created; `pur submit-existing` checks straight after its CSV load,
before its `ExtraInputFileIDs` preflight and before it builds an API client.

The three list columns — `LocalInputFiles`, `InputFiles` and `Automations` — use
`;` as their separator, because a path may legitimately contain a comma. `Tags`
and `ExtraInputFileIDs` are comma-separated. Every other column, `Directory` and
`TarSubpath` included, is a single scalar value and is not split at all, so a
path in one of those may hold either character. Ordinary CSV quoting is what lets
a cell hold its own comma, and any cell holding a comma needs it — including a
whole `;`-separated list, and a scalar column such as `Command` or
`LicenseSettings`.

Quoting does **not** buy you a literal `;` inside a member of a `;`-separated
list. Quotes protect the CSV field; the loader then splits that field on `;`
regardless, so `"a;b.inp"` comes back as two entries. There is no escape for it —
rename the file or leave it out of the job. Interlink refuses to write such a
value at all: `pur scan-files` and the other CSV writers stop before creating the
file, naming the job, the column and the value.

The two license columns are unrelated and are written differently. `LicenseSettings`
is a JSON object, so its commas and quotes need CSV quoting (doubling the inner
quotes); `LicenseFeatureName` is a bare string and `LicensesPerJob` a bare
integer:

```csv
Directory,JobName,AnalysisCode,Command,CoreType,CoresPerSlot,WalltimeHours,Slots,LicenseSettings,LicenseFeatureName,LicensesPerJob
Run_001,run_001,openfoam,./solve.sh,emerald,4,2,1,"{""ANSYSLMD_LICENSE_FILE"":""1055@lic.example.com"",""LM_PROJECT"":""alpha""}",ansys_hpc,8
```

Here the JSON becomes two environment variables on the job, while
`ansys_hpc`/`8` becomes the job's user-defined license feature.

A CSV written by Interlink carries every column above; one you write by hand needs
only the required headers. The optional columns may be missing, so a CSV an earlier
version wrote still loads.

A message about loading the CSV that says `row N` counts the header line as row 1. `job
N`, and the row the state-file check below names, count jobs from 1.

**Row order is part of the state.** Resume state is keyed by the row's 1-based
position in the CSV. Before any work starts, `pur run`, `pur resume` (`--dry-run`
included) and `pur submit-existing` compare the job name the state file holds for each
row with the CSV's. Where they differ the command stops, with nothing archived,
uploaded, created or saved:

```
state file state.csv does not match the jobs CSV: row 2 is "run_2" in the state file and "run_7" in the CSV (3 of 5 rows differ). If the CSV is another batch, start it with pur run or pur submit-existing and --state <a new file>. If it is this batch's CSV with rows renamed, moved, added or removed, put the rows back as they were and run again: a new state file would create the jobs this one records a second time
```

Only the names are compared, and only where both are set, so rows with the same name
are not told apart. Add new work at the end of the file, and keep the rows a state file
was written against exactly where they were. Give each batch a state file of its own,
and run one command on it at a time.

Where the state file records jobs as done, `pur run`, `pur resume` and `pur submit-existing`
say so on standard error before they start:

```
1 of 1 job(s) are recorded as done in state.csv and will not be created again. If this is a new batch, give it a --state file of its own.
```

A file that is not a state file is refused and left as it is, with exit code `1` and no error
report. That covers the jobs CSV given for `--state` by mistake, and a state file that a
spreadsheet program saved with semicolons:

```
jobs.csv does not start with a state file's header (Index,JobName,Directory,...) and was left as it is: give the state a file of its own or, if another program changed this one, restore it or save it with commas
```

An empty file is taken as a new state file.

#### pur make-dirs-csv
Generate jobs CSV from directory pattern

```bash
rescale-int pur make-dirs-csv --template TEMPLATE --output OUTPUT --pattern PATTERN [--overwrite]
```

**Flags:**
- `-t, --template string` - Template CSV file (required)
- `-o, --output string` - Output jobs CSV file (required unless `--command-pattern-test`)
- `-p, --pattern string` - Directory pattern, e.g., 'Run_*' (required)
- `--overwrite` - Overwrite existing output file
- `--iterate-command-patterns` - Vary command across runs by iterating numeric patterns: each numbered name it detects, such as `run_1.sh` or `mesh_5.dat`, gets the run's number, so `solve run_1.sh` becomes `solve run_7.sh` for `Run_7`. `--command-pattern-test` shows which names it detects
- `--command-pattern-test` - Preview pattern detection without generating CSV
- `--cwd string` - Directory to look for run directories in (default: the folder part of `--pattern`, or the current directory)
- `--run-subpath string` - Subdirectory path to navigate before finding runs. Without `--part-dirs`, a missing subpath fails the command; with it, a project that lacks the subpath is skipped
- `--validation-pattern string` - File pattern to validate directories: a run directory holding no matching file is skipped
- `--start-index int` - Starting index for job numbering (default: 1), for run directories whose name holds no number. `Run_7` is numbered 7 whatever this flag says. The number is the first one in the folder's name, so `v2_case_1` and `v2_case_2` are both numbered 2: both jobs get the same name and, with `--iterate-command-patterns`, the same command. Check the `JobName` and `Command` columns before you run the batch. The app's folder scan numbers folders the same way
- `--part-dirs strings` - Project directories for multi-part mode. This takes **one** argument: give the directories comma-separated, or repeat the flag. A directory after a space is not part of the flag, and the command stops with `unexpected argument "<dir>": the command reads only flags; to give several directories, use --part-dirs a,b or repeat --part-dirs, and quote a pattern (--pattern "Run_*")`

Every `Directory` it writes is absolute, and a run folder that is a symbolic link is
written as the folder it points to; job names still come from the name it was found
under. Each skipped directory or project gets a log line naming it and the reason
(`Skipped directory: no file matches the validation pattern "*.avg.fnc"`, or
`Skipped directory: run subpath "Simcodes" not found in it`), and the final line counts
them: `Generated 3 jobs in jobs.csv (2 skipped, listed above)`.

**Example:**
```bash
rescale-int pur make-dirs-csv \
  --template template.csv \
  --output jobs.csv \
  --pattern "Run_*"

# Preview how command patterns would vary:
rescale-int pur make-dirs-csv \
  --template template.csv \
  --pattern "Run_*" \
  --command-pattern-test

# Generate with pattern iteration:
rescale-int pur make-dirs-csv \
  --template template.csv \
  --output jobs.csv \
  --pattern "Run_*" \
  --iterate-command-patterns

# Multi-part mode: scan multiple project directories.
# --part-dirs takes one comma-separated value (or repeat the flag); the
# directories must not be space-separated.
rescale-int pur make-dirs-csv \
  --template template.csv \
  --output jobs.csv \
  --pattern "Run_*" \
  --part-dirs /data/DOE_1,/data/DOE_2,/data/DOE_3 \
  --validation-pattern "*.avg.fnc"
```

#### pur scan-files
Scan a directory tree for primary input files, optionally attaching secondary files to each, and emit either a printed summary or a generated jobs CSV. Useful for setting up a PUR pipeline when each job is keyed off a single solver input file with an associated mesh, config, etc.

```bash
rescale-int pur scan-files --primary <pattern> [flags]
```

**Flags:**
- `-r, --root string` - Root directory to scan (default: current directory)
- `--primary string` - Primary file pattern, e.g., `*.inp`, or `**/*.inp` to search subfolders too (required)
- `--recursive` - Search subfolders too, as `**/` in front of `--primary` does; a pattern holding `**` is unchanged
- `--secondary stringArray` - Secondary file pattern; repeat for multiple. Each entry may end with `:required` (default) or `:optional`. Wildcard `*` is replaced with the primary file's name without its extension. Unlike `--part-dirs`, this is a repeat-only flag: a comma inside one value is part of the pattern, not a separator
- `-t, --template string` - Template CSV used as the row prototype when generating jobs CSV
- `-o, --output string` - Output jobs CSV path. A CSV is written only when both `--template` and `--output` are given; `--output` on its own prints the summary and writes nothing
- `--overwrite` - Overwrite an existing output file
- `--json` - Emit the scan result as JSON instead of a printed summary. Standard output carries only the JSON; if the scan fails, it is empty and the command exits `1`. This returns before any CSV is generated, so `--json` together with `--template` and `--output` writes no CSV. The object holds `Jobs`, `TotalCount` (primary files found), `MatchCount` (jobs), `SkippedFiles` (with their reasons), `Warnings` and `Error` (empty); each entry of `Jobs` holds `PrimaryFile`, `PrimaryRel` (its path below the root), `PrimaryDir`, `PrimaryBase`, `InputFiles` and `Warnings`. `Jobs` with nothing in it, as when every matched file was skipped, is `[]`; any other list with nothing in it is `null`

**How `--primary` matches.** The pattern is a path relative to `--root`, matched
with ordinary shell globbing: `*` does not cross a `/`.
So `--primary "*.inp"` finds only the `.inp` files sitting directly in the root,
and `--primary "inputs/*.inp"` finds those one level down in `inputs/`. A `**`
matches any number of folders, so `--primary "**/vasprun.xml"` finds every
`vasprun.xml` under the root at any depth; that search matches files only, skips
hidden folders and does not follow links to folders. `--recursive` (**Recursive scan**
in the PUR tab's file scan) searches a pattern without `**` the same way, as
`**/<pattern>`, so `--primary "*.xml" --recursive` finds every `.xml` file under the
root. Because it searches as `**/` does, it never goes through a hidden or linked
folder, even one the pattern names: `--primary ".hidden/*.xml"` finds the files in
`.hidden`, and with `--recursive` finds none, failing with `no files found matching
pattern: **/.hidden/*.xml; a recursive scan does not go into hidden or linked folders`.
Leave `--recursive` off for such a pattern, or make the hidden folder the `--root`. An
absolute pattern, or one that climbs out of the root with `..`, is rejected. A match that is
not a regular file — a directory named `model.inp`, say — is skipped and reported
rather than failing the job later at tar time.

**Command tokens:**
The template's command and job name are rendered per file, so each job runs
against its own input rather than every job repeating one fixed command. For a
primary file of `inputs/case1.inp`:

| Token | Value |
| --- | --- |
| `{{file}}` | `case1.inp` |
| `{{base}}` | `case1` |
| `{{ext}}` | `inp` (no leading dot) |
| `{{dir}}` | `inputs` — the containing folder, which is what tells apart a `case1/model.inp`, `case2/model.inp` layout |
| `{{index}}` | `1` (1-based) |

```
template:  abaqus job={{base}} input={{file}} cpus=8
case1.inp: abaqus job=case1 input=case1.inp cpus=8
case2.inp: abaqus job=case2 input=case2.inp cpus=8
```

No token resolves to a path on the submitting machine. Every job's archive holds
exactly its own files — the primary plus its resolved secondaries — flattened
into the working directory, so `{{file}}` is the bare name the job will find
there. A secondary pattern may therefore point outside the primary file's folder
(`--secondary "../meshes/*.cfg"`) and still be uploaded; `{{dir}}` names the
folder the primary was scanned from, which is a label for telling jobs apart
rather than a folder the job has. Data genuinely shared by every job belongs in
`--common-input-files`, which uploads once and attaches to all of them.

An unknown token is an error rather than a warning, since substitution leaves
what it cannot resolve in place: a typo like `{{bse}}` would otherwise submit
every job with a literal `{{bse}}` on its command line. A command with no tokens
is accepted with a warning — every job then runs the same command, which is
occasionally intended. A value that would restructure the command (a space, or a
shell metacharacter such as `$`, `*` or `(`) skips that file and reports why; the rest
of the batch is unaffected. The check covers only the tokens the command and job-name
templates actually use, so a space in a folder name matters when `{{dir}}` is
being substituted and not otherwise.

A job name containing tokens is rendered the same way, and an unknown token there
is an error too. Two files that render to one job name are an error as well,
naming both files and suggesting `{{index}}` or `{{dir}}` (`{{index}}` alone when the
job name already uses `{{dir}}`): progress and skip
messages are reported by job name, so a duplicate would make two jobs
indistinguishable in the output. A job name with no tokens keeps the `Name_1`,
`Name_2` numbering. A generation in which every matched file was skipped fails
rather than writing a header-only CSV, so an existing output file survives even
under `--overwrite`.

Rendered output is bounded, as it is for `pur doe`: a command that renders longer
than 32KiB, or a job name longer than 128 bytes, is rejected rather than
submitted.

Generated jobs carry their file list in the `LocalInputFiles` column of the jobs
CSV, semicolon-separated and as absolute paths, so `scan-files` → `jobs.csv` →
`pur run` round-trips from any folder.
The column is optional on load, so older CSVs still work.

**Examples:**
```bash
# Print a summary of matched primary/secondary files
rescale-int pur scan-files --root /data --primary "*.inp" --secondary "*.mesh"

# Optional secondary from a sibling directory
rescale-int pur scan-files --root /data --primary "inputs/*.inp" \
  --secondary "*.mesh:required" --secondary "../common.cfg:optional"

# Generate jobs.csv from a template, one rendered command per file
# (template.csv's Command column: abaqus job={{base}} input={{file}} cpus=8)
rescale-int pur scan-files --root /data --primary "*.inp" \
  --secondary "*.mesh:required" \
  --template template.csv --output jobs.csv
```

#### pur doe
Expand one base job into a design of experiments (parameter sweep)

```bash
rescale-int pur doe --template TEMPLATE --param SPEC... [--output OUTPUT | --preview]
```

The base job's command must contain a `{{name}}` token for each swept parameter.
Each case renders its own values into that command, so every case's configuration
is visible in the command line on its Rescale job page:

```
template:  starccm+ -param alpha {{alpha}} -param beta {{beta}} -load input.sim
case 1:    starccm+ -param alpha 10 -param beta 15 -load input.sim
```

Parameters and command tokens are checked against each other in both directions:
a swept parameter with no matching token, or a token with no matching parameter,
is an error rather than a silently wrong job. The two built-in tokens are the
exception in one direction: `{{__base}}` and `{{__index}}` may appear in the
command without being declared as parameters, because the generator supplies
them. An unknown `{{token}}` in the job-name or tag template is an error too, and
a token that survives substitution in any of the three is fatal rather than
shipped as literal text.

**Flags:**
- `-t, --template string` - Template jobs CSV whose first row is the base job (required)
- `-o, --output string` - Output jobs CSV file (required unless `--preview`)
- `--overwrite` - Overwrite existing output file
- `-m, --method string` - Sampling method (default `full-factorial`)
- `--param stringArray` - Swept parameter, e.g. `"alpha=10:20:5"` or `"model=a,b,c"` (repeatable)
- `--param-format stringArray` - Numeric rendering format, e.g. `"alpha=%.3f"` (repeatable; values render with `%g` when unset)
- `--samples int` - Design points for `latin-hypercube`, `sobol` and `monte-carlo`. Those three require it: the registered default of `0` fails their validation with `method "<name>" needs Samples >= 1, got 0`, so a sampled design has to name a count. The grid designs ignore it
- `--seed uint` - Seed for the randomized samplers (`latin-hypercube` and `monte-carlo`); `sobol` is deterministic and ignores it
- `--center-points int` - Center point repeats for `central-composite` and `box-behnken` (default 1)
- `--max-cases int` - Maximum cases; 0 uses the default of 1000. A negative value is an error
- `--job-name-template string` - Case name template (default `"{{__base}}_{{__index}}"`)
- `--tag-template stringArray` - Per-case Rescale job tag, e.g. `"alpha={{alpha}}"` (repeatable)
- `--base-file-ids string` - Comma-separated IDs of already-uploaded input files shared by every case
- `--cases-csv string` - CSV of explicit cases, one column per parameter (selects `--method explicit`; any other `--method` beside it is refused)
- `--preview` - Show the generated cases without writing a CSV
- `--preview-limit int` - How many cases to list; 0 lists all of them (default 20)

Three of those defaults are stated above as the value you get, which is not the
value the flag is registered with. `--center-points`, `--max-cases` and
`--job-name-template` are all registered as their zero values — `0`, `0` and `""`
— and the generator substitutes `1`, `1000` and `{{__base}}_{{__index}}` when it
sees them. It matters in one direction only: passing `--center-points 0` or
`--max-cases 0` explicitly is the same as leaving them out, so neither can be used
to ask for no center points or no ceiling. `--samples` and `--seed` are registered
at `0` and mean it: zero samples fails the sampled methods, and seed `0` is a
seed like any other.

**Parameter syntax:**

| Spec | Meaning |
|------|---------|
| `alpha=10:20:5` | Numeric range, 5 levels from 10 to 20 |
| `alpha=10:20` | Numeric range, the two endpoints |
| `model=kepsilon,komega,les` | Categorical, one case per value |

Level counts apply to the designs that sample on a grid (`full-factorial` and
`ofat`); the continuous samplers draw from the range directly and ignore them.
A `--param-format` may name only a parameter that is actually being swept, and
its width and precision are each capped at 32.

**Methods:**

| Method | Design |
|--------|--------|
| `full-factorial` | Every combination of every level |
| `ofat` | One factor at a time from a baseline |
| `latin-hypercube` | `--samples` points, every parameter evenly covered |
| `sobol` | `--samples` low-discrepancy points (up to 6 parameters) |
| `monte-carlo` | `--samples` uniform random points |
| `central-composite` | Corners, axial points and center, for a quadratic fit |
| `box-behnken` | Quadratic design avoiding the corners (3+ parameters) |
| `explicit` | Cases read from `--cases-csv` |

`central-composite` and `box-behnken` fit a quadratic response surface, so they
take numeric parameters only; a categorical parameter is rejected rather than
mapped onto coded coordinates.

**Reproducibility:** `latin-hypercube` and `monte-carlo` draw from a seeded
generator, so re-running with the same `--seed` on the same build reproduces the
same sweep. `sobol` is a deterministic low-discrepancy sequence and is unaffected
by `--seed` — the same `--samples` always yields the same points. The exact
values a seed produces are a property of the build's Go runtime, not a
cross-version guarantee; pin the generated CSV if you need the sweep itself to
be an artifact.

**Name and tag templates** may use any parameter token plus `{{__base}}` (the
template's job name with any trailing `_<n>` removed, so sweeping a job called
`sim_1` yields `sim_1`, `sim_2`, …) and `{{__index}}` (the 1-based case number).
Both built-in names are reserved and cannot be used as parameter names. Rendered
tags are applied to that case's Rescale job, one API call per tag per job — a
sweep whose tagging would add more than about 500 calls says so as a warning.

**Limits.** A sweep is capped at `--max-cases` (default 1000) and, whatever that
is raised to, at an absolute ceiling of 100,000 cases; at most 128 parameters may
be swept. A rendered command is bounded at 32 KiB, a job name at 128 bytes and a
tag at 64 bytes. Each parameter value must be a single command-line argument: a
value carrying whitespace, a quote or a shell metacharacter is rejected rather
than rendered, and a categorical or explicit value additionally may not contain
glob characters, which numeric output never produces. Negative numbers are fine.
Every one of these is reported before anything is generated or written.

**Shared input files:** every case in a sweep uses the same input deck, and a
sweep never zips a working directory — generated cases carry no directory of
their own. There are two ways to supply the deck, and the deck transfers once for
the whole sweep either way:

- Pass `--base-file-ids` with the IDs of an already-uploaded deck. Each case
  references those files directly, and the generated CSV is run with
  `pur submit-existing`. These IDs replace any in the template's
  `ExtraInputFileIDs` and `InputFiles` columns, so list every file the cases need.
- Leave it unset and supply the deck once at run time with
  `pur run --common-input-files`, which uploads it once and attaches it to every
  job. A job not yet created that reaches `pur run` or `pur resume` with no directory,
  no file IDs and no common input files is rejected rather than created with no inputs
  at all.

Either way, `pur doe` prints the command that runs the sweep, with a state file named
after its CSV: `--output sweep.csv` gives `--state sweep.state`. When that file is
already there, it adds:

```
Note: sweep.state already exists. A run with it skips every case it records as done, also where a sweep with other values and the same case names wrote it. Give another --state unless you mean to continue that run.
```

A sweep generated again under the same name has the same case names, so a run with the
earlier sweep's state file is not refused, and skips the cases that file records as done.
A file that is not a state file is refused.

**Examples:**
```bash
# 3x3 full factorial written to a jobs CSV
rescale-int pur doe --template base.csv --output sweep.csv \
  --param "alpha=10:20:3" --param "beta=15:25:3"

# Preview a 20-point Latin hypercube without writing anything
rescale-int pur doe --template base.csv --preview \
  --method latin-hypercube --samples 20 --seed 7 \
  --param "alpha=10:20" --param "beta=15:25"

# Share one uploaded deck across the sweep and tag each job
rescale-int pur doe --template base.csv --output sweep.csv \
  --base-file-ids abcde,fghij --tag-template "alpha={{alpha}}" \
  --param "alpha=10:20:5"
rescale-int pur submit-existing --jobs-csv sweep.csv --state sweep.state

# Cases from a hand-written CSV
rescale-int pur doe --template base.csv --output sweep.csv --cases-csv cases.csv
```

The `--cases-csv` file is read as ordinary CSV: its header names the parameters,
values may be quoted to carry embedded commas, and a row whose field count does
not match the header is an error naming the line rather than a silently dropped
case. The file is bounded at 4 MiB. A byte order mark at its start is ignored.

#### pur plan
Validate job pipeline without executing

```bash
rescale-int pur plan --jobs-csv FILE [--validate-coretype]
```

**Flags:**
- `-j, --jobs-csv string` - Jobs CSV file (required)
- `--validate-coretype` - Check that each row's core type is one of the platform's active core types

`pur plan` checks each row against the jobs-CSV rules — required fields, value
ranges, the `Submit` values, the license-feature pairing, the SSH public key's
type. A `Directory`
that does not exist is a warning, not a failure, and so is an empty one, as every case
of a sweep has. It does not build the job
requests, resolve `--common-input-files`, resolve a `--folder` target or look at
the contents of any run directory, so a plan that passes is not a promise that
every job will create.

With `--validate-coretype` it first checks each row's core type against the platform's
active ones. The first row whose core type is not among them ends the command, with no
error report: `job run_1 (index 1): core type "<code>" is not one of the platform's active
core types, so a job on it would be refused; did you mean: … ('rescale-int hardware list'
shows them all)`.

`pur plan`, `pur run --dry-run` and `pur resume --dry-run` all load the
configuration before they read the jobs CSV, so an API key must be resolvable even when
the command reaches no network. Without one they stop with
`failed to load config: API key is required`.

**Example:**
```bash
rescale-int pur plan --jobs-csv jobs.csv --validate-coretype
```

#### pur run
Execute complete job pipeline

```bash
rescale-int pur run --jobs-csv FILE [--state FILE] [--multipart]
```

**Pipeline stages:** each job moves through three stages, and the stages run
concurrently across the batch — a job can be uploading while another is still
being archived.

1. Create tar archives from run directories
2. Upload files to Rescale
3. Create and submit jobs on Rescale

State is not a fourth stage at the end: the run checkpoints throughout, including
immediately before each irreversible job creation, so a run given `--state` and
then interrupted leaves a state file describing exactly where it stopped.

**Name a state file unless you are certain you will not want one.** `--state` is
optional and a run without it works: the run keeps its state in memory, so every
checkpoint succeeds and the batch completes normally. What it does not do is
leave anything behind. Nothing on disk records which jobs were created, `pur
resume` has nothing to read, and a run that dies mid-flight leaves no way to tell
which jobs the platform already accepted. `pur run` says so once, on stderr,
before the pipeline starts:

```
No --state file given: this run cannot be resumed and its progress is not recorded.
```

The line is not printed for `--dry-run`, which starts no pipeline, and not
printed when `--state` is given.

**Flags:**
- `-j, --jobs-csv string` - Jobs CSV file (required)
- `-s, --state string` - State file, one per batch: a state file whose job names differ from the CSV's is refused (see [The jobs CSV](#the-jobs-csv)). Optional; without it the run's state lives in memory for the life of the process (see above)
- `--multipart` - Archive a run directory by its absolute path (`tar -P`) instead of relative to its parent, so runs of the same name coming from different project trees stay distinct inside their archives. It applies to directory archives only, and only when `--flatten-tar` is off — flattening wins, and a row with `LocalInputFiles` is archived under bare filenames whatever this flag says. This is about tar layout only and has nothing to do with multi-part uploads to storage, which happen anyway
- `--common-input-files string` - Comma-separated local files, folders and/or `id:<fileId>` references to share across all jobs. A folder adds every file under it, leaving out hidden files and folders and the resume and lock files Interlink keeps beside a file it uploads (`<file>.upload.resume`, `<file>.upload.lock`); a hidden file listed by name is included. Here, hidden means a file or folder whose name starts with `.`; Windows hidden attributes do not affect this check. Each file is uploaded once, under its own name, and attached to every job. Because the separator is a comma, a path containing one cannot be expressed here. The entries are checked before anything else, `--dry-run` included (see **Common input files are checked first** below)
- `--decompress-common` - Decompress common input files on cluster (default: false). This governs the common files only; a job's own inputs follow its `NoDecompress` column, and `ExtraInputFileIDs` are always decompressed. A common file ID that is *already* among a job's own inputs is not attached twice, and the setting that stands is the one the earlier entry carried — so for such a job this flag has no effect
- `--folder string` - Remote folder path for this batch's uploads, created if missing (e.g. `"sweeps/alpha-beta"`). It is created before the state file is checked, so it is there even when that check refuses the run
- `--folder-parent string` - Folder ID that `--folder` is resolved beneath (default: My Library). Given on its own, it is the upload target
- `--file-tags string` - Comma-separated tags applied to every file this batch uploads
- `--include-pattern stringArray` - Only tar files matching glob (repeatable; a comma in a value is part of the pattern, not a separator)
- `--exclude-pattern stringArray` - Exclude files matching glob from tar (repeatable; a comma in a value is part of the pattern, not a separator)
- `--flatten-tar` - Remove subdirectory structure in tarball
- `--tar-compression string` - Tar compression: "none" or "gzip"
- `--tar-workers int` - Parallel tar workers (default from config). A value of zero or less is ignored and the configured count stands; see [Advanced Configuration Options](#advanced-configuration-options)
- `--upload-workers int` - Parallel upload workers (default from config), same rule
- `--job-workers int` - Parallel job creation workers (default from config), same rule
- `--rm-tar-on-success` - Delete local tar after successful upload
- `--recreate-indeterminate` - Create again every job in the batch whose creation a previous run could not confirm. Use it only after checking the platform for each of them: the flag is batch-wide, and any job that already exists is created a second time
- `--dry-run` - List the jobs that would run and stop. It loads the configuration and the jobs CSV and prints one line per job — index, name, run directory, core type, walltime and a truncated command — without creating or submitting anything. Its own help calls this "validate and show plan"; what it validates is what loading the inputs enforces anyway — the common input files, the CSV's own rules, the worker counts, the `Submit` values and the license pairs. It does not run `pur plan`'s remaining per-row checks, so use [`pur plan`](#pur-plan) for those

**What gets archived.** A row with `LocalInputFiles` archives exactly the files
that column names, under their bare filenames, and `Directory` is not walked for
it. `TarSubpath` and the include/exclude and flatten settings narrow a directory
walk, so they have nothing to act on for such a row and are ignored. Only the
include/exclude and flatten case is announced — once per run, at `--verbose`,
`Include/exclude/flatten settings do not apply to jobs with an explicit file
list; archiving exactly the listed files`. A `TarSubpath` on such a row is dropped
silently. Two rules apply to an explicit list and to nothing else: every entry
must be a regular file (a directory, a device or a socket fails the row), and no
two entries may share a filename, since they would collide in the flat archive.

A row with `Directory` and no `LocalInputFiles` is archived by walking that
directory. Rows may share a folder, for example to run it with different commands: each
builds and uploads an archive of its own. Two things about that walk are easy to get
wrong:

- **`--include-pattern` and `--exclude-pattern` match the file's *basename*, not
  its path inside the directory.** `--exclude-pattern "*.log"` works;
  `--exclude-pattern "logs/*"` matches nothing, because no basename contains a
  slash. `config.csv` refuses to load with both `include_pattern` and
  `exclude_pattern` set, but the flags are not re-checked against each other, so
  passing both on the command line is accepted and the includes win. A pattern
  the matcher cannot parse (an unclosed `[`, say) is not a validation error
  either — it simply never matches, which for `--include-pattern` means an
  archive with none of the files in it.
- **`--flatten-tar` drops the directory structure and therefore rejects duplicate
  basenames**, failing the row with `duplicate filename '<name>' found in '<a>'
  and '<b>'`. It also skips directory entries entirely.

The plain walk is also the one case with an external dependency: an unfiltered,
unflattened directory archive is built by running the system's `tar`, so `tar`
has to be on `PATH`. Everything else — an explicit file list, or a directory with
include/exclude patterns or `--flatten-tar` — is archived in-process and needs
nothing installed.

**Walltime is rounded up.** `WalltimeHours` is submitted as a whole number of
hours: a fractional value rounds up and anything at or below 1 becomes 1, so
`0.25` and `1.5` are submitted as 1 and 2.

A CSV that Interlink writes formats the column to **one decimal place**, and that
is a rounding of its own — enough to change what a later run submits. `1.01`
submits as 2 hours; written back out it becomes `1.0`, which submits as 1. Keep
the hand-written CSV as the source of truth when the fractions are finer than a
tenth, rather than a copy some command has rewritten.

**Common input files are checked first.** Before the run starts, before they read the
jobs CSV, reach the platform or create the upload folder, `pur run` and `pur resume`
check every `--common-input-files` entry for its file information and file type, and
expand each folder. The run is refused, naming the entry, for a path whose file
information cannot be read, a special file, a folder that is, or holds, one Interlink
cannot read, a folder that holds no files once hidden ones are left out, an `id:` with no
file ID, and two local files that would be uploaded under one name:

```
Error: common input files /data/m1/model.inp and /data/m2/model.inp would both be uploaded as "model.inp"
```

The other refusals read `common input file <path> cannot be read: <reason>`,
`common input file <path> is not a regular file`, `common input folder <path>: cannot
read <folder> (<reason>), so a job would run without the files in there: make each folder
readable, or give the other files and folders one by one`, `common input folder <path>
holds no files (hidden ones are left out)` and `common input file id: names no file ID`.
Up to ten folders that cannot be read are named. A hidden folder is left out unread, and
one the system keeps for itself on a volume, such as `lost+found`, is passed over when it
cannot be read. A folder given as a link is followed. Inside a folder, a link to a file is
uploaded like a file, and a link to a folder is refused as `common input file <path> is a
directory, not a file`. The same checks run when the PUR tab starts a run. File contents
are read during upload, so an unreadable regular file can pass this check.

**Common input files transfer once per invocation, not once per batch.** Local
files given to `--common-input-files`, those a folder adds included, are uploaded
before any row is processed, and their file IDs are not recorded in the state file;
the run prints the IDs of all its common input files at its end, `Common input file
IDs: <id>, …`.
A resumed run therefore uploads them again, even when every job it would attach them
to is already done, unless you give it those IDs instead: `--common-input-files
"id:<id>,id:<id>"`. Entries given as `id:<fileId>` are referenced as they are: not
uploaded, not moved into `--folder`, and not tagged by `--file-tags`.

**Where the archives go.** A batch writes its tar archives to
`<common parent>/.rescale-int-<hash>/`, where the common parent is the directory
containing the run directories of the jobs that have something to archive. For
jobs from `pur scan-files` whose files sit directly in the scanned folder, that is the
folder above the scanned one, so that folder must allow new folders. A
batch with nothing to archive (`submit-existing`, or rows without a directory)
creates no such directory. When those jobs share nothing below a drive or volume
root, the directory goes under your cache folder instead, as
`rescale/staging/.rescale-int-<hash>` (`~/Library/Caches` on macOS, `~/.cache` on
Linux, `%LOCALAPPDATA%` on Windows). With `--state` the hash comes from the
absolute state-file path, so a resumed batch gets the directory it had before —
and two batches given the same state-file path share one. With no `--state` the
hash comes from the process id, the current time and a per-process count instead,
so each such run gets a directory of its own and reuses nothing — including two
stateless runs over the same job list.
`--rm-tar-on-success` deletes only an archive that sits directly inside such a
directory, resolved through symlinks and carrying the name Interlink gave it, and
the directory itself is removed when the run leaves it empty.

**Metadata failures do not fail a job.** A file tag, a job tag or a project
assignment that the platform refuses is logged as a warning while the job goes on
being created and submitted, so check the job page if those matter. The one
failure worth acting on is a job that was submitted but whose state could not be
written: the run warns that a resume could submit it again, and that job should be
reconciled against the platform before resuming.

**Run PUR with `--verbose` when you need these warnings.** The pipeline's own
per-job messages — the metadata warnings above, the skip notice below, the
storage retry notices — all go through the standard logger, which is discarded at
default verbosity. What a default run shows is the progress display, a line
`✓ <job name>: created job <ID>` as each job is created, the end-of-run failure count
and, on stderr, one line per failed job with its reason (`✗ <job name>: <reason>`,
credentials removed): at most ten, then `... and N more (--verbose lists them all)`.
The notice that an upload runs without resume is printed on stderr too (see
[files upload](#files-upload)).
The final error names unconfirmed jobs without reproducing the detailed text.

**A run you cancel says how far it got.** Ctrl-C stops `pur run`, `pur resume` and
`pur submit-existing --jobs-csv` without the success line. Once the pipeline has
started, the run names on stderr each job it leaves failed, as above, then the batch's
problems, such as `3 of 5 job(s) failed` or `1 job(s) could not be confirmed as
created: <names>`, and prints `Cancelled: N of M job(s) finished, K did not`. A job
counts as finished once it is created and, where its row asks, submitted; the count
covers the whole batch, jobs a previous run finished included, and a job whose submit
failed or is still pending, or whose creation could not be confirmed, counts as not
finished. The command then exits `1` with `Error: run cancelled: context canceled`,
and writes no error report. A cancel before its local common input files were uploaded
ends instead with that upload's error, such as `Error: pipeline failed: failed to
resolve shared files: …`. A cancel during the `--folder` setup ends before the run
starts, with `Error: failed to resolve upload folder: …` and no `Cancelled:` line, and
`pur submit-existing --ids` reports each submission itself and prints no `Cancelled:`
line. A submit the cancel cut off stays pending, and the next resume submits it (see
[`pur resume`](#pur-resume)).

**Jobs a previous run could not confirm.** If a create request went out and no
answer came back, the job may be running on the platform under a name this run
cannot look it up by. Such a job is never created again on its own. `pur run` and
`pur resume` skip it, and with `--verbose` say so:

```
Skipped: a previous run could not confirm whether "job_7" was created (...).
Check the platform for a job of that name; once every unconfirmed job in this
batch has been checked, resume with --recreate-indeterminate, which creates all
of them.
```

Check the platform for each name the run lists, and only once none of them are
there, rerun with `--recreate-indeterminate`. `pur resume --dry-run` lists the
same names at default verbosity, under `Could not be confirmed as created`.

> **Deprecated:** `--extra-input-files` and `--decompress-extras` are hidden aliases for
> `--common-input-files` and `--decompress-common`. They still work but emit a warning;
> passing a flag together with its alias is an error. Use the `common` names.
> Both aliases, and the same exclusivity rule, are registered on `pur resume` as
> well as on `pur run`.

**Example:**
```bash
rescale-int pur run --jobs-csv jobs.csv --state state.csv

# With common input files shared by every job:
rescale-int pur run --jobs-csv jobs.csv --state state.csv \
  --common-input-files "/path/to/shared_script.py,id:AbCdEf123"

# Collect the batch's uploads in a folder and tag every file:
rescale-int pur run --jobs-csv jobs.csv --state state.csv \
  --folder "sweeps/alpha-beta" --file-tags "sweep-2026-q3,cfd"

# With tar filtering:
rescale-int pur run --jobs-csv jobs.csv --state state.csv \
  --exclude-pattern "*.log" --exclude-pattern "*.tmp"

# Dry-run: list the loaded jobs without executing
rescale-int pur run --jobs-csv jobs.csv --dry-run
```

#### pur resume
Resume interrupted pipeline

```bash
rescale-int pur resume --jobs-csv FILE --state FILE [--multipart]
```

**Flags:**
- `-j, --jobs-csv string` - Jobs CSV file (required)
- `-s, --state string` - State file (required)
- `--multipart` - Archive run directories by absolute path, as for [`pur run`](#pur-run)
- `--common-input-files string` - Comma-separated local files, folders and/or `id:<fileId>` references, as for [`pur run`](#pur-run), checked the same way before anything else
- `--decompress-common` - Decompress common input files on cluster
- `--folder string` - Remote folder path for this batch's uploads, created if missing
- `--folder-parent string` - Folder ID that `--folder` is resolved beneath (default: My Library)
- `--file-tags string` - Comma-separated tags applied to every file this batch uploads
- `--include-pattern stringArray` - Only tar files matching glob (repeatable; a comma in a value is part of the pattern, not a separator)
- `--exclude-pattern stringArray` - Exclude files matching glob from tar (repeatable; a comma in a value is part of the pattern, not a separator)
- `--flatten-tar` - Remove subdirectory structure in tarball
- `--tar-compression string` - Tar compression: "none" or "gzip"
- `--tar-workers int` - Parallel tar workers
- `--upload-workers int` - Parallel upload workers
- `--job-workers int` - Parallel job creation workers
- `--rm-tar-on-success` - Delete local tar after successful upload
- `--recreate-indeterminate` - Create again every job in the batch whose creation a previous run could not confirm. Use it only after checking the platform for each of them: the flag is batch-wide, and any job that already exists is created a second time
- `--dry-run` - Show what would be resumed without executing

**Common input files on a resume.** A resume attaches the common input files it is given
to the jobs it creates, and knows nothing of the ones an earlier run was given. While any
job is still to be created, pass the same `--common-input-files` again. A job already
created keeps the inputs it was created with, so a resume without the flag leaves
finished jobs as they are.

`--dry-run` checks the state file against the CSV as the resume does (see
[The jobs CSV](#the-jobs-csv)), then reports how many jobs are already complete
and how many still need tarring, uploading, creating or submitting. Jobs whose
creation could not be confirmed are listed by name under their own heading,
`Could not be confirmed as created: N`, and are not counted as work unless
`--recreate-indeterminate` is given.

Each job is counted at the step the resume itself would start it at:

- A job with an archive of its own resumes at the first of tar, upload and create
  that the state file does not record as done. Once created, it counts under
  `Need submit` only if its row asks for a submit and the state file still records it as
  `pending`, as after a cancel. A job created as a draft counts as `Already complete` and
  stays a draft, also when its row now says `yes`: submit such jobs with
  `pur submit-existing --ids <job IDs>`; their IDs are in the state file.
  A job whose submit failed is counted on a line of its own,
  `Submit failed:    N (a resume does not retry these)`, shown only when there are
  such jobs and not part of `Remaining`.
- A job without an archive of its own, such as a DOE case or a job whose inputs are
  already on Rescale, counts under `Need job create` until it is created, then under
  `Need submit` while its row asks for a submit that has not succeeded, a failed one
  included, which a resume submits again.

A submit that a cancel cut off is not recorded as failed: it stays pending, and the
next resume submits it. If the platform had already taken that submit, the resume's
submit is refused with the platform's own text, `This job has already been submitted.`

Tags and the project are set after a job is created and before it is submitted, and a
resume does not set them again. If Ctrl-C or a crash stops a batch that uses `Tags` or
`ProjectID` between the two, the resume submits that job without them. Before you resume
such a batch, open the state file and find each row that has a job ID and a submit status
of `pending`. Check the tags and the project on that job's page, and set what is missing.

Archives, the archive directory and the treatment of unconfirmed jobs are the same
as for [`pur run`](#pur-run).

**A resume trusts what the state file says about the archive.** A row recorded as
`tar` `success` goes straight to the upload stage; the archive is not rebuilt and
its contents are not re-checked. If that file has been deleted or moved in the
meantime — a cleaned temporary directory, a `--rm-tar-on-success` from a run whose
upload was never recorded — the resume fails that row with a `Failed to stat
file` error rather than archiving it again. Rerunning the batch as a `pur run`
against a fresh state file is what builds a new archive, and it also creates again every
job the earlier state file records.

**Example:**
```bash
rescale-int pur resume --jobs-csv jobs.csv --state state.csv

# Dry-run: analyze state and show remaining work
rescale-int pur resume --jobs-csv jobs.csv --state state.csv --dry-run
```

#### pur submit-existing
Submit jobs using existing uploaded file IDs

```bash
rescale-int pur submit-existing --jobs-csv FILE [--state FILE]
rescale-int pur submit-existing --ids JOB1,JOB2,JOB3
```

Skips tar and upload phases. Use when files are already uploaded to Rescale.

**Flags:**
- `--jobs-csv string` - Jobs CSV file with extrainputfileids column (default `"jobs.csv"`)
- `--state string` - State file (default `"submit_existing_state.csv"`). Passing it explicitly empty (`--state ""`) keeps the run's state in memory, as a `pur run` without `--state` does; this command prints no notice when you do. The default is the same file for every batch run from one folder, so name one for each batch
- `--ids string` - Comma-separated IDs of jobs that already exist, to submit directly (mutually exclusive with `--jobs-csv`). A list that names no job, as an unset script variable gives, is refused: `--ids names no job; give the IDs of the jobs to submit, as in --ids XxYyZz,AaBbCc`. With `--jobs-csv` given too, an empty `--ids` is ignored
- `--recreate-indeterminate` - Create again every job in the batch whose creation a previous run could not confirm. Use it only after checking the platform for each of them: the flag is batch-wide, and any job that already exists is created a second time

Two different things share this command. With `--jobs-csv` it creates jobs from
rows whose input files are already on Rescale, then submits them; every row must
carry a non-empty `extrainputfileids` value, and one that does not fails the
command up front, naming the row. It runs the same pipeline as `pur run` with the
tar and upload stages skipped, so it honours the `Submit` column — a
`create_only` row is created and not submitted — and it honours the state file,
so a row a previous run already created or submitted is not done again, and a state
file whose job names differ from the CSV's is refused. The same
preflight checks as `pur run` apply: a worker count below 1 in the configuration,
an unrecognized `Submit` value, half a license pair and an SSH public key of a type
the platform does not accept are all refused before the API client is built. With
`--ids` it creates nothing — it submits jobs that already exist, printing
`[SUBMIT] <id> -> OK` or `-> FAILED` per ID and exiting non-zero if any of them
failed.

**Examples:**
```bash
# Create and submit from a CSV of pre-uploaded file IDs
rescale-int pur submit-existing --jobs-csv jobs_with_fileids.csv

# ... with an explicit state file
rescale-int pur submit-existing --jobs-csv jobs_with_fileids.csv --state state.csv

# Submit jobs that already exist, by ID
rescale-int pur submit-existing --ids "abc123,def456,ghi789"
```

### Shortcuts

Convenient aliases for commonly-used commands. `upload` is `files upload` itself;
`download` and `ls` carry a smaller flag set than the command they stand for — use
the full command when you need a flag the shortcut does not have.

#### upload
`files upload` under a shorter name, with all of its flags and the same duplicate
prompt at a terminal. See [files upload](#files-upload).

```bash
rescale-int upload <file> [file...] [flags]
```

**Example:**
```bash
rescale-int upload input.txt data.csv
```

#### download
Shortcut for `files download`

```bash
rescale-int download <file-id> [file-id...] [flags]
```

**Flags:**
- `-m, --max-concurrent int` - Maximum concurrent downloads, 1-20 (default 5)
- `-o, --outdir string` - Output directory (default `.`)

Conflict handling (`--overwrite`, `--skip`, `--resume`) and `--skip-checksum` are
not available here; use `files download` for those.

**Example:**
```bash
rescale-int download abc123 --outdir ./downloads
```

#### ls
Shortcut for `jobs list`. Default limit is `10`; pass `--limit 0` to list all jobs.

```bash
rescale-int ls [--limit N]
```

**Flags:**
- `-n, --limit int` - Maximum number of jobs to display (default 10)

**Example:**
```bash
rescale-int ls --limit 50
```

### Internal Commands

These exist on the command line but are not part of the documented surface. They
are listed here so that seeing one in a process list or a completion script is
not a mystery; there is no reason to run them by hand.

- **`ratelimit-coordinator run`** and **`ratelimit-coordinator status`** — the
  cross-process rate limiter described under [Rate limit notices](#rate-limit-notices).
  The group is hidden, so it does not appear in `--help`. Interlink starts `run` as a
  subprocess of its own accord when a transfer needs a coordinator and none of the
  user's own is listening, so each signed-in user has one; `status` reports what that
  process is doing, and exits `1` when none is running. Stopping or starting one by hand
  only interferes with the transfers already relying on it.
- **`help [command]`**, the `-h/--help` flag on every command, and the hidden
  `__complete` / `__completeNoDesc` pair are generated by the command framework.
  `__complete` is the protocol the installed completion scripts call; it is not
  meant to be typed.
- Compatibility mode carries its own generated **`completion`** group —
  `bash`, `zsh`, `fish`, `powershell` — each of which takes `--no-descriptions`
  (default false) to emit a script without completion descriptions. Like `help`, it
  needs no API key and makes no network call. The native `completion` commands
  documented below take no flags of their own.

## Shell Completion

Enable shell completion for tab-completion of commands and flags.

Each `completion` subcommand writes a script to standard output and nothing else.
Installing it — into a completion directory, or into the shell's startup files —
is a separate step, and the target directory has to exist and be writable.

### Bash

The script needs the `bash-completion` package, installed and loaded by your shell.

**Linux** (`/etc` needs root):
```bash
rescale-int completion bash | sudo tee /etc/bash_completion.d/rescale-int > /dev/null
```

**macOS** (for the system's own bash, 3.2; with bash 4.2 or later, install
`bash-completion@2` instead):
```bash
brew install bash-completion
rescale-int completion bash > $(brew --prefix)/etc/bash_completion.d/rescale-int
# then in ~/.bash_profile:
#   [[ -r "$(brew --prefix)/etc/profile.d/bash_completion.sh" ]] && . "$(brew --prefix)/etc/profile.d/bash_completion.sh"
```

**Current session:**
```bash
eval "$(rescale-int completion bash)"
```

### Zsh

**macOS** (a directory of your own, then add it to `fpath`):
```bash
mkdir -p ~/.zsh/completions
rescale-int completion zsh > ~/.zsh/completions/_rescale-int
# then in ~/.zshrc:
#   fpath=(~/.zsh/completions $fpath)
#   autoload -Uz compinit && compinit
```

**Linux:**
```bash
rescale-int completion zsh > "${fpath[1]}/_rescale-int"
```

**Current session** (the first line is for a zsh whose `~/.zshrc` does not run `compinit`):
```bash
autoload -Uz compinit && compinit
source <(rescale-int completion zsh)
```

### Fish

```bash
mkdir -p ~/.config/fish/completions
rescale-int completion fish > ~/.config/fish/completions/rescale-int.fish
```

### PowerShell

**Persistent** (appends to your PowerShell profile):
```powershell
rescale-int completion powershell >> $PROFILE
```

**Current session:**
```powershell
rescale-int completion powershell | Out-String | Invoke-Expression
```

Writing the script to a file of its own (`rescale-int completion powershell >
rescale-int.ps1`) does not enable anything until that file is dot-sourced or
added to the profile.

## Compatibility Mode

Rescale Interlink includes a compatibility layer that stands in for `rescale-cli`, the legacy Java-based Rescale CLI. It aims to run a script that uses the supported commands and options unchanged. What is documented here is what this layer accepts and does; how closely that matches a particular `rescale-cli` version is not something this reference can settle, so test a script against the layer before relying on it. `spub`, the [flags it does not act on](#flags-compat-mode-does-not-act-on) and the [known limitations](#known-limitations) are the exceptions to check for first.

### Activation

**Flag activation:**
```bash
rescale-int --compat status -j JOB_ID
```

**Symlink activation:** Name or symlink the binary as `rescale-cli` and it activates automatically:
```bash
ln -s /usr/local/bin/rescale-int /usr/local/bin/rescale-cli
rescale-cli status -j JOB_ID
```

### Global Flags

| Flag | Short | Description |
|------|-------|-------------|
| `--api-token` | `-p` | API token for authentication |
| `--api-base-url` | `-X` | Rescale API base URL |
| `--quiet` | `-q` | Suppress informational output |
| `--no-prompt` | | Disable interactive prompts (default behavior) |
| `--profile` | | CLI configuration profile name (apiconfig INI section) |

`--version/-v` prints the version and exits. Like the native `--version`, it is a
root-command flag rather than a global one, so it is used *without* a subcommand:
`rescale-cli --version`. Putting it before or after a subcommand fails with
`unknown flag: --version` and exit `33`, because the subcommand parses its own
flags and does not inherit this one.

### Flags Compat Mode Does Not Act On

These flags are registered, so a script that passes one does not fail on an unknown
flag. All of them except `--no-prompt` are hidden from the help output by design.

**Accepted and ignored** — the flag parses, the value has no effect:

| Flag | Type and registered default | Where |
|---|---|---|
| `--enableErrorTracking` | bool, `false` | global |
| `--no-ssl-verify` | bool, `false` | global |
| `--no-prompt` | bool, `false` | global (compat mode is already non-interactive) |
| `-t`, `--type` | string, `"script"` | `submit` |
| `--verify` | **string**, `"true"` | `submit`, `sync` |
| `--max-concurrent` | int, `5` | `submit`, `sync` |

`--verify` takes a value even though it reads like a switch: pass
`--verify true`, not a bare `--verify`, or the next argument is consumed as its
value.

**Not implemented** — the flag parses and then fails with a "not yet implemented"
message and exit `33`; there is no equivalent behavior:

| Flag | Type and registered default | Where |
|---|---|---|
| `-T`, `--Target` | string list, empty | `upload` |
| `--copy-to-cfs` | bool, `false` | `upload` |
| `-d`, `--desktops` | bool, `false` | `list-info` |
| `-i`, `--install-available` | bool, `false` | `check-for-update` |

### Credential Resolution

`check-for-update`, `help`, `completion` and the unsupported `spub` commands use no
account: they need no API key and make no network call. Every other command needs a
key, and credentials are resolved in this order, independently of the native CLI:
1. `-p` flag (explicit)
2. `RESCALE_API_KEY` environment variable
3. apiconfig INI file (`--profile` section or `[default]`)

Base URL resolution: `-X` flag > `RESCALE_API_URL` env > profile > `https://platform.rescale.com`

The profile is read **only when steps 1 and 2 produced no key**. Supplying a key
with `-p` or `RESCALE_API_KEY` therefore skips the profile entirely, including
its base URL: without `-X` or `RESCALE_API_URL`, such a run goes to
`https://platform.rescale.com` even when the profile names another region. Pass
`-X` alongside the key, or let the profile supply both.

An explicit `--profile` fails the run with `failed to load profile "<name>"` when
the profile is actually consulted and reading it goes wrong — the section is
missing from an INI file that does exist, or the file cannot be read or parsed at
all. Two cases are not errors: a **missing** INI file yields no profile and no
error, so the run fails later with the generic `no API key provided` instead, and
a `--profile` passed alongside `-p` or `RESCALE_API_KEY` is never looked at,
whether its section exists or not.

### Exit Codes

- `0` — Success
- `33` — Error, an unrecognized flag included (matches rescale-cli convention)

### Commands

Every short flag below has a long form; both are accepted. The mapping is
`-j/--job-id`, `-e/--extended-output`, `-p/--api-token`, `-d/--directory-id` on
`upload` and `-d/--sync-interval` on `sync`, `-f/--files` on `upload` but
`-f/--file-name` on `download-file` and `-f/--file-matcher` on `submit`/`sync`,
`-r/--report` on `upload` but `-r/--run-id` on `download-file`/`list-files`,
`-o/--output`, `-s/--search`, `-i/--input-file`, `-n/--newer-than-job-id`,
`-E/--end-to-end`, `-c/--core-types` and `-a/--analyses`.

Help text uses an argparse4j-style renderer so the structure matches rescale-cli's,
with minor formatting differences.

**`status`** — Check job status, as text or, with `-e`, as JSON
```
rescale-cli status -j JOB_ID [-e] [--load-hours N]
```
`--load-hours` is read only in extended output: it takes effect with `-e` and a
value above zero, when it fetches
`/api/v2/jobs/<id>/cluster-load-measurements/`, and nothing is fetched otherwise.
Where that endpoint is not available the measurements come back as `[]` rather than
as an error; an authentication, network or server failure is still surfaced.

**`stop`** — Stop a running job
```
rescale-cli stop -j JOB_ID
```
It prints `Job <id> is stopping.` to stdout even under `-q`, matching rescale-cli.

**`delete`** — Delete a job
```
rescale-cli delete -j JOB_ID
```

**`check-for-update`** — Print current version and releases URL (skips authentication)
```
rescale-cli check-for-update
```

**`list-info`** — List hardware or software as JSON
```
# Core types
rescale-cli list-info -c
# Analyses
rescale-cli list-info -a
```

**`upload`** — Upload files
```
rescale-cli upload -f file1.txt -f file2.txt [-d DIRECTORY_ID] [-e] [-r REPORT]
```
A successful upload prints one line of JSON, with `success`, `startTime` and `endTime`; `-e` adds the files. Without `-q`, a line `<time> - Authenticated as <e-mail>` comes first on standard output, as for every command that uses an account, and with `-e` also `Uploading N file(s)`. Pass `-q` when a script reads the JSON. `-r/--report` writes an upload report to a file; `-` writes it to stdout. The report holds the files' encryption keys, so the file is written `0600` through a temporary file, and a link or special file at that path is refused.

**`download-file`** — Download job output files, or with `--file-id` and `-e` print a file's metadata
```
rescale-cli download-file -j JOB_ID -f FILENAME [-o OUTPUT]
rescale-cli download-file --file-id FILE_ID [-o OUTPUT] [-e]
rescale-cli download-file -j JOB_ID -r RUN_ID [-f FILENAME] [-o OUTPUT]
```
`-e` takes `--file-id`, not `-j`. With `-j` and neither `-f` nor `-r` the command asks for
a file name and exits `0` without downloading. A file named with `-f` that the job, or the
run, does not have exits `33`, also when there are no files at all. With `-j`, a file already on
disk at its expected size is skipped and one of another size is downloaded again; `-o` names
the folder, which is created if missing. With `--file-id`, a file already at the destination
is replaced without a question, whatever its size; `-o` names the file, or a folder when that
folder exists or the path ends in `/` (`\` on Windows).

**`submit`** — Parse SGE script, upload inputs, create and submit job
```
rescale-cli submit -i SCRIPT [FILE...] [-E] [-e] [-f GLOB] [-s SEARCH]
                   [--exclude TERM] [--p-cluster ID] [--waive-sla]
```
Without `-i`, the first argument is the script. `-E` (end-to-end) follows the job until
it ends and downloads its files into the current directory; a job that ends as anything
but `Completed` downloads nothing and exits `33`. `-f`, `-s` and `--exclude` filter that
download. `-e` and `-E` do not combine: `-e` prints the transformed job JSON as soon as
the job is submitted and returns there, so a run given both gets the JSON and no
monitoring and no download.

The script's directives are read as for [`jobs submit --script`](#jobs-submit), in
Interlink's spelling and in rescale-cli's (`#RESCALE_NAME=job1`), and a directive
Interlink cannot carry out is refused, naming its line. Where the script leaves a value
unset, `submit` fills it instead of refusing the script: the name `Unnamed Job`, the
analysis `user_included`, the core type `emerald`, a walltime of 48 hours, and 1 core,
or, when `#RESCALE_CORE_TYPE` names a core type and the script gives no core count, the
first core count that core type offers. `--waive-sla` makes the job low priority;
without it, the script's `#RESCALE_LOW_PRIORITY` or `#RESCALE_PRIORITY` decides. The
script's tags are added to the job once it is created (see **Job tags** under
[`jobs submit`](#jobs-submit)).

Two files are uploaded: the script, staged as `run.sh`, and `input.zip`, which holds
the input files named on the command line. **The working folder is not uploaded.**
rescale-cli puts everything in the folder it is started in, subfolders included, into
`input.zip`. Compat mode takes only the files you name, so `submit -i run.sh` alone sends
an empty `input.zip` and the job starts without its inputs. Name them right after the
script: `rescale-cli submit -i run.sh mesh.dat case.inp`. A folder is refused: pack it
into an archive, name that, and unpack it in the script. `input.zip` is **flat**: every additional input file goes
in under its basename, with no directory structure and no duplicate check, so two
inputs sharing a basename become two entries of the same name in the archive. The
job's command is overridden to `./run.sh` whatever the script was called, and `run.sh`
and `input.zip` are attached after the files the script's `#RESCALE_EXISTING_FILES`
names.

**`list-files`** — List the output files Rescale has stored for a job's run
```
rescale-cli list-files -j JOB_ID [-r RUN_ID]
```
Without `-r` it lists the files of the run under way, and fails when the job has none;
use `sync` for a job that has ended. It lists the files Rescale has stored for the run,
not the folder of the running cluster as rescale-cli does, so a file that exists only on
the cluster is not listed. `download-file -j` finds stored files only, too.

**`sync`** — Download job output files with optional polling
```
rescale-cli sync -j JOB_ID [-d INTERVAL] [-o DIR] [-f GLOB] [--exclude TERM] [-s SEARCH]
rescale-cli sync -n NEWER_THAN_JOB_ID [-d INTERVAL] [-o DIR] [-f GLOB] [--exclude TERM] [-s SEARCH]
```
`sync` decides what to re-download from what is already on disk, rather than from
the `.rescale` metadata directory rescale-cli keeps, and writes no metadata
directory of its own. With `-d`, it polls until the job ends, and exits `33` when the job
ends as anything but `Completed` or when its last download pass failed (`job <id>: last
download pass failed: …`). With `-n`, each job's files go into
`rescale_job_<id>` under the output directory, and the command goes on until every job
it found has ended. It then exits `33` when a job's last download pass failed; how the
jobs themselves ended does not count. A job that was saved but never submitted never ends, so with one among
the newer jobs the command does not return.

### Argument Normalization

Compat mode normalizes rescale-cli's argument conventions for Cobra compatibility:
- `-fid VALUE` → `--file-id VALUE`
- `-lh VALUE` → `--load-hours VALUE`
- Multi-value flags on `upload` and `submit`: `-f a b c` → `-f a -f b -f c`. The
  same expansion applies to `--files` and `--file-matcher`.

### Output

Compat mode reproduces rescale-cli's output format:

- **Timestamps**: SLF4J-style format (`2006-01-02 15:04:05,000`).
- **`submit -e` JSON**: the v3 API response is reshaped into rescale-cli's
  client-side structure rather than passed through.
- **`upload -e` and `download-file -e`**: each file is emitted as exactly nine
  fields, in rescale-cli's order — `name`, `pathParts`, `storage`,
  `encodedEncryptionKey`, `isUploaded`, `decryptedSize`, `typeId`,
  `fileChecksums`, `id`.
- **Quiet mode** (`-q`): suppresses informational output and, at the top level,
  the error message itself, so a script that uses `-q` has to work from the exit
  code. It is not silence, though: only quiet-gated output is suppressed. Data
  output (job status lines, JSON, reports) is always printed, `stop` prints its
  acknowledgement regardless, and a failing `upload -e` writes its failure JSON
  envelope to stdout before returning the error that `-q` then hides.
- **Debug suppression**: `log.Printf` output is discarded in compat mode unless
  `RESCALE_DEBUG` is set.

### Unsupported Commands

Software publisher (`spub`) commands are not supported. `spub register`, `spub upload`,
`spub validate`, `spub list` and `spub status` each fail with exit code `33` and, for
example, `compat command 'spub list' is not supported in Interlink`; `spub` on its own
does the same. They accept unknown flags rather than rejecting them, so an unknown-flag
typo there is reported as not supported, not as an unknown flag.

### Migration from rescale-cli

Check a script against the known differences below before switching it over, and
run it once against the layer: the supported commands and options are meant to
need no changes, but that equivalence is not something this document can
demonstrate.

1. **Symlink approach** (recommended): Create a symlink so existing scripts call the compatibility layer:
   ```bash
   ln -s /usr/local/bin/rescale-int /usr/local/bin/rescale-cli
   ```

2. **Flag approach**: Add `--compat` to your Interlink invocations:
   ```bash
   rescale-int --compat status -j JOB_ID
   ```

3. **Credential setup**: Compat mode reads the same `apiconfig` INI file as
   rescale-cli, so an existing one works as it is. It looks for it at
   `~/.config/rescale/apiconfig` on macOS and Linux and at
   `%APPDATA%\Rescale\Interlink\apiconfig` (Roaming) on Windows, falling back to
   `%USERPROFILE%\AppData\Roaming\Rescale\Interlink\apiconfig` when `APPDATA` is
   unset. `RESCALE_CONFIG_FILE` overrides the path on every platform.

4. **Known differences**: `spub` commands are not supported, and the four flags
   under [Not implemented](#flags-compat-mode-does-not-act-on) fail. In a job script,
   a core type set, an on-demand license seller, a start hour, a second analysis and a
   priority other than `ON_DEMAND` or `INSTANT` are refused, naming the line (see
   [`jobs submit`](#jobs-submit)). The rest are below.

### Known Limitations

- `submit` does not upload the working folder, as rescale-cli does. Name each input file
  on the command line; see [`submit`](#commands).
- `sync -f` takes no second pattern after a space, and passes it over without a message:
  write `-f "*.dat" -f "*.csv"` or `-f "*.dat,*.csv"`. Patterns are case-sensitive, and
  `-s` and `--exclude` take one term each, commas included.
- `sync -j` without `-o` saves in the current folder, where rescale-cli makes
  `rescale_job_<id>/`; give `-o` to choose.
- Words a command does not read are passed over, not refused: `delete -j A B` deletes `A`
  only.
- `submit` uploads the script as it is, line endings included, and reads a directive
  only from a line that begins with it, indentation aside.
- Neither Ctrl+C nor SIGTERM cancels a compat command. The signal handler prints
  `Received signal interrupt, cancelling...` (`terminated` for SIGTERM) on standard
  error but leaves the command's context alone, so the work in flight runs to
  completion: a `submit` interrupted during its upload still creates and submits the
  job. To end a compat command early on macOS or Linux, use `kill -9`.
- `download-file`, `sync` and `submit -E` do not tell apart two files of a job that land
  on one local path, which on macOS and Windows includes names that differ only in letter
  case. Use [`jobs download`](#jobs-download) for such a job.
- Proxy settings do not apply at all. Compat mode builds its own configuration
  from the API key and base URL only, and a configuration with no proxy mode
  gives a transport with proxying switched off — so its traffic goes direct
  regardless of `proxy_mode` in `config.csv` *and* regardless of `HTTP_PROXY` or
  `HTTPS_PROXY` in the environment, which that transport never consults. Where a
  proxy is required, use the native commands.

## Examples

### Basic File Operations

```bash
# Upload files
rescale-int upload model.tar.gz input.dat

# List files
rescale-int files list --limit 50

# Download file into a directory (-o is a directory, not a filename)
rescale-int download abc123 -o ./results

# Delete old files (moved to Trash; add --permanent to delete irreversibly)
rescale-int files delete -i old_file_id1 -i old_file_id2
```

### Folder Management

```bash
# Create project folder
rescale-int folders create --name "CFD Project Q1 2025"

# Upload an entire simulation directory in one command, with concurrent
# transfers and connection reuse
rescale-int folders upload-dir ./simulation_cases --parent-id abc123

# List folder contents
rescale-int folders list --folder-id abc123
```

### Job Management

```bash
# List recent jobs
rescale-int ls --limit 20

# Get job details
rescale-int jobs get -j GgHhI

# Follow status changes in real-time
rescale-int jobs tail -j GgHhI

# Download all job outputs
rescale-int jobs download -j GgHhI -d ./results

# Stop job
rescale-int jobs stop -j GgHhI

# Delete old jobs
rescale-int jobs delete -j job1 -j job2 --confirm
```

### Batch Job Pipeline (PUR)

```bash
# 1. Generate jobs CSV from Run_* directories
rescale-int pur make-dirs-csv \
  --template template.csv \
  --output jobs.csv \
  --pattern "Run_*"

# 2. Validate pipeline
rescale-int pur plan \
  --jobs-csv jobs.csv \
  --validate-coretype

# 3. Execute pipeline
rescale-int pur run --jobs-csv jobs.csv --state state.csv

# 4. If interrupted, resume from where it left off
rescale-int pur resume \
  --jobs-csv jobs.csv \
  --state state.csv
```

### Parameter Sweep (DOE)

```bash
# 1. Upload the input deck once; every case will reference these files
rescale-int upload input.sim
# note the file ID(s) reported, e.g. AbCdEf

# 2. Preview the design before committing to it. The template's command must
#    contain a {{token}} per swept parameter, e.g.
#      starccm+ -param alpha {{alpha}} -param beta {{beta}} -load input.sim
rescale-int pur doe \
  --template base.csv \
  --method latin-hypercube --samples 24 --seed 7 \
  --param "alpha=10:20" --param "beta=15:25" \
  --preview

# 3. Generate the sweep, tagging each job with its own values
rescale-int pur doe \
  --template base.csv \
  --output sweep.csv \
  --method latin-hypercube --samples 24 --seed 7 \
  --param "alpha=10:20" --param "beta=15:25" \
  --param-format "alpha=%.2f" \
  --tag-template "alpha={{alpha}}" --tag-template "beta={{beta}}" \
  --base-file-ids AbCdEf

# 4. Submit. Tar and upload are skipped because the deck is already on Rescale.
rescale-int pur submit-existing --jobs-csv sweep.csv --state sweep.state

# The alternative to step 1: generate the sweep with no --base-file-ids, so the
# cases carry no input files, and supply the shared deck once at run time.
# It needs its own CSV and its own state file — reusing sweep.csv and
# sweep.state above would find every case already created and submit nothing.
rescale-int pur doe \
  --template base.csv \
  --output sweep_nofiles.csv \
  --method latin-hypercube --samples 24 --seed 7 \
  --param "alpha=10:20" --param "beta=15:25"

rescale-int pur run --jobs-csv sweep_nofiles.csv --state sweep_nofiles.state \
  --common-input-files ./input.sim \
  --folder "sweeps/alpha-beta" --file-tags "sweep-2026-q3"
```

### Configuration Management

```bash
# Interactive setup
rescale-int config init

# Test connection
rescale-int config test

# View current configuration
rescale-int config show

# Find config file location
rescale-int config path
```

### Using Environment Variables

```bash
# Set API key via environment
export RESCALE_API_KEY="your-api-key-here"
export RESCALE_API_URL="https://platform.rescale.com"

# Now commands work without config file
rescale-int ls
rescale-int upload input.txt
```

### Scripting Examples

**Upload all CSV files in directory:**
```bash
for file in *.csv; do
  rescale-int upload "$file"
done
```

**Download all completed jobs:**
```bash
# There is no status flag, so filter client-side. Each job prints as a block with
# ID, Name, then Status, so the ID is two lines above the status line — hence
# `grep -B2`. --limit 0 lists every job; a smaller limit searches only that many.
rescale-int jobs list --limit 0 | \
  grep -B2 "Status: Completed" | \
  grep "ID:" | \
  awk '{print $2}' | \
  while read job_id; do
    rescale-int jobs download -j "$job_id" -d "./job_$job_id" --skip
  done
```

**Monitor job until completion:** `jobs tail -j <id>` already does this and stops
at every terminal status, so prefer it. Where a loop is wanted, it has to handle
all five terminal statuses and a failing command, or it spins forever:

```bash
job_id="GgHhI"
while true; do
  if ! out=$(rescale-int jobs get -j "$job_id"); then
    echo "status check failed" >&2
    exit 1
  fi
  # Status values can contain a space ("Force Stopped"), so take the whole field.
  status=$(printf '%s\n' "$out" | sed -n 's/^  Status: //p')
  echo "Job $job_id status: $status"
  case "$status" in
    Completed|Failed|Stopped|"Force Stopped"|Terminated) break ;;
  esac
  sleep 30
done
```

## Performance Tips

### Multi-Threaded Transfers

**Automatic (recommended for most users)**:
```bash
# Auto-detects system resources and optimizes transfer speed
rescale-int files upload largefile.tar.gz
rescale-int files download <file-id>
```

**Manual control for specific scenarios**:
```bash
# High-bandwidth connection (>500 Mbps): increase threads
rescale-int files upload bigfile.tar.gz --max-threads 16

# Low-memory system (< 4GB RAM): reduce threads
rescale-int files download <id> --max-threads 4

# Many small files: spread threads across files
rescale-int files upload *.log --max-concurrent 10 --max-threads 10

# Few large files: concentrate threads per file
rescale-int files upload huge1.tar.gz huge2.tar.gz --max-threads 16

# Conservative allocation (disable auto-scaling)
rescale-int files upload file.tar.gz --no-auto-scale
```

**Threads allocated per file**. A file is asked for threads by size, then capped:

| File size | Auto-scale (default) | `--no-auto-scale` |
|---|---:|---:|
| < 500MB | 1 | 1 |
| 500MB - 1GB | 4 | 2 |
| 1GB - 5GB | 12 | 3 |
| 5GB - 10GB | 21, capped to 16 | 3 |
| 10GB and up | 32, capped to 16 | 3 |

The auto-scale column already includes the aggressive multiplier, which is on by
default for every file of 100MB or more: the base allocation of 1/4/8/12/16 is
multiplied by 1.5x in the 1–5GB band, 1.75x in 5–10GB and 2x above 10GB. The
result is then capped three ways — by this file's share of the pool, by a hard
ceiling of 16 threads per file, and by the machine's CPU core count — which is
what brings the last two rows down to 16 on a machine with enough cores, and
lower on one without them. So a file under 500MB is given one thread whatever
you pass — *per file*. The pool still matters for a batch of them, because it
also caps how many run at once: see the note under adaptive concurrency below.

One thread is not one connection. In the current CBC-streaming format a file given one
thread moves up to four parts at a time, in an upload and in a download; a file given
more moves as many as it has threads. `--max-threads 1` therefore does not hold such a
file to one connection. A legacy download or a `--pre-encrypt` upload with one thread
moves one part at a time.

The pool share is the thread pool (`--max-threads`, or the auto-detected size when
it is unset) divided by the number of transfers running **concurrently** — which
is the adaptive worker count described below, itself never more than
`--max-concurrent` or the number of files. It is not divided by the batch length,
so a hundred small files at the default cap divide the pool by at most 20, and a
single file does not divide it at all. The share never falls below 1.

The `--no-auto-scale` column is returned as it stands: that branch is not subject
to the pool-share or CPU caps.

**Global flags for thread control**:
- `--max-threads N`: Total thread pool size (0=auto, 1-32)
- `--no-auto-scale`: Disable adaptive thread allocation

Both are read by the ordinary transfer commands. `pur run`, `pur resume` and
`pur submit-existing` build their own resource manager with auto-detected threads
and scaling on, so those two flags do not change a PUR batch; tune it with
`--tar-workers`, `--upload-workers` and `--job-workers` instead.

**Adaptive concurrency:**
`--max-concurrent` is not a global flag — it is registered per command, and it
sets an upper bound rather than a fixed number of transfers. Within that bound,
batch transfers scale their concurrency to the file size distribution:
- Many small files (<100MB): up to 20 concurrent transfers
- Medium files (100MB–1GB): up to 10 concurrent transfers
- Large files (>1GB): up to 5 concurrent transfers (more threads per file)

The default cap differs by command. `folders upload-dir` and `folders download-dir`
are the only two that raise it to 20 when you do not set `--max-concurrent`, so
adaptive scaling can reach the top of that range there. Every other command that
takes the flag defaults to a cap of 5 — `files upload`, `files download`,
`jobs submit`, `jobs download`, `jobs watch`, `daemon run`, and the `upload` and
`download` shortcuts. Raise it explicitly (up to 20) for a directory full of
small files.

The adaptive count is then validated against a memory budget (the free memory on
Windows, a fixed estimate of about 3GB on macOS and Linux; Interlink also limits its own
memory to that figure, see [`GOMEMLIMIT`](#environment-variables)) and thread pool
capacity, and this is the second thing `--max-threads` controls. The batch asks for its
tier's worth of concurrent transfers, each at that tier's threads per file; if the total
exceeds the pool, the concurrency is scaled down to fit. Small files ask for one thread
each, so a pool of 4 holds a batch of them to 4 simultaneous transfers however high
`--max-concurrent` is set. Raising `--max-threads` therefore does raise throughput on
many small files — not by giving any one file more threads, but by letting more of them
move at once.

### General Tips

1. **Use folders upload-dir for bulk uploads**: one command transfers files concurrently over reused connections, instead of paying setup per invocation
2. **Batch operations**: Upload/download multiple files in one command
3. **PUR pipeline**: Manage dozens or hundreds of jobs from one CSV
4. **State files**: Resume interrupted operations without starting over
5. **Thread tuning**: `--max-threads` raises the pool that both a large file's
   per-file allocation and a batch's concurrency are drawn from. It gives no
   extra threads to a file under 500MB, which gets one regardless, but it does
   let more such files transfer at the same time
6. **Adaptive concurrency**: For folders with many small files, leave `--max-concurrent` unset so the cap rises to 20 and adaptive scaling can use it

## Troubleshooting

### Connection Issues

```bash
# Test your connection
rescale-int config test

# Check configuration
rescale-int config show

# Check that an API key is set, without printing it
[ -n "$RESCALE_API_KEY" ] && echo "key is set"
```

### File Upload Failures

```bash
# Check file exists and is readable
ls -lh input.txt

# Try with verbose logging
rescale-int upload input.txt --verbose

# In the default streaming mode every upload is multipart and the part size
# scales with the file; --pre-encrypt sends a small file in one request
```

If a command fails in a way Interlink can report, it writes a diagnostic report file.
Mistakes you can fix yourself, such as conflicting flags, an argument the command does
not read, a missing `--job-id`, a file to upload that does not exist or is a folder, an
output file that already exists, a jobs CSV row with half a license pair or a `Submit`
value Interlink cannot read, a jobs CSV in which `pur plan` finds errors, a `pur resume`
state file that does not exist, a core type that `pur plan --validate-coretype` refuses,
a job script that `jobs submit --script` refuses, or a platform URL Interlink does not
accept, print only the error and write no report. A full disk, a missing permission, a
read-only file, a link or a folder at the `<output>.tmp` a CSV is saved through, a file
name a download cannot save safely, a link at a download's destination and, on Windows,
a file another program has open write none either. `folders download-dir` writes one
when any of its failed files calls for it. Credentials in a report are redacted. Each
report is a file of its own, `report-<date>T<time>-<first eight characters of its Error
ID>.json`, so reports written in the same second do not replace one another. Look for it
under `%LOCALAPPDATA%\Rescale\Interlink\reports` on Windows, `~/Library/Application
Support/rescale/reports` on macOS and `~/.config/rescale/reports` on Linux — where,
unlike the config file, the directory follows `XDG_CONFIG_HOME` when that is set, so it
is `$XDG_CONFIG_HOME/rescale/reports` on such a system. Note also that logs use a
different macOS location, `~/.config/rescale/logs`.

### Job Issues

```bash
# Check job status
rescale-int jobs get --job-id GgHhI

# Follow status changes (polls every 10 seconds by default)
rescale-int jobs tail --job-id GgHhI

# List job files to verify outputs
rescale-int jobs listfiles --job-id GgHhI
```

### A Command Looks Hung

Retries are bounded and reported, in two shapes. A storage transfer prints
`⟳ Retrying <operation> (attempt N/10, <cause>): <error> — waiting <delay>`,
starting from its second retry and stopping at the ninth (ten tries in all). A
PUR batch routes those same lines through its own logger, so add `--verbose` to
see them there. An API call prints
`Retrying <request> in <delay> (N attempt(s) left)`, from its first. Each
operation gives up after 90 seconds of retrying: storage transfers say `retries
exhausted after ... (limit ..., N attempt(s))`, API calls say `retry budget (1m30s)
spent after ... elapsed` and quote the server's own response. An elapsed time well past
90 seconds is not a broken budget — it is only checked between attempts, so a single
hung attempt is never cut short. If you instead see rate limit notices, the server or
the local limiter is throttling you and the wait is expected. See
[Output, Retries, and Rate Limits](#output-retries-and-rate-limits).

### Download Refused for Disk Space

```
insufficient disk space for <file>: need N MB, have M MB available
```

The legacy download path holds the encrypted and decrypted copies at once, so it
requires roughly 2x the file size plus a 15% margin. The reported `need` figure is the
requirement that was actually enforced, and the available figure is measured on the
filesystem holding the output directory — including when that directory is its own mount
point. If `need` looks larger than the file, that is the 2x-plus-margin rule, not an
error in the message. The refusal writes no error report. A `<file>.encrypted` that an
interrupted attempt left counts as used space, and the check asks for the full amount again
even where the rerun would continue from it. If a rerun is refused, free that much space, or
delete `<file>.encrypted` and `<file>.encrypted.download.resume`; the download then starts
over.

### Non-Interactive Runs

In CI, or with input from a pipe, there is no terminal to prompt on. Commands that would ask
a question fail and name the flag that answers it rather than guessing. Supply the
relevant flag up front: `--overwrite` / `--skip` / `--resume` / `--merge` for conflicts,
`--confirm` for destructive operations, and `--continue-on-error` for error prompts.
Supply it also when you redirect only the output at a terminal: the question can go into the
redirected output, and the command waits for your answer.

Without a terminal, `folders download-dir` needs a flag only when the destination already
holds files; a new or empty destination, or a `--dry-run`, needs none. At a terminal it
always asks unless a flag answers. `files upload` (and the `upload`
shortcut) is the other exception. Without a duplicate-handling flag it does not
fail: it warns that duplicate checking is disabled and uploads everything. Pass
`--skip-duplicates`, `--allow-duplicates`, or `--no-check-duplicates` to choose
deliberately; `--check-duplicates` has to ask, so it fails when a file already
exists. `--dry-run` is safe either way —
it uploads nothing in any mode, and previews in every mode that does not have to ask,
including the no-check fallback —
but pairing it with `--skip-duplicates` or `--allow-duplicates` is what makes the
preview report which files already exist.

## Support

For issues and feature requests:
- GitHub Issues: https://github.com/rescale-labs/Rescale_Interlink/issues
- Documentation: https://docs.rescale.com

## Version

```bash
rescale-int --version
```

See [RELEASE_NOTES.md](RELEASE_NOTES.md) for what each release changed and [FEATURE_SUMMARY.md](FEATURE_SUMMARY.md) for comprehensive feature details.
