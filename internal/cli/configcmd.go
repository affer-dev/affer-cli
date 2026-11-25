package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/paths"
)

// cmdConfig implements `affer config` (get/set/list).
func (c *CLI) cmdConfig(args []string) int {
	sub := "list"
	var rest []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	} else {
		rest = args
	}
	global := false
	var positional []string
	for _, a := range rest {
		switch {
		case a == "--global":
			global = true
		case strings.HasPrefix(a, "-") && len(a) > 1:
			fmt.Fprintf(c.err(), "affer config: unknown flag %q\n", a)
			return ExitUsage
		default:
			positional = append(positional, a)
		}
	}

	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return ExitError
	}

	switch sub {
	case "list", "show":
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		fmt.Fprintf(c.out(), "%s\n\ndata dir:  %s\ndb path:   %s\n",
			data, cfg.Data.Directory, dbPath(cfg))
		return ExitOK
	case "get":
		if len(positional) == 0 {
			fmt.Fprintln(c.err(), "usage: affer config get <dot.path>")
			return ExitUsage
		}
		v, ok := config.Get(cfg, positional[0])
		if !ok {
			fmt.Fprintf(c.err(), "affer config: no such key %q\n", positional[0])
			return ExitError
		}
		switch vv := v.(type) {
		case string:
			fmt.Fprintln(c.out(), vv)
		default:
			data, _ := json.Marshal(vv)
			fmt.Fprintln(c.out(), string(data))
		}
		return ExitOK
	case "set":
		if len(positional) < 2 {
			fmt.Fprintln(c.err(), "usage: affer config set <dot.path> <value> [--global]")
			return ExitUsage
		}
		dotPath := positional[0]
		raw := strings.Join(positional[1:], " ")
		value := coerceScalar(raw)
		// File-backed set honors config.SetInFile so comments and unknown
		// keys in the target file are preserved verbatim.
		path := ""
		switch {
		case global:
			path = paths.GlobalConfigPath()
		case c.Config != "":
			path = c.Config
		default:
			path = paths.FindProjectConfig(".")
			if path == "" {
				path = paths.GlobalConfigPath()
			}
		}
		if dir := dirOf(path); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
		}
		if _, err := os.Stat(path); os.IsNotExist(err) {
			doc := map[string]any{}
			if err := setDotPathMap(doc, dotPath, value); err != nil {
				fmt.Fprintf(c.err(), "affer: %v\n", err)
				return ExitError
			}
			data, _ := json.MarshalIndent(doc, "", "  ")
			if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
				fmt.Fprintf(c.err(), "affer: %v\n", err)
				return ExitError
			}
		} else if err := config.SetInFile(path, dotPath, value); err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		// Validate the mutated file parses cleanly.
		if _, err := config.Load(config.Options{ExtraPath: path}); err != nil {
			fmt.Fprintf(c.err(), "affer: config file no longer valid: %v\n", err)
			return ExitError
		}
		fmt.Fprintf(c.out(), "set %s = %s in %s\n", dotPath, raw, path)
		return ExitOK
	default:
		fmt.Fprintf(c.err(), "affer config: unknown subcommand %q (want get|set|list)\n", sub)
		return ExitUsage
	}
}

// coerceScalar interprets a raw CLI value as JSON scalar when possible.
func coerceScalar(raw string) any {
	switch strings.ToLower(raw) {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	}
	if raw == "" {
		return raw
	}
	if raw[0] == '"' || raw[0] == '{' || raw[0] == '[' {
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err == nil {
			return v
		}
		return raw
	}
	var num float64
	if _, err := fmt.Sscanf(raw, "%g", &num); err == nil && isNumeric(raw) {
		return num
	}
	return raw
}

func isNumeric(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' && r != '-' && r != '+' && r != 'e' && r != 'E' {
			return false
		}
	}
	return strings.TrimSpace(s) != ""
}

// setDotPathMap sets a dot path in a plain map for fresh config files.
func setDotPathMap(m map[string]any, dotPath string, value any) error {
	segs := strings.Split(dotPath, ".")
	cur := m
	for i, seg := range segs {
		if i == len(segs)-1 {
			cur[seg] = value
			return nil
		}
		next, ok := cur[seg].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[seg] = next
		}
		cur = next
	}
	return nil
}

func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[:i]
		}
	}
	return ""
}
