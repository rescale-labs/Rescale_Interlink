package multipart

import (
	archivetar "archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/rescale/rescale-int/internal/util/tar"
)

// mkdirs creates each path under root, and writes an empty file for any path
// ending in a filename rather than a directory name.
func mkdirs(t *testing.T, root string, dirs []string, files []string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(root, f), []byte("valid"), 0644); err != nil {
			t.Fatalf("WriteFile %s: %v", f, err)
		}
	}
}

// resolvedTempDir is t.TempDir with symlinks resolved, as scan results are:
// macOS keeps temporary folders under the symlinked /var.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	return dir
}

func TestScanDirectories(t *testing.T) {
	tests := []struct {
		name string
		dirs []string
		// files are validation-pattern files created after dirs.
		files []string
		// opts is built from the temp root: singleDir true uses it as SingleDir,
		// otherwise partDirs are joined onto it.
		singleDir         bool
		partDirs          []string
		pattern           string
		validationPattern string
		runSubpath        string
		wantCount         int
		wantErr           bool
		validate          func(t *testing.T, results []ScanResult)
	}{
		{
			name:      "single dir matches every run",
			dirs:      []string{"Run_1", "Run_2", "Run_3"},
			singleDir: true, pattern: "Run_*", wantCount: 3,
			validate: func(t *testing.T, results []ScanResult) {
				for _, r := range results {
					if want := fmt.Sprintf("TestJob_%d", r.DirNumber); r.JobName != want {
						t.Errorf("job name %q, want %q: single-dir mode names no project", r.JobName, want)
					}
				}
			},
		},
		{
			name:      "validation pattern filters unvalidated runs",
			dirs:      []string{"Run_1", "Run_2"},
			files:     []string{filepath.Join("Run_1", "output.avg.fnc")},
			singleDir: true, pattern: "Run_*", validationPattern: "*.avg.fnc", wantCount: 1,
			validate: func(t *testing.T, results []ScanResult) {
				if got := filepath.Base(results[0].Directory); got != "Run_1" {
					t.Errorf("expected Run_1, got %s", got)
				}
			},
		},
		{
			// The validation walk is recursive, so a file in a subdirectory counts.
			name:      "validation file in a subdirectory",
			dirs:      []string{filepath.Join("Run_1", "subdir")},
			files:     []string{filepath.Join("Run_1", "subdir", "result.avg.fnc")},
			singleDir: true, pattern: "Run_*", validationPattern: "*.avg.fnc", wantCount: 1,
		},
		{
			name: "multi-part scan across project dirs",
			dirs: []string{
				filepath.Join("DOE_1", "Run_1"), filepath.Join("DOE_1", "Run_2"),
				filepath.Join("DOE_2", "Run_1"), filepath.Join("DOE_2", "Run_4"),
			},
			partDirs: []string{"DOE_1", "DOE_2"}, pattern: "Run_*", wantCount: 4,
			validate: func(t *testing.T, results []ScanResult) {
				for _, r := range results {
					project := filepath.Base(filepath.Dir(r.Directory))
					if want := fmt.Sprintf("TestJob_%d_%s", r.DirNumber, project); r.JobName != want {
						t.Errorf("job name %q, want %q", r.JobName, want)
					}
				}
			},
		},
		{
			name: "multi-part scan with validation",
			dirs: []string{
				filepath.Join("DOE_1", "Run_1"), filepath.Join("DOE_1", "Run_2"),
				filepath.Join("DOE_2", "Run_1"), filepath.Join("DOE_2", "Run_4"),
			},
			files: []string{
				filepath.Join("DOE_1", "Run_1", "output.avg.fnc"),
				filepath.Join("DOE_2", "Run_4", "output.avg.fnc"),
			},
			partDirs: []string{"DOE_1", "DOE_2"}, pattern: "Run_*", validationPattern: "*.avg.fnc", wantCount: 2,
			validate: func(t *testing.T, results []ScanResult) {
				names := make(map[string]bool)
				for _, r := range results {
					names[r.JobName] = true
				}
				if !names["TestJob_1_DOE_1"] {
					t.Error("expected Run_1 from DOE_1 to be validated")
				}
				if !names["TestJob_4_DOE_2"] {
					t.Error("expected Run_4 from DOE_2 to be validated")
				}
			},
		},
		{
			name: "run subpath",
			dirs: []string{
				filepath.Join("Simcodes", "Powerflow", "Run_1"),
				filepath.Join("Simcodes", "Powerflow", "Run_2"),
			},
			singleDir: true, runSubpath: filepath.Join("Simcodes", "Powerflow"),
			pattern: "Run_*", wantCount: 2,
		},
		{
			name:      "empty pattern is an error",
			singleDir: true, wantErr: true,
		},
		{
			name:      "no matching directories is an error",
			singleDir: true, pattern: "Run_*", wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			mkdirs(t, root, tt.dirs, tt.files)

			opts := ScanOpts{
				Pattern:           tt.pattern,
				ValidationPattern: tt.validationPattern,
				RunSubpath:        tt.runSubpath,
				BaseJobName:       "TestJob",
				StartIndex:        1,
			}
			if tt.singleDir {
				opts.SingleDir = root
			}
			for _, p := range tt.partDirs {
				opts.PartDirs = append(opts.PartDirs, filepath.Join(root, p))
			}

			results, err := ScanDirectories(opts)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %d results", len(results))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(results) != tt.wantCount {
				t.Fatalf("expected %d results, got %d", tt.wantCount, len(results))
			}
			if tt.validate != nil {
				tt.validate(t, results)
			}
		})
	}
}

