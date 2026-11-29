package tools

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	fetchMaxBytes = 5 * 1024 * 1024
	fetchCacheTTL = 15 * time.Minute
	fetchCacheMax = 64
	fetchUA       = "affer/0.0.1"
)

// fetchCache is a tiny LRU with TTL.
type fetchCache struct {
	mu       sync.Mutex
	entries  map[string]fetchEntry
	order    []string
}

type fetchEntry struct {
	body  string
	mime  string
	stamp time.Time
}

var fetchLRU = &fetchCache{entries: map[string]fetchEntry{}}

func (c *fetchCache) removeOrderKeyLocked(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

func (c *fetchCache) sweepExpiredLocked() {
	kept := c.order[:0]
	for _, k := range c.order {
		e, ok := c.entries[k]
		if !ok || time.Since(e.stamp) > fetchCacheTTL {
			delete(c.entries, k)
			continue
		}
		kept = append(kept, k)
	}
	c.order = kept
}

func (c *fetchCache) get(key string) (string, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Since(e.stamp) > fetchCacheTTL {
		delete(c.entries, key)
		c.removeOrderKeyLocked(key)
		return "", "", false
	}
	c.removeOrderKeyLocked(key)
	c.order = append(c.order, key)
	return e.body, e.mime, true
}

func (c *fetchCache) put(key, body, mime string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepExpiredLocked()
	c.removeOrderKeyLocked(key)
	c.entries[key] = fetchEntry{body: body, mime: mime, stamp: time.Now()}
	c.order = append(c.order, key)
	for len(c.entries) > fetchCacheMax && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
}

var (
	reScriptStyle   = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	reComment       = regexp.MustCompile(`(?s)<!--.*?-->`)
	reTag           = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces        = regexp.MustCompile(`\n{3,}`)
	reMarkdownPunct = regexp.MustCompile(`[*_#>\[\]()]`)
)

// htmlToMarkdown does a lightweight HTML→Markdown conversion.
func htmlToMarkdown(html string) string {
	s := reScriptStyle.ReplaceAllString(html, "")
	s = reComment.ReplaceAllString(s, "")
	// headings
	for lvl := 6; lvl >= 1; lvl-- {
		tag := fmt.Sprintf("h%d", lvl)
		re := regexp.MustCompile(`(?is)<` + tag + `\b[^>]*>(.*?)</` + tag + `>`)
		prefix := strings.Repeat("#", lvl) + " "
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			inner := reTag.ReplaceAllString(re.FindStringSubmatch(m)[1], "")
			return "\n\n" + prefix + strings.TrimSpace(inner) + "\n\n"
		})
	}
	// links: <a href="url">text</a> → [text](url)
	reLink := regexp.MustCompile(`(?is)<a\s[^>]*href\s*=\s*["']([^"']*)["'][^>]*>(.*?)</a>`)
	s = reLink.ReplaceAllString(s, "[$2]($1)")
	// bold / italic
	s = regexp.MustCompile(`(?is)<(?:b|strong)\b[^>]*>(.*?)</(?:b|strong)>`).ReplaceAllString(s, "**$1**")
	s = regexp.MustCompile(`(?is)<(?:i|em)\b[^>]*>(.*?)</(?:i|em)>`).ReplaceAllString(s, "_$1_")
	// code
	s = regexp.MustCompile(`(?is)<code\b[^>]*>(.*?)</code>`).ReplaceAllString(s, "`$1`")
	s = regexp.MustCompile(`(?is)<pre\b[^>]*>(.*?)</pre>`).ReplaceAllString(s, "\n```\n$1\n```\n")
	// list items
	s = regexp.MustCompile(`(?is)<li\b[^>]*>(.*?)</li>`).ReplaceAllString(s, "- $1\n")
	// paragraphs and breaks
	s = regexp.MustCompile(`(?is)<br\s*/?>`).ReplaceAllString(s, "\n")
	s = regexp.MustCompile(`(?is)</(p|div|section|article)>`).ReplaceAllString(s, "\n\n")
	s = reTag.ReplaceAllString(s, "")
	// decode a handful of entities
	for _, e := range [][2]string{{"&amp;", "&"}, {"&lt;", "<"}, {"&gt;", ">"}, {"&quot;", `"`}, {"&#39;", "'"}, {"&nbsp;", " "}} {
		s = strings.ReplaceAll(s, e[0], e[1])
	}
	s = reSpaces.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func registerFetch(r *Registry) {
	r.add(Def{
		Name: "fetch",
		Description: "Fetch a URL over HTTP/HTTPS (5MB cap, markdown/text/html formats, 15m cache). " +
			"Returns extracted content or raw HTML.",
		Params: objSchema(map[string]any{
			"url":      strP("http(s) URL"),
			"format":   map[string]any{"type": "string", "enum": []any{"markdown", "text", "html"}},
			"timeout_s": map[string]any{"type": "integer", "description": "1..120 (default 30)"},
		}, "url"),
	}, func(ctx *Context, args map[string]any) Result {
		rawURL := argStr(args, "url")
		format := argStr(args, "format")
		if format == "" {
			format = "markdown"
		}
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return Result{IsErr: true, Output: "only http/https URLs are allowed"}
		}
		timeout := 30 * time.Second
		if v, ok := argInt(args, "timeout_s"); ok && v >= 1 && v <= 120 {
			timeout = time.Duration(v) * time.Second
		}
		key := format + "|" + rawURL
		if body, _, ok := fetchLRU.get(key); ok {
			return Result{Output: fmt.Sprintf("[cached]\n%s", body)}
		}
		cctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		req.Header.Set("User-Agent", fetchUA)
		req.Header.Set("Accept", "text/html,application/json,text/plain,*/*")
		client := &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				ResponseHeaderTimeout: timeout,
			},
		}
		resp, err := client.Do(req)
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return Result{IsErr: true, Output: fmt.Sprintf("HTTP %d from %s", resp.StatusCode, rawURL)}
		}
		limited := io.LimitReader(resp.Body, fetchMaxBytes+1)
		data, err := io.ReadAll(limited)
		if err != nil {
			return Result{IsErr: true, Output: "read error: " + err.Error()}
		}
		body := string(data)
		truncatedNote := ""
		if len(data) > fetchMaxBytes {
			body = utf8Prefix(body, fetchMaxBytes)
			truncatedNote = "\n[content truncated at 5MB]"
		}
		switch format {
		case "html":
			// raw
		case "text":
			body = htmlToMarkdown(body)
			body = strings.TrimSpace(reMarkdownPunct.ReplaceAllString(body, ""))
		default: // markdown
			if strings.Contains(resp.Header.Get("Content-Type"), "html") {
				body = htmlToMarkdown(body)
			}
		}
		out := fmt.Sprintf("HTTP %d (%s)\n%s%s", resp.StatusCode, resp.Header.Get("Content-Type"), body, truncatedNote)
		fetchLRU.put(key, out, "")
		return Result{Output: out}
	})
}


