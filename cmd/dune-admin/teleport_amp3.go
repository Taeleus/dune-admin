package main

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// FLS IDs are opaque account identifiers, not necessarily UUIDs. The handler
// verifies the exact ID against the selected server database before publishing.
var amp3TeleportPlayerID = regexp.MustCompile("^[A-Za-z0-9_.:@+/=-]{1,128}$")

func amp3TeleportArgs(command, player string, x, y, z float64) ([]string, error) {
	if command != "TeleportTo" && command != "TeleportToExact" {
		return nil, fmt.Errorf("unsupported teleport command")
	}
	if !amp3TeleportPlayerID.MatchString(player) {
		return nil, fmt.Errorf("invalid player identifier")
	}
	args := []string{"game", command, player}
	for _, value := range []float64{x, y, z} {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > 1e9 {
			return nil, fmt.Errorf("invalid teleport coordinate")
		}
		args = append(args, strconv.FormatFloat(value, 'f', 6, 64))
	}
	return args, nil
}

func submitAMP3Teleport(c *ampControl, exec Executor, command, player string, x, y, z float64) error {
	if c == nil || !c.isAMP3() || exec == nil {
		return fmt.Errorf("AMP 3 teleport control unavailable")
	}
	args, err := amp3TeleportArgs(command, player, x, y, z)
	if err != nil {
		return err
	}
	out, err := exec.Exec(c.amp3MonitorCommand("broker-teleport", args...))
	if err != nil {
		if strings.Contains(out, "operator command token not configured") {
			return fmt.Errorf("AMP 3 teleport disabled: operator command token not configured")
		}
		return fmt.Errorf("AMP 3 teleport submission failed; delivery unknown, verify before retrying")
	}
	if strings.TrimSpace(out) != "Teleport command submitted" {
		return fmt.Errorf("AMP 3 teleport submission not confirmed; verify before retrying")
	}
	return nil
}

// handleAMP3Teleport routes live requests through the selected server's control
// and database, never the global broker. Until offline teleport is qualified
// for AMP 3, do not fall back to a database write on an unknown or offline
// player. The registered route already requires capPlayersWrite when auth is
// enabled; this additionally refuses anonymous mode entirely for AMP 3.
func handleAMP3Teleport(w http.ResponseWriter, r *http.Request, command, player string, x, y, z float64) bool {
	c, ok := controlFromCtx(r).(*ampControl)
	if !ok || !c.isAMP3() {
		return false
	}
	if !authEnabled(loadedConfig) {
		jsonErr(w, fmt.Errorf("enable dashboard authentication before using AMP 3 teleport"), http.StatusForbidden)
		return true
	}
	if _, err := sessionFromRequest(r); err != nil {
		jsonErr(w, fmt.Errorf("authentication required"), http.StatusUnauthorized)
		return true
	}
	if _, err := amp3TeleportArgs(command, player, x, y, z); err != nil {
		jsonErr(w, err, http.StatusBadRequest)
		return true
	}
	pool := dbFromCtx(r)
	if pool == nil {
		jsonErr(w, fmt.Errorf("database unavailable"), http.StatusServiceUnavailable)
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !isHexIDOnlinePool(ctx, pool, player) {
		jsonErr(w, fmt.Errorf("player must be confirmed online for AMP 3 teleport"), http.StatusConflict)
		return true
	}
	if err := submitAMP3Teleport(c, executorFromCtx(r), command, player, x, y, z); err != nil {
		jsonErr(w, err, http.StatusServiceUnavailable)
		return true
	}
	componentLog("control_amp").Info().Str("operation", command).Str("player", player).Msg("AMP 3 teleport submitted")
	jsonOK(w, map[string]any{"ok": "Teleport command submitted; verify in game", "path": "rmq"})
	return true
}
