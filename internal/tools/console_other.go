//go:build !windows

package tools

// decodeConsoleOutput is a no-op outside Windows: POSIX programs print in
// the locale encoding, which is UTF-8 on the systems affer supports.
func decodeConsoleOutput(s string) string { return s }
