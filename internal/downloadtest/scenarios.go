// Package downloadtest puts one table of download scenarios to every front end
// that downloads a job's or a folder's files. The front ends share the engine
// that fetches a file, but each has a policy of its own (internal/util/paths)
// for where the file goes and what is done about a file already there. The table
// pins what each of them does today, differences included, not what it should
// do: a change to a policy has to change its cells here.
//
// Each front end's test is in its own package, as TestDownloadScenarios, since
// nothing it is driven by is exported.
package downloadtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// FrontEnd is a way to download files, as the user knows it.
type FrontEnd string

const (
	CLIJob    FrontEnd = "jobs download"
	CLIFolder FrontEnd = "folders download-dir --merge"
	Compat    FrontEnd = "compat sync"
	AppFolder FrontEnd = "app, a folder merged"
	AppFiles  FrontEnd = "app, selected files"
	Daemon    FrontEnd = "auto-download"
)

// scenario is what is on the platform and in the local folder before a
// download, and what each front end makes of it.
type scenario struct {
	name   string
	remote []File
	// local is what is in the folder: "name" is a file with that content,
	// "name/" a folder, and "name@" a link to a file with that content.
	local    map[string]string
	together bool     // the files are downloaded at the same time
	only     []string // the systems the scenario is for; nil: all

	// want is "what is in the folder → what the front end reports", where "…"
	// stands for any text and "?" for any character. The CLI and compat mode
	// report an exit code and an error, the app the state of each row of its
	// Transfers tab, and auto-download the job's outcome and the reason it
	// records.
	want map[FrontEnd]string
}

var outDat = []File{{ID: "F1", Name: "out.dat"}}

