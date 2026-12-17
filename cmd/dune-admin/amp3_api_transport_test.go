package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAMP3APITransportOrigin(t *testing.T) {
	for _, origin := range []string{
		"https://amp.example.invalid:8443", "http://127.0.0.1:8080", "http://[::1]:8080",
	} {
		if _, err := newAMP3APITransport(origin); err != nil {
			t.Errorf("valid origin %q: %v", origin, err)
		}
	}
	for _, origin := range []string{
		"", "http://amp.example.invalid", "https://user:secret@amp.example.invalid",
		"https://amp.example.invalid/api", "https://amp.example.invalid/?token=secret",
		"https://amp.example.invalid/#secret", "file:///etc/passwd", "https://",
	} {
		if _, err := newAMP3APITransport(origin); err == nil {
			t.Errorf("accepted invalid origin %q", origin)
		}
	}
}

func TestAMP3APITransportRequest(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/fixture/action" ||
			r.Header.Get("Authorization") != "Bearer fixture-token" ||
			r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected request")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"fixture":"value"}` {
			t.Error("unexpected body")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"accepted":true}`)
	}))
	defer server.Close()
	c, err := newAMP3APITransport(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.client.Transport = server.Client().Transport
	var result struct {
		Accepted bool
	}
	if err := c.request(context.Background(), http.MethodPost, "/fixture/action",
		"Bearer fixture-token", map[string]string{"fixture": "value"}, &result); err != nil || !result.Accepted {
		t.Fatalf("request: accepted=%v err=%v", result.Accepted, err)
	}
}

func TestAMP3APITransportFailsClosed(t *testing.T) {
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("redirect was followed")
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
		case "/denied":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "fixture-private-data")
		case "/large":
			_, _ = io.WriteString(w, strings.Repeat("x", amp3APIResponseLimit+1))
		case "/invalid":
			_, _ = io.WriteString(w, "not JSON")
		default:
			t.Error("unexpected request")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := newAMP3APITransport(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/redirect", "/denied", "/large", "/invalid", "//evil", "/../private", "/foo?token=x", "/%2fprivate", "https://evil.invalid"} {
		var result map[string]any
		err := c.request(context.Background(), http.MethodGet, route, "Bearer fixture-token", nil, &result)
		if err == nil || strings.Contains(err.Error(), "fixture-token") || strings.Contains(err.Error(), "fixture-private-data") {
			t.Errorf("route %q did not fail safely", route)
		}
		if route == "/denied" {
			var status *amp3APIHTTPError
			if !errors.As(err, &status) || status.Status != http.StatusForbidden {
				t.Errorf("expected typed HTTP 403, got %v", err)
			}
		}
	}
}
