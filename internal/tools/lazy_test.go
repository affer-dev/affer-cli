package tools

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestDeferredRegistryLifecycle(t *testing.T) {
	r := NewRegistry()
	r.AddDeferred(Def{
		Name:        "mcp__github__create_issue",
		Server:      "github",
		Description: "Create a GitHub issue",
		Params:      objSchema(map[string]any{"title": strP("Issue title")}, "title"),
	}, func(_ *Context, args map[string]any) Result {
		return Result{Output: "created:" + argStr(args, "title")}
	})

	for _, d := range r.Defs() {
		if d.Name == "mcp__github__create_issue" {
			t.Fatal("deferred tool must not appear in Defs()")
		}
	}
	for _, n := range r.Names() {
		if n == "mcp__github__create_issue" {
			t.Fatal("deferred tool must not appear in Names()")
		}
	}
	hasAll := false
	for _, n := range r.AllNames() {
		if n == "mcp__github__create_issue" {
			hasAll = true
		}
	}
	if !hasAll {
		t.Fatal("deferred tool missing from AllNames()")
	}
	if defs := r.DeferredDefs(); len(defs) != 1 || defs[0].Name != "mcp__github__create_issue" {
		t.Fatalf("DeferredDefs() = %+v, want 1 github tool", defs)
	}

	active, deferred := r.SearchTools("github issue", 10)
	if len(active) != 0 || len(deferred) != 1 || deferred[0].Name != "mcp__github__create_issue" {
		t.Fatalf("SearchTools() = active:%d deferred:%d", len(active), len(deferred))
	}

	activated := r.Activate("mcp__github__create_issue", "nonexistent")
	if len(activated) != 1 || activated[0].Name != "mcp__github__create_issue" || activated[0].Deferred {
		t.Fatalf("Activate() = %+v", activated)
	}
	if len(r.DeferredDefs()) != 0 {
		t.Fatalf("expected 0 deferred tools after Activate, got %d", len(r.DeferredDefs()))
	}
	found := false
	for _, d := range r.Defs() {
		if d.Name == "mcp__github__create_issue" {
			found = true
		}
	}
	if !found {
		t.Fatal("activated tool missing from Defs()")
	}
}

func TestToolSearchBuiltin(t *testing.T) {
	r := NewRegistry()
	ctx, _ := newTestCtx(t)
	r.AddDeferred(Def{
		Name:        "mcp__slack__post_message",
		Server:      "slack",
		Description: "Post a message to a Slack channel",
		Params:      objSchema(map[string]any{"channel": strP("Channel ID")}, "channel"),
	}, func(_ *Context, args map[string]any) Result {
		return Result{Output: "posted:" + argStr(args, "channel")}
	})

	// activate=false inspects without activating.
	res := r.Run(ctx, "tool_search", `{"query":"slack","activate":false}`)
	if res.IsErr || !strings.Contains(res.Output, "mcp__slack__post_message") || !strings.Contains(res.Output, "Channel ID") {
		t.Fatalf("tool_search preview failed: %+v", res)
	}
	if len(r.DeferredDefs()) != 1 {
		t.Fatalf("activate=false should keep tool deferred, got %d", len(r.DeferredDefs()))
	}

	// Default activate=true activates matching tools.
	res = r.Run(ctx, "tool_search", `{"query":"slack"}`)
	if res.IsErr || !strings.Contains(res.Output, "1 newly activated") {
		t.Fatalf("tool_search activate failed: %+v", res)
	}
	if len(r.DeferredDefs()) != 0 {
		t.Fatalf("expected 0 deferred tools after tool_search, got %d", len(r.DeferredDefs()))
	}

	// Exact names lookup + auto-activate on Run.
	r.AddDeferred(Def{
		Name:        "mcp__db__query",
		Server:      "db",
		Description: "Run SQL query",
		Params:      objSchema(map[string]any{"sql": strP("SQL text")}, "sql"),
	}, func(_ *Context, args map[string]any) Result {
		return Result{Output: "rows:" + argStr(args, "sql")}
	})
	res = r.Run(ctx, "tool_search", `{"names":"mcp__db__query"}`)
	if res.IsErr || !strings.Contains(res.Output, "mcp__db__query") {
		t.Fatalf("tool_search names failed: %+v", res)
	}
	res = r.Run(ctx, "mcp__db__query", `{"sql":"SELECT 1"}`)
	if res.IsErr || res.Output != "rows:SELECT 1" {
		t.Fatalf("running activated tool failed: %+v", res)
	}
}

func TestShouldDeferMCPTools(t *testing.T) {
	t.Setenv("AFFER_LAZY_MCP", "")
	if ShouldDeferMCPTools(6) {
		t.Fatal("6 tools should be eager by default")
	}
	if !ShouldDeferMCPTools(7) {
		t.Fatal("7 tools should be deferred by default")
	}
	t.Setenv("AFFER_LAZY_MCP", "1")
	if !ShouldDeferMCPTools(1) {
		t.Fatal("AFFER_LAZY_MCP=1 should defer even 1 tool")
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	r := NewRegistry()
	ctx, _ := newTestCtx(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			name := fmt.Sprintf("mcp__srv__t%d", id)
			r.AddDeferred(Def{Name: name, Server: "srv", Description: "concurrent tool"}, func(_ *Context, _ map[string]any) Result {
				return Result{Output: name}
			})
			_ = r.Defs()
			_ = r.DeferredDefs()
			_, _ = r.SearchTools("concurrent", 10)
			_ = r.Activate(name)
			_ = r.Run(ctx, name, `{}`)
		}(i)
	}
	wg.Wait()
	if len(r.DeferredDefs()) != 0 {
		t.Fatalf("expected all concurrent tools activated, got %d deferred", len(r.DeferredDefs()))
	}
}
