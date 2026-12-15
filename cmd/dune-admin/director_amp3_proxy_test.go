package main

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAMP3DirectorURLRewrite(t *testing.T) {
	t.Parallel()
	in := `<script src="/Script/main.js"></script><link href="Stylesheet/bootstrap.min.css"> fetch("/v0/battlegroup"); fetch('v0/BattlegroupFetchCharacterTransferRules'); import "./utils/requestUtils.js"`
	want := `<script src="/director/Script/main.js"></script><link href="Stylesheet/bootstrap.min.css"> fetch("/director/v0/battlegroup"); fetch('v0/BattlegroupFetchCharacterTransferRules'); import "./utils/requestUtils.js"`
	if got := rewriteAMP3DirectorURLs(in); got != want {
		t.Fatalf("rewrite: %s", got)
	}
	if rewriteAMP3DirectorURLs(want) != want {
		t.Fatal("rewrite must be idempotent")
	}
}

func TestAMP3DirectorAssets(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	e := &fakeAMPExecutor{out: base64.StdEncoding.EncodeToString([]byte(`fetch("/v0/battlegroup")`))}
	w := httptest.NewRecorder()
	serveAMP3Director(w, httptest.NewRequest(http.MethodGet, "/director/Script/main.js", nil), c, e)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || w.Body.String() != `fetch("/director/v0/battlegroup")` {
		t.Fatalf("asset: %d %s %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	for _, path := range []string{"/director/Script/../secret.js", "/director/Script//main.js"} {
		e.cmd = ""
		w = httptest.NewRecorder()
		serveAMP3Director(w, httptest.NewRequest(http.MethodGet, path, nil), c, e)
		if w.Code != http.StatusNotFound || e.cmd != "" {
			t.Fatalf("unsafe path: %s %d %s", path, w.Code, e.cmd)
		}
	}
}
