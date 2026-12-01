package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// servicePrefix is where each service UI is mounted: /services/<name>/...
const servicePrefix = "/services/"

// maxRewriteSize bounds the HTML bodies the proxy rewrites in memory.
const maxRewriteSize = 8 << 20

// absURLAttr matches root-relative URLs in href/action/src attributes
// (but not protocol-relative "//host" URLs).
var absURLAttr = regexp.MustCompile(`((?:href|action|src)\s*=\s*["'])/([^/"'][^"']*|)(["'])`)

// newServiceProxy reverse-proxies /services/<name>/<path> to the service UI at
// target/<path>. Service UIs are written for "/" so the proxy rewrites
// root-relative links in HTML and Location headers to stay under the prefix,
// sets <meta name="openaws-base-path"> for the shared app.js, and injects the
// console bar so every service looks part of one console. The service UI
// requires a sign-in: the proxy authenticates with the shared openaws token
// (the console has already checked its own login).
func newServiceProxy(name string, target *url.URL, token string, bar func(r *http.Request) string) http.Handler {
	base := servicePrefix + name
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = singleJoin(target.Path, strings.TrimPrefix(pr.In.URL.Path, base))
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			// The service UIs reject cross-origin form posts by comparing
			// Origin with Host. The console already checked the browser's
			// Origin against its own host, so present the service's origin.
			if pr.In.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
			if ref := pr.In.Header.Get("Referer"); ref != "" {
				pr.Out.Header.Set("Referer", target.Scheme+"://"+target.Host+"/")
			}
			// Never forward the console session or credentials to services.
			// Cookies the service UI set (scoped to its prefix, see
			// scopeSetCookies) are forwarded.
			forwardServiceCookies(pr.In, pr.Out)
			pr.Out.Header.Del("Authorization")
			if token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+token)
			}
			// Ask for an uncompressed body so HTML can be rewritten.
			pr.Out.Header.Del("Accept-Encoding")
			pr.SetXForwarded()
		},
		ModifyResponse: func(resp *http.Response) error {
			if loc := resp.Header.Get("Location"); loc != "" {
				resp.Header.Set("Location", rewriteLocation(loc, base, target))
			}
			scopeSetCookies(resp, base)
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
				return nil
			}
			body, err := readBody(resp)
			if err != nil {
				return err
			}
			out := rewriteHTML(body, base, bar(resp.Request))
			resp.Body = io.NopCloser(bytes.NewReader(out))
			resp.ContentLength = int64(len(out))
			resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
			resp.Header.Del("Content-Encoding")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, fmt.Sprintf("The %s service UI is unreachable: %v", name, err), http.StatusBadGateway)
		},
	}
	return rp
}

func readBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	var reader io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		reader = gz
	}
	b, err := io.ReadAll(io.LimitReader(reader, maxRewriteSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxRewriteSize {
		return nil, fmt.Errorf("service page too large to proxy")
	}
	return b, nil
}

// rewriteHTML prefixes root-relative URLs with base, adds the base-path meta
// tag and inserts the console bar into the page's bar slot (the shared
// layout's sidebar), else right after <body>.
func rewriteHTML(body []byte, base, bar string) []byte {
	out := absURLAttr.ReplaceAll(body, []byte("${1}"+base+"/${2}${3}"))
	meta := []byte(`<meta name="openaws-base-path" content="` + html.EscapeString(base) + `">`)
	if i := bytes.Index(bytes.ToLower(out), []byte("<head>")); i >= 0 {
		out = insertAt(out, i+len("<head>"), meta)
	}
	if bar != "" {
		lower := bytes.ToLower(out)
		// Shared-layout pages mark where the bar goes (the sidebar); other
		// pages get it right after <body>.
		i := bytes.Index(lower, []byte("data-oa-bar-slot"))
		if i < 0 {
			i = bytes.Index(lower, []byte("<body"))
		}
		if i >= 0 {
			if j := bytes.IndexByte(out[i:], '>'); j >= 0 {
				out = insertAt(out, i+j+1, []byte(bar))
			}
		}
	}
	return out
}

// forwardServiceCookies copies the request cookies to the service request,
// except the console session. Service cookies are path-scoped to the
// service prefix by scopeSetCookies, so a service only receives its own.
func forwardServiceCookies(in, out *http.Request) {
	out.Header.Del("Cookie")
	for _, c := range in.Cookies() {
		if c.Name == sessionCookie {
			continue
		}
		out.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
}

// scopeSetCookies rewrites the cookies a service UI sets so they live under
// the service prefix of the console origin: Path is prefixed with base and
// Domain is dropped. Cookies that would clobber the console session are
// discarded.
func scopeSetCookies(resp *http.Response, base string) {
	cookies := resp.Cookies()
	resp.Header.Del("Set-Cookie")
	for _, c := range cookies {
		if c.Name == sessionCookie {
			continue
		}
		path := c.Path
		if !strings.HasPrefix(path, "/") {
			path = "/"
		}
		c.Path = singleJoin(base, path)
		c.Domain = ""
		resp.Header.Add("Set-Cookie", c.String())
	}
}

func insertAt(b []byte, i int, ins []byte) []byte {
	out := make([]byte, 0, len(b)+len(ins))
	out = append(out, b[:i]...)
	out = append(out, ins...)
	return append(out, b[i:]...)
}

// rewriteLocation maps a redirect from the service UI back under base.
func rewriteLocation(loc, base string, target *url.URL) string {
	u, err := url.Parse(loc)
	if err != nil {
		return loc
	}
	if u.IsAbs() {
		if u.Host != target.Host {
			return loc
		}
		u.Scheme, u.Host = "", ""
	}
	if strings.HasPrefix(u.Path, "/") && !strings.HasPrefix(u.Path, base+"/") {
		u.Path = base + u.Path
	}
	return u.String()
}

func singleJoin(a, b string) string {
	a = strings.TrimSuffix(a, "/")
	if b == "" {
		b = "/"
	}
	if !strings.HasPrefix(b, "/") {
		b = "/" + b
	}
	return a + b
}