var scenarios = []scenario{
	{
		name:   "one file, nothing in its place",
		remote: outDat,
		want:   allSaved("out.dat=<F1>", "out.dat completed"),
	},
	{
		// Most go by the size alone, so they keep the file and report success.
		// Auto-download goes by the checksum too, and the app replaces the file
		// when it was selected itself. In a folder download the app has no row
		// for a file it keeps, and "(no files)" when that leaves none.
		name:   "a file of the right size with other content",
		remote: outDat,
		local:  map[string]string{"out.dat": "mine"},
		want: map[FrontEnd]string{
			CLIJob:    "out.dat=mine → exit 0",
			CLIFolder: "out.dat=mine → exit 0",
			Compat:    "out.dat=mine → exit 0",
			AppFolder: "out.dat=mine → (no files) completed",
			AppFiles:  "out.dat=<F1> → out.dat completed",
			Daemon:    "out.dat=<F1> → downloaded",
		},
	},
	{
		name:   "a file of another size",
		remote: outDat,
		local:  map[string]string{"out.dat": "part of it"},
		want:   allSaved("out.dat=<F1>", "out.dat completed"),
	},
	{
		// The CLI saves the file beside the folder, under another name. The app
		// saves a selected file inside the folder. The rest refuse.
		name:   "a folder in the file's place",
		remote: outDat,
		local:  map[string]string{"out.dat/": ""},
		want: map[FrontEnd]string{
			CLIJob:    "out.dat.file=<F1>, out.dat/ → exit 0",
			CLIFolder: "out.dat.file=<F1>, out.dat/ → exit 0",
			Compat:    "out.dat/ → exit 33: refusing to download to …: it is not a regular file",
			AppFolder: "out.dat/ → out.dat failed: refusing to download to …: it is not a regular file",
			AppFiles:  "out.dat/, out.dat/out.dat=<F1> → out.dat completed",
			Daemon:    "out.dat/ → partial_failure: 1 of 1 file could not be downloaded: refusing to download to …: it is not a regular file",
		},
	},
	{
		// The link points at a file of the right size, and both are left alone.
		name:   "a symbolic link in the file's place",
		remote: outDat,
		local:  map[string]string{"out.dat@": "mine"},
		want: map[FrontEnd]string{
			CLIJob:    "out.dat@=mine → exit 1: refusing to download to …: it is a symbolic link",
			CLIFolder: "out.dat@=mine → exit 1: some files failed to download: 1 failed, the first: refusing to download to …: it is a symbolic link",
			Compat:    "out.dat@=mine → exit 33: refusing to download to …: it is a symbolic link",
			AppFolder: "out.dat@=mine → out.dat failed: refusing to download to …: it is a symbolic link",
			AppFiles:  "out.dat@=mine → out.dat failed: refusing to download to …: it is a symbolic link",
			Daemon:    "out.dat@=mine → partial_failure: 1 of 1 file could not be downloaded: refusing to download to …: it is a symbolic link",
		},
	},
	{
		// Each file gets a path of its own, but in compat mode. That writes both
		// to one path at once and reports success; which of the two is left is
		// down to timing.
		name:     "two files of one name",
		remote:   []File{{ID: "F1", Name: "out.dat"}, {ID: "F2", Name: "out.dat"}},
		together: true,
		want: map[FrontEnd]string{
			CLIJob:    "out_F1.dat=<F1>, out_F2.dat=<F2> → exit 0",
			CLIFolder: "out_F1.dat=<F1>, out_F2.dat=<F2> → exit 0",
			Compat:    "out.dat=<F?> → exit 0",
			AppFolder: "out_F1.dat=<F1>, out_F2.dat=<F2> → out_F1.dat completed, out_F2.dat completed",
			AppFiles:  "out_F1.dat=<F1>, out_F2.dat=<F2> → out_F1.dat completed, out_F2.dat completed",
			Daemon:    "out_F1.dat=<F1>, out_F2.dat=<F2> → downloaded",
		},
	},
	{
		// The same as for one name, since here both name one local file.
		name:     "two names that differ in case, where the system ignores it",
		remote:   []File{{ID: "F1", Name: "out.dat"}, {ID: "F2", Name: "Out.dat"}},
		together: true,
		only:     []string{"darwin", "windows"},
		want: map[FrontEnd]string{
			CLIJob:    "Out_F2.dat=<F2>, out_F1.dat=<F1> → exit 0",
			CLIFolder: "Out_F2.dat=<F2>, out_F1.dat=<F1> → exit 0",
			Compat:    "?ut.dat=<F?> → exit 0",
			AppFolder: "Out_F2.dat=<F2>, out_F1.dat=<F1> → Out_F2.dat completed, out_F1.dat completed",
			AppFiles:  "Out_F2.dat=<F2>, out_F1.dat=<F1> → Out_F2.dat completed, out_F1.dat completed",
			Daemon:    "Out_F2.dat=<F2>, out_F1.dat=<F1> → downloaded",
		},
	},
	{
		name:     "two names that differ in case, where the system does not",
		remote:   []File{{ID: "F1", Name: "out.dat"}, {ID: "F2", Name: "Out.dat"}},
		together: true,
		only:     []string{"linux"},
		want:     allSaved("Out.dat=<F2>, out.dat=<F1>", "Out.dat completed, out.dat completed"),
	},
	{
		name:   "a name with a control character, beside a good one",
		remote: []File{{ID: "F1", Name: "a.dat"}, {ID: "F2", Name: "b\t1.dat"}},
		want:   secondNameRefused(`filename cannot contain a control character: "b\t1.dat"`),
	},
	{
		name:   "a name only Windows refuses, on Windows",
		remote: []File{{ID: "F1", Name: "a.dat"}, {ID: "F2", Name: "b:1.dat"}},
		only:   []string{"windows"},
		want:   secondNameRefused(`filename cannot contain ':': "b:1.dat"`),
	},
	{
		name:   "a name only Windows refuses, on another system",
		remote: []File{{ID: "F1", Name: "a.dat"}, {ID: "F2", Name: "b:1.dat"}},
		only:   []string{"darwin", "linux"},
		want:   allSaved("a.dat=<F1>, b:1.dat=<F2>", "a.dat completed, b:1.dat completed"),
	},
	{
		// folders download-dir stops at the first file that fails, unless told
		// to go on. The rest download the others.
		name:   "the second of three files fails",
		remote: []File{{ID: "F1", Name: "a.dat"}, {ID: "F2", Name: "b.dat", Lost: true}, {ID: "F3", Name: "c.dat"}},
		want: map[FrontEnd]string{
			CLIJob:    `a.dat=<F1>, c.dat=<F3> → exit 1: download failed for "b.dat" (file F2, job JOB1, …HTTP 404…`,
			CLIFolder: `a.dat=<F1> → exit 1: some files failed to download: 1 failed, the first: download failed for "b.dat" (file F2, …HTTP 404…`,
			Compat:    "a.dat=<F1>, c.dat=<F3> → exit 33: failed to download b.dat: S3Storage download failed: …404…",
			AppFolder: "a.dat=<F1>, c.dat=<F3> → a.dat completed, b.dat failed: S3Storage download failed: …404…, c.dat completed",
			AppFiles:  "a.dat=<F1>, c.dat=<F3> → a.dat completed, b.dat failed: S3Storage download failed: …404…, c.dat completed",
			Daemon:    "a.dat=<F1>, c.dat=<F3> → partial_failure: 1 failed + 0 cancelled of 3 files; first failure: b.dat: S3Storage download failed: …404…",
		},
	},
}

