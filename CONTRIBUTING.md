# Contributing to Rescale Interlink

**Version**: 4.9.9

Thank you for your interest in contributing to Rescale Interlink!

For complete architecture details, see [ARCHITECTURE.md](ARCHITECTURE.md).
For comprehensive feature list, see [FEATURE_SUMMARY.md](FEATURE_SUMMARY.md).

## Development Setup

### Prerequisites

- Go 1.26.12 (the version in `go.mod`, and what CI pins)
- Node.js 24 (CI pins 24.21.0; the frontend uses Vite 6 and Vitest 4)
- Wails v2 CLI v2.12.0 (matching the `github.com/wailsapp/wails/v2` require in `go.mod`)
- macOS, Linux, or Windows development environment
- Git

### Getting Started

```bash
# Clone the repository (use your fork URL if contributing)
git clone https://github.com/rescale-labs/Rescale_Interlink.git
cd Rescale_Interlink

# Install Go dependencies
go mod download

# Build the CLI only, for the current platform (use the Makefile for the proper output
# location)
make build

# Build the frontend once: the root package embeds frontend/dist
cd frontend && npm ci && npm run build && cd ..

# Run tests the way CI does (FIPS module + fips build tag)
make test
```

### GUI Development (Wails)

```bash
# Install Wails CLI (if not already installed)
go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0
# go install puts it in $(go env GOPATH)/bin (usually ~/go/bin). Put that on your
# PATH, or invoke the CLI as ~/go/bin/wails in the commands below.

# Install frontend dependencies (this is what wails.json's frontend:install runs)
cd frontend && npm ci && cd ..

# Development mode (hot reload). This build does not use the FIPS module, so the startup
# check needs the development override.
RESCALE_ALLOW_NON_FIPS=true wails dev

# Production build (macOS). GOFIPS140=certified is what the startup FIPS check tests —
# a GUI built without it exits 2. -tags fips selects the FIPS-only proxy/NTLM paths,
# so production builds need both.
GOFIPS140=certified CGO_LDFLAGS="-framework UniformTypeIdentifiers" wails build -tags fips -platform darwin/arm64
```

Use `npm ci` rather than `npm install`: it installs exactly what `package-lock.json`
pins, which is what `wails build` and CI do. `npm install` can silently move
dependencies and produce a lockfile diff you did not intend.

### Windows Without Administrator Rights

`build/windows_local_build/` keeps a portable toolchain in one folder and changes nothing
system-wide. `install-deps.ps1` downloads the pinned Go, Node.js and .NET SDK versions,
checking each against its SHA-256, plus the Wails CLI and WiX. Re-running it skips a tool
already at its pinned version and reinstalls one at another version; `-Force` reinstalls
them all. `check.ps1` vets, and with `-Test` tests, the packages CI tests (all but the
root package, so no frontend build is needed first), in FIPS mode as CI does; `dev.ps1`
runs `wails dev`; `dist.ps1` builds the unsigned distribution; and `installer.ps1`
builds the MSI.

### Line Endings

`.gitattributes` stores text files with LF line endings and checks them out that way,
whatever your `core.autocrlf` says.

## Build Requirements (CRITICAL)

**FIPS 140-3 Compliance is MANDATORY**

All production builds MUST be compiled with FIPS 140-3 support for FedRAMP compliance:

```bash
# REQUIRED: Use the Makefile for all builds (enforces FIPS and correct output path)
# Build for the current platform
make build
# Build for macOS ARM64, macOS Intel, Linux x64 and Windows x64
make build-darwin-arm64
make build-darwin-amd64
make build-linux-amd64
make build-windows-amd64
# Build all four
make build-all

# Output goes to: bin/{VERSION}/{PLATFORM}/rescale-int (rescale-int.exe on Windows)
# Example: bin/v4.9.9/darwin-arm64/rescale-int

# Production GUI build
GOFIPS140=certified CGO_LDFLAGS="-framework UniformTypeIdentifiers" wails build -tags fips -platform darwin/arm64

# Development only (not for production releases). RESCALE_ALLOW_NON_FIPS is read at
# run time, not build time, so it belongs on the run rather than on the build.
# Note: Output to bin/dev/ to avoid polluting project root
go build -o bin/dev/rescale-int ./cmd/rescale-int
RESCALE_ALLOW_NON_FIPS=true ./bin/dev/rescale-int --version
```

The build targets make the command-line program, one file per platform. The macOS ones use
cgo, for the sleep prevention in `internal/platform`, so they, and `make build-all` with
them, need a Mac with the Xcode command line tools; an Apple silicon Mac builds both. The
Linux and Windows ones need no cgo and cross-compile.

**IMPORTANT:** Never output binaries to the project root directory. The `bin/` directory is gitignored; the root is not.

`GOFIPS140=certified` selects the latest Go Cryptographic Module version that holds a
CMVP validation certificate, which is the audit-grade choice for FedRAMP. Do not
substitute `latest`, which tracks the toolchain-bundled module and may not yet be
CMVP-validated.

Non-FIPS builds will refuse to run (exit code 2) unless `RESCALE_ALLOW_NON_FIPS=true` is set. This environment variable is for development purposes only and must not be used in production.

