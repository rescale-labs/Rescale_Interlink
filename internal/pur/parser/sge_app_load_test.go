package parser

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Loading a script into the app refuses a line that sets an environment
// variable or turns the Rescale license on, naming it and the way out, while
// the request jobs submit --script and compat mode build from the same script
// carries both as before.
func TestSGEMetadataToJobSpec_RefusesEnvAndRescaleLicense(t *testing.T) {
	const head = "#!/bin/bash\n#RESCALE_NAME j\n#RESCALE_ANALYSIS user_included\n#RESCALE_CORES emerald\n" +
		"#RESCALE_CORES_PER_SLOT 2\n#RESCALE_WALLTIME 1\n"
	for _, tt := range []struct {
		line    string   // line 7 of the script
		refusal []string // what the app's refusal says; nil when the script loads
		env     map[string]string
		license bool
	}{
		{"#RESCALE_ENV_LM_LICENSE_FILE 1055@lic", []string{"RESCALE_ENV_LM_LICENSE_FILE at line 7",
			"variable LM_LICENSE_FILE", "License Settings", "jobs submit --script"},
			map[string]string{"LM_LICENSE_FILE": "1055@lic"}, false},
		{"#RESCALE_ENV_OMP_NUM_THREADS=8", []string{"RESCALE_ENV_OMP_NUM_THREADS at line 7"},
			map[string]string{"OMP_NUM_THREADS": "8"}, false},
		{"#USE_RESCALE_LICENSE", []string{"USE_RESCALE_LICENSE at line 7", "jobs submit --script"}, nil, true},
		{"#USE_RESCALE_LICENSE false", nil, nil, false},
		{"", nil, nil, false},
	} {
		path := filepath.Join(t.TempDir(), "job.sh")
		if err := os.WriteFile(path, []byte(head+tt.line+"\n./run.sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		m, err := NewSGEParser().Parse(path)
		if err != nil {
			t.Fatalf("%q: %v", tt.line, err)
		}

		spec, err := SGEMetadataToJobSpec(m)
		switch {
		case tt.refusal == nil && (err != nil || spec.JobName != "j"):
			t.Errorf("%q: the app loaded %q, %v; want the job", tt.line, spec.JobName, err)
		case tt.refusal != nil && err == nil:
			t.Errorf("%q: the app loaded the script", tt.line)
		case err != nil:
			for _, want := range tt.refusal {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%q: refusal %q does not say %q", tt.line, err, want)
				}
			}
		}

		req, err := m.ToJobRequest(context.Background(), &fakeLookup{})
		if err != nil {
			t.Fatalf("%q: request: %v", tt.line, err)
		}
		if a := req.JobAnalyses[0]; !maps.Equal(a.EnvVars, tt.env) || a.UseRescaleLicense != tt.license {
			t.Errorf("%q: request carries %v and license %v, want %v and %v", tt.line, a.EnvVars,
				a.UseRescaleLicense, tt.env, tt.license)
		}
	}
}
