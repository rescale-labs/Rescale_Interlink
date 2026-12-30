# Release Notes - Rescale Interlink

## v4.9.9 - December 30, 2026

### Before you upgrade

Most of this release is fixes, but some of them change what a script or a routine sees.

- **Windows: auto-download no longer runs as a Windows service.** It runs in your own
  session, and the tray starts it when you sign in if it is enabled. A service installed by
  an earlier version removes itself. If you used the service, see
  [Windows: auto-download runs in your session](#windows-auto-download-runs-in-your-session).
  Auto-download that an earlier version started must be ended before this version can
  start it; see [Windows](#windows).
- **Windows: the installer ends your running Interlink without asking** when it upgrades: the
  app, the tray, auto-download and any `rescale-int` command, with the transfers they are
  running. Let transfers finish first. It starts nothing afterwards: open Interlink, or sign
  out and in again, to start the tray and, if it is enabled, auto-download.
- **macOS and Linux: end auto-download that was started from the command line.**
  Auto-download that v4.9.8 started with `daemon run` and without `--ipc`, in the
  background or not, leaves no record that this version can find: `daemon status` reports
  no daemon, and starting auto-download adds a second one on the same jobs and folder. End
  the earlier process before you start auto-download with this version. `ps ax | grep
  rescale-int` lists the Interlink processes that are running; the earlier auto-download is
  the one whose command line holds `daemon` and `run`. Auto-download started from the app is
  found and stopped as before, but it goes on running the earlier version's program although
  the Setup tab shows the new one: click **Stop Auto-Download**, then **Start Auto-Download**,
  once after the upgrade.
- **Linux: the minimum is now GLIBC 2.28** (Red Hat/Rocky/Alma 8, Debian 10, Ubuntu 20.04
  or later). Ubuntu 18.04 is no longer supported.
- **Auto-download names job folders after the job, and tags jobs differently.** A job's
  folder is now its name, with the job ID in a `.jobid` file inside it; a folder an earlier
  version made for the job is reused. A downloaded job is tagged `autodownload:done`
  instead of `autoDownloaded:true`, and the default tag for `Conditional` jobs is
  `autodownload` instead of `autoDownload` where `daemon.conf` records none. Update every
  computer that downloads the same jobs: v4.9.8 does not know the new tags, so a computer that
  stays on it downloads again each job another one has downloaded. See
  [Auto-download](#auto-download-workspace-folders-several-computers-job-named-folders).
- **Leftover upload locks from v4.9.8.** A pre-encrypted upload (`--pre-encrypt`) that
  v4.9.8 did not finish (crash, kill, power loss) can leave `<file>.upload.lock` beside
  the source file. v4.9.8 did not record which machine wrote a lock, so v4.9.9 cannot tell
  whether its owner is still running, perhaps on another machine that shares the folder.
  It uploads that file without resume, as a separate upload, and names the lock:

  `Uploading <name> without resume, because its upload lock could not be taken: upload of <file> is locked by PID <n> on host unknown as user unknown since <time>; if that upload is not running, delete <file>.upload.lock to release it. If no other upload of <name> is running, delete <file>.upload.lock so that later uploads of it can resume.`

  When no transfer of that file is running on any machine that can reach the folder,
  delete the lock file the message names. Delete only the `.upload.lock` file. To find
  such locks in advance, run `find <folder> -name '*.upload.lock'` on macOS or Linux, or
  `Get-ChildItem -Path <folder> -Recurse -Filter *.upload.lock` in PowerShell on Windows.
  A lock that an interrupted v4.9.9 upload leaves is cleared by the next upload of that
  file on the same machine once Interlink can tell that its owner has exited; on macOS, one
  left across a reboot needs the same check and deletion.
- **Files uploaded with `--pre-encrypt`.** If you used `--pre-encrypt` with v4.9.8 or earlier
  for a file of 1 GB or more, or for a file on a network drive, download that file and compare
  it with your original, or upload it again. See
  [Upload integrity](#upload-integrity-and-very-large-transfers).
- **`upload` asks about duplicates.** At a terminal, `rescale-int upload` now asks how to
  handle files that are already on Rescale, as `files upload` does; it used to upload without
  asking. In a script you start from a terminal, add `--no-check-duplicates` to keep the
  earlier behaviour.
- **Exit codes.** These now exit 1 (most used to exit 0):
  - `folders upload-dir` and `pur run` when any item failed, and choosing Abort at a
    prompt, which now stops the batch, except in `files download` (see
    [Known limitations](#known-limitations)); a local folder `folders upload-dir` cannot read
    counts as failed, where it was left out without a word, except a folder the system
    keeps for itself on a volume, such as `lost+found` or `System Volume Information`,
    which is named as skipped;
  - `folders upload-dir` when the folder it uploads is gone as its scan starts or ends, and
    when the platform does not confirm that the file on Rescale that **Overwrite** replaces is
    deleted, so that both may be there;
  - a cancelled `files download`, `jobs download`, `files upload`, `folders upload-dir`
    or `folders download-dir`, and a cancelled `pur run`, `pur resume` or
    `pur submit-existing --jobs-csv` (see [PUR pipeline fixes](#pur-pipeline-fixes));
  - `folders download-dir` when a file conflict could not be resolved, and any download
    that refused a file name (see [Downloads](#download-integrity-and-safe-file-names));
  - `jobs watch` when a job's last download pass failed or was cancelled;
  - `automations list` when the platform answers with an HTTP error, such as 401 or 403; a
    404 still lists no automations;
  - every command outside compat mode that reads only flags, when its command line carries
    anything else, such
    as the second file of `--files a.dat b.dat` or of an unquoted `--files *.dat`, or the
    `false` of `--overwrite false` (write `--overwrite=false`); such arguments used to be
    passed over, so the job got the first file only and the flag stayed on;
  - a mistyped subcommand, such as `jobs downlaod`, which used to print the group's help;
  - `daemon run --once` when its scan failed: the jobs, or the workspace folders, could
    not be listed;
  - `daemon stop` when the daemon is still running 10 seconds after the request, and when
    a daemon it finds does not answer and `--force` is not given.

  Compat mode's `submit -E` now exits 33, rescale-cli's error code, when the job ends
  Stopped or Force Stopped; it used to keep polling. Its `sync -d` and `sync -n` exit 33
  when a job's last download pass failed, as a plain `sync` does; they used to exit 0. Its
  `download-file -j` exits 33 for a file named with `-f` also when the job, or the run given
  with `-r`, has no files at all; it used to exit 0 without the file.
- **Commands that now refuse instead of guessing:**
  - destructive confirmations without a terminal fail and name `--confirm` (they printed
    "Cancelled" and exited 0), and `config init` refuses to run without a terminal;
  - `files delete` takes IDs only through `--fileid`, and the `jobs` commands refuse
    `--job-id` together with `--id`, which is the same flag;
  - `jobs download` refuses `-o/--output` for a whole job (use `--outdir`), and
    `--max-concurrent` outside 1–20 on every command that has it (`-m 32` used to run);
  - `jobs download --file-id` refuses the batch-only flags and a directory `--output`;
  - a foreground or `--once` `daemon run` refuses while another daemon is running;
  - `daemon run`, and Start in the GUI and the tray, refuse a `daemon.conf` whose
    `download_folder` is not an absolute path or whose `max_concurrent` is outside 1–20,
    0 included, and `daemon config set` refuses a relative folder, a `max_concurrent`
    outside 1–20, and a true/false setting given anything but true/false, yes/no, on/off
    or 1/0, in any case (`True` and `on` used to store false);
  - `daemon run` stops with an error when its `--log-file` names a directory or cannot be
    opened for writing; it used to run without that log, or rename what was there;
  - `pur run`, `pur resume` and a PUR run in the app refuse, before the run starts, two
    common input files that would be uploaded under one name, naming both; v4.9.8
    uploaded both;
  - a Single Job with an **Add Folder** entry that is, or holds, a folder Interlink cannot
    read fails before anything is uploaded, naming that folder; the job used to run without
    the files in it;
  - `jobs submit --script`, compat mode's `submit` and loading an SGE script in the app
    refuse, naming its line, a directive Interlink cannot carry out and a value that does
    not fit, such as `#RESCALE_WALLTIME twelve`, a count of 0 or
    `#USE_RESCALE_LICENSE yes`; such a line used to be ignored or overridden by a default;
  - loading an SGE script in the app refuses a `#RESCALE_ENV_<NAME>` line, and a
    `#USE_RESCALE_LICENSE` line that turns the Rescale license on, where it used to drop
    them; `jobs submit --script` takes both;
  - `pur run`, `pur resume` and `pur submit-existing` refuse a state file whose saved job
    names differ from the jobs CSV's, as after rows were renamed or moved, or with another
    batch's state file (see [PUR pipeline fixes](#pur-pipeline-fixes));
  - the same three commands refuse a `--state` file that is not a state file, such as the jobs
    CSV or a state file a spreadsheet program saved with semicolons, and leave it as it is;
    it used to count as one that records none of the jobs, and the run then replaced it;
  - `pur submit-existing --ids` refuses a list that names no job, as an unset script variable
    gives; an empty one used to create jobs from the default `jobs.csv`;
  - `pur plan --validate-coretype` refuses a core type that is not active, which the
    platform would refuse as it creates the job;
  - a download refuses a file or folder name that holds a control character and, on
    Windows, one Windows cannot hold, such as a name with a colon;
  - saving a jobs CSV or `config.csv` first writes `<file>.tmp` in the same folder, so it
    fails in a folder that allows no new files, and it refuses a link or a folder of that
    name.
- **Existing files are handled differently.** A download that keeps the files it finds
  (`jobs download`, `files download --skip`, `folders download-dir --merge`, compat mode and
  **Merge** in the app) keeps a local file only when it has the size of the one on Rescale. It
  replaces any other, such as one you edited, where v4.9.8 kept every file. The local file
  can be removed before the new one has arrived, so if that download fails, neither may be
  left: keep a copy of a file you edited.
  `folders upload-dir --sequential --merge-folder-conflicts` skips the files that are already
  on Rescale, as the default mode does; it used to upload each again beside the first. Compat
  mode's `sync -n` applies `-f`, `--exclude` and `-s`, which it used to ignore, so it
  downloads only the files they let through.
- **Job scripts run as written.** In `jobs submit --script` and compat mode's `submit`, a
  bare `#USE_RESCALE_LICENSE` line now turns the Rescale license on; it used to be
  ignored. Compat mode's `submit` reads a script written for rescale-cli,
  `#RESCALE_NAME=job1` and the rest, as rescale-cli does, where it used to run it as
  "Unnamed Job" on the default core type with one core for 48 hours; in that spelling
  `#RESCALE_CORES=8` asks for 8 cores, while Interlink's `#RESCALE_CORES emerald` still
  names the core type. `jobs submit --files` adds its uploads to the input files a
  `--job-file` or a script names, instead of replacing them. The tags a script
  (`#RESCALE_TAGS`) or a job file (`tags`) gives now reach the job, so tag-based
  auto-download can pick it up. A job script's
  `#RESCALE_PUBLIC_KEY` and a job file's `publicKey` now reach the platform, which does
  not take Ed25519 keys: such a script or file is refused before anything is uploaded. Use
  an ECDSA or RSA key. See [Compat mode](#compat-mode-reads-rescale-clis-job-scripts).
- **Some file names change.** The archive PUR uploads for a run folder has a name that
  starts with its row's number, `1_<parent>_<folder>_<hash>.tar` where it was
  `<parent>_<folder>_<hash>.tar`. With `tar_compression` set to `gzip` both end in
  `.tar.gz`. A command that unpacks the archive itself (`NoDecompress`) should match it by
  pattern, such as `*.tar`, or `*.tar.gz` with gzip compression. `folders download-dir`,
  the app and auto-download now save files of one name in one folder as `jobs download`
  does, each with its file ID in its name, `out_<file ID>.dat` for `out.dat`. On macOS and
  Windows every download outside compat mode does the same for names that differ only in
  upper and lower case. In the app, folders of one name selected together, such as two jobs
  called `cfd-run`, each download into a folder with the folder's ID in its name,
  `cfd-run_<folder ID>`. See [Downloads](#download-integrity-and-safe-file-names).
- **Some messages change.** The error of `folders download-dir`, which was
  `some files failed to download`, goes on with `: <count> failed, the first: <reason>`.
  The error of a job that auto-download could not finish, such as
  `1 failed + 0 cancelled of 3 files`, goes on with `; first failure: <file>: <error>`. The
  refusal of `pur plan --validate-coretype` reads
  `core type "<name>" is not one of the platform's active core types`, where it read
  `invalid core type "<name>"`. When the platform refuses the list of core types or of
  software, the error says `list core types failed` or `list analyses failed`, where it said
  `get core types failed` or `get analyses failed`. `pur scan-files --json` prints
  `"Jobs": []` when it skipped every matched file, where it printed `"Jobs": null`. The
  summary of `folders upload-dir` counts the links and other entries it left out as
  `Entries skipped`, and the scan of `--sequential` as `Entries (skipped)`; they were
  `Symlinks skipped` and `Symlinks (skipped)`, both with `--sequential` only. The summary of
  `folders download-dir --dry-run --merge` counts a local file of another size as
  `Would overwrite: … (already exist with another size)`, no longer under `Would skip`, and one
  the download would refuse as `Would fail`. Where a state file records jobs as done,
  `pur run`, `pur resume` and `pur submit-existing` print one more line on standard error
  before they start: `<n> of <m> job(s) are recorded as done in <state file> and will not be
  created again. If this is a new batch, give it a --state file of its own.`
- **Interlink limits its own memory.** The CLI, the app and auto-download aim to stay within
  about 3 GB on macOS and Linux, and on Windows within the physical memory that is free when
  they start. A process that needs more still gets it, and spends more processor time. To
  choose another limit, set `GOMEMLIMIT`, for example to `6GiB`; `off` removes it.
- **Transfer diagnostics are hidden by default.** They could corrupt the progress bars.
  Add `--verbose` (or `--debug`, or set `RESCALE_DEBUG`) to see them; rate-limit and
  retry notices are always shown, except storage retries in a PUR batch. Please include
  `--verbose` output when you report a problem.
- **File-scan mode uploads only each job's own files.** Data every job needs now belongs in
  `--common-input-files`, which uploads it once for the batch.
- **The auto-download daemon is stricter.** A failed job is retried after 5, 10, 20 and
  then 30 minutes, and after five failures it is held until `daemon retry` releases it. A
  job whose output list contains a file name Interlink refuses (see
  [Downloads](#download-integrity-and-safe-file-names)) counts as a failed attempt;
  `jobs download` refuses only that file.
- **New files Interlink may leave beside yours:** `<file>.upload.lock` and
  `<file>.upload.resume` beside an upload's source (the resume record is kept up to seven
  days after a failure or cancel), `<file>.encrypted` and
  `<file>.encrypted.download.resume` beside a download that is running, failed or was
  cancelled, when the file is in the legacy format (one that Interlink's default upload
  did not write), `<file>.partial` while a file uploaded by Interlink v3.0 or v3.1
  downloads, `<file>.corrupt` for a download that failed its size or checksum check,
  `<jobs CSV>.tmp` while a jobs CSV is saved (its folder needs write access),
  `.rescale-int-<hash>/` for PUR archives next to the input folders (that folder needs
  write access), `daemon.pid.lock` and `daemon-state.json.lock` beside the daemon's PID
  and state files, and a `.jobid` file in each job folder auto-download creates.
- **S3 transfers ignore your AWS environment.** They use only the settings the Rescale
  platform supplies. `AWS_CA_BUNDLE` (which made S3 transfers fail), `AWS_ENDPOINT_URL`,
  AWS profiles and shared config files no longer affect them.
- **Removed:** the Org Code field of the job template (stored values are still honoured;
  see [Job template](#job-template-project-picker-and-coretype-aware-core-stepper)); the
  app's `--mesa-doctor` option (see [Windows](#windows)); and on Windows the service
  controls in the app and the tray, and the `service install`, `start`, `stop`, `status`
  and `install-and-start` commands, which now exit 1 with a message saying that
  auto-download runs from the Interlink app or with `rescale-int daemon run`.
- **The next steps `config init` prints are quoted for macOS and Linux shells.** In Windows
  `cmd.exe`, replace the single quotes around a path with double quotes. The command
  `pur doe` prints is not quoted: put quotes around a file name that holds a space.
- **Going back to v4.9.8.** Before you return to v4.9.8:
  - end auto-download that this version started: v4.9.8's `daemon run` starts a second
    one beside it;
  - run `pur resume --dry-run --jobs-csv <jobs CSV> --state <state file>` with this version
    for every batch you mean to continue, and check the platform for each job it lists
    under `Could not be confirmed as created`. If one of them is there, finish that batch
    with this version: v4.9.8 does not know that record, takes each of those jobs as not
    yet created and creates it again;
  - expect auto-download to fetch jobs again: v4.9.8 looks only for the `autoDownloaded:true`
    tag, so it downloads once more every job this version downloaded that completed within
    the last `lookback_days` (7 by default). To keep it from a job, add that tag to the job
    first;
  - last, on Windows, if you used the installer, uninstall this version: the v4.9.8 installer
    does not install over a newer version. Uninstalling keeps your settings.
- **From a version older than v4.9.4**, these apply too:
  - an `api_key` or `proxy_password` row in `config.csv` is ignored, with a warning: give
    the key in `RESCALE_API_KEY` or a token file, and the proxy password when asked;
  - only the six Rescale platform addresses are accepted (see
    [Manual Configuration](CLI_GUIDE.md#manual-configuration));
  - a download whose checksum does not match fails; `--skip-checksum` turns that into a
    warning;
  - `hardware list` shows only active hardware types unless you add `--all`;
  - on Windows, the token file and `config.csv` move from `%APPDATA%\Rescale\Interlink` to
    `%LOCALAPPDATA%\Rescale\Interlink` when the app or auto-download first starts.

### Security

Security hardening in credential handling, file handling, Windows auto-download and the
release process.

### DOE parameter sweeps in PUR (`pur doe`, GUI sweep builder) (#66)

One base job can now be expanded into a design of experiments — one Rescale job per
design point — from either the CLI or the PUR tab. Feature and documentation contributed
by @ctusa-rescale ([PR #66](https://github.com/rescale-labs/Rescale_Interlink/pull/66));
review fixes by the maintainers.

Each case's values are rendered into the **job's command line** rather than passed as
environment variables, so the configuration of every case is visible on its Rescale job
page:

```
template:  starccm+ -param alpha {{alpha}} -param beta {{beta}} -load input.sim
case 1:    starccm+ -param alpha 10 -param beta 15 -load input.sim
```

Parameters and `{{token}}`s are validated against each other in both directions: a swept
parameter whose token is not in the command (a token used only in the job-name or tag
template does not count), and a token with no matching parameter, are both errors
rather than silently wrong jobs. An unknown token in the job-name or tag template is
an error too, and a token that survives substitution anywhere is fatal rather than
shipped as literal text. A rendered command over 32 KiB or a job name over 128 bytes is
refused before anything is submitted.

Eight designs are available — full factorial, one-factor-at-a-time, Latin hypercube,
Sobol, Monte Carlo, central composite, Box-Behnken, and explicit cases from a CSV. The
randomized samplers (Latin hypercube and Monte Carlo) take a `--seed`, so the same seed
reproduces the same sweep; Sobol is a deterministic low-discrepancy sequence and is
unaffected by the seed.

Per-case job names and Rescale job tags come from templates that may use any parameter
token plus `{{__base}}` and `{{__index}}`, which makes a sweep filterable on the platform
by the values that produced it.

Because every case in a sweep shares one input deck, a sweep never zips a working
directory. `--base-file-ids` (Shared Input File IDs in the GUI) points every case at an
already-uploaded deck; leave it unset and the deck is supplied once at run time with
`pur run --common-input-files`. Either way it transfers once for the whole sweep instead
of once per case. A generated sweep is an ordinary jobs CSV, so it runs through the
existing `pur run` / `pur submit-existing` pipeline with resume, state and monitoring
unchanged. The command `pur doe` prints for running the sweep names a state file of the
sweep's own, the output's name with `.state` in place of `.csv`, and a note says so when
that file already exists: a run with an earlier run's state file skips every case it
records as done. `--cases-csv` gives the cases itself, so `pur doe` refuses it together with
a `--method` other than `explicit`.

In the GUI, **PUR → Create Parameter Sweep** builds the sweep with a live case preview,
showing the case table, the first case's rendered command and tags, and any validation
problems before anything is submitted.

### Per-file commands in PUR file-scan mode (`pur scan-files`, GUI Job Source → Files)

Scanning a tree for input files now renders **each job's command from its own file**, instead of giving every job the template's command verbatim. Contributed by @ctusa-rescale as part of [PR #66](https://github.com/rescale-labs/Rescale_Interlink/pull/66); review fixes by the maintainers.

```
template:   abaqus job={{base}} input={{file}} cpus=8
case1.inp:  abaqus job=case1 input=case1.inp cpus=8
case2.inp:  abaqus job=case2 input=case2.inp cpus=8
```

Five tokens are available in both the command and the job name: `{{file}}`, `{{base}}` (the stem), `{{ext}}`, `{{dir}}` and `{{index}}`. A misspelled token fails the scan with a message naming it, rather than submitting a batch of jobs carrying a literal `{{bse}}` on their command lines. Two files that render to the same job name fail the scan too: a job name is the identifier progress and state are tracked by, so a duplicate would misroute one job's updates onto the other. That message names both files by folder and file name — `case1/model.inp` and `case2/model.inp` under a bare `{{base}}` — and suggests adding `{{index}}` or `{{dir}}`, or `{{index}}` alone when the name already uses `{{dir}}`. A job name with no tokens keeps the existing `Name_1` / `Name_2` numbering, so existing setups are unchanged. The same command and name length limits apply as in a sweep.

Each job also uploads **only its own files** now — its primary file plus the secondary files resolved for it — flattened into its working directory, instead of the whole containing folder. Secondary patterns that reach outside the primary's folder (`../meshes/*.cfg`) are therefore uploaded rather than validated and dropped, and jobs sharing a folder no longer overwrite each other's archive, which previously surfaced as `upload incomplete: received 1 of 9 parts`. A secondary pattern that resolves to the primary file itself is dropped rather than listed twice, and two different files that would flatten onto one name skip the job at scan time with both paths named. Data genuinely shared by every job still belongs in `--common-input-files`, which uploads it once for the batch.

The per-job file list survives the `scan-files` → `jobs.csv` → `pur run` round trip through a new semicolon-separated `LocalInputFiles` column; jobs CSVs written before it still load. A path the column cannot carry, such as one containing a semicolon, is refused when the CSV is written, naming the job and the path. `pur scan-files` leaves the `LicensesPerJob` and `SSHPort` columns empty when they are not set, instead of writing `0`.

In the GUI, **Job Source → Files** lists the five tokens and what each one resolves to beside the file pattern, and the scan results name every file it declined to turn into a job, with the reason and its path from the scan root. **Include hidden directories** appears only for a folder scan, since a file scan does not read it.

- A primary pattern can use `**` to match any number of folders, so `**/vasprun.xml` finds every `vasprun.xml` under the root, at any depth. Such a search matches files only, skips hidden folders and does not follow links to folders. When a bare pattern such as `*.xml` finds nothing, the error suggests `**/*.xml`. **Recursive scan** in a file scan, or `pur scan-files --recursive`, does the same for a pattern without `**`: `*.xml` is searched as `**/*.xml`. To search a hidden folder, make it the scan root. (#69)

### PUR uploads can target a folder and carry file tags

`pur run` and `pur resume` accept `--folder` (created if missing), `--folder-parent`, and
`--file-tags`, so a batch's uploads can be collected in one Rescale folder and tagged as a
set. The PUR tab carries the same upload-folder and file-tag fields. Contributed by
@ctusa-rescale as part of [PR #66](https://github.com/rescale-labs/Rescale_Interlink/pull/66).

### `--extra-input-files` renamed to `--common-input-files`

The flag that uploads a file once and attaches it to every job is now
`--common-input-files`, with `--decompress-common` alongside it; the GUI label matches.
The old `--extra-input-files` and `--decompress-extras` names still work as hidden aliases
but emit a deprecation warning, and passing both a flag and its alias is an error.
Contributed by @ctusa-rescale as part of
[PR #66](https://github.com/rescale-labs/Rescale_Interlink/pull/66).

### PUR common input files: several files, folders and library files (#68)

The PUR tab's **Common Input Files** gains **Add Files**, which takes several files at
once, **Add Folder** and **Browse Rescale Library**, and lists the entries as Single Job
does, with a remove button for each and **Clear All**. The text field stays, for typed
paths and `id:<fileId>` references. `pur run` and `pur resume` take a folder in
`--common-input-files` too.

- A folder adds every file under it, leaving out files and folders whose names start
  with `.`; such a file listed by name is included. Each file is uploaded once, under its own name, and
  attached to every job, and `--decompress-common` applies to it as to any listed file.
- The entries are checked before the run starts, before anything is created or
  uploaded, and by `--dry-run` too: a path whose file information cannot be read, a
  special file, an empty folder, a folder that is, or holds, one Interlink cannot read, an
  `id:` with no file ID, and two files that would be uploaded under one name are refused,
  naming them. A folder used to fail the run after it had started, with
  `cannot upload a directory`.
- A folder given as a link is followed, in Single Job's **Add Folder** too, which used to
  fail it with `cannot upload a directory`.

### PUR pipeline fixes

- A scan root whose name contains `[`, `]`, `?` or `*` was joined into the file pattern, so
  a root such as `proj [v2]` silently scanned its sibling `proj v` and would have uploaded
  the wrong project's decks as a success. Every scan now matches the pattern inside the
  root, and a pattern that is absolute or escapes the root is an error.
- A job that would run with no inputs at all — no directory, no per-job files and no
  common files — is refused with an error naming it. `submit-existing` keeps its bypass,
  since its inputs are already on Rescale. A job already created is not checked again, so
  a `pur resume` without `--common-input-files` leaves finished jobs finished.
- `pur run`, `pur resume` and `pur submit-existing` match a state file to the jobs CSV by
  row number, and stop before any work when a saved job name differs from the name in its
  row; `pur resume --dry-run` does the same. The message names the state file, the first
  such row and both names, and says what to do: give another batch its own
  `--state <a new file>`, or put the rows of this batch's CSV back as they were. Batches
  whose jobs have the same names cannot be told apart, so use one state file per batch. The
  three commands say on standard error, before they start, how many of the jobs the state file
  records as done.
- A `--state` file that is not a state file, such as the jobs CSV or a state file saved again
  with semicolons, is refused and left as it is. The jobs CSV used to be replaced with the
  run's state, and a state file with semicolons read as empty, so that a finished batch was
  created a second time.
- `pur submit-existing --ids` refuses a list that names no job, unless `--jobs-csv` is given
  too. With an empty list it used to go on with the default `jobs.csv`.
- Two rows of a jobs CSV that run the same folder, for example with different commands,
  each build and upload an archive of their own, so both jobs run.
- Iterating a command's numbered names (`--iterate-command-patterns`, and the app's
  folder scan) gives each name it detects the run's number (`--command-pattern-test`
  shows which) and keeps the rest of the command as written, accented and other
  non-ASCII characters included.
- The jobs CSV gains columns for automations, input file IDs and the SSH fields, and a
  scan that builds no jobs no longer writes an empty file over a good one. In the GUI, the
  **Export CSV** refusal is shown beside the button instead of disappearing into the
  console.
- A run in which every job failed is reported as failed from every GUI entry point, and
  the GUI offers an error report when every job failed on the server.
- `pur run`, `pur resume` and `pur submit-existing` print each failed job and its reason
  at the end of the run, on stderr, without `--verbose`: up to ten, or all of them with
  `--verbose`.
- On Windows, GNU tar read the drive-letter colon in an absolute path as a remote host
  and failed with "Cannot connect to C:"; the archiver now passes `--force-local` when it
  detects GNU tar. Contributed by @ctusa-rescale. A job folder whose name starts with
  `-` is passed to tar safely.
- A batch stages its archives in a directory of its own under the input files' common
  parent (`.rescale-int-<hash>/`, keyed by the batch's state file), so two batches over
  one deck do not overwrite or delete each other's archives. A batch with nothing to
  archive (`submit-existing`, or jobs that only reference uploaded files) creates no
  staging directory, and a batch whose inputs share nothing below a drive or volume root
  stages in your cache folder (`~/Library/Caches/rescale/staging` on macOS,
  `~/.cache/rescale/staging` on Linux, `%LOCALAPPDATA%\rescale\staging` on Windows).
- The pipeline stops an item when a checkpoint cannot be written before an irreversible
  step. `pur run` without `--state` keeps its state in memory and says once, before it
  starts, that the run cannot be resumed.
- `pur run`, `pur resume` and `pur submit-existing` refuse a jobs CSV whose `Submit`
  column holds an unrecognised value, naming the row and the value, instead of silently
  creating the jobs without submitting them; a `tar_workers`, `upload_workers` or
  `job_workers` value below 1 in `config.csv` is refused before any work instead of
  stalling the run or crashing it. GUI runs apply the same checks.
- `pur scan-files` and `pur make-dirs-csv` write absolute paths into the jobs CSV, so it
  works from any folder; they could write paths relative to the folder the scan ran in,
  which pointed elsewhere when the CSV was used from another folder. `make-dirs-csv`
  writes a run folder that is a symbolic link as the folder it points to, and
  `--validation-pattern` now looks inside such a folder.
- `pur make-dirs-csv`, `pur scan-files`, `pur doe` and the app save a jobs CSV whole or not
  at all: a save that cannot finish, on a full disk for example, reports its error and
  leaves the earlier file. It could leave a cut-off CSV and report success. A read-only
  jobs CSV is refused with a message that says to make it writable.
- `pur plan --validate-coretype` accepts only the core types the platform has active, and
  its refusal names similar ones and `rescale-int hardware list`, which shows them all. It
  used to accept inactive ones.
- `make-dirs-csv` names each directory it skips, with the reason: one without a file
  matching `--validation-pattern`, or a `--part-dirs` project without the `--run-subpath`
  folder. Its final line counts them. It used to drop them silently. A `--part-dirs` folder
  that holds no folder matching `--pattern` or, without `--run-subpath`, one that does not
  exist, is still left out without a message: check the number of jobs it reports.
- `pur scan-files --json` prints only the JSON on standard output; if the scan fails,
  standard output is empty and the command exits 1.
- `pur scan-files` says so when the `--root` folder does not exist.
- A jobs CSV, a `--cases-csv` file and a `--job-file` that start with a byte order mark,
  as Excel's "CSV UTF-8" writes, load.
- `pur resume --dry-run` counts each job at the step the resume itself would start it at.
  A created job whose row does not ask for a submit counts as complete, where it was
  counted under `Need submit`; a job without an archive of its own, such as one whose
  input files are already on Rescale, is counted by the step it needs instead of under
  `Need tar`; and a job with an archive whose submit failed is counted on a line of its
  own, `Submit failed`, since a resume does not submit it again.
- When Ctrl-C stops a running pipeline in `pur run`, `pur resume` or
  `pur submit-existing --jobs-csv`, it prints `Cancelled: N of M job(s) finished, K did
  not` instead of the success line, after naming jobs left failed or unconfirmed, and
  exits 1 with `Error: run cancelled: context canceled`, where it exited 0; a cancel
  that had already failed the run keeps that run's own error, as before. A submit the
  cancel cut off stays pending, and the next resume submits it. After **Cancel
  Pipeline**, the app's activity log ends `Pipeline stopped by user` instead of
  `Pipeline completed successfully`.
- `pur run` and `pur resume` print each job's ID as it is created
  (`✓ <job name>: created job <ID>`) and, at the end, the IDs of the common input files,
  which no state file records; neither needs `--verbose`.
- A resume that creates a job whose creation had failed records it as created, without
  the old failure.

### Linux GUI: blank window fixed (#31)

The Linux AppImage bundled WebKit's library but relied on the host system for WebKit's
helper executables (`WebKitWebProcess`, `WebKitNetworkProcess`). On hosts where the two
didn't match — or the helpers didn't exist — the GUI launched to a blank window. The
AppImage now ships the helper processes and WebKit's injected bundle alongside the
library, and the bundled library loads only those copies. If `LD_LIBRARY_PATH` makes the
AppImage use the host's WebKit instead, that WebKit keeps its own helpers. The blank
window was not a graphics problem: the GUI renders on machines without a GPU.
The input-method cache is also regenerated inside the bundle, removing a cosmetic ibus
warning at startup.

### New Job Status tab (#62)

A new **Job Status** tab lists your Rescale jobs with their current status, newest first,
fifty at a time with on-demand paging. Contributed by @hjung-rescale
([PR #62](https://github.com/rescale-labs/Rescale_Interlink/pull/62)).

### File Browser: search, owner filtering, and sorting (#65)

The File Browser's remote pane can now search folder contents by name in My Library, My
Jobs, and Legacy views. Legacy view additionally gains an owner filter (mine / shared
with me / all) and server-side sorting by name, size, or created date from the column
headers; the other views keep their existing client-side column sorting. Contributed by
@jbeardslee-rescale ([PR #65](https://github.com/rescale-labs/Rescale_Interlink/pull/65));
the maintainers added paging of search results through the full result set.

A failed listing is reported as an error instead of shown as an empty folder or library,
in My Library and My Jobs as in Legacy. In My Library and My Jobs, a search that finds
nothing says "No files match your search." A search or a Refresh made right after
opening a folder, clicking a breadcrumb or switching views acts on the folder the
breadcrumb names, which shows that folder at once.

### Transfers: cancellation and status accuracy (#24, #27, #28)

- Cancel and Cancel All now stop queued and in-flight work promptly. **Cancel All** is
  shown while one of the app's own transfers is active, and cancels auto-download's
  transfers too; when only auto-download is transferring, use **Cancel** on its rows.
- Cancelled batches show **Cancelled** end to end — including batches cancelled before
  their folder scan registered any files, which previously showed Completed.
- Local filesystem errors and user cancellations no longer raise the error-report modal.
  Neither does a Single Job whose selected paths hold no files, nor a file a folder
  download refuses, for its name or because, without the Input/Output split, an Output
  file has its place.
- A newly queued transfer appears in the Transfers tab promptly. The tab's poll no longer
  stacks requests when one runs long, and paging a large batch's rows no longer copies
  the whole batch while holding up progress updates.
- A row carrying an error survives until **Clear Completed** acknowledges it, and that
  button appears for a finished folder scan even when no file was queued. Clearing waits
  for the result before the list refreshes.
- The row of an auto-download shows its file count and reads **Complete** when done, where
  it showed "NaN". Two auto-downloaded files that fail for lack of disk space no longer
  replace the tab with an error page; the disk space banner appears, as for the app's own
  downloads.
  An auto-download's row opens to list the job's files, fifty at a time, with **Show more**
  and the status filters; it opened empty, and the files were listed below the batches. The
  counts at the top and the bottom of the tab include auto-download's transfers.
- In an opened row, files added by **Show more** stay up to date, and stay listed while a
  status filter is on.
- **Retry** on a failed file of an auto-download works; the button did nothing. It retries
  every failed file of that job, as its tooltip says. A cancelled one has no **Retry**.
- When a **Retry** cannot be carried out, the tab says why above the list; it did nothing
  you could see. That covers a row with no file behind it, such as one left by a scan
  cancelled early. For an auto-download it adds how to start auto-download, and that a job
  is held after five failed attempts until you run `rescale-int daemon retry --all`.
- **Cancel All** cancels the app's own transfers first, then auto-download's. When one
  cannot be cancelled, for example because auto-download does not answer, the others still
  are, and the tab says above the list which could not and why, as it does for **Cancel** on
  one row. **Cancel All** used to stop there, and neither said a word.
- Names in the Transfers tab are cut to fit their column and keep their end, where files and
  folders of one name have their IDs; the end used to be cut off. A name with letters
  written from right to left, as in Arabic and Hebrew, is still cut at its end. An
  auto-download's row shows the job's name alone, with the **Daemon** badge on the line
  below.

### GUI responsiveness and correctness

- The Setup and Activity tabs poll only while they are visible; they used to keep polling
  for the rest of the session after one visit.
- A store update in one tab no longer re-renders every other tab, including the File
  Browser tables and the Transfers list.
- The remote file picker forgets its resolved workspace, listing and selection when the
  API key changes, so a job cannot be submitted with file IDs from the previous account,
  and a slow folder listing that arrives after you have navigated away no longer replaces
  the newer view. A folder it cannot list shows the error, in the Legacy view too, where it
  used to look empty. When it lists only the first page of a folder, of your jobs or of the
  Legacy view, a notice says so and how to reach a file that is not listed.
- Changing the API key drops the coretype, project, software and automation catalogs so
  the pickers cannot show the previous account's entries.
- A job whose creation is rejected counts as failed at once, in the header and the stats
  bar.
- Single Job accepts a jobs-list JSON or CSV file, loads its first job and says so. An
  SGE script that cannot be loaded says why, in Single Job and in PUR, and in PUR the
  settings an SGE script leaves empty take the template's defaults, as for a CSV or JSON
  file.
- In PUR's results, a job that completed after an earlier error counts as succeeded, not
  failed.
- The Activity tab's run history, and a run the app restores after a restart, show each job
  as it ended. A job that failed could be shown as submitted, and a run with failed jobs as
  completed. A run in the history whose state file cannot be read shows the reason, with
  **Try again**.
- A window that reconnects to a running run numbers its first job 1, where it showed 2.
- A run starts with the settings on screen: started right after a pipeline or tar setting
  was edited, it waits until the change is applied, where it could start with the earlier
  value. When the app does not accept the settings, a negative worker count for example, the
  run does not start, and the tab says why and, for a worker count, where to correct it. Both
  go for a Single Job and a queued run too.
- When a PUR run or Single Job cannot be started, the tab stays on its step with your jobs
  and says why, so you can start it again. It used to show an error page, whose one button
  discarded them.
- A queued run is shown at the top of the PUR and Single Job tabs until it has started,
  with **Discard** while it waits. One that is refused when its turn comes is kept
  there, with the reason, **Start Again** and **Discard**; it used to be dropped. One run
  can be queued at a time: **Queue Job** is greyed out while a run is queued or kept, where
  it used to put its job in the place of the queued run.
- A queued run is kept, with the reason, also when the API key or the platform was changed
  after it was queued. **Start Again** starts it with the new one. It used to start by itself
  and go to the new account.
- **Cancel Pipeline** cancels the run on screen and no other. It also cancelled a queued run
  that started within five seconds of it. A cancelled run ends with what became of each job,
  however long the pipeline takes to stop, and is listed once in the run history; its counts
  stayed those of the click, and it could be listed twice. While it is stopping, both job
  tabs and the status bar say so, and no other run starts: a start is refused with the
  reason, and a queued run waits. A run started after **Start New Pipeline** used to go
  beside the cancelled one, and was shown as over when that one stopped.
- **Start New Pipeline** leaves alone a single job that has started since the PUR run ended;
  it cancelled the job without a word. The results of a PUR run stay on its tab when a
  single job starts, where those of a failed run gave way to `Pipeline Complete!`.
- A run that ends without the app learning how its jobs ended is shown as
  `Pipeline Ended without a Result`, or `Job Ended without a Result`, with where to look,
  and as `interrupted` in the run history. It was shown as completed, and a run queued
  behind it did not start.
- A PUR run whose upload folder cannot be found or created, or whose common input files
  cannot be uploaded, ends as failed, each of its jobs with the reason. A run whose common
  input files could not be uploaded was shown as completed.
- The Single Job tab shows the run of the job it has just submitted. After a queued job had
  run, the next one was called submitted at once, even when it then failed.
- When a single job fails, its page shows the reason, and **Try Again** returns to the
  review step with the job as it was submitted. For a job that failed after its start the
  page gave no reason, and **Try Again** discarded the job. The Activity tab has the reason
  too when a job failed before it was submitted.
- When a single job failed or was cancelled after the platform had created it, its page gives
  the job ID, and when its creation could not be confirmed, the page says that the job may
  exist. After **Try Again** the review step says so too, since submitting again creates
  another job.
- A single job whose **Submit Mode** is **Create Only (Do Not Submit)** or **Save as Draft**
  ends with `Job Created, Not Submitted`, where the page said `Job Submitted Successfully!`.
- Two jobs of one name in a run, as a folder scan can make from `Run_1_coarse` and
  `Run_1_fine`, each show their own folder, job ID and state, in the run history too. The
  second one showed the first one's.
- A run takes one consistent set of the app's settings: a change made as it starts applies
  whole or not at all. After **Remove saved key**, later changes of the settings reach the
  runs, where they reached none until the API key or the proxy changed or the app
  restarted.
- **Remove saved key** removes every token file the app reads, one that an earlier version
  kept elsewhere included. Saving the settings without a key does the same, and fails with
  the reason when a token file cannot be removed.
- After a change of the API key, the platform or the proxy, a PUR run or Single Job is
  refused until the new settings are in use, which takes a moment, and longer with a proxy
  warm-up: `the connection settings were changed and the new ones are not in use yet:
  wait a moment and start again, or apply them again in the Setup tab`. Such a run used to
  go out with the earlier account or proxy. A Single Job whose files are still uploading
  when the new settings come into use ends as failed, with `the connection settings were
  changed after this run was checked: start it again`.
- When a connection with changed settings cannot be made, for example because the warm-up of
  a proxy failed, the Activity tab says that the new settings are not in use yet, and
  applying them again tries again. The app went on with the earlier ones without a word, and
  applying the same settings again did nothing.
- The pipeline log in the PUR tab shows errors in red and warnings in yellow.
- The Setup tab has one **Auto-Download Control** panel; the second set of controls under
  **My Downloads** is gone. Stopped, it offers **Start Auto-Download**. Running, it shows
  the state, the jobs downloaded and the daemon's details, with **Pause Auto-Download**
  or **Resume Auto-Download**, **Scan Now**, **Stop Auto-Download** and **Show Logs**,
  and shows an error once. **Scan Now** and **Show Logs** now look like the buttons they
  are.
- A region chosen in the Setup tab is still the region after a restart, and auto-download
  and the CLI use it too; a restart could bring back the earlier one.
- Saving settings replaces `config.csv` whole or not at all: a save that cannot finish, on
  a full disk for example, reports its error and leaves the earlier settings. A read-only
  `config.csv` is refused with a message that says to make it writable.
- **Overwrite** on a folder download replaces a local folder of that name. When a file has
  the name, the file stays, and the download fails with a message that says to move or
  rename it.
- A folder download that is refused opens a dialog with the reason for each folder, and the
  File Browser's status line counts the folders that started apart from those that did not;
  it said "Download started" whatever happened.
- When a folder upload is refused, or its destination is gone, the app returns to the File
  Browser and shows the reason there. The dialog used to open out of sight, behind the
  Transfers tab.
- A refused folder no longer holds back the rest of an upload: the other folders and the
  files selected with it are uploaded, the dialog lists each refused folder with its reason,
  and the File Browser's status line says how many folders were not uploaded. The upload used
  to end there. When it is the destination that is refused, the upload does end, and the
  dialog says so once and names what was not uploaded, up to twenty items. A selection of
  which nothing was uploaded stays selected.
- An upload into a folder that is already on Rescale names that folder in the status line,
  where it said "Merged 0 files".
- **Save logs to file** also records transfer and engine messages, the same entries the
  Activity tab shows, each once.
- An empty folder in the File Browser's remote pane says "This folder is empty".
- A **New Folder** that is refused, for example for a name already in use, keeps its
  dialog open with the name as typed and shows the reason; the dialog used to close and
  show nothing.
- File Browser error messages follow the status the platform returned, when it returned
  one, rather than words in a file or folder name: a folder named `timeout_study` no
  longer turns an error into "Request timed out". A status other than 401, 403, 404, 429
  or 500 shows the platform's own message.

### CLI: visible retries, intact progress bars, truthful exit codes (#22, #23)

- Persistent storage or API errors are retried with visible notices and a bounded retry
  budget, so uploads no longer hang for minutes with no output. The same retry notices
  are shown in the GUI, and auto-download writes them to its log, each on one line. For one
  kind of storage request on one file it logs the first retry in each minute and how many it
  left out.
- A storage range or part that breaks after transferring for longer than the 90-second
  retry budget is retried instead of failing at once. A first attempt that timed out
  still counts against the budget.
- A storage request refused on every try ends with
  `refused after 10 attempts with fresh credentials:` and the service's answer, and each
  retry notice names the cause `refused`.
- A proxy that refuses its credentials (HTTP 407) fails an API call at once instead of
  after about 90 seconds of retries, with no error report, as for a wrong API key. A job
  creation it refused is recorded as failed, not as possibly created, so `pur resume`
  creates the job.
- A job creation that never got a connection, because a proxy refused it, answered with
  an error or never answered, or because the certificate is not trusted, is reported as
  failed with the cause, not as possibly created, and `pur resume` creates the job.
- The refusal of a platform address, and `config show`, name the address by its scheme,
  host, port and path.
- A download the storage service refuses names the storage request as the step that
  failed, and its cause gives the operation, the HTTP status, the error code and the
  request IDs that support needs. When S3 rejects a request's signature and its answer
  shows that the request changed on the way, a further line names what changed, for
  example
  `Changed on the way: S3 received the range header empty (sent: bytes=0-33554431)`, and
  the advice points to a proxy or security software that inspects HTTPS traffic.
  `files download` asks you to verify access to the file rather than to a job.
- When S3 refuses the ranges of a legacy-format file over 100 MB and the Range header is
  the only thing that changed on the way, the file is downloaded as one request without
  that header, in the CLI, the app and auto-download. A notice says so, in the CLI, in the
  app's Activity tab and in auto-download's log: `S3 refused the ranged request because the
  range header was changed on the way; downloading <name> in one request instead (ask your
  network team to let the Range header through unchanged)`. The single request cannot be
  resumed, and it is given up after 10 minutes without an answer or any data. If it fails
  too, the error is S3's refusal of the ranges, and it adds why the single request failed.
- A command that fails at run time ends with its error and the report summary, without
  the command's usage text, which now follows only a mistake in the flags or arguments
  typed, or a missing API key. A mistyped `pur doe --param` or `--param-format` value shows the usage text and
  saves no error report.
- Error reports keep ordinary sentences that mention a key or a token, such as
  `Check your key and signing method.`, as written.
- A failure whose message holds `dns` or `network` only inside a name or an ID, such as
  an S3 host ID or `mdns_log.txt`, is offered an error report like any other.
- A failed file's line ends with `(after N retries)` only when the file was retried.
- Log output is routed around the progress bars, so bars no longer shred into multi-line
  noise when logging is enabled (including rate-limit and retry notices). Messages from
  the storage libraries no longer print over the progress display.
- Log lines are coloured only on a terminal, so output piped to another program or
  redirected to a file carries no colour codes. `NO_COLOR` still turns colour off.
- Exit codes reflect what actually happened; see [Before you upgrade](#before-you-upgrade).
- Mistakes on the command line, such as conflicting flags or an output file that already
  exists, print the error only: no "share this report with Rescale support" block and no
  error report. The same goes for a refused `daemon run`, `daemon retry` with neither
  `--all` nor `--job-id`, `daemon config edit` with no editor, and a `daemon stop` that
  timed out or found a daemon it could not reach; `jobs submit` given both `--job-file`
  and `--script`, or a job specification and `--job-id`; a PUR template that cannot be
  loaded; a worker count below 1 in the configuration; a jobs CSV that holds no job, lacks a
  required column or has a value that cannot be read (`pur plan`, `pur run`, `pur resume` and
  `pur submit-existing`), and one with a row without file IDs for `pur submit-existing`; a
  jobs CSV row refused for half a license pair, an SSH public key of a type the platform does
  not accept or a `Submit` value Interlink cannot read (`pur run`, `pur resume` and
  `pur submit-existing`); a `--state` file that is not a state file; an `--ids` list that
  names no job; a job script that `jobs submit --script` refuses, for a
  directive Interlink cannot carry out, a value that does not fit, a missing required
  directive, a project you do not have or such a public key, and a job file with such a
  key for `jobs submit --job-file`; a path to upload that does not exist or is a folder;
  a core type that `pur plan --validate-coretype` refuses; a jobs CSV in which `pur plan`
  finds errors; a `pur resume` whose state file does not exist; a missing conflict mode; a
  download refused because its destination is a symbolic link; a file name a download cannot
  save safely; `ratelimit-coordinator status` when no coordinator runs; an API key that
  `config test` or `daemon config validate` rejects, and any other setting `config test`
  reports as an invalid configuration; a platform URL Interlink does not accept, on any
  command; and a workspace without the "Auto Download" field.
- A problem on your own computer saves no error report either: a download that will not fit
  on the disk, a file or folder Interlink may not read or write, a save over a read-only
  file, or one refused for a link or folder at the `<file>.tmp` it writes first, and, on
  Windows, a file that another program has open or locked.
- A failure whose file or folder name contains digits such as `503` or `404` is no longer
  mistaken for a server error: it is not retried as one and does not produce an error
  report.
- `files delete` checks a file exists before hunting for its parent folder — deleting a
  nonexistent ID now fails in a single API call instead of walking the library.
- `files list` lists up to `--limit` files that pass its filters, reading as many pages
  as that takes, and `--limit 0` lists every file; `--search` is run by the platform over
  the whole library. It used to read only the ten newest files, whatever the limit, and
  filter only those. A listing that stopped at `--limit` ends with
  `(Stopped at --limit N. Use --limit to change, 0 for all)`. The examples in its help give
  several patterns to `--include`; the deprecated `--filter` takes one.
- Rate limiting: a cooldown the platform imposes while requests are already queued is
  honored instead of ignored, degraded mode is announced once on entry and once on exit,
  and a detached daemon's rate-limit, API retry and storage retry notices reach its log.
- Paging through API results works when the configured platform host differs from the
  canonical one only by letter case; every page after the first used to fail.
- A rejected file tag reports the server's explanation instead of a bare status code.
- Exported log files carry a date-and-time name, so two exports on one day no longer
  collide, and per-request proxy routing lines are logged only with `RESCALE_DEBUG`.
- Error reports written in the same second no longer replace one another: a report's
  file name ends with the first eight characters of its Error ID,
  `report-<date>T<time>-<8 characters>.json`, and an existing report is never
  overwritten. A failed `jobs list`, `jobs listfiles`, `jobs download` or `jobs watch`,
  or a job download by auto-download, is filed under the category `transfer` instead of
  `job_create`.
- `files upload --dry-run` never uploads. With duplicate checking off, which is the
  default whenever the command runs without a terminal, the preview used to upload for
  real; every mode now prints the destination and each file that would be uploaded, and
  uploads nothing.
- `--timing` is a flag on every native command, equivalent to `RESCALE_TIMING=1`; it used
  to be rejected as unknown. Compat mode does not accept it. With it, a download's
  `[TIMING]` lines print above the progress bars instead of across them, together with
  the format detected and the download method chosen for each file.
- `folders download-dir` lists the remote folder tree up to eight folders at a time
  instead of one at a time, and its `Scanning:` line shows cumulative counts across the
  scan instead of restarting for each folder.
- Creating a folder whose name is already in use in that place, also by a folder in
  Trash, which listings do not show, says so and what to do: `a folder of that name
  already exists in this location, possibly in Trash (restore it or delete it
  permanently from Trash in the Rescale web UI, or use another name)`. This applies to
  `folders create`, `folders upload-dir` and the upload folder of `pur run` and
  `pur resume`, and in the app to a folder upload, **New Folder** and a PUR run's upload
  folder. `folders create` and `folders upload-dir` used to pass on the platform's own
  error text.
- When the platform does not accept a folder's name, `folders upload-dir` says so in plain
  words, names the local folder and says that its files were not uploaded: `failed to
  create folder <name>: the platform does not accept this folder name, so the files in
  <path> were not uploaded and the upload is not complete: rename the folder, then upload
  again` (`failed to create root folder: …` for the folder given itself). In the app this
  applies to a folder inside the one uploaded. A `folders upload-dir` that ran to its end
  with failures ends with `N upload failure(s), listed in the summary`.
- `folders upload-dir` refuses an empty path, `.`, `..` and the top of a drive before it
  contacts Rescale, and says what to give instead.
- `folders upload-dir` names each failed file relative to the uploaded folder, also when
  the folder was given through a link or as a relative path, where it could print a path
  climbing out of it (`../../…`).
- `jobs tail` refuses an interval below one second instead of crashing, and Ctrl+C now
  ends it.
- The hint printed after an interrupted upload now says truthfully that a rerun can
  resume from the completed parts while the file is unchanged and the interrupted upload
  is less than seven days old.
- `config init` writes to the file `--config` names, with or without `--force`, refuses a
  `--config` path that is the token file or a directory, will not replace an existing
  token file without `--force`, and prints next steps that include `--config` when you
  used it.
- The `upload` shortcut is `files upload` itself, with all of its flags. Like
  `files upload`, at a terminal it asks how to handle duplicates unless a duplicate flag
  is given. `files upload` accepts `-m` for `--max-concurrent`, and an upload to the top
  of My Library names My Library as its destination.
- The question `files upload` asks about a file whose name is already in the destination
  says what its choices do: 3 and 4 upload anyway and keep both files. They were worded as
  "Overwrite", though the upload has always added a second file of the same name.
- `HTTPS_PROXY` given with a login, such as `http://user:password@host:8080`, or with an
  IPv6 address in brackets gives the proxy's own host and port, in `config show` and in
  `basic` mode without a `proxy_host`. No part of the login becomes a setting; `system`
  mode reads the variable itself. Spaces around the address are ignored. Percent-encode
  special characters in the login: an address that cannot be read gives no host, unless it has
  no login and only its port cannot be read, and one line on standard error says so and how to
  write it.
- `folders download-dir` without a terminal needs `--skip`, `--overwrite` or `--merge`
  only when the destination already holds files, and `--dry-run` needs none.
- `folders download-dir --dry-run` decides about each file as the download does: with `--merge`
  a local file of another size counts under `Would overwrite`, and a link in a file's place
  under `Would fail`.
- `folders download-dir` says so when its output path is a file, also with `--dry-run`,
  which then exits 1: `cannot download into <path>: it is a file, not a folder; give
  another output folder with --outdir`.
- Answering Skip for a subfolder in `folders download-dir` leaves out everything that is in it
  and asks about none of it; its files count under `Files skipped`. They used to be downloaded
  all the same. Remote folders of one name in one place share a local folder, so the question
  about it is asked once and the answer goes for all of them.
- `jobs download --file-id` honours `--skip`, `--overwrite`, `--resume` and
  `--skip-checksum` as a whole-job download does.
- `files download` names each existing file it leaves in place,
  `⊘ Skipping existing file: <name>`, as `jobs download` does; it printed only the
  count.
- The warning about several API keys appears only when they differ.
- Compat mode: `submit -E` and `sync -n` apply their download filters (`-f`, `--exclude`,
  `-s`), and the help shows `JOB_ID` as the job ID's placeholder. `download-file -j` with a
  file name exits 33 also when the job or the run has no files; it exited 0. `completion`,
  `help` and the `spub` commands run without an API key and make no network call; they used to
  need a key and to sign in first. The `spub` commands stop with exit code 33 and
  `compat command 'spub <name>' is not supported in Interlink`.
- `automations list`, `automations get` and the app's **Load Automations** button report
  an HTTP error from the platform, such as 401 or 403, with its status, instead of an
  empty list. A 404, which the platform gives some accounts, still means no automations.
- Every command that reads only flags stops with
  `unexpected argument "<name>": the command reads only flags; …` when it is given anything
  else, before it does any work. The rest of the message says how to give several values
  where a flag takes them: comma-separated, or the flag repeated, with a pattern quoted. For
  a `true` or `false` left over after an on/off flag it says to write the value after `=`.
  The help examples of `jobs submit` and `pur make-dirs-csv` show those forms.
- A mistyped subcommand, such as `rescale-int jobs downlaod`, stops with
  `unknown command "downlaod" for "rescale-int jobs"` and, where one is close, suggests the
  subcommand you may have meant. It used to print the group's help and exit 0. A group run
  alone, or with an empty word such as an unset script variable leaves, still does.
- `rescale-int-gui --cli <command>` runs the CLI command with the app's program; it used to
  stop with an error. The program reads `--cli` and `--gui` only before a `--`; what follows
  it is an argument, such as a file's name.

### Auto-download: workspace folders, several computers, job-named folders

Contributed by @bdobrzelecki-rescale ([PR #64](https://github.com/rescale-labs/Rescale_Interlink/pull/64)).

- **Jobs in workspace folders, if you choose.** **Include jobs in workspace folders** in
  the Setup tab (`include_workspace_folders` in `daemon.conf`, off by default) also
  downloads eligible jobs in the workspace's shared folders, including jobs other users
  own. Each job still needs its "Auto Download" field. A job is downloaded by one client
  only, whoever owns the job and whichever account the client uses: when a colleague's
  auto-download fetches a job in a shared folder first, yours skips it, also when the job is
  your own. To get the files of such a job too, use `rescale-int jobs download`. The folder
  tree is mirrored under
  your download folder (a job in `Shared/ExampleFolder/Subfolder` lands in
  `<download folder>/ExampleFolder/Subfolder/<job>`), or, with
  **Flatten folder structure** (`flatten_folder_structure`), every job lands in the
  download folder itself. Archived folders are skipped. A job in a folder whose name
  cannot be used on this computer (on Windows one containing `:`, for example) fails with
  the reason, shown by `daemon list --failed`, unless the structure is flattened or the
  job has its own "Auto Download Path". If the workspace folders cannot be listed, your
  own jobs are still downloaded and the failure is shown as the last scan error. A job of
  your own that lies in a workspace folder is then saved in the download folder itself, not
  in the mirror of its folder, and stays there, unless the job has its own "Auto Download
  Path".
  `daemon status` counts the folders the last poll skipped and the jobs it left out as
  older than the lookback window. A workspace with more jobs than one poll can check is
  checked over several polls.
- **Several computers share the work**, on one account or, for jobs in shared workspace
  folders, on the accounts of several people. Each job is downloaded by one of
  them. A computer claims a job with a tag, `autodownload:started:<client>:<time>`, reads
  the job's tags again a few seconds later, and downloads the job only if its claim is
  the earliest. This relies on the computers' clocks agreeing to within a couple of
  seconds, which automatic time synchronization normally ensures. The others skip the
  job, logging which tag holds it and until when, and `daemon status` counts such jobs.
  A claim holds its job for 24 hours at most. It is removed when the download fails or
  the daemon stops, so another computer can take the job, and `daemon retry` removes
  this computer's claims while no daemon is running. Each poll interval varies at random
  by up to a tenth, 30 seconds at most, so computers started together do not poll in
  step.
- **New tags.** A downloaded job is tagged `autodownload:done` instead of
  `autoDownloaded:true`; a job with the old tag still counts as downloaded, so upgrading
  does not download it again. The default tag for `Conditional` jobs is now
  `autodownload`, all lowercase. A `daemon.conf` that records a tag keeps it; the new
  default applies where none is recorded. The tag must match exactly, so set the same
  `auto_download_tag` on every computer that works on the same jobs. Bring them all to this
  version: v4.9.8 looks only for `autoDownloaded:true`, so it downloads once more a job this
  version has downloaded, and it does not see another computer's claim.
- **Job folders are named after the job.** Characters a Windows folder name cannot hold
  are replaced, on every system, so a job's folder has the same name wherever it is
  downloaded, and the job ID is written to a `.jobid` file inside the folder instead of
  being added to its name. When another job already has a folder of that name, the folder
  is named `<name>_<jobID>`. A job's existing folder, including the `<name>_<shortID>`
  folder an earlier version made, is reused, so upgrading does not download a job a second
  time. A job output file named `.jobid` at the top of the job is refused, and the job
  fails with that reason. `use_job_name_dir = false` (or `--use-job-id`) keeps `job_<id>`
  folders.
- **`daemon stop --force`** ends a daemon that does not answer or does not stop in time,
  once it has checked that the process is your own Interlink daemon.

### File Browser: download jobs without the Input/Output split

**Download jobs without Input/Output split** (Setup tab → File Browser Settings, or
`flatten_job_download` in `config.csv`) puts a downloaded job folder's files directly
under the job folder, as auto-download does, instead of in `Input/` and `Output/`.
Deeper folders are kept (`Output/run1/…` becomes `run1/…`). It is off by default, and it
is saved as soon as you change it. If an Input file and an Output file would land on
the same local file, the Output file is downloaded and the Input file shows as a failed
row. Contributed by @bdobrzelecki-rescale ([PR #64](https://github.com/rescale-labs/Rescale_Interlink/pull/64)).

### Auto-download reliability

- `daemon run` refuses a `--log-file` that names a directory, whose folder cannot be
  created or that cannot be opened for writing, and leaves what is at that path as it is.
  Auto-download started from the app or the tray runs without a log file in that case.
- A daemon that breaks now reports it on every surface (GUI Setup tab, CLI status, logs)
  instead of silently going idle, and the staleness of the last error is shown.
- A failed download is retried after 5, 10, 20 and then 30 minutes instead of on every
  poll. After five failed attempts the job is held until `daemon retry` releases it, which
  also works while the daemon is running. A job that had already failed five times under
  an earlier version gets one more attempt before it is held. `daemon list --failed`
  shows when each job will be tried next. A download cut short because the daemon was
  stopping does not count as a failure.
- A job is recorded and tagged downloaded only when every file it lists is verified on
  disk or downloaded. A file whose name is refused or a folder that cannot be created
  fails the attempt, and the record starts with the reason, for example "1 of 2 files
  could not be downloaded: ...". When a file's transfer fails, the record, which
  `daemon list --failed` shows, and the daemon's log name the first such file and its
  error, `1 failed + 0 cancelled of 3 files; first failure: b.dat: ...`, where they gave
  the counts alone.
- Files already present locally are verified against the platform's checksum before the
  daemon skips downloading them. After each restart the daemon checks present files
  again once, so the first poll after a restart can take longer.
- Only one daemon per user runs at a time. Every `daemon run` mode, foreground and
  `--once` included, claims the PID file under an operating-system lock before it does
  anything else, so a second launch refuses without changing anything. `daemon status`
  sees a foreground daemon, and the PID file is removed when the daemon exits on its own.
  A PID file left by a forced stop or a crash no longer blocks a start once its process ID
  names another program, as Windows often reuses it: the file counts only while its
  process is a running `daemon run`, or while that cannot be told, as for another user's
  process. `daemon status`, `daemon stop`, the app and the tray judge it the same way.
  When the file stands in the way, their messages add how to clear one left behind:
  `If PID <n> is not a rescale-int process, delete <path>`, with the file's path.
- When auto-download has not answered for ten seconds, the app and the tray show the error
  until it answers, another one is started or it is turned off. They used to go back to
  "Activating..." at the next refresh.
- **Pause Auto-Download** takes effect during a poll too: the job being checked or
  downloaded finishes, no other job is started, and the jobs left wait for the first poll
  after **Resume Auto-Download**. `daemon status` counts them as left unchecked.
- `daemon stop` waits up to 10 seconds for the daemon to exit and exits 1 with a clear
  message if it does not. A daemon that does not answer is not stopped without
  `--force`: the command exits 1 and says how to end it.
- `daemon retry --job-id` lists only the jobs it marked for retry, and names each ID
  that is not a failed download (`Not a failed download: <id>`); it used to report every
  ID as marked.
- `daemon run --background` passes its other arguments on to the background daemon, so
  `--token-file`, `--config`, `--api-url` and `--once` reach it; they used to
  be dropped.
- The daemon's log file ends each line with the entry's details, such as the job ID, the
  path or the error, as `key=value`; it used to keep the message alone. Auto-download
  started from the app or the tray logs to `daemon.log` in Interlink's log folder on
  every platform (`~/.config/rescale/logs`, or `%LOCALAPPDATA%\Rescale\Interlink\logs`
  on Windows), where on macOS and Linux it used to keep no log file, and it reads its
  settings from `daemon.conf` itself.
- A job's custom fields are read once per download, for the eligibility check and the
  job's own download path together, and its files are downloaded with the details its file
  list gives, where each file took a request of its own. A **Retry** of a file from an
  auto-download or a folder download asks for no details again either. This leaves more of
  the API rate limit for everything else.
- `max_concurrent` is 1–20 everywhere: `daemon run --max-concurrent`, `daemon.conf`,
  `daemon config set` and the GUI's Save and Start (`daemon config set` and Save used to
  allow only 1–10). A value outside that range, including 0 or a negative number in
  `daemon.conf`, is refused before the daemon starts, and the message names
  `daemon.conf` when the value came from there. A `daemon.conf` without the key still
  gets the default of 5.
- `download_folder` must be an absolute path. `daemon config set download_folder`
  expands `~` and `~/…` to your home folder and refuses any other path that is not
  absolute, such as `~name` or `results`. The GUI's Save refuses a relative folder before
  creating anything. `daemon run` and Start in the GUI and the tray refuse a
  `download_folder` in `daemon.conf` that is relative or starts with `~`, naming the fix.
  A relative `daemon run --download-dir` is still taken from the folder you run it in.
- A download batch that registered no work (every file already on disk) no longer wedges
  the poll loop; the daemon used to stay alive but never scan again. A job that failed
  once can be recorded as downloaded later, stale failures no longer raise an error report
  on every poll, and a completed job with no output files is tagged like any other
  finished job.
- **Scan now** reports why a scan did not start (stopped, paused, or one already running).
  **Save all settings**, turning auto-download on and **Retry** ask the running daemon to
  reload and report what happened, or say that auto-download needs starting. While
  downloads run, auto-download keeps its old settings and the message says to restart it
  to apply them; it used to promise they would apply when the downloads finished.
  Switching **Enable Auto-Download** off stops auto-download that is running, as
  **Stop Auto-Download** does, and says so. The Setup tab's status check and its
  **Test Connection** write-probe the download folder with a uniquely named file they then
  remove, creating the folder if need be, as saving already did, so a read-only folder is
  reported before the first download fails.
- The daemon's persistent state is now bounded. As part of this, the lifetime
  `JobsDownloaded` counter becomes a trailing count covering `lookback_days` plus 30 days
  (37 days at the default); jobs still waiting for their tag are kept at any age. Error
  reports are pruned to the newest 500.
- The `daemon config validate` help now names the values the daemon actually accepts
  (`Enabled`, `Conditional`, `Disabled`) and the required custom-field setup; the old
  text suggested values the daemon would silently skip.

### Job submission (#61, #63, #43)

- The job template Tags field no longer rewrites itself while you type; the
  comma-separated list is parsed into tags when you leave the field. Contributed by
  @hjung-rescale ([PR #61](https://github.com/rescale-labs/Rescale_Interlink/pull/61)).
- The Single Job flow's **Select Inputs** step has a Back button that returns to
  **Configure**. Contributed by @hjung-rescale
  ([PR #63](https://github.com/rescale-labs/Rescale_Interlink/pull/63)).
- SSH access fields in job files — CIDR rule, public key, SSH port — are carried into the
  create call instead of being silently dropped, and unknown top-level keys in a
  `--job-file` produce a warning (#43). The GUI's job template carries the same fields,
  so an SGE script's CIDR rule and public key survive the GUI (the SGE format has no
  port directive). A public key of a type the platform does not accept is refused before
  anything is uploaded: by `jobs submit --job-file` and `--script`, compat mode's
  `submit`, `pur run`, `pur resume` and `pur submit-existing`, and by a Single Job or PUR
  run started in the app, a PUR run started right after **Load Jobs File** included,
  with the CLI's text and no error report; `pur plan` reports it. The platform takes
  `ecdsa-sha2-nistp256`, `ecdsa-sha2-nistp384`, `ecdsa-sha2-nistp521`, `ssh-dss` and
  `ssh-rsa` keys.
- Tags given to `jobs submit`, by a script's `#RESCALE_TAGS` or a job file's `tags`, and
  to compat mode's `submit` reach the job: each is added with its own request once the job
  is created, as PUR does, so tag-based auto-download picks the job up. A tag that cannot
  be added is named in a warning, on standard error in compat mode, and the job is still
  submitted.
- `jobs submit --script` states in its summary the slot count the job is sent with:
  `1 slot` when the script sets none, where it said `0 slots`.
- Template fields no longer die silently on the GUI's load paths: the tar subpath and the
  input file list were dropped on every template load and emptied on a CSV round trip
  (the CSV fix contributed by @ctusa-rescale).
- `jobs submit -E`, `jobs tail` and compat mode's wait end when a job reaches Stopped or
  Force Stopped instead of polling forever. Compat mode counts only Completed as
  success; `jobs submit -E` and `jobs tail` report the status and exit 0.

### Compat mode reads rescale-cli's job scripts

Compat mode's `submit` and `jobs submit --script` read the directives as rescale-cli
writes them, `#RESCALE_NAME=job1` and the rest, with rescale-cli's meanings. Compat
`submit` used to read none of them, and ran such a script as "Unnamed Job" on the
default core type, with one core for 48 hours, without a message. Interlink's own
spelling, `#RESCALE_NAME job1`, keeps its meanings.

- In the `=` spelling, `#RESCALE_CORES=8` is a core count (`#RESCALE_CORES emerald` still
  names the core type) and `#RESCALE_PROJECT_ID=` the name of one of your projects.
  `#RESCALE_CORE_TYPE` takes a core type's code or name, `#RESCALE_EXISTING_FILES`
  attaches files already on Rescale, `#RESCALE_PRIORITY` and `#RESCALE_LOW_PRIORITY` set
  low priority, and a bare `#USE_RESCALE_LICENSE` turns the Rescale license on. The
  parser handles quoted values, repeated directives and environment variables, and empty
  values using the rules in the CLI guide.
- A directive Interlink cannot carry out is refused with its line number instead of being
  ignored: a core type set, an on-demand license seller, a start hour, a second
  analysis, a priority other than `ON_DEMAND` or `INSTANT`, and an empty
  `#RESCALE_INBOUND_SSH_CIDR=`. A nonblank `#RESCALE_AUTO_TERMINATE_CLUSTER` is accepted
  with a warning that the platform no longer reads it. A malformed value is refused the
  same way, in either spelling, instead of being replaced by a default.
- With `#RESCALE_CORE_TYPE` and no core count, compat `submit` takes the first core count
  the core type offers, as rescale-cli does, instead of 1.
- `#$ -pe <environment> N` gives the core count for any parallel environment, not only
  `smp`, and `#$ -N` drops the quotes around a name.
- `jobs submit --files` adds its uploads after the input files a `--job-file` or a
  script names, instead of replacing them, and compat `submit` adds `run.sh` and
  `input.zip` after the script's own.
- Loading an SGE script in the app reads rescale-cli's spelling too. Low priority loads
  into the template, and the script's existing files are attached to every job run from
  it. A script that gives its project by name is refused, naming the line, since the
  template takes a project's ID. So is a script with a `#RESCALE_ENV_<NAME>` line or a
  `#USE_RESCALE_LICENSE` line that turns the license on: the template holds one variable,
  in **License Settings**, and has no setting for the Rescale license. The message says
  how to change the script, or to submit it as it is with
  `rescale-int jobs submit --script`.

### Disk-space errors report real numbers (#34)

Downloads were occasionally refused with a self-contradicting message ("need X, have Y"
where Y exceeded X). The space check now measures the destination's actual filesystem,
the message matches the check, and macOS "disc quota exceeded" errors, and on Windows a full
disk or a used-up quota in any display language, are classified as disk-full.

### Upload integrity and very large transfers

- Multipart part size now scales with file size instead of capping at 64 MB, so uploads
  are no longer limited to 640 GB on S3 or 3.2 TB on Azure by backend part-count limits.
  Files beyond a backend's supported maximum are refused up front with a clear message
  instead of failing mid-transfer, memory use for very large uploads is bounded, and
  concurrent large uploads share a memory budget instead of each claiming the machine.
- Large transfers take less memory. An upload keeps at most four encrypted parts waiting to
  be sent, where it kept three for every connection it used, and Interlink as a whole aims
  to stay within the budget its transfers are planned with (see
  [Before you upgrade](#before-you-upgrade)).
- Pre-encrypted uploads (the optional pre-encrypt mode) of files of 1 GB or more could
  stop early while the file was still registered as complete, leaving a truncated object
  in storage. Every multi-part upload now verifies that all its parts arrived, in order,
  immediately before the file is committed — and aborts rather than registering a partial
  object. Interrupted pre-encrypted uploads no longer attempt an unsafe resume
  that could mix two encryptions in one object.
- Fixed a silent truncation in pre-encrypted uploads: a short read while encrypting the
  source file could commit a truncated object that every later size check agreed with.
  Every encrypt and upload read path now reads full buffers.
- Streaming uploads read every part exactly full before encrypting it; short reads from
  network filesystems can no longer produce undersized parts or failed completion checks.
- A source file that changes while it is being uploaded is refused instead of registered
  with a size taken before the transfer and a checksum computed after it. A file that
  shrinks, empties or grows after the upload was planned fails with "changed during the
  upload" instead of stopping the program; a file that is empty to begin with still
  uploads. A file removed while it waits its turn in an upload fails that file only.
- Each upload part has at least 10 minutes, retries included, and a part too large to
  cross the link at 32 KiB/s in that time has proportionally longer, about 34 minutes for
  a 64 MiB part, so a large upload over a slow connection keeps going while its parts
  move.
- Special files (named pipes, devices, sockets) are refused as upload sources.
- `folders upload-dir` and the GUI's folder upload skip a symbolic link that leads back
  into the folder being uploaded, or into a folder that contains it, instead of uploading
  a second copy, and name each broken link instead of leaving it out silently. Both are
  counted in the summary. Other links are followed; on Windows, links to folders are not
  followed.
- A folder upload fails for a local folder it cannot read, or for a file in a folder it
  cannot enter, instead of leaving it out silently. `folders upload-dir` names it among the
  failed files with the reason, uploads the rest and exits 1; the app shows it as a failed
  row, and names the first ten such folders in the Activity tab. A folder the system keeps
  for itself on a volume, such as `lost+found` or `System Volume Information`, is no
  failure when it cannot be read: it is named as skipped, with the reason.
- A folder upload whose local folder is gone when the scan starts or ends, for example because
  its drive was unplugged, fails with the reason. It used to end as the upload of an empty
  folder, or of the files found until then.
- In the app, a folder upload for which a folder could not be created on Rescale, for example
  because one of that name is in Trash, has a failed row with the reason and how many files
  were queued and left out. It used to read as complete.
- Answering **Overwrite** in `folders upload-dir` uploads the local file first and then deletes
  the one on Rescale. When the local file cannot be read or its upload fails, the one on
  Rescale stays and the file is listed as failed with the reason; it used to be deleted first.
  The one exception, with `--sequential`, is under
  [folders upload-dir](CLI_GUIDE.md#folders-upload-dir) in the CLI guide. The one on Rescale
  is deleted only when the platform's answer names the new file. When the platform does not
  confirm the delete, both may be there: the command lists the file with the old one's ID,
  says so and exits 1. With `--sequential` and without `--check-conflicts`, the question about
  a name that is taken is asked only when the platform refused the upload for that; a file
  such as `conflict.dat` whose upload failed for another reason used to get it too.
- `folders upload-dir` asks one question at a time. When several of its folders or files were
  already on Rescale, their questions were open together, and an answer could go to another
  one than the one shown. An answer "for all" is the last question of its kind, and Abort is
  the last of all. After an Abort the summary lists every file that failed, with its reason.
- `folders upload-dir --sequential --merge-folder-conflicts` skips the files that are already on
  Rescale, as the default mode does. Without `--check-conflicts` it used to upload each again
  beside the first.
- A folder upload no longer keeps a CPU core busy while the last remote folders are
  created.
- An S3 response that lacks expected fields (for example behind a proxy that strips
  headers) fails that file instead of stopping the program.
- A disk-full error during the final flush of a job archive made by Interlink's built-in
  archiver no longer uploads a truncated archive marked as success, and its entries use
  forward-slash names on Windows and carry symlink targets.
- Single-blob Azure uploads stream the file instead of reading it into memory, and Azure
  no longer logs a line per block.
- The File Browser uploads only to the folder it is actually showing. Switching between
  Jobs and My Library, or navigating while a folder is still loading, can no longer send
  files to the previous view's folder (which for job output folders failed with an
  "immutable folder" error only after the entire file had transferred). Upload stays
  disabled until the destination has loaded, and the confirmation dialog names the exact
  folder that will receive the files.

### Download integrity and safe file names

- A download whose checksum or size does not match what the platform recorded is renamed
  to `<file>.corrupt` instead of being left in place as if it were good, and the error
  says where it went.
- Checksums are recognised however the platform spells SHA-512 (`SHA512`, `sha-512` and
  so on). When the platform lists checksums for a file but none is SHA-512, the download
  (or the daemon keeping a file already on disk) warns that the file was not verified.
- Every file and folder name the platform supplies is checked before it becomes a local
  path. A name that is empty or only dots, or holds a path separator or a control
  character, is refused on every system. Windows also refuses a reserved device name and a
  name with a colon, another character Windows forbids, or a trailing dot or space; on
  macOS and Linux such a file, WRF's `wrfout_d01_2025-06-01_00:00:00` for example,
  downloads under its own name. A refusal quotes the name and the reason: a file's name
  for that file, and a folder's name for that folder and everything in it. The rest of the
  download continues and the command exits 1; auto-download fails that job with the
  reason.
- Files of one download that would land on one local path are kept apart: each is saved with
  its file ID added before the extension, and a notice says how many were renamed. That
  covers files of one name in one folder and, on macOS and Windows, files whose names differ
  only in upper and lower case, such as `Result.dat` and `result.dat`. `jobs download`,
  `files download` and `jobs watch` used to do so for equal names only, and
  `folders download-dir`, the app and auto-download not at all. In the app it applies to the
  files of a folder and to files selected together; the row shows the name the file is saved
  under, and the notice is in the Activity tab. Auto-download's is in its log. The same
  files get the same names every time, so a later merge or attempt finds the ones it already
  has, and a renamed file never takes the name of another file of the download. Compat mode
  does not rename files. A file the platform lists twice is one file and keeps its name.
- The names depend on which files of one name are on Rescale at the time. When a second file
  of a name appears there later, the next download fetches both, each under a name with its
  ID, and the copy saved earlier under the plain name stays beside them.
- In the app, folders of one name selected together, such as two jobs called `cfd-run`,
  download into a local folder each, with the folder's ID added to its name. Names that
  differ only in upper and lower case count as the same on every system. The question about
  a folder that already exists is asked about these names, and the File Browser's status line
  lists them. The folders used to share one local folder, where files of one could replace
  the other's. A folder whose name no other one in the selection has keeps it.
- In the app, the files of a folder start downloading once that folder and those above it
  have been listed; with **Download jobs without Input/Output split** on, once everything
  has been. Until then the row counts the files found so far.
- A legacy-format file of 100 MB or less whose download breaks part-way is fetched again
  from its first byte, under the same retry policy as other storage requests, so its
  progress can step back. The error of a download that breaks off says so, and after how
  many bytes. When the system refuses to open or write a local file, the error names it.
- A download refuses a destination that is a symbolic link or special file, and leaves
  that entry alone. GUI folder downloads show each refused entry as a failed transfer.
  In merge mode, an existing local file is downloaded again when its size differs from
  the known remote size; when the remote size is unknown, it is kept.
- In the app, a folder download has a failed row, with the reason, when a folder could not be
  listed to its end, and one for each folder that could not be made on this computer. It could
  read as complete.
- In the app, the question about a local folder that already exists says that **Merge** replaces
  only files whose size differs. **Overwrite** deletes only the folders the question names, and
  merges into any other. Files selected beside the folders are downloaded as single files,
  which replace a local file of their name.
- Every download verifies the byte count it received before it is reported complete, and
  the S3 and Azure download paths now share one implementation. Legacy-format S3
  downloads no longer hold the whole file in memory.
- A failed concurrent download no longer leaves a full-size file with holes at the
  destination.
- Folder downloads and compat-mode downloads skip an existing local file only when its
  size matches the remote file, and `folders download-dir --overwrite` into an existing
  folder replaces files of the same size too.
- In a folder download, a file conflict that cannot be resolved counts as a failure and
  prints its cause; it used to be reported as success. Without `--continue-on-error` the
  first failure stops the download, and Abort always does. No file is removed once the
  download has stopped. The files the stop cut off or kept from starting are counted
  under `Not downloaded:`, and the summary says the download stopped. The summary counts
  merged folders correctly.
- When files of a `folders download-dir` fail, its error says how many and names the first
  with its reason, `some files failed to download: 2 failed, the first: ...`, where it said
  only that some had failed. It saves an error report by the rules of `jobs download`, and
  none for a refused name, a link in a file's place or a question that got no answer.
- Paginated listings that hit the page limit, or whose server repeats a page link, return
  an error instead of a truncated result presented as success. `jobs list` reads 200 jobs
  a page, and the listings of a job's or a run's files read 1,000 files a page, where each
  read 10, so they list up to 200,000 jobs or 1,000,000 files instead of stopping at
  10,000, and their error says how many entries were listed. A job with tens of thousands
  of files lists in a few dozen requests. The lists of core types, software and projects
  are read 1,000 entries a page too, in the CLI and the app, instead of the platform's far
  smaller default.

### Transfer hardening: resume, cancellation and object identity

- Interrupted streaming uploads (the default mode) resume on S3 and Azure. The
  next attempt continues from the last contiguous run of accepted parts and produces the
  same encrypted object an uninterrupted upload would. The resume record beside the source
  file (`<file>.upload.resume`) is rewritten at most every 10 seconds while parts
  complete, and once more when the upload stops. A cancelled upload keeps its record and
  its uploaded parts, so a retry continues; the record and the parts on the backend are
  dropped when the source file changes, when the record is older than seven days, or when
  the retry completes. Abandoning a resume deletes only the encrypted copy Interlink made
  for that source file.
- Rerunning an interrupted folder upload resumes it. Folder uploads, in the CLI and the
  app, and file patterns given to an upload or submit command leave out
  `<file>.upload.resume`, `<file>.upload.resume.tmp` (the record while it is being
  written) and `<file>.upload.lock` when `<file>` is beside them, and name each one they
  skip. A pattern whose only matches are such files is refused. One named explicitly is
  uploaded. A folder given to `--common-input-files`, or added to a Single Job in the app,
  leaves them out too.
- `files upload` takes a name that is a file's own as that file, whatever characters it or
  its folder holds. In a folder such as `proj [v2]` the name was read as a pattern, so the
  upload found no file, or took the file of that name from a folder `proj v`.
- Pre-encrypted uploads resume from their encrypted copy when the source file is
  unchanged, whatever order the parts completed in, and a resume uses the part size it
  was interrupted with.
- An upload from a directory that cannot hold the lock and resume files (read-only or
  full) runs without them instead of failing; such an upload cannot be resumed, which only
  the diagnostic output (`--verbose`) says. Cancelling a transfer waits up to a minute for
  the abort to reach the backend.
- Two uploads of one file can no longer write to the same stored object: the upload lock
  is exclusive across processes, and a live owner is never displaced (Windows previously
  treated every other process as gone). The upload that holds the lock keeps the resume
  record. A second upload of the file, from this process or another, runs as a separate
  upload without resume, leaves the first one's files alone, and prints a notice that
  names the lock file. A lock left by a crashed transfer on this same machine is reclaimed
  on the next upload attempt once Interlink can prove its owner has exited. A lock it
  cannot judge — written on another machine or by an earlier release, one it cannot read,
  or one whose owner the system will not answer about — is
  never cleared automatically: that file uploads without resume until you delete the lock
  the notice names. Compat mode and PUR batches print the notice on standard error, and
  the app shows it in the Activity tab as a warning. Locks left by v4.9.8, and on
  macOS locks left across a reboot, need the manual step in
  [Before you upgrade](#before-you-upgrade). Two Windows machines or Linux virtual
  machines cloned from one image with the same machine ID count as one machine for this
  purpose and do not protect a shared source file against each other, as before.
- A file replaced in storage while it is being downloaded aborts the download on every
  download path, instead of splicing parts of two objects into one file.
- Cancelling a download is reported as a cancellation, never as a completed file. A
  download that did not receive every part fails and keeps its resume state, and a
  resume record that claims more bytes than the partial file holds is discarded.
  When a failed download has kept its resume state, the CLI says so and how to go on
  (run the same command again; for `folders download-dir`, run it again with `--merge`),
  and `--resume` says how far the download had got; these messages never appeared before.
- A cancelled `files upload`, `folders upload-dir`, `files download` or `jobs download`, or a
  cancelled transfer of `jobs submit`, ends with one line that says so and how many files
  never started, such as `upload cancelled: 4 file(s) not started: context canceled`,
  without the advice to check access to the job. When a file had already failed or been
  refused, the line is `upload cancelled after an earlier failure:` or
  `download cancelled after an earlier failure:`, followed by that failure.
  `folders upload-dir` gives no count when the cancel came while it was still looking for
  files or creating folders, and it succeeds when every file was already uploaded.
- When one file of a CLI download fails, the threads it was using go back to the rest of
  the batch.
- Concurrent downloads bound how far they fetch ahead of a slow part, so a stalled part
  no longer holds the rest of the file in memory.
- A large upload or download could, rarely, end the program as its last part was sent or
  received, with `sync: WaitGroup is reused before previous Wait has returned`, when other
  transfers ended at the same moment. That is fixed.
- Rejected storage credentials are refreshed once for the whole transfer instead of
  never, and upload progress no longer double-counts a retried part. S3 resume checks
  and aborts are retried like Azure's, so one transient error no longer fails a whole
  upload.
- Downloads from your own storage folders do not ask for a credential per file. After
  the first reply names your storage folder, downloads from it share one credential for
  ten minutes; downloads that start at the same moment, before that reply, may each make
  one request. Credential requests also have a rate limit of their own (21.25 requests/s,
  as the platform counts them separately) instead of sharing the 1.7 requests/s of other
  API calls, so downloading many files from colleagues' workspace folders, which takes a
  credential per file, is not held near 1.7 files/s.
- A file registration whose response was lost is looked up on the platform instead of
  repeated, and adopts only the record of its own stored object. A job creation whose
  response was lost is reported as possibly created rather than sent again; check the
  platform before retrying it. A PUR job whose creation could not be confirmed is
  recorded as such, named at the end of the run and in `pur resume --dry-run`, and is
  never created again on resume unless `--recreate-indeterminate` says it is not on the
  platform.
- Cancel, Cancel Batch and Cancel All also cancel a retry that is still waiting to start,
  a failed folder creation ends a folder upload with an error instead of hanging, and the
  worker pool shrinks when the transfer count drops.
- Proxy warm-up connections are closed after use, and transfers with the same proxy
  settings share one connection pool.

### Windows

- Saving auto-download settings accepts local folders again; since v4.9.4 it refused every
  local folder. It now accepts any folder you can write to, including one on a mapped
  network drive.
- Several people signed in to one computer at once can each run auto-download.
  Auto-download that an earlier version started must be ended before this version can
  start it: run `rescale-int daemon stop --force`, or end the `rescale-int` process in
  Task Manager. Until then, Start says so.
- Each start of auto-download adds to `daemon-stderr.log` instead of replacing it.
- Opening Interlink while it is already open brings its window forward; it did nothing you
  could see.
- Interlink has no OpenGL drawing of its own: WebView2 draws the app's window, and both
  Windows packages bring its runtime. A computer without a GPU uses the same packages, with
  nothing to choose or set. The app's `--mesa-doctor` option, a report about the Mesa
  software renderer, which the Windows packages did not contain, is gone.
- The token-file permission warning no longer appears on every run.
- Error messages quote file patterns without doubling Windows backslashes.
- `jobs download --path-filter` matches as documented: `*` and `?` no longer run across a
  `/`, so `run_1/*.dat` no longer also takes files from folders inside `run_1`.

### Windows: auto-download runs in your session

Auto-download no longer runs as a Windows service. It runs in your own session, as on
macOS and Linux, so it can reach your mapped network drives and needs no administrator
rights. Contributed by @bdobrzelecki-rescale ([PR #64](https://github.com/rescale-labs/Rescale_Interlink/pull/64)).

- **It starts with the tray.** The MSI sets the tray to start when you sign in, and the
  tray starts auto-download if it is enabled, waiting up to a minute for a download folder
  on a mapped drive. The app starts the tray when you open it, unless a tray is already
  running on the computer, in another user's session for example. You can also use
  **Start Auto-Download** and **Stop Auto-Download** in the Setup tab, under
  **Auto-Download Control**. The tray can start, pause and resume auto-download and
  trigger a scan; stopping it is done in the Setup tab.
- **If you used the service:** open Interlink in each Windows account that needs
  auto-download, check its settings in the Setup tab and start it there.
- **A service installed by an earlier version removes itself** the next time Windows
  starts it, and uninstalling Interlink also tries to remove it. To remove it at once,
  run `rescale-int service uninstall` as administrator. While it is still running, Start
  says so.
- **The installer no longer starts anything.** After installing, open Interlink from the
  Start menu or the desktop shortcut. Upgrading, repairing and uninstalling end your own
  running Interlink first (the app, the tray, auto-download and any `rescale-int`
  command), so they no longer ask you to close programs or wait on them; other users'
  Interlink keeps running. After an upgrade, auto-download, if enabled, starts again with
  the tray: when you open Interlink or next sign in.

### Build and release

Go toolchain 1.26.12 with refreshed dependencies. Nine advisories in the frontend's build,
test and lint tools were cleared; none of them affected the shipped application. Release
builds use pinned toolchains: Go, checked against its published SHA-256; Node.js 24.21.0
(Node 20 is end of life), checksum-verified in the Linux build; and, for the Windows
installer, a WebView2 runtime pinned by version and SHA-256, whose build now stops if
the runtime could not be bundled completely. Every macOS and Windows release build runs the
Go and frontend test suites before packaging, and pushes to release branches and pull
requests also run the Go tests natively on Windows and Linux, and the frontend tests,
lint and build and `go vet` on macOS, and fail on Go files that `gofmt` would change. The
release workflow refuses a tag that does not match the version in the source. The Linux
release can now be built in GitHub Actions on AlmaLinux 8, with Go, Node.js, patchelf and
the AppImage tools it downloads checked against pinned SHA-256 sums, and its system
packages installed from the AlmaLinux and EPEL repositories. Every release asset, including
the Windows zip, now has a `.sha256` file that `shasum -a 256 -c` accepts.

`make build-darwin-amd64`, and with it `make build-all`, builds on an Apple silicon Mac.
make builds and packages one Windows binary: `build-windows-amd64-mesa`, which built the
same program under a second name, and `build-windows-all` are gone, as are the `install`,
`lint`, `preflight`, `version`, `check-stray` and `clean-stray` targets. `make help` lists
those there are.

### License feature sets on a job (#67)

**License Settings** in the job template gained **License Feature Name** and **Licenses Per Job**. Together they submit the job with a user-defined license feature set, so a job checks out a named feature from your own license server. Contributed by @ctusa-rescale ([PR #66](https://github.com/rescale-labs/Rescale_Interlink/pull/66)), with follow-up fixes by the maintainers.

```json
"userDefinedLicenseSettings": {
  "featureSets": [
    {"name": "USER_SPECIFIED_0", "features": [{"name": "ansys_hpc", "count": 8}]}
  ]
}
```

Both fields are optional, but only meaningful together: a name without a count, or a count without a name — including a negative count in a jobs CSV — is rejected rather than submitted as a job that quietly takes no license. `pur run`, `pur resume` and `pur submit-existing` refuse such a row as the jobs CSV loads, including `--dry-run` for `pur run` and `pur resume`, before anything is archived, uploaded or created, and a Single Job or PUR run started in the app, a PUR run started right after **Load Jobs File** included, refuses such a job with the same text before anything is archived or uploaded. Clearing the feature name in the GUI releases the count. Jobs CSVs carry them in new `LicenseFeatureName` and `LicensesPerJob` columns, and CSVs written before those columns still load.

An SGE script gives the same object in `#RESCALE_USER_DEFINED_LICENSE_SETTINGS`, written with a space or, as rescale-cli writes it, with `=`, and `jobs submit --script` and compat mode's `submit` send it as that object, with one or more feature sets; it used to go out as text, and the `=` spelling was ignored. A value that is not that object, or a feature that lacks a name or a count above zero, is refused with its line number before anything is uploaded; left empty after `=`, as rescale-cli allows, it sets nothing. Saving a job template as an SGE script writes its feature and count as the directive, and loading an SGE script reads a directive with one feature set holding one feature back into them; any other shape is refused, naming the line.

### Job template: project picker and coretype-aware core stepper

The **Project** field is now a dropdown of the projects the API key can see — the default project first, and each project's remaining budget alongside its name where the platform reports one — with a **Scan Projects** button beside it, matching **Scan Coretypes**. A project ID stored in a template that the account no longer lists is kept and shown as such rather than silently dropped. Contributed by @ctusa-rescale, with follow-up fixes by the maintainers.

The **Org Code** field has left the job template. It only ever existed to address the project-assignment endpoint, and the organization code is now resolved from the API key's own user profile and reused for the rest of the run, so choosing a project is all that is required. The field itself is preserved everywhere it was already written down — the `OrgCode` column of a jobs CSV, `org_code` in a PUR config file, and saved GUI templates — and an explicit value still overrides the resolved one, for an account whose profile reports a different code. Picking a project from the picker clears an organization code inherited from an older template, since the picker lists this key's projects.

The **Cores** control now steps through the core counts the selected coretype actually offers within a node, and whole nodes above that, instead of counting by one, so neither the stepper buttons nor the arrow keys can land on a value the platform rejects. Without coretype metadata the stepper, its hint and the empty-field default all use one node size.

### Known limitations

- A negative worker count typed in the PUR tab is not saved, nor is any other setting while
  it stands there, and the tab does not say so. Starting a run or a Single Job is then
  refused with a message that says where to correct it.
- In the app, let a run finish before you change the API key, the platform or the proxy. A
  PUR run, or a Single Job with **Archive Directory**, creates its jobs with the settings it
  started with, but the input files it uploads after the change go out with the new ones, so a
  job and its files can end up in different accounts. A Single Job with **Select Files** that
  is still uploading when the new settings come into use ends as failed, without a job, and
  the files it has uploaded stay in the account each went to. A run that is still queued when
  the API key or the platform is changed is kept, with the reason, until you click
  **Start Again**.
- Auto-download reads its API key and platform address as the command line does, also when the
  app or the tray starts it: `--api-key`, then `RESCALE_API_KEY`, then the token file, and
  `RESCALE_API_URL` before the platform in the settings. The app uses the saved key before
  `RESCALE_API_KEY` and does not read `RESCALE_API_URL`, so where these variables are set
  auto-download can work with another account than the one the app shows. On macOS and Linux,
  auto-download in the background has no terminal to show the warning about keys that differ;
  on Windows the warning is in `daemon-stderr.log`.
- The Single Job tab does not show how a job that waited in the queue ended, not even when it
  failed after the platform had created it. **Run History** in the Activity tab gives its job
  ID and the reason: look there before you submit the job again.
- After a cancel in the app, a folder that is being archived is archived to its end, and no
  other run can start until then. When the cancelled run never stops, for example because a
  network drive does not answer, restart the app to start another.
- In a folder download, a file-conflict prompt that is waiting for your answer stays open
  after another file's failure has stopped the download; answer it to finish.
- In `files download` and its shortcut `download`, **Abort** at the question about a file that
  already exists leaves out only that file. The others still download, and the next one that
  exists is asked about again. To stop the whole download, press Ctrl+C, then answer
  **Abort** to every question that is open or still opens: another answer can delete the
  local file without downloading the new one.
- The single-request download for a network that changes the Range header covers only
  legacy-format files. A file uploaded with the default (streaming) upload is always
  fetched from S3 in ranges and cannot be downloaded over such a network: ask your network
  team to let the Range header through unchanged, or use another network.
- That single request is not made while a resume record from an earlier attempt,
  `<file>.encrypted.download.resume`, lists finished parts or, in a download with one
  thread, cannot be read. If the download still ends with S3's refusal of the range
  header, delete that file and run the download again.
- After a download that S3 refused, the CLI can print `Resume state saved for <name>. To
  resume this download, run the same command again.` The rerun is refused too until the
  cause the error names is gone.
- In compat mode, whose scripts look for each file under its own name, two files of one
  download that land on the same local path are written to one local file, which can end up
  holding parts of both: two files with the same name in one folder and, on macOS and
  Windows, two files whose names differ only in upper and lower case. Use `jobs download` or
  `files download`, which keep them apart.
- In the app, files are compared within one download only. Two downloads started one after
  the other that lead to the same local path both write to it while the first is still
  running. Select the files together, or wait for the first to finish. Folders of one name
  are told apart within one selection only, too: downloaded one at a time, they go to the
  same local folder, after the question about a folder that already exists.
- In the app, when a folder download refused a file because a local folder has its name, move
  that folder away before you click **Retry**. With the folder still there, the file is saved
  inside it, and a file of that name in the folder is replaced.
- A file in the legacy format (one that Interlink's default upload did not write) is first
  downloaded, still encrypted, as `<name>.encrypted` into the folder `<name>` goes to, and
  that file is removed once `<name>` is written. A file of your own called `<name>.encrypted`
  in that folder is overwritten and removed: move it away first.
- When a folder on Rescale holds two files of one name, answering **Overwrite** for that name in
  `folders upload-dir` replaces one of them. The other stays, and the question does not say
  that there are two.
- A local file that an earlier version wrote from two files of one name stays as it is, and
  auto-download does not fetch a job again that it has recorded as downloaded. Download the
  folder again, or the job with `jobs download`: both files arrive under names of their own,
  and the old one can be deleted.
- The remote file picker in Single Job and PUR lists the first page only, of a folder or of
  your jobs, and says so when there is more. To use a file that is not listed, put it in a My
  Library folder with fewer items and open that folder in the picker.
- The Activity tab shows **Run History**, with its **Load from disk** button, only once a run
  has ended since the app was opened, or when the app restored one as it started.
- On Windows the memory limit is set once, from the memory that is free when Interlink
  starts. An app opened while memory is short keeps a low limit, and can use more processor
  time in large transfers, until it is opened again.
- On Windows, while auto-download is enabled but stopped, the tray shows the error
  "Auto-download is taking longer than expected to respond". The Setup tab says it is
  stopped.
- A file with a name only Windows refuses downloads on macOS and Linux, so with
  auto-download on several computers, such a job completes on one of those and fails on a
  Windows computer.
- A `config.csv` that v4.9.8 or earlier saved after a region change can hold two platform
  addresses, and it loads the earlier region once more. Choose the region again and save.
- On Windows, saving settings or a jobs CSV can fail while another program, such as Excel,
  has `config.csv` or the jobs CSV open. The earlier file stays; close the other program and
  save again.
- Auto-download that the app, the tray or `daemon run --background` starts cannot ask for
  a proxy password, and none is saved, so it does not start behind a `basic` proxy with a
  user name. Run `rescale-int daemon run` in a terminal, which asks for the password, or
  use a proxy that needs none.
- Saving a job template as an SGE script leaves out some of its settings, among them the
  variable in its **License Settings** and the low-priority setting. Save it as JSON or
  CSV to keep them.
- `pur run` and `pur resume` create the `--folder` folder before they check the state
  file, so a run that is then refused can leave an empty folder.
- On a Linux computer several people use, if the app does not start, its message names a
  link that has to be removed.
- In the app, fill in only one of **Include Patterns** and **Exclude Patterns** (PUR tab, and
  Single Job with **Archive Directory**), and write the patterns without spaces:
  `*.dat,*.csv`. With both fields filled in, only the include patterns are used, and
  `config.csv` cannot be loaded afterwards: at its next start the app uses its default
  settings, with the North America region and no proxy, and does not say so. To get your
  settings back, quit the app before it saves anything (leaving a field in the PUR tab or
  starting auto-download saves too, over your settings), remove the `include_pattern` or the
  `exclude_pattern` line from `config.csv`, and start it again. A pattern typed after a
  space, as in `*.dat, *.csv`, matches nothing until the app is restarted, so files can be
  missing from the archive.
- In the File Browser, **Download**, **Delete**, **Recover** and **Delete Permanently** work
  on the selected items of the page on screen. Items selected on another page, or before a
  search, are still counted, on **Download** and as "… selected" below the list, but left
  out; the question that follows gives the right number. Finish one page before you go to
  the next.
- The PUR tab keeps **Common Input Files** and their options, the upload folder and **File
  Tags** for the next batch until the app is closed. A batch opened with **Load Jobs File**
  gets them too, and its pages do not show them. Restart the app before you load a jobs file
  that should not have them.
- Compat mode's `submit` does not upload the folder it is started in, as rescale-cli does: a
  job gets only the input files named on the command line. Check a script that calls
  `submit -i` before you move it over. See the CLI guide, "Compatibility Mode".
- When a job creation is answered with `502`, `503` or `504`, the job may exist on the
  platform all the same. Interlink reports it as failed, and `pur run` or `pur resume` with
  that state file creates it again. Look for a job of that name on the platform first. If it
  is there, it was created but not submitted, and its tags and project are not set: set them
  on its page and submit it with `pur submit-existing --ids <job ID>`. Put the jobs that are
  still to do in a jobs CSV of their own, with a new state file.
- At a terminal, the progress display can wipe the last lines of a transfer, such as
  `Successfully downloaded 2 file(s)` or the IDs of uploaded files. The exit code says
  whether it worked, and `files list` shows the IDs.
- In the Transfers tab, a finished folder transfer of one file can read "No files to upload"
  or "No files to download", beside its count of one completed file. The file was
  transferred.
- On macOS and Linux, `daemon run --background` prints `Daemon started with PID …` also when
  auto-download ends at once, for example without an API key. Check with `daemon status`.
- A line in `daemon.conf` that cannot be read makes auto-download run with default settings,
  without your download folder and name filters. After editing the file by hand, run
  `daemon config show`, which names such a line.
- When `pur run` is stopped just after it created a job, by Ctrl-C or a crash, that job's tags
  and project may not be set yet, and `pur resume` submits it without them. Check such jobs
  before you resume; see `pur resume` in the CLI guide.
- In the PUR tab, **File Tags** and a sweep's **Job Tags per Case** drop a comma or a space as
  it is typed, so a second tag runs into the first. Paste the whole list instead, such as
  `sweep-1, cfd`.
- Running an interrupted download of a large legacy-format file again can be refused with
  `insufficient disk space`, although the first attempt was not. The part already downloaded,
  `<name>.encrypted`, stays on the disk, and the check asks for room for the whole download
  again (2.3 times the file's size). Free that much space, or delete `<name>.encrypted` and
  `<name>.encrypted.download.resume` and run the download again; it then starts over.
- **Retry** on a failed file of an auto-download fetches it again into the job's folder, also
  when auto-download has fetched it by itself since then. If that Retry fails, is cancelled or
  is cut short by stopping auto-download, the local file can be removed although the job is
  tagged `autodownload:done`, and auto-download does not fetch it again. Before you click
  **Retry**, look for a newer row of the same job; the line below its name starts with
  `Attempt 2:` or higher. If a file is missing, use `jobs download`, or remove the job's
  `autodownload:done` tag.
- On Windows, do not choose the top of a drive, such as `D:\`, as the auto-download folder,
  and leave out a `\` at the end of a folder you type. The setting is saved but reads back as
  another path: auto-download then does not start, or saves into a folder of another name.
  Choose a folder on the drive, such as `D:\rescale-jobs`.
- An interrupted upload to S3 storage can be continued only with the Rescale account that
  started it. When the same, unchanged file is uploaded with another account of the same
  platform within seven days, the default upload fails each time with
  `failed to check the interrupted upload of <name>: …`. Delete `<file>.upload.resume` beside
  the file, then upload it again.
- The Job Status tab asks the platform for the status history of each job it lists, every
  time it is opened or refreshed: up to 51 requests for a page of 50. Opening or refreshing
  it several times within a minute can make a load take about half a minute, and other work
  of the same account in the app, in auto-download and on the command line waits for the
  request limit meanwhile.
- After the last part of an upload, Interlink reads the file once more to compute its
  checksum, and only then registers it. For a very large file this takes from minutes to
  hours. Meanwhile the app stays at 100%, and at a terminal the file's progress bar can be
  gone although the command is still running. Ctrl+C takes effect only when the pass is
  over; **Cancel** marks the upload cancelled at once, but the pass goes on. Let it finish:
  an upload ended in that time starts over.

### Documentation (#33)

README covers installing and starting Interlink, the CLI guide the commands, their flags and
the configuration keys, FEATURE_SUMMARY the features, and
ARCHITECTURE the design. SECURITY covers FIPS, credentials, proxies and logs, and TESTING
and CONTRIBUTING cover testing and building.

---

## v4.9.8 - May 30, 2026

### File Browser Trash Bin, and deletes now go to Trash Bin (#30)

A new **Trash** mode joins **My Library**, **My Jobs**, and **Legacy** in the File Browser's remote pane. Deleting a file or folder — in the GUI or via the CLI — moves it to Trash, where it can be restored or permanently removed, consistent with the Rescale web UI. Soft-delete uses the platform's archive endpoint; the CLI `files delete` and `folders delete` commands add a `--permanent` flag for irreversible deletion. The Upload control is disabled in Trash view. Contributed by @roque-rescale ([PR #47](https://github.com/rescale-labs/Rescale_Interlink/pull/47)).

### Folder uploads no longer fail on Windows reparse-point junctions

Folder uploads of trees containing legacy junctions (e.g. "My Music" / "My Pictures") previously aborted mid-batch. The streaming walker now skips reparse points that resolve to directories instead of emitting them as files. Skipped entries are surfaced in the Activity log, `interlink.log`, and the Transfers tab, so uploads no longer silently drop files.

### Job submission fixes

- **Walltime** was submitted multiplied by 3600 (a 1-hour request became 3600 hours). It is now submitted correctly in hours across the GUI, CLI, and SGE-script paths, and a guard rejects legacy seconds-style values with a clear error.
- **Tags** entered for a job are now applied (the create-time field was ignored by the platform). Tags are comma-separated; multiple tags work.
- **Command validation errors**, such as an Abaqus command missing the required `interactive` keyword, now show an actionable hint instead of a raw API error.

### Automations load correctly

Loading automations no longer fails to decode when an automation defines environment variables.

### Folder upload and transfer UX

- Folder uploads no longer silently drop a folder when the destination already contains one with the same name.
- Starting a folder upload switches to the Transfers tab and shows an elapsed-time indicator during the destination check.
- A footer indicator shows when Interlink is pacing requests to stay within Rescale's API rate limits.
- The Transfers tab shows an indicator while transfers run and after they complete until the tab is viewed.
- File Browser state persists across tab switches, so an upload's confirmation and merge dialogs are not lost when navigating away.
- Uploading or downloading an empty folder now leaves a record in the Transfers tab like any other transfer, instead of disappearing.

### FIPS module pinned to the CMVP-validated version

Production builds now use `GOFIPS140=certified` — the Go Cryptographic Module version with a CMVP validation certificate — rather than `latest`. The `fips` build tag and the non-FIPS run guard are unchanged. Security-relevant dependencies were also refreshed.

### Other improvements

- Refreshed the Interlink logo for dark-mode surfaces. Contributed by @kday-rescale ([PR #51](https://github.com/rescale-labs/Rescale_Interlink/pull/51)).
- File Browser: status messages moved above the file panes; pane labels bolded.
- Credential-source reporting tightened so the GUI and CLI agree on the authoritative source.
- PUR transfer accounting aligned so the GUI and CLI report the same totals.
- Setup tab clarifies the "Remove saved key" action when an environment-variable key is active.

---

## v4.9.6 - May 9, 2026

### Linux file picker reliability on restricted desktop environments (#41)

File and folder picker dialogs on Linux now route through the freedesktop xdg-desktop-portal D-Bus interface, bypassing the WebKitGTK code path that caused a reproducible hard crash on some RHEL 9 VDIs. All dialog entry points (single-file, multi-file, folder, save-file, error-report, log-export) share the portal path, so the fix applies uniformly across Setup, Single Job, PUR, File Browser, and Transfers. Falls back to the previous GTK path when xdg-desktop-portal is unavailable; set `RESCALE_DISABLE_PORTAL=1` to force the legacy path. Behavior on macOS and Windows is unchanged.

### Template license values now survive a round-trip cleanly (#39)

Saving a template with a CUSTOM license value of the form `KEY=value` and reloading it no longer silently reclassifies the entry as a preset with a shortened value — a bug that looked like Interlink had corrupted the value on load. New hints also guide the experience: a type-time nudge when a CUSTOM value matches a known preset, a load-time explanation for pre-existing templates saved in the old state, and a sharper validation error for CUSTOM values that aren't in `KEY=value` form.

### Upload progress is always visible in Single Job and PUR (#42)

Single Job uploads now show live per-file progress in a job-rows table while the upload runs; previously the table didn't render in the executing state and the GUI looked frozen during long uploads. PUR uploads no longer briefly "lose" their progress display mid-upload — a state-merge issue could show an in-progress upload as pending while bytes were actively flowing.

### Short-lived JWT credentials

The API client now accepts short-lived session JWTs in addition to long-lived API tokens, selecting the correct `Authorization` scheme automatically based on the credential shape. Useful for agent-style integrations. See [#48](https://github.com/rescale-labs/Rescale_Interlink/issues/48) for the follow-up on automatic refresh for transfers that outlive the token.

---

## v4.9.5 - April 21, 2026

### File Browser: Typed-path errors are surfaced (#37)

- When a user types a path into the File Browser and the underlying directory read fails (permission denied, path not found, timeout), the OS-level error message is now displayed as a red banner instead of silently showing an empty list.
- Slow directory reads (over 5s) now show an amber warning banner above the file list rather than appearing as a long unexplained load.
- Rapid navigation no longer leaks "Operation cancelled" errors to the UI; the local pane now has a generation guard that discards stale responses, matching the remote pane's existing behavior.

### File Browser: Hidden-files toggle now actually fetches hidden files

- The "show hidden" toggle was previously a client-side filter only; the backend was always called with `includeHidden=false`, so hidden files were never returned. Fixed by switching to `ListLocalDirectoryEx(path, showHidden)`. Toggling now produces the expected result.

### Linux: Addresses a known WebKitGTK signal-handler crash class (#41)

- **Upgraded embedded Wails runtime to v2.12.0.** Upstream (wailsapp/wails#3965, fixes in wailsapp/wails#4855 and wailsapp/wails#4921) documents a long-standing Linux crash where WebKit2GTK's signal handler installation lacked the `SA_ONSTACK` flag, causing Go-side panics in JS-bound methods to terminate the process with `signal 11 received but handler not on signal stack`. Some Rescale VDI users reported hard-crashes when opening file/folder pickers on RHEL 9; the symptom matches this class.
- **Defense-in-depth layers added** to reduce residual crash modes:
  - Per-call `runtime.ResetSignalHandlers()` immediately before each native dialog call on Linux. A one-shot startup call is insufficient — WebKit can re-install its handlers at any time — so the reset runs right before the CGo boundary.
  - Process-wide dialog mutex: a second concurrent picker attempt now returns a clean "dialog already open" error instead of stacking and deadlocking the GTK main loop.
  - Named return values plus panic-recovery inside each dialog binding, so a recovered panic returns a real error rather than a false-success zero value.
  - Structured logging around each dialog invocation so that if a crash still occurs, the last log line shows exactly which binding was active when the process died.
- **Linux environment mitigations** for known-fragile subsystems, set at early init and opt-out-able:
  - `GIO_USE_VFS=local` — disables GVFS remote-backend enumeration in the file chooser. Interlink does not use GVFS remote paths; on some VDIs a broken GVFS/D-Bus setup crashes the chooser during widget construction. Opt out with `RESCALE_ENABLE_GVFS=1`.
  - `WEBKIT_DISABLE_DMABUF_RENDERER=1` — forces WebKitGTK off the DMA-BUF rendering path, which is known-broken on RHEL 9 and is a suspected trigger for GPU-state-dependent dialog instability. Opt out with `RESCALE_GPU_ACCEL=1`.

If you have experienced a hard crash when opening a file or folder picker on a Linux VDI, please update and let us know whether it persists.

---

## Earlier releases

Published builds of earlier releases are on the
[GitHub Releases page](https://github.com/rescale-labs/Rescale_Interlink/releases).

The app's update notification (v4.8.2) is based on a contribution by @roque-rescale ([PR #14](https://github.com/rescale-labs/Rescale_Interlink/pull/14)).
