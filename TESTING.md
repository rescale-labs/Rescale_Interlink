# Testing Guide - Rescale Interlink

**Version**: 4.9.9

For comprehensive feature details, see [FEATURE_SUMMARY.md](FEATURE_SUMMARY.md).

---

## Table of Contents

- [Running Tests](#running-tests)
- [Test Coverage](#test-coverage)
- [Manual Testing Procedures](#manual-testing-procedures)
- [GUI Testing](#gui-testing)
- [Troubleshooting Tests](#troubleshooting-tests)
- [Adding New Tests](#adding-new-tests)
- [Continuous Integration](#continuous-integration)

---

## Running Tests

### Quick Test Suite

```bash
# Run the whole suite the way CI does: FIPS module + fips build tag
make test

# Same, with a coverage profile and HTML report
make test-coverage
```

`make test` expands to `GOFIPS140=certified go test -tags fips -v ./...`. Use it rather
than a bare `go test ./...` — a handful of files are behind the `fips` build tag
(`internal/config/proxy_features_fips_test.go`,
`internal/config/proxy_features_nonfips_test.go`,
`internal/http/ntlm_transport_fips_test.go`), so an untagged run silently exercises the
non-FIPS half only.

The root package embeds `frontend/dist`, which is not in the repository, so run
`npm ci && npm run build` in `frontend/` first; without it `./...` reports that package as
failed.

```bash
# Plain runs (skip the fips-tagged files)
go test ./...
go test -v ./...

# Coverage
go test -cover ./...
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out

# Race detection (./internal/..., with the FIPS module and tag)
make test-race
```

On Windows without administrator rights, `build\windows_local_build\check.ps1 -Test`
vets and runs the Go suite (the packages CI tests: all but the root package) in FIPS
mode with the portable toolchain that `install-deps.ps1` sets up (see
[CONTRIBUTING.md](CONTRIBUTING.md)).

### Package-Specific Tests

```bash
# Core engine tests
go test -v ./internal/core/...

# Event system tests
go test -v ./internal/events/...

# CLI tests (includes compat mode)
go test -v ./internal/cli/...

# Transfer infrastructure
go test -v ./internal/transfer/...

# PUR integration tests
go test -v ./internal/pur/...

# Watch engine tests
go test -v ./internal/watch/...

# What each way to download does (see "Download Scenarios" below)
go test -run TestDownloadScenarios ./internal/cli/... ./internal/wailsapp ./internal/daemon
```

---

## Test Coverage

### Current Coverage by Area

Go tests sit beside the packages they test, under `internal/`, `installer/` and
`cmd/rescale-int-tray/`; the frontend has a vitest suite. Grouped by functional area:

#### CLI & Commands

| Package | Key Coverage |
|---------|--------------|
| `internal/cli` | Command parsing, arguments a command does not read, words that are no subcommand, examples in the help texts, flag aliases, config commands, daemon commands, file deletion, job-file decode, conflict resolution, job monitoring, folder-upload abort/failure paths (incl. a local folder that cannot be read or is gone, a system folder that is passed over, questions asked one at a time, and an overwrite whose local file cannot be read, whose upload fails or whose remote file cannot be deleted), download helper (incl. the skip-existing size gate), a folder download's skipped subfolder and dry run, a PUR run's state file, download scenarios, shortcut concurrency |
| `internal/cli/compat` | Compat mode detection, arg normalization, commands, execution, JSON output, submit, sync, parity, skip-existing size gate, download scenarios |

#### Core Infrastructure

| Package | Key Coverage |
|---------|--------------|
| `internal/api` | Client, retry policy and budget, pagination |
| `internal/core` | Engine pipeline orchestration, upload-progress reporting, settings that change whole, the API client they ask for until they have it, a run refused without it, the client a run keeps, a run that cannot be set up and ends as failed, with one save for all its jobs, no error for a client whose settings were replaced or put in use meanwhile |
| `internal/events` | EventBus pub/sub, ring buffer |
| `internal/config` | CSV config and jobs CSV, how each is saved and what a refused save says, a proxy address from the environment, API config, daemon config, platforms (incl. internal- and production-tagged variants), proxy features (FIPS / non-FIPS), token ACL on Windows |
| `internal/models` | Job serialization, including the SSH access fields |
| `internal/pathutil` | Path resolution, `~` expansion, download-folder write checks |
| `internal/validation` | File-name rules per operating system, ID and download-path checks |

#### Cloud & Transfer

| Package | Key Coverage |
|---------|--------------|
| `internal/cloud` | Timing utilities, retry notices |
| `internal/cloud/credentials` | Credential management |
| `internal/cloud/download` | Corrupt-file quarantine, downloaded-size verification |
| `internal/cloud/providers/s3` | S3 upload progress reader, provider behavior, pre-encrypt part-count plan and short-upload refusal, refused-signature diagnosis, the single request that replaces ranges whose header was changed |
| `internal/cloud/providers/azure` | Azure client, SAS token lookup, pre-encrypt block-count plan and short-upload refusal |
| `internal/cloud/state` | Resume state serialization, upload lock refusals (incl. a full disk) |
| `internal/cloud/transfer` | Transfer orchestration, object-format parsing, concurrent chunked download and range-fetch retry |
| `internal/cloud/upload` | Upload flow, resume, uploads that run without the lock |
| `internal/transfer` | Batch runs, queue (incl. paginated batch rows, and Retry on a row that stands for no file), speed window, manager |
| `internal/transfer/folder` | Folder creation, orchestrator, what a cancel leaves in its result |
| `internal/transfer/scan` | Remote folder scanning |
| `internal/downloadtest` | No tests of its own: the table of download scenarios that `TestDownloadScenarios` runs in `internal/cli`, `internal/cli/compat`, `internal/wailsapp` and `internal/daemon` (see [Download Scenarios](#download-scenarios)) |

#### Services & GUI Bindings

| Package | Key Coverage |
|---------|--------------|
| `internal/wailsapp` | Job bindings, job-status bindings, path helpers, version bindings, daemon bindings, config bindings, API key source bindings, settings while a proxy warms up or an API client cannot be built, the cached catalogs once a new client is in use, runs that are refused after they started, a single job that fails or is cancelled before it is submitted, run history, folder downloads and uploads with a folder that cannot be listed, read or created, download scenarios, progress + failure-path tests |
| `internal/services` | Transfer service, incl. a path each for files selected together |

#### PUR (Parallel Upload and Run)

| Package | Key Coverage |
|---------|--------------|
| `internal/pur/doe` | Sweep designs (full factorial, OFAT, Latin hypercube, Sobol, Monte Carlo and the rest), cases CSV parsing, seeded reproducibility |
| `internal/pur/filescan` | File scanning, common input files, folders of job inputs that cannot be read |
| `internal/pur/parser` | SGE script parsing, SSH directive round-trip |
| `internal/pur/pattern` | Pattern detection |
| `internal/pur/pipeline` | Pipeline orchestration, the checks made before a run, failed-job accounting, JobSpec → JobRequest mapping, a state file checked against the jobs CSV |
| `internal/pur/state` | State file persistence: concurrent saves and checkpoints, in-memory runs, unconfirmed creations, a private file without credentials |
| `internal/pur/validation` | Job spec validation, including the license pair; active core types |

#### Networking & Rate Limiting

| Package | Key Coverage |
|---------|--------------|
| `internal/http` | Proxy, proxy warm-up errors, retry logic, error classification and elapsed budget, NTLM transport under FIPS |
| `internal/ratelimit` | Token bucket, registry, store (incl. degraded-mode notices) |
| `internal/ratelimit/coordinator` | Cross-process coordination, one coordinator per user |

#### Background Auto-Download

| Package | Key Coverage |
|---------|--------------|
| `internal/daemon` | Daemon lifecycle, monitor, state pruning, transfer tracker, status snapshot errors, workspace folders, claims between clients, job folder names, download scenarios, the transfer notices in its log and what is held back |
| `internal/service` | Detection, daemon status and user matching, removal of an earlier version's service |
| `internal/ipc` | Client/server, messages, per-user pipe names and owner-only pipes, error texts |

#### Security & Crypto

| Package | Key Coverage |
|---------|--------------|
| `internal/crypto` | Encryption, streaming encryption |
| `internal/reporting` | Error classification by type and by words, redaction, reportability |

#### Platform & Utilities

| Package | Key Coverage |
|---------|--------------|
| `internal/diskspace` | Cross-platform disk space checking, margin-vs-message accuracy, what counts as a full disk |
| `internal/localfs` | Directory browser, WalkStream, entries a walk leaves out, system folders included, and folders it cannot read |
| `internal/launch` | The CLI-or-GUI choice from the command line, what the CLI gets of it |
| `internal/logging` | TeeWriter (log → EventBus), colour only on a terminal |
| `internal/platform` | Sleep prevention |
| `internal/progress` | Bar-safe log sink |
| `internal/resources` | Thread pool, memory management, upload plan geometry and shared memory budget |
| `internal/startup` | What a front end sets up: where log lines and notices go, their redaction, a shared rate limit only when asked for, the memory limit unless `GOMEMLIMIT` is set |
| `internal/watch` | Job watch engine |
| `internal/util/analysis` | Analysis utilities |
| `internal/util/buffers` | Buffer pooling |
| `internal/util/filter` | Path patterns for `--path-filter` and PUR file scans, matched part by part |
| `internal/util/glob` | Glob pattern matching, upload resume and lock files left out |
| `internal/util/multipart` | Multipart scan: absolute and resolved run folders, skipped directories |
| `internal/util/paths` | Where a download goes and what is in its way, path collisions, private-file writes |
| `internal/util/sanitize` | String sanitization |
| `internal/util/tags` | File tag utilities |
| `internal/util/tar` | Archive creation: explicit file sets, entry names and symlinks, partial-archive cleanup, finalization failures |

#### Other

| Package | Key Coverage |
|---------|--------------|
| `installer` | What the MSI source must and must not contain; the toolchain pins agree across workflows and scripts |
| `cmd/rescale-int-tray` | Windows only: Start refusals are shown, start at login only when enabled and after the download folder appears |

#### Frontend (vitest)

| File | Key Coverage |
|------|--------------|
| `stores/transferStore.test.ts` | Poll scheduling (no overlapping ticks, expanded-batch refresh cadence), a refresh of every row on screen, local-vs-daemon fetch namespaces, daemon rows mapped field by field, the rows of an expanded daemon batch, what Cancel, Cancel All and Retry say when they could not do it, error classification, enumeration reconciliation |
| `stores/fileBrowserStore.test.ts` | Local directory load (errors, slow path, stale responses), Trash browser, My Library search pagination, Legacy Files owner filter and sorting, per-mode setter scoping |
| `stores/runStart.test.ts` | Every way to start a run, a queued run included, waits until the last settings are applied, but not until they are on disk, and is refused when they were not accepted; a start the backend refuses keeps its jobs; a queued run starts once, after every way the run before it can end, and one that was refused starts only when asked to; a cancel ends one run; a start, and Start Again, while a cancelled run is still stopping; a queued run whose API key or platform was changed |
| `stores/runStore.test.ts` | `mergePolledJobRow` — a polled row must not downgrade an in-progress upload, but must accept terminal updates; the job numbers in a window that reconnects to a run; a run with jobs whose end was not reported; what a cancelled run ends with, however late its pipeline stops; two jobs of one name |
| `stores/errorReportStore.test.ts` | Report modal open/dismiss, duplicate suppression cooldown |
| `App.test.tsx` | The status bar while a cancelled run is still stopping |
| `components/tabs/JobStatusTab.test.tsx` | Fetch on tab activation, "Load next" paging, Refresh disabled during a page load, recovery when a tab-switch refresh supersedes an in-flight page |
| `components/tabs/FileBrowserTab.test.tsx` | Upload gating (job output folders, in-flight and failed folder loads) and destination resolution — the confirmation dialog names the folder the current view resolved, not the previous one; uploads into an existing folder; folder uploads and downloads that are refused, and the rest of the selection, which goes on, or stops when the destination is refused and is then named; the question about local folders that exist, and what Merge and Overwrite do; folders of one selection with the same name |
| `components/tabs/TransfersTab.test.tsx` | Auto-download batches: their files, file counts, the header's count, the disk space banner, Retry; why a Retry did nothing; long names and names in wide letters, cut before their end, and copied as one line; short names and names written from right to left, not cut in two |
| `components/tabs/ActivityTab.test.tsx` | A run from disk that cannot be read: the reason, and trying again |
| `components/widgets/TemplateBuilder.test.tsx` | License UX — CUSTOM/RLM preset auto-switch and its hint lifecycle |
| `components/widgets/RemoteFilePicker.test.tsx` | Workspace invalidation on API key change, discarding stale listings, failed listings, the notice for a listing cut short in each view |
| `components/widgets/PipelineLogPanel.test.tsx` | Error and warning colours |

Also: `jobStore`, the PUR, Setup and Single Job tabs, and the `ErrorSummary`,
`RemoteBrowser` and `StatsBar` widgets.

---

## Manual Testing Procedures

### Live API Testing (Requires Credentials)

**Prerequisites**:
```bash
export RESCALE_API_KEY=$(cat /path/to/rescale_token.txt)
```

The native CLI also reads the key from a file: add `--token-file /path/to/rescale_token.txt`
to a command, with `RESCALE_API_KEY` unset.

**Basic Upload/Download Test**:
```bash
# Create test file
echo "Test content" > /tmp/test.txt

# Upload
./bin/v4.9.9/darwin-arm64/rescale-int files upload /tmp/test.txt

# Note the file ID from output, then download
./bin/v4.9.9/darwin-arm64/rescale-int files download <FILE_ID> --outdir /tmp/test_download

# Verify
cat /tmp/test_download/test.txt
```

**Folder Upload Test**:
```bash
# Create test structure
mkdir -p /tmp/test_upload/subdir
echo "file1" > /tmp/test_upload/file1.txt
echo "file2" > /tmp/test_upload/subdir/file2.txt

# Create folder
FOLDER_ID=$(./bin/v4.9.9/darwin-arm64/rescale-int folders create --name "Test_$(date +%s)" | awk '$1 == "ID:" {print $2}')

# Upload directory
./bin/v4.9.9/darwin-arm64/rescale-int folders upload-dir /tmp/test_upload --parent-id $FOLDER_ID

# Verify
./bin/v4.9.9/darwin-arm64/rescale-int folders list --folder-id $FOLDER_ID
```

### Compat Mode Testing

```bash
# Verify compat mode activates
./bin/v4.9.9/darwin-arm64/rescale-int --compat --version

# Test via symlink
ln -s v4.9.9/darwin-arm64/rescale-int ./bin/rescale-cli
./bin/rescale-cli --version

# Test credential chain: RESCALE_API_KEY from the environment, then an apiconfig profile
./bin/rescale-cli status -j JOB_ID
env -u RESCALE_API_KEY ./bin/rescale-cli --profile PROFILE status -j JOB_ID

# Test argument normalization: -f with several values
./bin/rescale-cli upload -f file1.txt file2.txt file3.txt

# Test exit code convention: the exit code should be 33
./bin/rescale-cli status -j NONEXISTENT; echo "Exit code: $?"
```

### Jobs Watch Testing

```bash
# Single-job watch
./bin/v4.9.9/darwin-arm64/rescale-int jobs watch -j JOB_ID -d ./output -i 30

# Newer-than watch (all jobs after reference)
./bin/v4.9.9/darwin-arm64/rescale-int jobs watch --newer-than REF_JOB_ID -d ./output

# Watch with file filtering
./bin/v4.9.9/darwin-arm64/rescale-int jobs watch -j JOB_ID -d ./output --filter "*.dat" --exclude "debug*"
```

---

## GUI Testing

### Development Mode Testing

```bash
# Install Wails CLI (one-time setup)
go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0

# Install frontend dependencies (matches wails.json's frontend:install)
cd frontend && npm ci && cd ..

# Run in development mode with hot-reload. This build does not use the FIPS module, so
# the startup check needs the development override.
RESCALE_ALLOW_NON_FIPS=true wails dev
```

### Production Build Testing

```bash
# macOS (Apple Silicon). GOFIPS140=certified is what the startup FIPS check tests —
# a GUI built without it exits 2. -tags fips selects the FIPS-only proxy/NTLM paths,
# so production builds need both.
GOFIPS140=certified CGO_LDFLAGS="-framework UniformTypeIdentifiers" wails build -tags fips -platform darwin/arm64

# Test production build
open build/bin/rescale-int-gui.app
```

### Frontend Unit Tests

```bash
cd frontend

# Run the vitest suite once (what CI runs)
npm run test:run

# Watch mode
npm run test

# Lint (CI runs this with --max-warnings 0)
npm run lint

# Build verification (runs tsc, then vite build)
npm run build

# Type checking only
npx tsc --noEmit
```

### Backend Binding Tests

```bash
# Test wailsapp bindings compile correctly
go build ./internal/wailsapp/...

# Test event system
go test -v ./internal/events/...

# After changing Go bindings, regenerate TypeScript (this runs the app, whose startup
# check needs the development override)
RESCALE_ALLOW_NON_FIPS=true wails generate module
```

### GUI Functional Test Checklist

**Validation Points**:
- GUI launches without errors
- All tabs render correctly (Setup, Single Job, PUR, Job Status, File Browser, Transfers, Activity Logs)
- Real-time event updates via event bridge
- No UI freezes or deadlocks
- Error boundaries catch and display component errors
- Clean shutdown

**Tab-Specific Tests:**

1. **Setup Tab**
   - Configure API settings and test connection
   - Verify Advanced Settings collapsible contains "Logging Settings" card
   - Auto-download daemon enable/disable and status

2. **PUR Tab**
   - Load/Save job settings (CSV, JSON, SGE formats)
   - Pipeline Settings (workers, tar options); a run started right after an edit uses the new value, and settings the app does not accept, or a start the backend refuses, leave the tab on its step with the jobs and the reason
   - Scan to Create Jobs workflow
   - Monitor active run / Prepare new run choice screen
   - Queue run when another run is active
   - A queued run is shown at the top of both job tabs, the Run Monitor and the results included, until it has started, with Discard while it waits; one that is refused, or whose API key or platform was changed, is kept there, with the reason and the buttons Start Again and Discard
   - Cancel Pipeline with a run queued: the queued run starts and goes on. A queued single job goes on after Start New Pipeline too, and until then the results of the PUR run stay
   - Cancel Pipeline while a large folder is archived: both job tabs and the status bar say that the run is still stopping, and a start is refused with that reason until it has stopped

3. **Single Job Tab**
   - Three input modes: directory, local files, remote files
   - Tar options visible only in directory mode
   - Back button between step one and step two returns without losing entered values
   - Tags typed into the template's tag field survive save and template reload
   - Submit / Queue Job workflow; Queue Job is greyed out while a run is queued
   - A job that fails shows the reason, and Try Again returns to the review step with the job; one that failed or was cancelled after its creation gives its job ID, or says to check the platform, on both pages
   - A job with Submit Mode on Create Only ends with "Job Created, Not Submitted"

4. **Job Status Tab**
   - Loads on tab activation, refreshes on return
   - Name filter narrows the list
   - "Load next" pages forward; Refresh is disabled while a page load is in flight
   - Status badges render for every terminal and in-progress state

5. **File Browser Tab**
   - Two-pane local/remote navigation
   - Four remote browse modes: My Library, My Jobs, Legacy, Trash
   - Search within My Library / My Jobs; owner filter and column sorting on Legacy
   - A search or listing failure shows an error, not an empty library
   - Upload and download operations
   - Two folders with the same name downloaded together land in two local folders, each with its folder ID in the name
   - A folder that already exists here opens a dialog that names it: Merge replaces only files whose size differs, Overwrite deletes only the folders named. Files selected beside it are downloaded as single files, which replace a local file of their name
   - A folder upload with a local folder that cannot be read shows a failed row for it and uploads the rest; one named `lost+found` is skipped by name in the Activity tab, with no row
   - A folder upload with a subfolder whose name is in Trash shows a failed row with the reason, and never "Complete"
   - A folder of an upload that is refused does not hold back the other folders and files; a dialog names it with the reason. When the destination is refused, the upload stops and the dialog names what was not uploaded
   - Delete operations with confirmation; restore/purge from Trash

6. **Transfers Tab**
   - Batch grouping with collapsible rows
   - Progress bars, speed, and ETA display
   - Cancel and retry operations; a cancelled batch reads as cancelled, not completed
   - Storage retry notices appear in the batch rows and the Activity log
   - Disk space error banner
   - Daemon auto-download batches that expand to their files, with per-row Cancel/Retry via IPC; Retry on one file retries all the job's failed files
   - Cancel All goes on after a refusal
   - A Cancel or Retry that cannot be carried out says why above the list

7. **Activity Logs Tab**
   - Log display with level filtering
   - Run history with expandable job tables

---

## Troubleshooting Tests

### Unit Tests Fail

```bash
# Clean and retry
go clean -cache
make test
```

### API Tests Fail

```bash
# Check that a key is set, without printing it
[ -n "$RESCALE_API_KEY" ] && echo "key is set"

# Test connection
./bin/v4.9.9/darwin-arm64/rescale-int config test

# Run a command with debug output
./bin/v4.9.9/darwin-arm64/rescale-int files list --verbose
```

### Common Issues

**Race Detector Warnings**:
- Check for missing mutex locks
- Verify goroutine synchronization
- Review channel usage patterns

**Memory Profiling**:
```bash
go test -memprofile=mem.prof ./internal/core/
go tool pprof mem.prof
```

**CPU Profiling**:
```bash
go test -cpuprofile=cpu.prof ./internal/events/
go tool pprof cpu.prof
```

---

## Adding New Tests

### Unit Test Template

```go
package mypackage

import "testing"

func TestMyFeature(t *testing.T) {
    // Setup
    input := "test data"

    // Execute
    result := MyFunction(input)

    // Verify
    if result != expected {
        t.Errorf("Expected %v, got %v", expected, result)
    }
}
```

Keep every test hermetic. Point `HOME` (and `USERPROFILE`, `APPDATA` and `LOCALAPPDATA`
where Windows paths are involved) at `t.TempDir()`, clear credential variables such as
`RESCALE_API_KEY`, and serve API and storage calls from a local `httptest` server. A test
must never read the developer's configuration or token, or reach the live platform.

### Download Scenarios

`internal/downloadtest/scenarios.go` holds one table of download scenarios: what is on the
platform and in the local folder before a download, and what each of six ways to download
makes of it (`jobs download`, `folders download-dir --merge`, compat `sync`, a folder and
selected files in the app, and auto-download). `TestDownloadScenarios` in `internal/cli`,
`internal/cli/compat`, `internal/wailsapp` and `internal/daemon` runs it through those front
ends and the real download engine, against a platform and storage served on the local
machine.

```bash
# All of them
go test -run TestDownloadScenarios ./internal/cli/... ./internal/wailsapp ./internal/daemon

# One front end, one scenario (a space in a name becomes an underscore)
go test -v -run 'TestDownloadScenarios/jobs_download/two_files_of_one_name' ./internal/cli
```

How to read a scenario:

- `remote` is the files on the platform. The content of each is its ID in angle brackets,
  so `out.dat=<F1>` is file `F1` saved as `out.dat`.
- `local` is what is in the folder before, with its content: `name` is a file, `name/` a
  folder, `name@` a link to a file.
- `want` has a cell for each front end: "what is in the folder afterwards → what the front
  end reports", where `…` stands for any text and `?` for any character. The CLI and compat
  mode report an exit code and the error, the app the rows of its Transfers tab, and
  auto-download the job's outcome and the reason it records. The test writes `exit 1` or
  `exit 33` for any error, so the table does not check exit codes.
- `only` names the systems a scenario is about. Scenarios for Windows and Linux are
  skipped elsewhere and run in CI.

The table pins what each front end does, differences between them included, not what it
should do. What a front end does is mostly its policy in `internal/util/paths/place.go`;
`TestDecide` beside it checks the decisions alone. When a change alters a cell, the test
prints what the front end did above what the table says. If you did not mean to change
that, correct the code and leave the table. If you did, change the cell in the same commit
and give the old and the new outcome in its message. A new way to download gets a
`FrontEnd` of its own, a cell in every scenario, and a `TestDownloadScenarios` that calls
`downloadtest.Run`.

### GUI Test Checklist

- [ ] Feature works in relevant tab(s)
- [ ] No UI freezes or deadlocks
- [ ] Progress indicators update correctly
- [ ] Error messages display properly
- [ ] Clean shutdown after operations

---

## Continuous Integration

`.github/workflows/release.yml` runs on every `v*` tag push, and when a maintainer runs
it by hand from any branch (Actions → Release Rescale Interlink → Run workflow, with a
`vX.Y.Z` or `vX.Y.Z-rc.N` version). Either way it makes a draft release; a manual run's
draft has no Linux tarball, and its tag is created when the draft is published. A
`check` job runs first and never replaces a release: a manual run stops if its version
already has a tag or a release, draft or published, so a second manual run for one
version waits for the first and then stops; a tag push whose release was already published from
the same commit builds nothing, and from another commit it stops. The release job checks
again just before it creates the draft. Then comes a `verify` gate; the platform builds
declare `needs: [verify]`, so a failing check blocks the release instead of shipping
alongside it.

**`verify`** (macos-15; Go 1.26.12 downloaded and checked against its published SHA-256,
Node.js 24.21.0 via `actions/setup-node`):

| Step | Command |
|------|---------|
| Install frontend deps | `npm ci` (deterministic, from `package-lock.json`) |
| Frontend tests | `npm run test:run` |
| Frontend lint | `npm run lint` |
| Frontend build | `npm run build` — also produces `frontend/dist`, which `main.go` embeds |
| Go vet | `GOFIPS140=certified go vet -tags fips ./...` |
| Go tests | `make test` (the FIPS-tagged suite) |

The frontend is built before the Go steps on purpose: `frontend/dist` is not in the
repository, and without it the Go build cannot load package `main`.

**Release builds in the workflow** (both gated on `verify`, then a `release` job that
needs them both):
- Windows build (portable zip + MSI, Azure Trusted Signing)
- macOS build (Apple Silicon, built with Xcode 16.2, Developer ID signed + notarized)

The Linux build runs in `.github/workflows/release-linux.yml`, in an `almalinux:8`
container, through `build/linux/build-release.sh`; it runs no test suite. Go, Node.js,
patchelf and the AppImage tools it downloads are checked against pinned SHA-256 sums, the Wails
CLI comes through `go install`, and the system packages from the AlmaLinux and EPEL
repositories through `dnf`; `ldd -r` resolves the GUI and its WebKit helper executables, and the build fails if any shipped binary
needs a GLIBC newer than 2.28. Its AppImage carries its own gate:
`build/linux/bundle-webkit.sh` copies the host's WebKit helper executables into the
AppDir with `$ORIGIN`-relative RPATHs, and `build/linux/verify-appimage.sh` then
extracts the **finished AppImage** — deliberately the image rather than the AppDir — and
fails the release before the artifact ships if the helpers are missing, not executable,
or resolve their WebKit/GTK dependencies from outside the bundle, if a bundled
library's startup code no longer points at executable code, or if the launched app's
frontend never starts.

**`.github/workflows/test.yml`** runs on pull requests and on pushes to `release/**`: the
Go suite (without the root package, which embeds `frontend/dist`) natively on
`windows-latest` and, with `-race`, on `ubuntu-latest`, with Go 1.26.12 checked against
its published SHA-256. One step in each job lists the platform-only tests by package
and fails the job unless each ran and passed: on Linux the upload-lock tests; on Windows
those and the Windows-only tests of the retired service, the per-user pipes, the tray,
drive-relative scan roots, the file names only Windows refuses, the app's Start and Stop,
and `daemon stop --force`'s process checks. A skip or a missing test fails the job. The
Linux job also fails if `gofmt` would change a tracked Go file, and lists every such file. A
third job, on macos-15, runs the `verify` job's frontend
install, tests, lint and build and then `go vet -tags fips ./...`, with Node.js 24.21.0.

To make the formatting check locally, run what the job runs. It prints nothing when every
file is formatted; `make fmt` formats them all:

```bash
git ls-files -z '*.go' | xargs -0 gofmt -l
```

**Not automated**: a macOS Go test run on pull requests (the `verify` job runs it only
for releases), and performance regression detection.
