package main

import (
	"bytes"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/time/rate"
)

var client = &http.Client{
	Transport: &http.Transport{
		DialContext:           safeDialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 45 * time.Second,
	},
	// Redirects go back to the browser (rewritten), so its address bar stays right.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// dropSiteCookie removes our own vf_site cookie before a Cookie header goes to a real site.
func dropSiteCookie(c string) string {
	var keep []string
	for _, p := range strings.Split(c, ";") {
		if p = strings.TrimSpace(p); p != "" && !strings.HasPrefix(p, "vf_site=") {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "; ")
}

const maxRewrite = 25 << 20 // HTML/CSS bigger than this is passed through untouched

// Request headers never sent on to the real site.
var dropRequest = map[string]bool{
	"Host": true, "Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authorization": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true, "Accept-Encoding": true,
	"X-Forwarded-For": true, "X-Forwarded-Proto": true, "X-Forwarded-Host": true, "X-Real-Ip": true,
	"Forwarded": true, "True-Client-Ip": true, "Cf-Connecting-Ip": true, "Cf-Ipcountry": true, "Cf-Ray": true,
	"Cf-Visitor": true, "Render-Proxy-Ttl": true, "Rndr-Id": true, "Service-Worker": true,
	"Sec-Fetch-Site": true, "Sec-Fetch-Mode": true, "Sec-Fetch-Dest": true, "Sec-Fetch-User": true,
}

// Response headers that would stop the page working inside the proxy.
var dropResponse = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Transfer-Encoding": true, "Trailer": true, "Upgrade": true,
	"Content-Security-Policy": true, "Content-Security-Policy-Report-Only": true, "X-Frame-Options": true,
	"Strict-Transport-Security": true, "Cross-Origin-Opener-Policy": true, "Cross-Origin-Embedder-Policy": true,
	"Cross-Origin-Resource-Policy": true, "Alt-Svc": true, "Public-Key-Pins": true, "Link": true,
	"Report-To": true, "Nel": true, "Clear-Site-Data": true, "Set-Cookie": true, "Location": true,
	"Content-Location": true, "Refresh": true, "Permissions-Policy": true, "Origin-Agent-Cluster": true,
	"Access-Control-Allow-Origin": true, "Access-Control-Allow-Credentials": true,
}

func handleProxy(w http.ResponseWriter, r *http.Request) {
	target, ok := realURL(r.URL.EscapedPath(), r.URL.RawQuery)
	if !ok {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	out, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), r.Body)
	if err != nil {
		errorPage(w, http.StatusBadRequest, "That link doesn't look right.")
		return
	}
	out.ContentLength = r.ContentLength
	for k, vs := range r.Header {
		if !dropRequest[k] {
			out.Header[k] = vs
		}
	}
	if c := dropSiteCookie(out.Header.Get("Cookie")); c != "" {
		out.Header.Set("Cookie", strings.ReplaceAll(c, hostCookie, "__Host-"))
	} else {
		out.Header.Del("Cookie")
	}
	if ref, ok := pageOf(r); ok {
		out.Header.Set("Referer", ref.String())
	} else {
		out.Header.Del("Referer")
	}
	if r.Header.Get("Origin") != "" {
		origin := target
		if ref, ok := pageOf(r); ok {
			origin = ref
		}
		out.Header.Set("Origin", origin.Scheme+"://"+origin.Host)
	}

	resp, err := client.Do(out)
	if err != nil {
		msg := "Couldn't reach " + target.Host + "."
		if strings.Contains(err.Error(), errBlocked.Error()) {
			msg = "That address is not allowed."
		}
		errorPage(w, http.StatusBadGateway, msg)
		return
	}
	defer resp.Body.Close()

	h := w.Header()
	for k, vs := range resp.Header {
		if !dropResponse[k] {
			h[k] = vs
		}
	}
	for _, k := range []string{"Location", "Content-Location"} {
		if loc := resp.Header.Get(k); loc != "" {
			if u, err := target.Parse(loc); err == nil {
				h.Set(k, proxify(u.String()))
			}
		}
	}
	if ref := resp.Header.Get("Refresh"); ref != "" {
		h.Set("Refresh", rewriteRefresh(ref, target))
	}
	secure := isHTTPS(r)
	for _, sc := range resp.Header.Values("Set-Cookie") {
		if c := rewriteCookie(sc, target, secure); c != "" {
			h.Add("Set-Cookie", c)
		}
	}

	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	isHTML := strings.Contains(ctype, "text/html") || strings.Contains(ctype, "application/xhtml")
	isCSS := strings.Contains(ctype, "text/css")
	if (isHTML || isCSS) && r.Method != http.MethodHead && resp.ContentLength <= maxRewrite {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxRewrite+1))
		if err == nil && len(body) <= maxRewrite {
			if isHTML {
				body = rewriteHTML(body, target)
			} else {
				body = rewriteCSS(body, target)
			}
			h.Del("Content-Length")
			h.Del("Etag") // the body is different now
			w.WriteHeader(resp.StatusCode)
			w.Write(body)
			return
		}
		// Too big: send what was read, then the rest as-is.
		h.Del("Content-Length")
		w.WriteHeader(resp.StatusCode)
		w.Write(body)
		io.Copy(w, resp.Body)
		return
	}

	if resp.Uncompressed {
		h.Del("Content-Length")
	}
	w.WriteHeader(resp.StatusCode)
	flushCopy(w, resp.Body)
}