// The scan root names one directory; it is not part of the pattern. Joining the
// two before globbing made the root's own characters syntax, so a project
// folder called "proj [v2]" read as a character class and the scan returned run
// directories from the sibling "proj v" instead.
func TestScanDirectories_RootMetacharactersAreLiteral(t *testing.T) {
	for _, tt := range []struct {
		name  string
		root  string // the project directory the scan is pointed at
		decoy string // the sibling the joined pattern matched instead
	}{
		{"character class", "proj [v2]", "proj v"},
		{"single-character wildcard", "proj?x", "projAx"},
		{"star", "proj*x", "projAx"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.ContainsAny(tt.root, `?*`) {
				t.Skip("Windows filenames cannot contain ? or *")
			}

			base := resolvedTempDir(t)
			mkdirs(t, base, []string{
				filepath.Join(tt.root, "Run_1"),
				filepath.Join(tt.decoy, "Run_9"),
			}, nil)

			results, err := ScanDirectories(ScanOpts{
				SingleDir:   filepath.Join(base, tt.root),
				Pattern:     "Run_*",
				BaseJobName: "job",
				StartIndex:  1,
			})
			if err != nil {
				t.Fatalf("ScanDirectories failed: %v", err)
			}
			if len(results) != 1 {
				t.Fatalf("%d results, want 1: %v", len(results), results)
			}
			want := filepath.Join(base, tt.root, "Run_1")
			if results[0].Directory != want {
				t.Errorf("Directory = %s, want %s", results[0].Directory, want)
			}
		})
	}
}

// The multi-directory scan is the path `pur make-dirs-csv --part-dirs` takes,
// and it joined the part directory onto the pattern just as the single-directory
// scan did; the same bracketed folder must not scan its sibling here either.
func TestCollectAllRunDirectories_RootMetacharactersAreLiteral(t *testing.T) {
	base := t.TempDir()
	mkdirs(t, base, []string{
		filepath.Join("proj [v2]", "Run_1"),
		filepath.Join("proj v", "Run_9"),
	}, nil)

	runs, err := CollectAllRunDirectories([]string{filepath.Join(base, "proj [v2]")}, "", "Run_*", nil)
	if err != nil {
		t.Fatalf("CollectAllRunDirectories: %v", err)
	}
	if len(runs) != 1 || filepath.Base(runs[0].RunPath) != "Run_1" {
		t.Fatalf("runs = %+v, want only Run_1 under the bracketed project", runs)
	}
}

