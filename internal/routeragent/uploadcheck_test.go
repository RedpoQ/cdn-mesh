package routeragent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func uploadProbeConfig(t *testing.T, endpoint string) Config {
	t.Helper()
	root := t.TempDir()
	token := filepath.Join(root, "upload.token")
	if err := os.WriteFile(token, []byte("upload-secret-value"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{NetworkID: "mobile-home", VPSIDs: []string{"sj"}, Endpoint: endpoint, TokenFile: token}
}

// A rejection of the invalid candidate is the success signal: it proves the
// route and the token work.
func TestCheckUploadTreatsRejectionAsSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upload-secret-value" {
			t.Errorf("probe did not carry the token: %q", r.Header.Get("Authorization"))
		}
		http.Error(w, "candidate is not a Cloudflare address", http.StatusBadRequest)
	}))
	defer server.Close()
	probe := CheckUpload(context.Background(), uploadProbeConfig(t, server.URL))
	if !probe.OK || probe.Status != http.StatusBadRequest || !strings.Contains(probe.Message, "not a Cloudflare address") {
		t.Fatalf("unexpected result: %+v", probe)
	}
}

func TestCheckUploadClassifiesFailures(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		wantOK  bool
		mention string
	}{
		{"token", http.StatusUnauthorized, false, "token rejected"},
		{"route", http.StatusNotFound, false, "not routed"},
		{"proxy", http.StatusBadGateway, false, "not routed"},
		{"too lax", http.StatusOK, false, "accepted an invalid measurement"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			probe := CheckUpload(context.Background(), uploadProbeConfig(t, server.URL))
			if probe.OK != tc.wantOK || !strings.Contains(probe.Message, tc.mention) {
				t.Fatalf("unexpected result: %+v", probe)
			}
		})
	}
}

func TestCheckUploadReportsUnreachableEndpoint(t *testing.T) {
	probe := CheckUpload(context.Background(), uploadProbeConfig(t, "http://127.0.0.1:1/measurements"))
	if probe.OK || !strings.Contains(probe.Message, "cannot reach") {
		t.Fatalf("unexpected result: %+v", probe)
	}
}
