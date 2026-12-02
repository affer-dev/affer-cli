package mcp

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/affer-dev/affer/internal/schema"
)

const (
	maxDecodedContent = 8 * 1024 * 1024
	maxContentFiles   = 10
)

// ToolOutput can be copied directly into tools.Result without importing tools
// here. Output remains complete so the registry can spill large text safely.
type ToolOutput struct {
	Output      string
	Attachments []schema.AttachmentData
	IsError     bool
}

// Materialize turns MCP image/resource payloads into bounded local files and
// existing schema attachments. Callers preserve call errors separately, and
// still deliver this output/attachments when the server reports isError.
func (r ToolResult) Materialize(outputDir string, supportsImages bool) (ToolOutput, error) {
	out := ToolOutput{IsError: r.IsError}
	var pieces []string
	var errs []error
	files, totalBytes := 0, 0
	for _, block := range r.Content {
		piece := block.text()
		data, mime := "", block.MimeType
		switch block.Type {
		case "image", "audio":
			data = block.Data
		case "resource":
			if block.Resource != nil && block.Resource.Blob != "" {
				data, mime = block.Resource.Blob, block.Resource.MimeType
			}
		}
		if data != "" {
			var err error
			var decoded []byte
			if files >= maxContentFiles || len(data) > base64.StdEncoding.EncodedLen(maxDecodedContent-totalBytes) {
				err = fmt.Errorf("MCP binary content exceeds %d files or %d decoded bytes", maxContentFiles, maxDecodedContent)
			} else {
				decoded, err = base64.StdEncoding.DecodeString(data)
				if err == nil && len(decoded) > maxDecodedContent-totalBytes {
					err = fmt.Errorf("MCP binary content exceeds %d decoded bytes", maxDecodedContent)
				}
			}
			if err == nil {
				files++
				totalBytes += len(decoded)
				if strings.HasPrefix(mime, "text/") && utf8.Valid(decoded) {
					piece += "\n" + string(decoded)
				} else {
					var path string
					path, err = saveContentFile(outputDir, mime, decoded)
					if err == nil {
						piece = fmt.Sprintf("[MCP %s (%s) saved to %s]", block.Type, mime, path)
						if supportsImages && supportedImage(mime) && http.DetectContentType(decoded) == mime {
							out.Attachments = append(out.Attachments, schema.AttachmentData{Path: path, Mime: mime})
						} else if block.Type == "image" || strings.HasPrefix(mime, "image/") {
							piece += " [Image not attached: unsupported model/format or MIME mismatch.]"
						}
					}
				}
			}
			if err != nil {
				err = fmt.Errorf("MCP %s content: %w", block.Type, err)
				errs = append(errs, err)
				piece += "\n[" + err.Error() + "]"
				out.IsError = true
			}
		}
		if piece != "" {
			pieces = append(pieces, piece)
		}
	}
	if len(r.StructuredContent) > 0 && string(r.StructuredContent) != "null" {
		pieces = append(pieces, "[Structured content]\n"+string(r.StructuredContent))
	}
	out.Output = strings.Join(pieces, "\n\n")
	return out, errors.Join(errs...)
}

func supportedImage(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

func saveContentFile(dir, mime string, data []byte) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("no tool-output directory is configured")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp", "audio/wav": ".wav", "audio/mpeg": ".mp3"}[mime]
	if ext == "" {
		ext = ".bin"
	}
	sum := sha256.Sum256(data)
	file, err := os.CreateTemp(dir, fmt.Sprintf("mcp-%x-*%s", sum[:6], ext))
	if err != nil {
		return "", err
	}
	path := file.Name()
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err = file.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return filepath.Abs(path)
}