// The pattern is matched inside the scan root, so one that names somewhere else
// cannot be honored; the joined form used to reach outside the root silently.
func TestScanDirectories_PatternMustStayUnderTheRoot(t *testing.T) {
	for _, tt := range []struct {
		name    string
		pattern func(base string) string
		wantErr string
	}{
		{
			name:    "absolute",
			pattern: func(base string) string { return filepath.Join(base, "Run_*") },
			wantErr: "absolute path",
		},
		{
			name:    "climbing out of the root",
			pattern: func(string) string { return filepath.Join("..", "Run_*") },
			wantErr: "outside the scan root",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			mkdirs(t, base, []string{"Run_7", filepath.Join("proj", "Run_1")}, nil)

			pattern := tt.pattern(base)
			results, err := ScanDirectories(ScanOpts{
				SingleDir:   filepath.Join(base, "proj"),
				Pattern:     pattern,
				BaseJobName: "job",
				StartIndex:  1,
			})
			if err == nil {
				t.Fatalf("pattern %q was accepted: %v", pattern, results)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not say %q", err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), pattern) {
				t.Errorf("error %q does not name the pattern %q", err, pattern)
			}
		})
	}
}

// make-dirs-csv writes these directories into the jobs CSV, and `pur run`
// resolves a relative one against its own working directory. A relative --cwd
// or --part-dirs must still give paths that name the same folders from anywhere.
func TestScanDirectories_DirectoriesAreAbsolute(t *testing.T) {
	base := resolvedTempDir(t)
	mkdirs(t, base, []string{filepath.Join("proj", "Run_1"), filepath.Join("DOE_1", "Run_2")}, nil)
	t.Chdir(base)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	for _, tt := range []struct {
		name string
		opts ScanOpts
		want string
	}{
		{"single directory", ScanOpts{SingleDir: "proj"}, filepath.Join(wd, "proj", "Run_1")},
		{"multi-part", ScanOpts{PartDirs: []string{"DOE_1"}}, filepath.Join(wd, "DOE_1", "Run_2")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.Pattern, tt.opts.BaseJobName, tt.opts.StartIndex = "Run_*", "job", 1
			results, err := ScanDirectories(tt.opts)
			if err != nil {
				t.Fatalf("ScanDirectories: %v", err)
			}
			if len(results) != 1 || results[0].Directory != tt.want {
				t.Errorf("results = %+v, want one with Directory %s", results, tt.want)
			}
		})
	}
}

// A run directory without the validation file used to leave the batch without a
// word; the caller now hears of each one, in both scan modes, so it can say so.
func TestScanDirectories_ReportsValidationSkips(t *testing.T) {
	for _, multiPart := range []bool{false, true} {
		root := t.TempDir()
		mkdirs(t, root, []string{"Run_1", "Run_2", "Run_3"}, []string{filepath.Join("Run_2", "out.avg.fnc")})

		var skipped []string
		opts := ScanOpts{
			Pattern: "Run_*", ValidationPattern: "*.avg.fnc", BaseJobName: "job", StartIndex: 1,
			OnSkip: func(dir, _ string) { skipped = append(skipped, filepath.Base(dir)) },
		}
		if multiPart {
			opts.PartDirs = []string{root}
		} else {
			opts.SingleDir = root
		}
		results, err := ScanDirectories(opts)
		if err != nil || len(results) != 1 {
			t.Fatalf("multi-part=%v: %d results, %v; want Run_2 alone", multiPart, len(results), err)
		}
		if want := []string{"Run_1", "Run_3"}; !reflect.DeepEqual(skipped, want) {
			t.Errorf("multi-part=%v: skipped %v, want %v", multiPart, skipped, want)
		}
	}
}

// A part directory without the run subpath is passed over rather than failing
// the batch, and the caller hears of it with the reason.
func TestScanDirectories_ReportsProjectsWithoutRunSubpath(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, []string{filepath.Join("DOE_1", "sim", "Run_1"), filepath.Join("DOE_2", "Run_1")}, nil)

	var skipped []string
	results, err := ScanDirectories(ScanOpts{
		PartDirs:   []string{filepath.Join(root, "DOE_1"), filepath.Join(root, "DOE_2")},
		RunSubpath: "sim", Pattern: "Run_*", BaseJobName: "job", StartIndex: 1,
		OnSkip: func(dir, reason string) { skipped = append(skipped, filepath.Base(dir)+": "+reason) },
	})
	if err != nil || len(results) != 1 {
		t.Fatalf("%d results, %v; want DOE_1's Run_1 alone", len(results), err)
	}
	if len(skipped) != 1 || !strings.HasPrefix(skipped[0], "DOE_2: ") || !strings.Contains(skipped[0], `"sim"`) {
		t.Errorf("skipped %q, want DOE_2 alone, naming the subpath", skipped)
	}
}