// flushCopy streams a body, flushing as it goes (for video, live feeds, server-sent events).
func flushCopy(w http.ResponseWriter, body io.Reader) {
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// realFromProxyURL: "https://ourhost/go/https/example.com/x" -> https://example.com/x
func realFromProxyURL(s string) (*url.URL, bool) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, false
	}
	return realURL(u.EscapedPath(), u.RawQuery)
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// Browsers only accept "__Host-" cookies at Path=/, so they're renamed while
// stored here and renamed back on the way to the real site.
const hostCookie = "vfHost_"

// rewriteCookie scopes a cookie to its site's /go/<scheme>/<host>/ folder.
func rewriteCookie(raw string, target *url.URL, secure bool) string {
	c, err := http.ParseSetCookie(raw)
	if err != nil {
		return ""
	}
	if name, ok := strings.CutPrefix(c.Name, "__Host-"); ok {
		c.Name = hostCookie + name
	}
	if !secure && strings.HasPrefix(c.Name, "__Secure-") {
		c.Name = strings.TrimPrefix(c.Name, "__Secure-")
	}
	path := c.Path
	if path == "" || path[0] != '/' {
		path = "/"
	}
	c.Path = "/go/" + target.Scheme + "/" + target.Host + path
	c.Domain = ""
	c.Partitioned = false
	if !secure {
		c.Secure = false
		if c.SameSite == http.SameSiteNoneMode {
			c.SameSite = http.SameSiteLaxMode
		}
	}
	return c.String()
}

func errorPage(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	var b bytes.Buffer
	b.WriteString(`<!DOCTYPE html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>Voltify Go</title><link rel="stylesheet" href="/vf/style.css"><main class="err"><h1>VOLTIFY GO</h1><p>`)
	b.WriteString(htmlEscape(msg))
	b.WriteString(`</p><a class="btn" href="/">Back</a></main>`)
	w.Write(b.Bytes())
}

// ---- WebSockets: /ws/wss/example.com/path ----

var upgrader = websocket.Upgrader{
	ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10,
	CheckOrigin: func(r *http.Request) bool {
		u, err := url.Parse(r.Header.Get("Origin"))
		return err == nil && u.Host == r.Host
	},
}

var wsDialer = &websocket.Dialer{
	NetDialContext:   safeDialer.DialContext,
	HandshakeTimeout: 20 * time.Second,
	ReadBufferSize:   32 << 10, WriteBufferSize: 32 << 10,
}

func handleWebSocket(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/ws/")
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 || (parts[0] != "ws" && parts[0] != "wss") {
		http.NotFound(w, r)
		return
	}
	path := "/"
	if len(parts) == 3 {
		path += parts[2]
	}
	target := parts[0] + "://" + parts[1] + path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}

	hdr := http.Header{}
	scheme := "https"
	if parts[0] == "ws" {
		scheme = "http"
	}
	origin := scheme + "://" + parts[1]
	if ref, ok := pageOf(r); ok {
		origin = ref.Scheme + "://" + ref.Host
	}
	hdr.Set("Origin", origin)
	if c := dropSiteCookie(r.Header.Get("Cookie")); c != "" {
		hdr.Set("Cookie", strings.ReplaceAll(c, hostCookie, "__Host-"))
	}
	if ua := r.Header.Get("User-Agent"); ua != "" {
		hdr.Set("User-Agent", ua)
	}
	if p := r.Header.Get("Sec-Websocket-Protocol"); p != "" {
		hdr.Set("Sec-WebSocket-Protocol", p)
	}

	remote, resp, err := wsDialer.DialContext(r.Context(), target, hdr)
	if err != nil {
		code := http.StatusBadGateway
		if resp != nil {
			code = resp.StatusCode
		}
		http.Error(w, "websocket failed", code)
		return
	}
	defer remote.Close()

	reply := http.Header{}
	if p := remote.Subprotocol(); p != "" {
		reply.Set("Sec-WebSocket-Protocol", p)
	}
	local, err := upgrader.Upgrade(w, r, reply)
	if err != nil {
		return
	}
	defer local.Close()

	done := make(chan struct{}, 2)
	pipe := func(dst, src *websocket.Conn) {
		defer func() { done <- struct{}{} }()
		for {
			t, msg, err := src.ReadMessage()
			if err != nil {
				if ce, ok := err.(*websocket.CloseError); ok {
					dst.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(ce.Code, ce.Text))
				}
				return
			}
			if err := dst.WriteMessage(t, msg); err != nil {
				return
			}
		}
	}
	go pipe(remote, local)
	go pipe(local, remote)
	<-done
}

// ---- Per-visitor rate limit, so one person can't hog the server ----

type visitor struct {
	lim  *rate.Limiter
	seen time.Time
}

var (
	visitorsMu sync.Mutex
	visitors   = map[string]*visitor{}
)

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func limitPerIP(next http.Handler) http.Handler {
	go func() {
		for range time.Tick(time.Minute) {
			visitorsMu.Lock()
			for ip, v := range visitors {
				if time.Since(v.seen) > 5*time.Minute {
					delete(visitors, ip)
				}
			}
			visitorsMu.Unlock()
		}
	}()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		visitorsMu.Lock()
		v := visitors[ip]
		if v == nil {
			v = &visitor{lim: rate.NewLimiter(60, 600)}
			visitors[ip] = v
		}
		v.seen = time.Now()
		ok := v.lim.Allow()
		visitorsMu.Unlock()
		if !ok {
			http.Error(w, "Slow down a little.", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func init() { log.SetFlags(log.LstdFlags) }
