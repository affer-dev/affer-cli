package tools

import (
	"encoding/json"
	"fmt"
	"strings"
)

// TodoItem is one todo entry.
type TodoItem struct {
	Content    string `json:"content"`
	Status     string `json:"status"` // pending in_progress completed
	ActiveForm string `json:"activeForm,omitempty"`
}

func registerTodo(r *Registry) {
	r.add(Def{
		Name:        "todo",
		Description: "Replace the session todo list. At most one item may be in_progress.",
		Params: objSchema(map[string]any{
			"todos": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"content":    strP("what to do"),
						"status":     map[string]any{"type": "string", "enum": []any{"pending", "in_progress", "completed"}},
						"activeForm": strP("present-continuous label while in progress"),
					},
					"required": []any{"content", "status"},
				},
			},
		}, "todos"),
	}, func(ctx *Context, args map[string]any) Result {
		raw, err := json.Marshal(argAny(args, "todos"))
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		var todos []TodoItem
		if err := json.Unmarshal(raw, &todos); err != nil {
			return Result{IsErr: true, Output: "bad todos: " + err.Error()}
		}
		inProgress := 0
		for _, t := range todos {
			switch t.Status {
			case "pending", "in_progress", "completed":
			default:
				return Result{IsErr: true, Output: fmt.Sprintf("invalid status %q for %q", t.Status, t.Content)}
			}
			if t.Status == "in_progress" {
				inProgress++
			}
		}
		if inProgress > 1 {
			return Result{IsErr: true, Output: fmt.Sprintf("%d items in_progress; at most 1 allowed", inProgress)}
		}
		var b strings.Builder
		for _, t := range todos {
			fmt.Fprintf(&b, "[%s] %s\n", t.Status, t.Content)
		}
		if ctx.Todos != nil {
			if err := ctx.Todos(string(raw)); err != nil {
				return Result{IsErr: true, Output: "persist failed: " + err.Error()}
			}
		}
		return Result{Output: b.String()}
	})
}

func registerTask(r *Registry) {
	r.add(Def{
		Name: "task",
		Description: "Delegate a specific bounded task with a short description and a self-contained prompt. " +
			"Supply the goal, relevant paths/context, constraints, and expected findings; the helper does not inherit the conversation. " +
			"The built-in task profile is read-only. Returns only its final answer, or a visible error and partial findings " +
			"if it fails, times out, or reaches its round budget. Verify important findings before relying on them.",
		Params: objSchema(map[string]any{
			"description": strP("short task label"),
			"prompt":      strP("full instructions for the subagent"),
			"agent":       strP("optional agent profile name"),
		}, "description", "prompt"),
	}, func(ctx *Context, args map[string]any) Result {
		if ctx.Task == nil {
			return Result{IsErr: true, Output: "task tool unavailable in this context"}
		}
		out, err := ctx.Task(argStr(args, "description"), argStr(args, "prompt"), argStr(args, "agent"))
		if err != nil {
			message := err.Error()
			if strings.TrimSpace(out) != "" {
				message += "\n\nPartial findings:\n" + out
			}
			return Result{IsErr: true, Output: message}
		}
		return Result{Output: out}
	})
}

func registerDiagnostics(r *Registry) {
	r.add(Def{
		Name:        "diagnostics",
		Description: "Gather language-server diagnostics for a file (or the whole project).",
		Params:      objSchema(map[string]any{"path": strP("optional file path")}),
	}, func(ctx *Context, args map[string]any) Result {
		if ctx.Diagnostics == nil {
			return Result{Output: "<diagnostic_summary>no LSP servers configured</diagnostic_summary>"}
		}
		out, err := ctx.Diagnostics(normalizeDiagPath(ctx, argStr(args, "path")))
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		return Result{Output: out}
	})
}

// normalizeDiagPath normalizes ./x and relative paths against ctx.root.
func normalizeDiagPath(ctx *Context, p string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	return absPath(ctx, p)
}

func registerAsk(r *Registry) {
	r.add(Def{
		Name: "ask",
		Description: "Ask the user one or more questions with optional options. " +
			"Returns an explicit error in headless mode.",
		Params: objSchema(map[string]any{
			"questions": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"question": strP("the question"),
						"header":   strP("short header"),
						"options":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
					"required": []any{"question"},
				},
			},
		}, "questions"),
	}, func(ctx *Context, args map[string]any) Result {
		if ctx.Ask == nil {
			return Result{IsErr: true, Output: "interactive ask unavailable in headless mode"}
		}
		raw, _ := json.Marshal(argAny(args, "questions"))
		var qs []AskQuestion
		if err := json.Unmarshal(raw, &qs); err != nil {
			return Result{IsErr: true, Output: "bad questions: " + err.Error()}
		}
		if len(qs) == 0 {
			return Result{IsErr: true, Output: "no questions given"}
		}
		answers, err := ctx.Ask(qs)
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		out, _ := json.MarshalIndent(answers, "", "  ")
		return Result{Output: string(out)}
	})
}

// parseArgs decodes a raw JSON args string; empty string = empty object.
func parseArgs(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}
