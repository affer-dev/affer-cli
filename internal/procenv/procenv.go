// Package procenv builds safer environments for child processes.
package procenv

import "strings"

// Filtered returns base without variables that commonly carry credentials.
// Explicit per-process configuration may re-add a variable after filtering.
func Filtered(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if SensitiveName(name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Merge returns a filtered base environment overridden by explicit values.
func Merge(base []string, explicit map[string]string) []string {
	out := Filtered(base)
	pos := make(map[string]int, len(out))
	for i, kv := range out {
		name, _, _ := strings.Cut(kv, "=")
		pos[name] = i
	}
	for k, v := range explicit {
		kv := k + "=" + v
		if i, ok := pos[k]; ok {
			out[i] = kv
		} else {
			pos[k] = len(out)
			out = append(out, kv)
		}
	}
	return out
}

// SensitiveName reports whether name is credential-shaped.
func SensitiveName(name string) bool {
	u := strings.ToUpper(name)
	for _, part := range []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSPHRASE", "CREDENTIAL", "COOKIE", "AUTH"} {
		if strings.Contains(u, part) {
			return true
		}
	}
	return false
}
