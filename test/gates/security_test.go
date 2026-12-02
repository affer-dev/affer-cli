package gates

import (
	"os"
	"strings"
	"testing"
)

// The summary endpoint must rate-limit before it verifies the admin token,
// so an unauthenticated flood cannot buy unlimited token checks.
func TestWorkerSummaryRateLimitsBeforeAuth(t *testing.T) {
	src, err := os.ReadFile("../../telemetry-worker/src/index.ts")
	if err != nil {
		t.Fatalf("read worker source: %v", err)
	}
	s := string(src)
	i := strings.Index(s, `url.pathname === "/v1/summary"`)
	if i < 0 {
		t.Fatal("summary route not found")
	}
	block := s[i:]
	if end := strings.Index(block, "const sql = createSqlClient(env);"); end > 0 {
		block = block[:end]
	}
	rate := strings.Index(block, "rateLimitOk(")
	auth := strings.Index(block, "verifyToken(")
	if rate < 0 || auth < 0 {
		t.Fatalf("summary block missing rateLimitOk (%d) or verifyToken (%d)", rate, auth)
	}
	if rate > auth {
		t.Error("rate limit must run before token verification")
	}
}

// The worker must never commit local secrets or wrangler state.
func TestWorkerSecretsGitignored(t *testing.T) {
	data, err := os.ReadFile("../../telemetry-worker/.gitignore")
	if err != nil {
		t.Fatalf("read worker .gitignore: %v", err)
	}
	for _, want := range []string{".dev.vars", ".wrangler/"} {
		if !strings.Contains(string(data), want) {
			t.Errorf(".gitignore missing %q", want)
		}
	}
}
