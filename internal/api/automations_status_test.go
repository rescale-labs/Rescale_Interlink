package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Listing automations reports a refusal as an error that names its status,
// even when the refusal's body is JSON. A 200 page lists, and a 404, which
// some accounts get, lists none.
func TestListAutomationsReportsHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusOK, `{"count":1,"results":[{"id":"a1","name":"Simple"}]}`},
		{http.StatusUnauthorized, `{"detail":"Invalid token."}`},
		{http.StatusForbidden, `{"detail":"You do not have permission to perform this action."}`},
		{http.StatusNotFound, `{"detail":"Not found."}`},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		automations, err := newTestClient(t, server.URL).ListAutomations(context.Background())
		server.Close()

		if tc.status == http.StatusOK {
			if err != nil || len(automations) != 1 || automations[0].ID != "a1" {
				t.Errorf("200: got %v, %v, want the one automation", automations, err)
			}
			continue
		}
		if tc.status == http.StatusNotFound {
			if err != nil || automations == nil || len(automations) != 0 {
				t.Errorf("404: got %#v, %v, want an empty list and no error", automations, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("status %d", tc.status)) {
			t.Errorf("%d: got %v, %v, want an error naming the status", tc.status, automations, err)
		}
	}
}