// secondNameRefused is what comes of a.dat and a second file whose name is
// refused for reason. All agree: that file fails alone, and the other is
// downloaded.
func secondNameRefused(reason string) map[FrontEnd]string {
	return map[FrontEnd]string{
		CLIJob:    "a.dat=<F1> → exit 1: invalid filename from API for file F2: " + reason,
		CLIFolder: "a.dat=<F1> → exit 1: some files failed to download: 1 failed, the first: file at the top level not downloaded: " + reason,
		Compat:    "a.dat=<F1> → exit 33: invalid filename from API for file F2: " + reason,
		AppFolder: "a.dat=<F1> → a.dat completed, b?1.dat failed: file at the top level not downloaded: " + reason,
		AppFiles:  "a.dat=<F1> → a.dat completed, b?1.dat failed: invalid filename from API for file F2: " + reason,
		Daemon:    "a.dat=<F1> → partial_failure: 1 of 2 files could not be downloaded: " + reason,
	}
}

// allSaved is what comes of a download on which all agree: they leave files, and
// the app has rows for them.
func allSaved(files, rows string) map[FrontEnd]string {
	return map[FrontEnd]string{
		CLIJob:    files + " → exit 0",
		CLIFolder: files + " → exit 0",
		Compat:    files + " → exit 0",
		AppFolder: files + " → " + rows,
		AppFiles:  files + " → " + rows,
		Daemon:    files + " → downloaded",
	}
}

// Run puts each scenario to frontEnd. download downloads p's files into p.Dir,
// waits for the end, and returns what the front end reports.
func Run(t *testing.T, frontEnd FrontEnd, download func(t *testing.T, p *Platform) string) {
	for _, s := range scenarios {
		t.Run(string(frontEnd)+"/"+s.name, func(t *testing.T) {
			if s.only != nil && !slices.Contains(s.only, runtime.GOOS) {
				t.Skipf("only for %s", strings.Join(s.only, " and "))
			}
			home := t.TempDir()
			for _, name := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME"} {
				t.Setenv(name, home)
			}
			for _, name := range []string{"RESCALE_API_KEY", "RESCALE_API_URL", "RESCALE_CONFIG_FILE"} {
				t.Setenv(name, "")
			}
			p := newPlatform(t, s)
			fill(t, p.Dir, s.local)
			reported := download(t, p)
			if got := contents(p.Dir) + " → " + reported; !matches(s.want[frontEnd], got) {
				t.Errorf("%s: %s\n  it did:         %s\n  the table says: %s", s.name, frontEnd, got, s.want[frontEnd])
			}
		})
	}
}

// matches reports whether got is what want describes.
func matches(want, got string) bool {
	pattern := strings.NewReplacer("…", ".*", `\?`, ".").Replace(regexp.QuoteMeta(want))
	return regexp.MustCompile("(?s)^" + pattern + "$").MatchString(got)
}

// fill makes dir and puts local in it (see scenario).
func fill(t *testing.T, dir string, local map[string]string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range local {
		path := filepath.Join(dir, strings.TrimRight(name, "/@"))
		if strings.HasSuffix(name, "@") {
			target := filepath.Join(t.TempDir(), "target")
			if err := os.Symlink(target, path); err != nil {
				t.Skipf("cannot make a symbolic link here: %v", err)
			}
			path = target
		}
		var err error
		if strings.HasSuffix(name, "/") {
			err = os.Mkdir(path, 0o755)
		} else {
			err = os.WriteFile(path, []byte(content), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// contents lists what is in dir, in the notation of a scenario's local, but for
// the marker auto-download leaves in a job's folder.
func contents(dir string) string {
	var entries []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		name, _ := filepath.Rel(dir, path)
		if err != nil || name == "." || name == ".jobid" {
			return err
		}
		name = filepath.ToSlash(name)
		switch {
		case d.IsDir():
			entries = append(entries, name+"/")
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			name += "@"
		}
		content, err := os.ReadFile(path)
		entries = append(entries, name+"="+string(content))
		return err
	})
	if len(entries) == 0 {
		return "nothing"
	}
	slices.Sort(entries)
	return strings.Join(entries, ", ")
}