// make-dirs-csv's paths used to be relative, and `pur run` resolved them with
// pathutil.ResolveAbsolutePath, symlinks included. Absolute, they skip that, so
// the scan resolves them the same way: a run folder that is a symlink must
// archive the folder's contents each way a run directory is archived, and keep
// the job name the scanned folder gives it.
func TestScanDirectories_SymlinkedRunIsArchivedByContents(t *testing.T) {
	base := t.TempDir()
	mkdirs(t, base, []string{filepath.Join("store", "case_9"), "proj"}, []string{filepath.Join("store", "case_9", "data.txt")})
	if err := os.Symlink(filepath.Join(base, "store", "case_9"), filepath.Join(base, "proj", "Run_1")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	results, err := ScanDirectories(ScanOpts{SingleDir: filepath.Join(base, "proj"), Pattern: "Run_*", BaseJobName: "job", StartIndex: 1})
	if err != nil || len(results) != 1 || results[0].JobName != "job_1" {
		t.Fatalf("results %+v, %v; want one job_1, named from Run_1", results, err)
	}

	dir, out := results[0].Directory, t.TempDir()
	for name, archive := range map[string]func(string) error{
		"ordinary":  func(p string) error { return tar.CreateTarGz(dir, p, false, "gzip") },
		"multipart": func(p string) error { return tar.CreateTarGz(dir, p, true, "gzip") },
		"filtered/flattened": func(p string) error {
			return tar.CreateTarGzWithOptions(dir, p, false, []string{"*.txt"}, nil, true, "gzip")
		},
	} {
		p := filepath.Join(out, strings.ReplaceAll(name, "/", "-")+".tar.gz")
		if err := archive(p); err != nil {
			t.Errorf("%s archive of %s: %v", name, dir, err)
			continue
		}
		held := false
		for entry, data := range archiveEntries(t, p) {
			held = held || filepath.Base(entry) == "data.txt" && data == "valid"
		}
		if !held {
			t.Errorf("%s archive of %s does not hold data.txt: %v", name, dir, archiveEntries(t, p))
		}
	}
}

// archiveEntries reads a .tar.gz into entry name -> contents.
func archiveEntries(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip %s: %v", path, err)
	}
	entries := map[string]string{}
	for tr := archivetar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return entries
		}
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		data, _ := io.ReadAll(tr)
		entries[h.Name] = string(data)
	}
}

// A run folder that is a symlink holds what its target holds, but the walk that
// validates it never descended into a symlinked root, so --validation-pattern
// rejected it. Links inside a run are still not followed.
func TestValidateRunDirectory_SymlinkedRun(t *testing.T) {
	base := t.TempDir()
	mkdirs(t, base, []string{filepath.Join("store", "case_9"), filepath.Join("store", "elsewhere"), "Run_2"},
		[]string{filepath.Join("store", "case_9", "out.avg.fnc"), filepath.Join("store", "elsewhere", "out.avg.fnc")})
	if err := os.Symlink(filepath.Join(base, "store", "case_9"), filepath.Join(base, "Run_1")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	if err := os.Symlink(filepath.Join(base, "store", "elsewhere"), filepath.Join(base, "Run_2", "linked")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if !ValidateRunDirectory(filepath.Join(base, "Run_1"), "*.avg.fnc") {
		t.Error("the symlinked Run_1 holds out.avg.fnc but was rejected")
	}
	if ValidateRunDirectory(filepath.Join(base, "Run_2"), "*.avg.fnc") {
		t.Error("Run_2 was accepted through a link inside it, which the walk does not follow")
	}
}
