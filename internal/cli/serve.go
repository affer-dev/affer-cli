package cli

import (
	"fmt"

	"github.com/affer-dev/affer/internal/agent"
	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/eventbus"
	"github.com/affer-dev/affer/internal/server"
	"github.com/affer-dev/affer/internal/store"
	"github.com/affer-dev/affer/internal/tools"
)

// cmdServe implements `affer serve [--port N]`.
func (c *CLI) cmdServe(args []string) int {
	port := 4096
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--port":
			if i+1 >= len(args) {
				fmt.Fprintln(c.err(), "affer serve: --port requires a value")
				return ExitUsage
			}
			i++
			n := 0
			if _, err := fmt.Sscanf(args[i], "%d", &n); err != nil || n <= 0 || n > 65535 {
				fmt.Fprintf(c.err(), "affer serve: invalid --port %q\n", args[i])
				return ExitUsage
			}
			port = n
		default:
			fmt.Fprintf(c.err(), "affer serve: unknown flag %q\n", a)
			return ExitUsage
		}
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

	model := cfg.Model.String()
	perm := buildPermissionEngine(cfg, nil)
	bus := eventbus.NewBus()
	ag := agent.New(agent.Options{
		Model:      model,
		TitleModel: cfg.Agents["title"].Model.String(),
		ProjectDir: projectDir(),
		Store:      st,
		Bus:        bus,
		Perm:       perm,
		Registry:   tools.NewRegistry(),
		AutoCompact: cfg.AutoCompact,
		ResolveProvider: func(modelRef string) (ai.Provider, aiPrice, error) {
			return resolveVia(cfg, modelRef)
		},
	})

	srv := server.New(server.ServerDeps{
		Runner:     server.RealAgent{A: ag},
		Store:      st,
		ProjectDir: projectDir(),
	})
	fmt.Fprintf(c.out(), "affer server listening on 127.0.0.1:%d\n", port)
	if err := srv.Serve(port); err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return ExitError
	}
	return ExitOK
}
