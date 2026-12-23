package validation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/reporting"
)

// The platform refuses a job on an inactive core type, so a plan that checks
// core types refuses it too, as a usage error, like one that does not exist.
func TestCoreTypeValidatorAcceptsOnlyActiveCoreTypes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listed := `{"code": "emerald", "isActive": true}, {"code": "onyx", "isActive": true}`
		if r.URL.Query().Get("isActive") != "true" {
			listed += `, {"code": "zinc", "isActive": false}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results": [` + listed + `]}`))
	}))
	defer server.Close()
	v := NewCoreTypeValidator(api.NewClientForTest(&config.Config{APIBaseURL: server.URL, APIKey: "test"}))
	if err := v.FetchCoreTypes(context.Background()); err != nil {
		t.Fatal(err)
	}

	for _, active := range []string{"emerald", " Onyx "} {
		if err := v.Validate(active); err != nil {
			t.Errorf("Validate(%q) returned %v for an active core type", active, err)
		}
	}
	for refused, similar := range map[string]string{"zinc": "emerald, onyx", "emerald_max": "emerald"} {
		want := `core type "` + refused + `" is not one of the platform's active core types, so a job on it would be refused; ` +
			`did you mean: ` + similar + ` ('rescale-int hardware list' shows them all)`
		if err := v.Validate(refused); err == nil || err.Error() != want || !reporting.IsUsageError(err) {
			t.Errorf("Validate(%q) returned %v, want the usage error %q", refused, err, want)
		}
	}
}
