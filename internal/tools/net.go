package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/affer-dev/affer/internal/version"
)

const (
	fetchMaxBytes = 5 * 1024 * 1024
	fetchCacheTTL = 15 * time.Minute
	fetchCacheMax = 64
	fetchUA       = "affer/" + version.Version
)

// ErrBlockedFetchAddr is returned when a fetch target is, or resolves to, a
// loopback, link-local, or private address. The fetch tool never talks to
// those by default: they host local services and cloud metadata endpoints.
var ErrBlockedFetchAddr = errors.New("fetch: target address is loopback, link-local, or private")

// fetchCache is a tiny LRU with TTL.
type fetchCache struct {
	mu      sync.Mutex
	entries map[string]fetchEntry
	order   []string
}

type fetchEntry struct {
	body      string
	mime      string
	stamp     time.Time
	redirects []string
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

func (c *fetchCache) get(key string) (string, string, []string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Since(e.stamp) > fetchCacheTTL {
		delete(c.entries, key)
		c.removeOrderKeyLocked(key)
		return "", "", nil, false
	}
	c.removeOrderKeyLocked(key)
	c.order = append(c.order, key)
	return e.body, e.mime, append([]string(nil), e.redirects...), true
}

func (c *fetchCache) put(key, body, mime string, redirects ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepExpiredLocked()
	c.removeOrderKeyLocked(key)
	c.entries[key] = fetchEntry{body: body, mime: mime, stamp: time.Now(), redirects: append([]string(nil), redirects...)}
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

func blockedFetchIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsPrivate()
}

func blockedFetchHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(strings.SplitN(h, "%", 2)[0]); ip != nil {
		return blockedFetchIP(ip)
	}
	return false
}

// fetchDialControl rejects connections to blocked IPs after DNS resolution.
func fetchDialControl(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	if ip := net.ParseIP(strings.SplitN(host, "%", 2)[0]); ip != nil && blockedFetchIP(ip) {
		return ErrBlockedFetchAddr
	}
	return nil
}

// newFetchClient builds the fetch HTTP client: a dialer-level SSRF guard plus
// a redirect policy that re-validates scheme, host, and permission rules on
// every hop (at most 5).
func newFetchClient(timeout time.Duration, checkRedirect func(string) error) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, Control: fetchDialControl}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: timeout,
			DialContext:           dialer.DialContext,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("stopped after 5 redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("redirect to non-http(s) scheme %q", req.URL.Scheme)
			}
			if blockedFetchHost(req.URL.Hostname()) {
				return ErrBlockedFetchAddr
			}
			if checkRedirect != nil {
				if err := checkRedirect(req.URL.String()); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func registerFetch(r *Registry) {
	r.add(Def{
		Name: "fetch",
		Description: "Fetch a URL over HTTP/HTTPS (5MB cap, markdown/text/html formats, 15m cache). " +
			"Returns extracted content or raw HTML.",
		Params: objSchema(map[string]any{
			"url":       strP("http(s) URL"),
			"format":    map[string]any{"type": "string", "enum": []any{"markdown", "text", "html"}},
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
		if blockedFetchHost(u.Hostname()) {
			return Result{IsErr: true, Output: ErrBlockedFetchAddr.Error()}
		}
		timeout := 30 * time.Second
		if v, ok := argInt(args, "timeout_s"); ok && v >= 1 && v <= 120 {
			timeout = time.Duration(v) * time.Second
		}
		key := format + "|" + rawURL
		if body, _, redirects, ok := fetchLRU.get(key); ok {
			for _, target := range redirects {
				if ctx.CheckRedirect != nil {
					if err := ctx.CheckRedirect(target); err != nil {
						return Result{IsErr: true, Output: "cached redirect blocked: " + err.Error()}
					}
				}
			}
			return Result{Output: fmt.Sprintf("[cached]\n%s", body)}
		}
		cctx, cancel := context.WithTimeout(ctx.GoContext(), timeout)
		defer cancel()
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		req.Header.Set("User-Agent", fetchUA)
		req.Header.Set("Accept", "text/html,application/json,text/plain,*/*")
		var redirects []string
		client := newFetchClient(timeout, func(target string) error {
			if ctx.CheckRedirect != nil {
				if err := ctx.CheckRedirect(target); err != nil {
					return err
				}
			}
			redirects = append(redirects, target)
			return nil
		})
		defer client.CloseIdleConnections()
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
		fetchLRU.put(key, out, "", redirects...)
		return Result{Output: out}
	})
}
