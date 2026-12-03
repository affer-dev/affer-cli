package procenv

import "testing"

func TestFilteredRemovesCredentialShapedVariables(t *testing.T) {
	got := Filtered([]string{
		"PATH=/bin",
		"OPENAI_API_KEY=secret",
		"MY_TOKEN=secret",
		"PASSPHRASE=secret",
		"NORMAL=value",
	})
	joined := ""
	for _, kv := range got {
		joined += kv + "\n"
	}
	if joined == "PATH=/bin\nNORMAL=value\n" {
		return
	}
	t.Fatalf("filtered environment mismatch: %q", joined)
}

func TestMergeAllowsExplicitConfiguredSecrets(t *testing.T) {
	got := Merge([]string{"OPENAI_API_KEY=inherited", "PATH=/bin", "REGION=base"}, map[string]string{"OPENAI_API_KEY": "explicit", "REGION": "override"})
	seen := map[string]string{}
	for _, kv := range got {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				seen[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	if seen["OPENAI_API_KEY"] != "explicit" || seen["PATH"] != "/bin" || seen["REGION"] != "override" {
		t.Fatalf("merge mismatch: %#v", seen)
	}
}
