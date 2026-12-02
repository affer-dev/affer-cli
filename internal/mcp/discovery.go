package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
)

// listPages follows opaque server cursors, rejecting cycles and incomplete
// discovery rather than silently hiding tools after the first page.
func (c *Conn) listPages(ctx context.Context, method string, consume func(json.RawMessage) error) error {
	params := map[string]any{}
	seen := map[string]bool{}
	for page := 0; page < maxListPages; page++ {
		raw, err := c.rpc(ctx, method, params)
		if err != nil {
			return err
		}
		var envelope struct {
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return err
		}
		if err := consume(raw); err != nil {
			return err
		}
		if envelope.NextCursor == "" {
			return nil
		}
		if seen[envelope.NextCursor] {
			return fmt.Errorf("%s returned a repeated cursor", method)
		}
		seen[envelope.NextCursor] = true
		params["cursor"] = envelope.NextCursor
	}
	return fmt.Errorf("%s exceeded %d pages", method, maxListPages)
}

func (c *Conn) listTools(ctx context.Context) error {
	var tools []Tool
	seen := map[string]bool{}
	err := c.listPages(ctx, "tools/list", func(raw json.RawMessage) error {
		var page struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		for _, t := range page.Tools {
			if t.Name == "" || seen[t.Name] {
				continue
			}
			seen[t.Name] = true
			tools = append(tools, Tool{Server: c.cfg.Name, OriginalName: t.Name, Description: t.Description, Schema: t.InputSchema})
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Assign names only after sorting: page/server ordering must not change
	// collision suffixes or invalidate the provider's cached tool prefix.
	sort.Slice(tools, func(i, j int) bool { return tools[i].OriginalName < tools[j].OriginalName })
	c.byName = map[string]string{}
	for i := range tools {
		name := exposedToolName(c.cfg.Name, tools[i].OriginalName)
		if _, taken := c.byName[name]; taken {
			name = uniqueToolName(name, func(n string) bool { _, ok := c.byName[n]; return ok })
		}
		tools[i].Name = name
		c.byName[name] = tools[i].OriginalName
	}
	c.tools = tools
	return nil
}

func (c *Conn) listPrompts(ctx context.Context) error {
	var prompts []Prompt
	seen := map[string]bool{}
	err := c.listPages(ctx, "prompts/list", func(raw json.RawMessage) error {
		var page struct {
			Prompts []struct {
				Name        string           `json:"name"`
				Description string           `json:"description"`
				Arguments   []PromptArgument `json:"arguments"`
			} `json:"prompts"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		for _, p := range page.Prompts {
			if p.Name == "" || seen[p.Name] {
				continue
			}
			seen[p.Name] = true
			prompts = append(prompts, Prompt{Name: p.Name, Server: c.cfg.Name, Description: p.Description, Arguments: p.Arguments})
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(prompts, func(i, j int) bool { return prompts[i].Name < prompts[j].Name })
	c.prompts = prompts
	return nil
}
