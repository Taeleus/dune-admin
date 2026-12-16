package main

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const amp3TestPlayer = "0123456789abcdef0123456789abcdef"

func TestAMP3TeleportArgs(t *testing.T) {
	t.Parallel()
	args, err := amp3TeleportArgs("TeleportTo", amp3TestPlayer, 12.5, -7, 0)
	if err != nil || strings.Join(args, " ") != "game TeleportTo "+amp3TestPlayer+" 12.500000 -7.000000 0.000000" {
		t.Fatalf("unexpected arguments: %v, %v", args, err)
	}
	for _, player := range []string{"fls:example-123", "0x0123456789abcdef0123456789abcdef", strings.Repeat("a", 64), "abc+/="} {
		args, err := amp3TeleportArgs("TeleportTo", player, 1, 2, 3)
		if err != nil || args[2] != player {
			t.Fatalf("opaque FLS ID not preserved: %q, %v", player, err)
		}
	}
	for _, tc := range []struct {
		command string
		player  string
		x       float64
	}{
		{"KickPlayer", amp3TestPlayer, 1},
		{"TeleportTo", "bad;eval", 1},
		{"TeleportTo", "bad\"id", 1},
		{"TeleportTo", strings.Repeat("a", 129), 1},
		{"TeleportTo", amp3TestPlayer, math.NaN()},
		{"TeleportTo", amp3TestPlayer, math.Inf(1)},
		{"TeleportTo", amp3TestPlayer, 1e10},
	} {
		if _, err := amp3TeleportArgs(tc.command, tc.player, tc.x, 0, 0); err == nil {
			t.Fatalf("accepted invalid input: %+v", tc)
		}
	}
}

func TestAMP3TeleportSubmission(t *testing.T) {
	t.Parallel()
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	e := &fakeAMPExecutor{out: "Teleport command submitted\n"}
	if err := submitAMP3Teleport(c, e, "TeleportToExact", amp3TestPlayer, 1, 2, 3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.cmd, "broker-teleport") || !strings.Contains(e.cmd, "TeleportToExact") || strings.Contains(e.cmd, "eval") {
		t.Fatalf("unexpected helper command: %s", e.cmd)
	}
	e.out = "unknown"
	if err := submitAMP3Teleport(c, e, "TeleportTo", amp3TestPlayer, 1, 2, 3); err == nil {
		t.Fatal("ambiguous output accepted")
	}
	e.out = "operator command token not configured"
	e.err = errors.New("exit 1")
	if err := submitAMP3Teleport(c, e, "TeleportTo", amp3TestPlayer, 1, 2, 3); err == nil || !strings.Contains(err.Error(), "token not configured") {
		t.Fatalf("missing opt-in error: %v", err)
	}
}

func TestAMP3TeleportAnonymousDisabled(t *testing.T) {
	// Uses global configuration and control; run serially.
	oldCfg, oldControl := loadedConfig, globalControl
	t.Cleanup(func() { loadedConfig, globalControl = oldCfg, oldControl })
	loadedConfig = appConfig{}
	globalControl = &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/players/teleport-coords", nil)
	if !handleAMP3Teleport(w, r, "TeleportTo", amp3TestPlayer, 1, 2, 3) || w.Code != http.StatusForbidden {
		t.Fatalf("anonymous request not blocked: %d", w.Code)
	}
}
