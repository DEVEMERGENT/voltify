package main

import (
	"bytes"
	"html"
	"net/url"
	"regexp"
	"strings"

	xhtml "golang.org/x/net/html"
)

// Attributes that hold a single URL.
var urlAttrs = map[string]bool{
	"href": true, "src": true, "action": true, "formaction": true, "poster": true,
	"data": true, "background": true, "xlink:href": true, "manifest": true, "ping": true,
}

func htmlEscape(s string) string { return html.EscapeString(s) }

// proxyURL rewrites one URL found in a page, resolved against base.
func proxyURL(v string, base *url.URL) string {
	t := strings.TrimSpace(v)
	low := strings.ToLower(t)
	if t == "" || t[0] == '#' || strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "data:") ||
		strings.HasPrefix(low, "blob:") || strings.HasPrefix(low, "mailto:") || strings.HasPrefix(low, "tel:") ||
		strings.HasPrefix(low, "about:") || strings.HasPrefix(low, "sms:") {
		return v
	}
	u, err := base.Parse(t)
	if err != nil {
		return v
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return v
	}
	return proxify(u.String())
}

func rewriteSrcset(v string, base *url.URL) string {
	parts := strings.Split(v, ",")
	for i, p := range parts {
		f := strings.Fields(p)
		if len(f) == 0 {
			continue
		}
		f[0] = proxyURL(f[0], base)
		parts[i] = strings.Join(f, " ")
	}
	return strings.Join(parts, ", ")
}

var (
	cssURL    = regexp.MustCompile(`(?i)url\(\s*("[^"]*"|'[^']*'|[^)]*?)\s*\)`)
	cssImport = regexp.MustCompile(`(?i)@import\s+("[^"]*"|'[^']*')`)
)

func rewriteCSSString(s string, base *url.URL) string {
	unquote := func(q string) (string, string) {
		if len(q) >= 2 && (q[0] == '"' || q[0] == '\'') {
			return q[1 : len(q)-1], q[:1]
		}
		return q, ""
	}
	s = cssURL.ReplaceAllStringFunc(s, func(m string) string {
		inner := cssURL.FindStringSubmatch(m)[1]
		v, q := unquote(inner)
		if q == "" {
			q = `"`
		}
		return "url(" + q + proxyURL(v, base) + q + ")"
	})
	return cssImport.ReplaceAllStringFunc(s, func(m string) string {
		v, q := unquote(cssImport.FindStringSubmatch(m)[1])
		return "@import " + q + proxyURL(v, base) + q
	})
}

func rewriteCSS(b []byte, base *url.URL) []byte { return []byte(rewriteCSSString(string(b), base)) }

var refreshURL = regexp.MustCompile(`(?i)^(\s*\d+\s*[;,]\s*url\s*=\s*)['"]?([^'"]*)['"]?\s*$`)

func rewriteRefresh(v string, base *url.URL) string {
	if m := refreshURL.FindStringSubmatch(v); m != nil {
		return m[1] + proxyURL(m[2], base)
	}
	return v
}

// rewriteHTML points every link in a page back through the proxy and adds
// the helper script at the top of <head>.
func rewriteHTML(body []byte, page *url.URL) []byte {
	base := page
	z := xhtml.NewTokenizer(bytes.NewReader(body))
	var out bytes.Buffer
	out.Grow(len(body) + 1024)
	injected := false
	inject := func() {
		if !injected {
			injected = true
			out.WriteString(`<script src="/vf/inject.js" data-url="` + htmlEscape(page.String()) + `"></script>`)
		}
	}
	inStyle := false

	for {
		tt := z.Next()
		switch tt {
		case xhtml.ErrorToken:
			inject()
			return out.Bytes()

		case xhtml.TextToken:
			if inStyle {
				out.WriteString(rewriteCSSString(string(z.Raw()), base))
			} else {
				out.Write(z.Raw())
			}

		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			tok := z.Token()
			name := tok.Data
			if !injected && name != "html" && name != "head" {
				inject()
			}
			if name == "meta" && isCSPMeta(tok) {
				continue
			}
			if name == "base" {
				for _, a := range tok.Attr {
					if a.Key == "href" {
						if u, err := page.Parse(strings.TrimSpace(a.Val)); err == nil {
							base = u
						}
					}
				}
			}
			attrs := tok.Attr[:0]
			for _, a := range tok.Attr {
				switch {
				case a.Key == "integrity" || a.Key == "nonce":
					continue
				case urlAttrs[a.Key]:
					a.Val = proxyURL(a.Val, base)
				case a.Key == "srcset" || a.Key == "imagesrcset":
					a.Val = rewriteSrcset(a.Val, base)
				case a.Key == "style":
					a.Val = rewriteCSSString(a.Val, base)
				case a.Key == "content" && name == "meta" && isRefreshMeta(tok):
					a.Val = rewriteRefresh(a.Val, base)
				}
				attrs = append(attrs, a)
			}
			tok.Attr = attrs
			out.WriteString(tok.String())
			if name == "head" {
				inject()
			}
			inStyle = name == "style" && tt == xhtml.StartTagToken

		case xhtml.EndTagToken:
			inStyle = false
			out.Write(z.Raw())

		default:
			out.Write(z.Raw())
		}
	}
}

func attr(t xhtml.Token, key string) string {
	for _, a := range t.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func isCSPMeta(t xhtml.Token) bool {
	return strings.HasPrefix(strings.ToLower(attr(t, "http-equiv")), "content-security-policy")
}

func isRefreshMeta(t xhtml.Token) bool {
	return strings.EqualFold(attr(t, "http-equiv"), "refresh")
}
