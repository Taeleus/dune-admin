package main

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var amp3DirectorAsset = regexp.MustCompile(`^(Script/(?:[A-Za-z0-9_-]+/)*[A-Za-z0-9_.-]+\.js|Stylesheet/[A-Za-z0-9_.-]+\.css|Icons/(?:[A-Za-z0-9_-]+/)*[A-Za-z0-9_.-]+\.(?:css|svg|woff2?))$`)

// Scope root-relative asset and API references to the existing authenticated
// Director route. Relative module imports and relative fetches stay unchanged.
func rewriteAMP3DirectorURLs(text string) string {
	for _, prefix := range []string{"/Script/", "/Stylesheet/", "/Icons/", "/v0/"} {
		for _, quote := range []string{"\"", "'", "`"} {
			text = strings.ReplaceAll(text, quote+prefix, quote+"/director"+prefix)
		}
	}
	return text
}

func amp3DirectorContentType(path string) string {
	switch {
	case strings.HasSuffix(path, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(path, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(path, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(path, ".woff2"):
		return "font/woff2"
	default:
		return "font/woff"
	}
}

// AMP 3's content root can differ from its installed public webroot. Use the
// restricted monitor for static files and the actual Director HTTP API for
// dynamic requests. No new unauthenticated root-level routes are registered.
func serveAMP3Director(w http.ResponseWriter, r *http.Request, c *ampControl, exec Executor) {
	if exec == nil {
		http.Error(w, "Director unavailable", http.StatusServiceUnavailable)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/director/")
	if strings.Contains(path, "..") || strings.Contains(path, "//") {
		http.NotFound(w, r)
		return
	}
	if amp3DirectorAsset.MatchString(path) {
		serveAMP3DirectorAsset(w, r, c, exec, path)
		return
	}
	target, err := url.Parse(c.directorURL)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		http.Error(w, "Director URL unavailable", http.StatusServiceUnavailable)
		return
	}
	if path == "" && r.Method == http.MethodGet {
		serveAMP3DirectorPage(w, r, target, exec)
		return
	}
	newDirectorProxy(target, exec.Dial).ServeHTTP(w, r)
}

func serveAMP3DirectorAsset(w http.ResponseWriter, r *http.Request, c *ampControl, exec Executor, path string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	out, err := exec.Exec(c.amp3MonitorCommand("director-asset", path))
	if err != nil || len(out) > 3*1024*1024 {
		http.NotFound(w, r)
		return
	}
	body, err := base64.StdEncoding.DecodeString(out)
	if err != nil || len(body) > 2*1024*1024 {
		http.Error(w, "Director asset unavailable", http.StatusBadGateway)
		return
	}
	if strings.HasSuffix(path, ".js") {
		body = []byte(rewriteAMP3DirectorURLs(string(body)))
	}
	w.Header().Set("Content-Type", amp3DirectorContentType(path))
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func serveAMP3DirectorPage(w http.ResponseWriter, r *http.Request, target *url.URL, exec Executor) {
	client := &http.Client{
		Transport: httpTransportVia(exec.Dial),
		Timeout:   5 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimRight(target.String(), "/")+"/", nil)
	if err != nil {
		http.Error(w, "Director unavailable", http.StatusBadGateway)
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "Director unavailable", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024+1))
	if err != nil || len(body) > 2*1024*1024 || resp.StatusCode != http.StatusOK {
		http.Error(w, "Director page unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(rewriteAMP3DirectorURLs(string(body))))
}