See [Go FIPS 140-3 Documentation](https://go.dev/doc/security/fips140) for details.

## Code Style

- Follow standard Go conventions and idioms
- Run `gofmt` before committing; CI fails on a Go file it would change
- Run `go vet` to catch common mistakes
- Add comments for exported functions and types

### Formatting

```bash
# Format all code
gofmt -w .

# List the Go files that need formatting (same check CI makes; prints nothing when all is well)
git ls-files -z '*.go' | xargs -0 gofmt -l

# Check for issues (same invocation CI runs)
GOFIPS140=certified go vet -tags fips ./...
```

## Testing

All new features should include appropriate tests:

```bash
# Run the whole Go suite the way CI does
make test

# Run with coverage
make test-coverage

# Run specific package tests
go test -v ./internal/events/

# Frontend suite and lint
cd frontend && npm run test:run && npm run lint
```

`make test` is `GOFIPS140=certified go test -tags fips -v ./...`. A bare `go test ./...`
skips the files behind the `fips` build tag, so use the make target before opening a PR.

Go tests must not read from a checked-in fixture directory: `testdata/` is gitignored.
Inline fixture content in the test file and write it to `t.TempDir()`, which is what the
config tests do. Keep tests hermetic: an isolated home directory, cleared credential
variables such as `RESCALE_API_KEY`, and local test servers instead of the live platform.
Pull requests run the Go suite on Windows and Linux, a `gofmt` check on Linux, and the
frontend tests, lint and build and `go vet` on macOS (`.github/workflows/test.yml`).

One table pins what each way to download does about names and about what is already in the
folder. A change that alters one of its cells changes the table in the same commit; see
[Download Scenarios](TESTING.md#download-scenarios).

See [TESTING.md](TESTING.md) for the full test guide.

## Pull Request Process

1. **Fork the repository**
2. **Create a feature branch**: `git checkout -b feature/your-feature-name`
3. **Make your changes**:
   - Write clean, documented code
   - Add tests for new functionality
   - Update documentation as needed
4. **Test thoroughly**:
   - Run `make test`
   - Run `GOFIPS140=certified go vet -tags fips ./...`
   - Check the formatting of your Go files, as under [Formatting](#formatting)
   - Run `npm run test:run` and `npm run lint` in `frontend/` if you touched the frontend
   - Test the GUI manually if UI changes
5. **Commit with clear messages**:
   ```
   feat: Add new feature X

   - Implemented Y
   - Updated Z
   - Fixes #123
   ```
6. **Push to your fork**: `git push origin feature/your-feature-name`
7. **Create a Pull Request**:
   - Provide clear description of changes
   - Reference any related issues
   - Include screenshots for UI changes

## Commit Message Guidelines

Format: `type: subject`

Types:
- `feat`: New feature
- `fix`: Bug fix
- `docs`: Documentation only
- `style`: Formatting, missing semicolons, etc.
- `refactor`: Code restructuring
- `test`: Adding tests
- `chore`: Maintenance

## Architecture Overview

The package tree, with what each package is for, is in
[ARCHITECTURE.md](ARCHITECTURE.md#package-structure).

## Key Patterns

### Event System

Use the event bus for decoupled communication:

```go
// Publish a log line, which the GUI shows on its Activity tab
eventBus.PublishLog(events.InfoLevel, message, stage, jobName)

// Publish any other event as a value of its own type
eventBus.Publish(&events.StateChangeEvent{
    BaseEvent: events.BaseEvent{EventType: events.EventStateChange, Time: time.Now()},
    JobName:   jobName,
    NewStatus: newStatus,
    Stage:     stage,
})

// Subscribe to events
ch := eventBus.Subscribe(events.EventStateChange)
```

### Thread Safety

- UI updates must be thread-safe
- Use mutexes appropriately but avoid deadlocks
- In Wails, use the event bridge to communicate with frontend
- Release a lock before calling into another component

### Commands, Errors and Start-Up

- A new CLI command reads only flags unless it sets `Args`; one that reads arguments is also
  listed in `internal/cli/stray_args_test.go`. In a help text or a guide, put a comment on a
  line of its own, never behind a command: interactive zsh and `cmd.exe` pass it on as
  arguments, which the command then refuses.
- Give an error that is the user's to act on a type rather than wording to match:
  `reporting.UsageError` for a refusal of what was asked for, or an error that
  `ClassifyErrorClass` knows (`internal/reporting/classifier.go`), such as
  `validation.ErrRefusedTarget`. Interlink offers no error report for either.
- Logging, rate limit notices, rate limit sharing and the memory limit are set up in one
  place, `startup.Init` (`internal/startup`), for the CLI, `daemon run`, compat mode and the
  app. What one of them does differently is a field of `startup.Options`.

### Wails GUI

- Go bindings in `internal/wailsapp/`
- Frontend React code in `frontend/src/`
- State management via Zustand stores
- Event bridge connects Go EventBus → Wails events → React stores
- Build with: `GOFIPS140=certified wails build -tags fips -platform <target>` (on macOS with
  the `CGO_LDFLAGS` shown under [GUI Development](#gui-development-wails))

### Frontend Development

```bash
# Start development server with hot reload
RESCALE_ALLOW_NON_FIPS=true wails dev

# Lint frontend code (CI runs this with --max-warnings 0, so warnings fail)
cd frontend && npm run lint

# Run the vitest suite once
cd frontend && npm run test:run

# Build frontend only (runs tsc, then vite build)
cd frontend && npm run build
```

## Debugging

```bash
# Run any command with debug output. The CLI prints its log lines to the terminal
# (`daemon run --log-file` also writes them to a file).
rescale-int --verbose files list

# The GUI's log, interlink.log, and the log of a daemon started from the app or the
# tray, daemon.log, are written to:
#   macOS/Linux: ~/.config/rescale/logs/
#   Windows:     %LOCALAPPDATA%\Rescale\Interlink\logs\

# Test profiling for specific packages
go test -cpuprofile=cpu.prof -memprofile=mem.prof ./internal/transfer/
go tool pprof cpu.prof
```

## Documentation

Update documentation when:
- Adding new features
- Changing behavior
- Fixing significant bugs
- Updating dependencies

## Questions?

- Check existing issues
- Review the README.md
- Contact the maintainers

## License

By contributing, you agree that your contributions will be licensed under the MIT License.
