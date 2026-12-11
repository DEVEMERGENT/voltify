// Voltify Go: a web proxy. Paste a link on the home page and the site is
// loaded through this server, at /go/<scheme>/<host>/<path>.
//
// Three layers keep a page inside the proxy:
//  1. The server rewrites links in HTML and CSS (rewrite.go).
//  2. A service worker (static/sw.js) sends every request the page makes,
//     even ones built by JavaScript, back through /go/.
//  3. A small script injected into each page (static/inject.js) catches
//     navigations, window.open, WebSockets and cookie paths.
package main

import (
	"embed"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

//go:embed static
var staticFiles embed.FS

func main() {
	addr := ":" + envOr("PORT", "8090")
	sub, _ := fs.Sub(staticFiles, "static")
	assets := http.FileServer(http.FS(sub))

	mux := http.NewServeMux()
	mux.HandleFunc("/go/", handleProxy)
	mux.HandleFunc("/ws/", handleWebSocket)
	mux.HandleFunc("/vf-log", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 2048))
		log.Printf("[page] %s", b)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" || r.URL.Path == "/index.html" || r.URL.Path == "/sw.js" ||
			r.URL.Path == "/favicon.svg" || strings.HasPrefix(r.URL.Path, "/vf/"):
			w.Header().Set("Cache-Control", "no-cache")
			if r.URL.Path == "/sw.js" {
				w.Header().Set("Service-Worker-Allowed", "/")
			}
			assets.ServeHTTP(w, r)
		default:
			leaked(w, r)
		}
	})

	srv := &http.Server{
		Addr:              addr,
		Handler:           limitPerIP(mux),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Printf("Voltify Go listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}

// leaked handles a request that escaped the proxy, e.g. "/login" requested by
// a page at /go/https/example.com/. It is sent back to the right site using
// the page it came from.
func leaked(w http.ResponseWriter, r *http.Request) {
	base, ok := realFromProxyURL(r.Referer())
	if !ok {
		base, ok = siteCookie(r) // pages show real paths in the address bar ("/foryou")
	}
	if ok {
		target := &url.URL{Scheme: base.Scheme, Host: base.Host, Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
		http.Redirect(w, r, proxify(target.String()), http.StatusTemporaryRedirect)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// siteCookie: the site the visitor's tab is on, set by inject.js as vf_site.
func siteCookie(r *http.Request) (*url.URL, bool) {
	c, err := r.Cookie("vf_site")
	if err != nil {
		return nil, false
	}
	v, err := url.QueryUnescape(c.Value)
	if err != nil {
		return nil, false
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, false
	}
	return u, true
}

// pageOf: the real URL of the page that made a request. The Referer is either
// a /go/ URL or a real path on our host ("/foryou") paired with vf_site.
func pageOf(r *http.Request) (*url.URL, bool) {
	if u, ok := realFromProxyURL(r.Referer()); ok {
		return u, true
	}
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Host != r.Host {
		return nil, false
	}
	site, ok := siteCookie(r)
	if !ok {
		return nil, false
	}
	return site.ResolveReference(&url.URL{Path: ref.Path, RawPath: ref.RawPath, RawQuery: ref.RawQuery}), true
}

// proxify turns a real URL into its proxy path:
// https://example.com/a?b -> /go/https/example.com/a?b
func proxify(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return raw
	}
	p := "/go/" + u.Scheme + "/" + u.Host + u.EscapedPath()
	if u.EscapedPath() == "" {
		p += "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		p += "#" + u.EscapedFragment()
	}
	return p
}

// realURL is the reverse of proxify: /go/https/example.com/a -> https://example.com/a
func realURL(escapedPath, rawQuery string) (*url.URL, bool) {
	rest, ok := strings.CutPrefix(escapedPath, "/go/")
	if !ok {
		return nil, false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 || (parts[0] != "http" && parts[0] != "https") || parts[1] == "" {
		return nil, false
	}
	path := "/"
	if len(parts) == 3 {
		path += parts[2]
	}
	u, err := url.Parse(parts[0] + "://" + parts[1] + path)
	if err != nil || u.Host == "" {
		return nil, false
	}
	u.RawQuery = rawQuery
	return u, true
}

// ---- Safety: never let the proxy reach the server's own private network ----

var errBlocked = errors.New("that address is not allowed")

func blockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() ||
		(ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1]&0xc0 == 64) // 100.64.0.0/10 carrier NAT
}

var safeDialer = &net.Dialer{
	Timeout: 15 * time.Second,
	Control: func(_, address string, _ syscall.RawConn) error {
		host, _, _ := net.SplitHostPort(address)
		if ip := net.ParseIP(host); ip == nil || blockedIP(ip) {
			return errBlocked
		}
		return nil
	},
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
