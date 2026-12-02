package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchLatestReleaseUsesAFFERCLIRepoAndLimitsBody(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if strings.Contains(r.URL.Path, "/repos/affer-dev/affer/") {
			t.Errorf("old repository used: %s", r.URL.Path)
		}
		if strings.Contains(r.URL.Path, "/pad") {
			_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","pad":"` + strings.Repeat("x", 200*1024) + `"}`))
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"v1.2.3"}`))
	}))
	defer srv.Close()
	old := githubAPIBase
	githubAPIBase = srv.URL
	defer func() { githubAPIBase = old }()

	if got := fetchLatestRelease(); got != "1.2.3" {
		t.Fatalf("latest = %q, want 1.2.3", got)
	}
	if !strings.HasPrefix(gotPath, "/repos/affer-dev/affer-cli/") {
		t.Fatalf("unexpected API path %q", gotPath)
	}

	// A response body beyond 64KB must not be decoded.
	githubAPIBase = srv.URL + "/pad"
	if got := fetchLatestRelease(); got != "" {
		t.Fatalf("oversized body decoded to %q, want empty", got)
	}
}
