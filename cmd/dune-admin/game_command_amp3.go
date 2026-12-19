package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// handleAMP3GameCommand is an authenticated, request-scoped path for typed
// game commands. The root-owned helper independently validates the schema.
func handleAMP3GameCommand(w http.ResponseWriter, r *http.Request, fields map[string]any) bool {
	c, ok := controlFromCtx(r).(*ampControl)
	if !ok || !c.isAMP3() {
		return false
	}
	if !authEnabled(loadedConfig) {
		jsonErr(w, fmt.Errorf("enable dashboard authentication before using AMP 3 game commands"), http.StatusForbidden)
		return true
	}
	if _, err := sessionFromRequest(r); err != nil {
		jsonErr(w, fmt.Errorf("authentication required"), http.StatusUnauthorized)
		return true
	}
	if player, ok := fields["PlayerId"].(string); ok {
		if !amp3TeleportPlayerID.MatchString(player) {
			jsonErr(w, fmt.Errorf("invalid player identifier"), http.StatusBadRequest)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if !isHexIDOnlinePool(ctx, dbFromCtx(r), player) {
			jsonErr(w, fmt.Errorf("player must be confirmed online"), http.StatusConflict)
			return true
		}
	}
	if err := submitAMP3GameCommand(c, executorFromCtx(r), fields); err != nil {
		jsonErr(w, err, http.StatusServiceUnavailable)
		return true
	}
	componentLog("control_amp").Info().Interface("operation", fields["ServerCommand"]).Msg("AMP 3 game command submitted")
	jsonOK(w, map[string]any{"ok": "Game command submitted; verify in game", "path": "rmq"})
	return true
}

func submitAMP3GameCommand(c *ampControl, exec Executor, fields map[string]any) error {
	if c == nil || !c.isAMP3() || exec == nil {
		return fmt.Errorf("AMP 3 game command control unavailable")
	}
	data, err := json.Marshal(fields)
	if err != nil || len(data) > 24576 {
		return fmt.Errorf("invalid game command payload")
	}
	out, err := exec.Exec(c.amp3MonitorCommand("broker-command", "game", base64.StdEncoding.EncodeToString(data)))
	if err != nil {
		if strings.Contains(out, "AMP 3 broker registration not found") {
			return fmt.Errorf("AMP 3 game broker not found on EPMD ports 4369 or 4569, no command sent")
		}
		if strings.Contains(out, "AMP 3 broker discovery ambiguous") {
			return fmt.Errorf("AMP 3 game broker registered on multiple EPMD ports, no command sent")
		}
		if strings.Contains(out, "operator command token not configured") {
			return fmt.Errorf("AMP 3 command disabled: operator command token not configured")
		}
		if strings.Contains(out, "Invalid or unsupported game command") {
			return fmt.Errorf("invalid or unsupported AMP 3 game command")
		}
		return fmt.Errorf("AMP 3 game command submission failed; delivery unknown, verify before retrying")
	}
	if strings.TrimSpace(out) != "Game command submitted" {
		return fmt.Errorf("AMP 3 game command submission not confirmed; verify before retrying")
	}
	return nil
}
