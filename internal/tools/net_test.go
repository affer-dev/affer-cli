package tools

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBlockedFetchHost(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.1.2.3", "::1", "0.0.0.0",
		"localhost", "foo.localhost",
		"169.254.169.254", "10.1.2.3", "172.16.0.1", "192.168.1.1",
		"fe80::1", "fc00::1",
		"fe80::1%eth0", "::1%1", "fc00::1%eth0",
	}
	for _, h := range blocked {
		if !blockedFetchHost(h) {
			t.Errorf("%q must be blocked", h)
		}
	}
	for _, h := range []string{"93.184.216.34", "8.8.8.8", "example.com", ""} {
		if blockedFetchHost(h) {
			t.Errorf("%q must not be blocked", h)
		}
	}
}

func TestFetchToolBlocksLoopback(t *testing.T) {
	ctx, _ := newTestCtx(t)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret"))
	}))
	defer ts.Close()
	for _, u := range []string{ts.URL, "http://localhost:8080/"} {
		res := run(t, ctx, "fetch", `{"url":"`+u+`"}`)
		if !res.IsErr || !strings.Contains(res.Output, "loopback, link-local, or private") {
			t.Errorf("%s must be blocked, got err=%v out=%q", u, res.IsErr, res.Output)
		}
	}
}

func TestFetchClientRedirectPolicy(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()
	client := newFetchClient(2*time.Second, nil)

	req, _ := http.NewRequest(http.MethodGet, ts.URL, nil)
	if err := client.CheckRedirect(req, []*http.Request{{URL: req.URL}}); !errors.Is(err, ErrBlockedFetchAddr) {
		t.Fatalf("redirect to loopback must be blocked, got %v", err)
	}

	ftpReq, _ := http.NewRequest(http.MethodGet, "ftp://example.com/x", nil)
	if err := client.CheckRedirect(ftpReq, nil); err == nil || !strings.Contains(err.Error(), "non-http(s)") {
		t.Fatalf("non-http redirect must be blocked, got %v", err)
	}

	var seen string
	cb := newFetchClient(2*time.Second, func(u string) error { seen = u; return nil })
	allow, _ := http.NewRequest(http.MethodGet, "https://example.com/ok", nil)
	if err := cb.CheckRedirect(allow, nil); err != nil {
		t.Fatalf("public redirect rejected: %v", err)
	}
	if seen != "https://example.com/ok" {
		t.Fatalf("permission callback not called, saw %q", seen)
	}

	via := make([]*http.Request, 5)
	if err := cb.CheckRedirect(allow, via); err == nil || !strings.Contains(err.Error(), "5 redirects") {
		t.Fatalf("redirect cap not enforced, got %v", err)
	}

	blockedCB := newFetchClient(2*time.Second, func(u string) error { return errors.New("deny rule") })
	if err := blockedCB.CheckRedirect(allow, nil); err == nil || !strings.Contains(err.Error(), "deny rule") {
		t.Fatalf("permission callback error not propagated, got %v", err)
	}
}

func TestFetchDialBlocksScopedPrivateIPv6(t *testing.T) {
	for _, addr := range []string{"[fe80::1%eth0]:80", "[::1%1]:80", "[fc00::1%eth0]:443"} {
		if err := fetchDialControl("tcp", addr, nil); !errors.Is(err, ErrBlockedFetchAddr) {
			t.Errorf("scoped private address %q bypassed dial guard: %v", addr, err)
		}
	}
}

func TestFetchCacheRechecksRedirectPermissions(t *testing.T) {
	ctx, _ := newTestCtx(t)
	url := "https://cache-policy.invalid/" + t.Name()
	fetchLRU.put("markdown|"+url, "previously permitted content", "text/plain", "https://blocked.invalid/final")
	ctx.CheckRedirect = func(target string) error { return errors.New("redirect is no longer allowed") }
	res := auditRun(t, ctx, "fetch", map[string]any{"url": url})
	if !res.IsErr || !strings.Contains(res.Output, "cached redirect blocked") || strings.Contains(res.Output, "previously permitted content") {
		t.Fatalf("cache bypassed changed redirect rules: %+v", res)
	}
}
