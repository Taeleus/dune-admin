package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// amp3APITransport is the internal HTTP foundation for the AMP 3 API adapter.
// It is deliberately not connected to server controls until the installed
// AMP version's API contract (including authentication) has been verified.
// Never construct a route or credential from a dashboard HTTP request.
type amp3APITransport struct {
	origin *url.URL
	client *http.Client
}

const amp3APIResponseLimit = 4 << 20

func newAMP3APITransport(origin string) (*amp3APITransport, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		(u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("AMP 3 API requires a base origin without credentials or path")
	}
	// Cleartext is allowed only for literal loopback addresses. An AMP
	// controller reachable over the LAN requires HTTPS with trusted TLS.
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("AMP 3 API requires HTTPS or literal HTTP loopback")
		}
	}
	// Never inherit HTTP_PROXY or forward credentials through redirects.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &amp3APITransport{
		origin: u,
		client: &http.Client{
			Transport: transport,
			Timeout:   20 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// amp3APIHTTPError deliberately excludes upstream error bodies and headers:
// they may include credentials, internal URLs, or configuration values.
type amp3APIHTTPError struct {
	Status int
}

func (e *amp3APIHTTPError) Error() string {
	return fmt.Sprintf("AMP 3 API returned HTTP %d", e.Status)
}

// request is an internal transport, not a general-purpose proxy or an
// externally callable endpoint. A future typed adapter owns fixed methods,
// routes, payloads and success schemas. It must not retry a mutation whose
// outcome is unknown. Authorization is passed only in memory, never via
// shell commands, URLs, logs or process arguments. The actual AMP 3 token
// header format must be confirmed from the API browser before wiring it in.
func (c *amp3APITransport) request(ctx context.Context, method, route, authorization string, payload, result any) error {
	if method != http.MethodGet && method != http.MethodPost {
		return fmt.Errorf("unsupported AMP 3 API method")
	}
	if !strings.HasPrefix(route, "/") || route == "/" || path.Clean(route) != route ||
		strings.ContainsAny(route, "?#%\\") || strings.Contains(route, "//") {
		return fmt.Errorf("invalid AMP 3 API route")
	}
	if strings.TrimSpace(authorization) == "" || strings.ContainsAny(authorization, "\r\n") {
		return fmt.Errorf("AMP 3 API authorization required")
	}
	if method == http.MethodGet && payload != nil {
		return fmt.Errorf("AMP 3 GET requests cannot carry a body")
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil || len(data) > amp3APIResponseLimit {
			return fmt.Errorf("invalid AMP 3 API request payload")
		}
		body = bytes.NewReader(data)
	}
	target := *c.origin
	target.Path = route
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return fmt.Errorf("could not construct AMP 3 API request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", authorization)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("AMP 3 API request failed; outcome may be unknown")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &amp3APIHTTPError{Status: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, amp3APIResponseLimit+1))
	if err != nil || len(data) > amp3APIResponseLimit {
		return fmt.Errorf("invalid or oversized AMP 3 API response")
	}
	if result != nil && json.Unmarshal(data, result) != nil {
		return fmt.Errorf("unexpected AMP 3 API response format")
	}
	return nil
}
