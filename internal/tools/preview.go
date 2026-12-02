package tools

import "strings"

// Preview describes the operation with bounded before/after evidence.
func Preview(name string, args map[string]any) string {
	var text string
	switch name {
	case "bash", "run_shell":
		text = argStr(args, "command")
	case "patch":
		text = argStr(args, "patch_text", "patch")
	case "edit":
		text = UnifiedDiff(argStr(args, "oldText", "old_string"), argStr(args, "newText", "new_string"), argStr(args, "path"))
	case "write":
		text = "Write " + argStr(args, "path") + "\n" + argStr(args, "content")
	default:
		text = argStr(args, "path", "url")
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 60 {
		text = strings.Join(lines[:45], "\n") + "\n[... preview shortened ...]\n" + strings.Join(lines[len(lines)-10:], "\n")
	}
	return truncatedOutput(text, 6000)
}
