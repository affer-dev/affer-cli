package tools

import (
	"crypto/sha256"
	"fmt"
	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/schema"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// AttachmentPaths recognizes explicit @file references outside fenced code.
// Quoted paths support spaces; email addresses and ordinary prose are ignored.
func AttachmentPaths(text string) []string {
	var out []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		runes := []rune(line)
		for i := 0; i < len(runes); i++ {
			if runes[i] != '@' || i > 0 && !unicode.IsSpace(runes[i-1]) {
				continue
			}
			i++
			if i == len(runes) {
				break
			}
			quote := rune(0)
			if runes[i] == '"' || runes[i] == '\'' {
				quote = runes[i]
				i++
			}
			start := i
			for i < len(runes) && (quote != 0 && runes[i] != quote || quote == 0 && !unicode.IsSpace(runes[i])) {
				i++
			}
			path := strings.TrimRight(string(runes[start:i]), ",;")
			if path != "" {
				out = append(out, path)
			}
		}
	}
	return out
}

// ResolveAttachments reads only explicitly selected files, bounds their size,
// and preserves text as text rather than pretending every attachment is an image.
func ResolveAttachments(root, prompt string, explicit []string, canRead func(string) bool, allowOutside ...func(string) bool) ([]schema.AttachmentData, error) {
	paths := append(append([]string(nil), explicit...), AttachmentPaths(prompt)...)
	var out []schema.AttachmentData
	seen := map[string]bool{}
	for _, raw := range paths {
		path := raw
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		path = filepath.Clean(path)
		if seen[path] {
			continue
		}
		seen[path] = true
		explicitlySelected := false
		for _, p := range explicit {
			if p == raw {
				explicitlySelected = true
				break
			}
		}
		if !explicitlySelected && !pathWithinRoot(root, path) {
			allowed := false
			for _, fn := range allowOutside {
				if fn != nil && fn(path) {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, fmt.Errorf("attachment %q is outside the workspace; pass it explicitly or add its directory", raw)
			}
		}
		info, err := os.Stat(path)
		if err != nil {
			required := explicitlySelected
			if !required && !strings.ContainsAny(raw, "./\\") {
				continue
			}
			return nil, fmt.Errorf("attachment %q: %w", raw, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("attachment %q is not a regular file", raw)
		}
		if canRead != nil && !canRead(path) {
			return nil, fmt.Errorf("attachment %q is blocked by a read rule", raw)
		}
		if info.Size() > 10*1024*1024 {
			return nil, fmt.Errorf("attachment %q exceeds 10 MiB", raw)
		}
		if len(out) >= 10 {
			return nil, fmt.Errorf("at most 10 attachments may be submitted at once")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		attachment := schema.AttachmentData{Path: path}
		if kind := imageKind(data); kind != "" {
			attachment.Mime = "image/" + strings.ToLower(kind)
			if kind == "JPEG" {
				attachment.Mime = "image/jpeg"
			}
		} else {
			text, err := DecodeText(data)
			if err != nil {
				return nil, fmt.Errorf("attachment %q: %w", raw, err)
			}
			attachment.Mime = "text/plain"
			attachment.Text = utf8Prefix(text, 32*1024)
			if len(attachment.Text) < len(text) {
				attachment.Text += "\n[Attachment excerpt shortened; use read with offset/limit for the rest.]"
			}
		}
		out = append(out, attachment)
	}
	return out, nil
}

func pathWithinRoot(root, path string) bool {
	root = paths.CanonicalPath(root)
	path = paths.CanonicalPath(path)
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func persistAttachmentBlob(data []byte, mime string) (string, error) {
	sum := sha256.Sum256(data)
	ext := ".bin"
	switch mime {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	}
	dir := filepath.Join(paths.DataDir(), "attachments", "blobs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%x%s", sum[:16], ext))
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	tmp, err := os.CreateTemp(dir, ".blob-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", err
	}
	return path, nil
}
