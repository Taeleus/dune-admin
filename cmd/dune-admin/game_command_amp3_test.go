package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAMP3GameCommandSubmission(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	e := &fakeAMPExecutor{out: "Game command submitted\n"}
	fields := map[string]any{"ServerCommand": "KickPlayer", "PlayerId": amp3TestPlayer}
	if err := submitAMP3GameCommand(c, e, fields); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.cmd, "broker-command") || strings.Contains(e.cmd, "eval") || strings.Contains(e.cmd, amp3TestPlayer) {
		t.Fatalf("unexpected helper command: %s", e.cmd)
	}
	e.out = "unknown"
	if err := submitAMP3GameCommand(c, e, fields); err == nil {
		t.Fatal("ambiguous output accepted")
	}
	e.err = errors.New("exit 1")
	for _, diagnostic := range []string{"AMP 3 broker registration not found", "AMP 3 broker discovery ambiguous"} {
		e.out = diagnostic
		if err := submitAMP3GameCommand(c, e, fields); err == nil || !strings.Contains(err.Error(), "no command sent") {
			t.Fatalf("unexpected discovery error: %v", err)
		}
	}
	e.out = "operator command token not configured"
	if err := submitAMP3GameCommand(c, e, fields); err == nil || !strings.Contains(err.Error(), "token not configured") {
		t.Fatalf("missing token error: %v", err)
	}
}

func TestAMP3GameCommandAnonymousDisabled(t *testing.T) {
	oldCfg, oldControl := loadedConfig, globalControl
	t.Cleanup(func() { loadedConfig, globalControl = oldCfg, oldControl })
	loadedConfig = appConfig{}
	globalControl = &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/broadcast", nil)
	if !handleAMP3GameCommand(w, r, map[string]any{"ServerCommand": "ServiceBroadcast"}) || w.Code != http.StatusForbidden {
		t.Fatalf("anonymous request not blocked: %d", w.Code)
	}
}
