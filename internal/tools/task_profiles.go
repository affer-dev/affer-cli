package tools

import (
	"sort"
	"strings"
)

func (r *Registry) SetTaskProfiles(profiles map[string]string) {
	def := r.defs["task"]
	names := make([]string, 0, len(profiles))
	for name := range profiles { names = append(names, name) }
	sort.Strings(names)
	var text strings.Builder
	for _, name := range names { text.WriteString("\n- "+name+": "+profiles[name]) }
	if text.Len() > 0 { def.Description += "\nAvailable agent profiles:"+text.String() }
	if props, ok := def.Params["properties"].(map[string]any); ok {
		props["agent"] = map[string]any{"type":"string","enum":names,"description":"Optional named profile; omit for the built-in read-only task agent"}
	}
	r.defs["task"] = def
}
