package compat

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// submit adds each #RESCALE_TAGS tag to the job with its own request, after
// the create and before the submit. A tag that is not added leaves the submit
// successful, with a warning on standard error naming it and standard output
// exactly as when every tag is added.
func TestCompatSubmitAddsEachTagAfterCreate(t *testing.T) {
	orig := compatNow
	t.Cleanup(func() { compatNow = orig })
	compatNow = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }

	script := filepath.Join(t.TempDir(), "job.sge")
	if err := os.WriteFile(script, []byte("#!/bin/bash\n#RESCALE_TAGS autodownload,cfd\n./solve.sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout := map[int]string{}
	for _, tagStatus := range []int{http.StatusCreated, http.StatusInternalServerError} {
		f := newFakeSubmitAPI(t)
		f.tagStatus = tagStatus
		out := filepath.Join(t.TempDir(), "stdout")
		errOut := filepath.Join(t.TempDir(), "stderr")
		err := func() error {
			o, err := os.Create(out)
			if err != nil {
				t.Fatal(err)
			}
			defer o.Close()
			e, err := os.Create(errOut)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			defer func(so, se *os.File) { os.Stdout, os.Stderr = so, se }(os.Stdout, os.Stderr)
			os.Stdout, os.Stderr = o, e
			cmd := newSubmitCmd()
			cmd.SetContext(context.Background())
			SetCompatContext(cmd, &CompatContext{apiClient: f.client})
			return cmd.RunE(cmd, []string{script})
		}()
		if err != nil {
			t.Fatalf("tag answer %d: submit returned %v, want success", tagStatus, err)
		}
		f.mu.Lock()
		steps := f.steps
		f.mu.Unlock()
		want := []string{"create", `tag {"name":"autodownload"}`, `tag {"name":"cfd"}`, "submit"}
		if !reflect.DeepEqual(steps, want) {
			t.Errorf("tag answer %d: requests = %q, want %q", tagStatus, steps, want)
		}
		printed, _ := os.ReadFile(out)
		stdout[tagStatus] = string(printed)
		warning, _ := os.ReadFile(errOut)
		warned := strings.Contains(string(warning), "these tags were not added") &&
			strings.Contains(string(warning), `"autodownload"`) && strings.Contains(string(warning), `"cfd"`)
		if warned != (tagStatus != http.StatusCreated) {
			t.Errorf("tag answer %d: standard error was %q", tagStatus, warning)
		}
	}
	if stdout[http.StatusCreated] == "" || stdout[http.StatusInternalServerError] != stdout[http.StatusCreated] {
		t.Errorf("standard output with a tag not added:\n%s\nwant it as with every tag added:\n%s",
			stdout[http.StatusInternalServerError], stdout[http.StatusCreated])
	}
}
