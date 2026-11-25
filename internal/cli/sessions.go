package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
	"github.com/google/uuid"
)

// cmdSessions implements `affer sessions` (list/show/fork/delete).
func (c *CLI) cmdSessions(args []string) int {
	var sub string
	var all bool
	limit := 20
	force := false
	asJSON := false
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--all":
			all = true
		case a == "--limit":
			if i+1 >= len(args) {
				fmt.Fprintln(c.err(), "affer sessions: --limit requires a value")
				return ExitUsage
			}
			i++
			n := 0
			if _, err := fmt.Sscanf(args[i], "%d", &n); err != nil || n <= 0 {
				fmt.Fprintf(c.err(), "affer sessions: invalid --limit %q\n", args[i])
				return ExitUsage
			}
			limit = n
		case a == "--force":
			force = true
		case a == "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") && len(a) > 1 {
				fmt.Fprintf(c.err(), "affer sessions: unknown flag %q\n", a)
				return ExitUsage
			}
			if sub == "" {
				sub = a
			} else {
				positional = append(positional, a)
			}
		}
	}
	if sub == "" {
		sub = "list"
	}

	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return ExitError
	}
	st, err := store.Open(dbPath(cfg))
	if err != nil {
		fmt.Fprintf(c.err(), "affer: cannot open database: %v\n", err)
		return ExitError
	}
	defer st.Close()

	project := projectDir()
	switch sub {
	case "list":
		sessions, err := st.ListSessions(project, limit, all)
		if err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			for _, s := range sessions {
				_ = enc.Encode(s)
			}
			return ExitOK
		}
		if len(sessions) == 0 {
			fmt.Fprintln(c.out(), "no sessions")
			return ExitOK
		}
		for _, s := range sessions {
			title := s.Title
			if title == "" {
				title = "(untitled)"
			}
			fmt.Fprintf(c.out(), "%s  %s  %s  in=%d out=%d cost=$%.4f\n",
				s.ID, time.UnixMilli(s.TimeUpdated).Format("2006-01-02 15:04"), title,
				s.PromptTokens, s.CompletionTokens, s.Cost)
		}
		return ExitOK
	case "show":
		if len(positional) == 0 {
			fmt.Fprintln(c.err(), "affer sessions show: session id required")
			return ExitUsage
		}
		sess, err := st.GetSession(positional[0])
		if err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		history, err := st.History(sess.ID, true)
		if err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		enc := json.NewEncoder(c.out())
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"session": sess, "messages": history})
		return ExitOK
	case "fork":
		if len(positional) == 0 {
			fmt.Fprintln(c.err(), "affer sessions fork: session id required")
			return ExitUsage
		}
		src, err := st.GetSession(positional[0])
		if err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		newID := uuid.NewString()
		title := store.SuggestForkTitle(src.Title)
		if err := st.ForkSession(src.ID, newID, title); err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		fmt.Fprintf(c.out(), "%s\n", newID)
		return ExitOK
	case "delete":
		if len(positional) == 0 {
			fmt.Fprintln(c.err(), "affer sessions delete: session id required")
			return ExitUsage
		}
		if !force {
			fmt.Fprintln(c.err(), "affer sessions delete: refusing to delete without --force")
			return ExitError
		}
		if err := st.DeleteSession(positional[0]); err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return ExitError
		}
		return ExitOK
	default:
		fmt.Fprintf(c.err(), "affer sessions: unknown subcommand %q (want list|show|fork|delete)\n", sub)
		return ExitUsage
	}
}

var _ = schema.Session{}
