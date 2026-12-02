package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ContentBlock retains multimodal MCP content. Callers that can display images
// or audio should use CallToolResult instead of the legacy text-only CallTool.
type ContentBlock struct {
	Type     string           `json:"type"`
	Text     string           `json:"text,omitempty"`
	Data     string           `json:"data,omitempty"`
	MimeType string           `json:"mimeType,omitempty"`
	URI      string           `json:"uri,omitempty"`
	Name     string           `json:"name,omitempty"`
	Resource *ResourceContent `json:"resource,omitempty"`
}

type ResourceContent struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// ToolResult preserves content and structured data even when isError is true.
type ToolResult struct {
	Content           []ContentBlock  `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
}

// Text provides an honest fallback for text-only consumers, without injecting
// base64 blobs into the model's text context or silently dropping resources.
func (r ToolResult) Text() string {
	text := r.FullText()
	if len(text) > maxTruncate {
		head := utf8CutPrefix(text, maxTruncate*2/3)
		tail := utf8CutSuffix(text, maxTruncate/3-80)
		text = head + fmt.Sprintf("\n[... %d bytes truncated ...]\n", len(text)-len(head)-len(tail)) + tail
	}
	return text
}

// FullText is the unshortened text projection. Registry consumers must use it
// (or Materialize) so their normal output spill retains the entire response.
func (r ToolResult) FullText() string {
	parts := make([]string, 0, len(r.Content)+1)
	for _, block := range r.Content {
		if text := block.text(); text != "" {
			parts = append(parts, text)
		}
	}
	if len(r.StructuredContent) > 0 && string(r.StructuredContent) != "null" {
		parts = append(parts, "[Structured content]\n"+string(r.StructuredContent))
	}
	return strings.Join(parts, "\n\n")
}

func (b ContentBlock) text() string {
	switch b.Type {
	case "text":
		return b.Text
	case "resource":
		if b.Resource != nil {
			r := b.Resource
			if r.Text != "" {
				return "[Resource: " + r.URI + "]\n" + r.Text
			}
			return fmt.Sprintf("[Binary resource: %s (%s); available in MCP content]", r.URI, r.MimeType)
		}
	case "resource_link":
		return fmt.Sprintf("[Resource link: %s] %s", b.Name, b.URI)
	case "image", "audio":
		return fmt.Sprintf("[MCP %s (%s); binary data available in MCP content]", b.Type, b.MimeType)
	}
	if b.Text != "" {
		return b.Text
	}
	return fmt.Sprintf("[Unsupported MCP content type: %s]", b.Type)
}
