package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

func amp3UpdateMode() bool {
	return strings.Contains(AppVersion, "-amp3.") || os.Getenv("DUNE_ADMIN_AMP3_REQUIRE_DB") == "1"
}

func amp3UpdateOwner(w http.ResponseWriter, r *http.Request) bool {
	if !amp3UpdateMode() {
		jsonErr(w, fmt.Errorf("AMP 3 updater not enabled"), http.StatusNotFound)
		return false
	}
	if !authEnabled(loadedConfig) {
		jsonErr(w, fmt.Errorf("dashboard authentication required"), http.StatusForbidden)
		return false
	}
	claims, err := sessionFromRequest(r)
	if err != nil {
		jsonErr(w, fmt.Errorf("authentication required"), http.StatusUnauthorized)
		return false
	}
	if !claims.Owner {
		jsonErr(w, fmt.Errorf("only the dashboard owner may manage application updates"), http.StatusForbidden)
		return false
	}
	return true
}

func validAMP3UpdateArgs(args []string) bool {
	if len(args) == 1 {
		return args[0] == "check" || args[0] == "status" || args[0] == "queue"
	}
	return len(args) == 2 && args[0] == "select" && (args[1] == "stable" || args[1] == "development")
}

func amp3UpdateCommand(ctx context.Context, args ...string) (map[string]any, error) {
	return amp3UpdateCommandInput(ctx, "", args...)
}

func amp3UpdateCommandInput(ctx context.Context, input string, args ...string) (map[string]any, error) {
	if !validAMP3UpdateArgs(args) {
		return nil, fmt.Errorf("invalid updater operation")
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	argv := append([]string{"-n", "/usr/local/libexec/dune-admin-amp3-updater"}, args...)
	cmd := exec.CommandContext(ctx, "/usr/bin/sudo", argv...) // #nosec G204,G702 -- fixed executable and enumerated operation arguments only
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("host updater unavailable or failed; check bootstrap and host journal")
	}
	var result map[string]any
	if err := json.Unmarshal(out, &result); err != nil || result == nil {
		return nil, fmt.Errorf("invalid host updater response")
	}
	return result, nil
}

func handleAMP3UpdateOperation(w http.ResponseWriter, r *http.Request, args ...string) {
	if !amp3UpdateOwner(w, r) {
		return
	}
	result, err := amp3UpdateCommand(r.Context(), args...)
	if err != nil {
		jsonErr(w, err, http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonOK(w, result)
}

func handleAMP3UpdateChannel(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		handleAMP3UpdateOperation(w, r, "status")
		return
	}
	if !amp3UpdateOwner(w, r) {
		return
	}
	var req struct {
		Channel string `json:"channel"`
	}
	if err := decode(r, &req); err != nil || !validAMP3UpdateArgs([]string{"select", req.Channel}) {
		jsonErr(w, fmt.Errorf("channel must be stable or development"), http.StatusBadRequest)
		return
	}
	handleAMP3UpdateOperation(w, r, "select", req.Channel)
}

var amp3UpdateTargetPattern = regexp.MustCompile(`^amp3-(stable|development)-[1-9][0-9]{0,9}$`)
var amp3UpdateCurrentPattern = regexp.MustCompile(`^amp3-[1-9][0-9]{0,9}$`)

type amp3UpdateConfirmation struct {
	Target         string `json:"target"`
	Current        string `json:"current"`
	AllowDowngrade bool   `json:"allow_downgrade"`
}

func validAMP3UpdateConfirmation(req amp3UpdateConfirmation) bool {
	return amp3UpdateTargetPattern.MatchString(req.Target) && amp3UpdateCurrentPattern.MatchString(req.Current) &&
		(!req.AllowDowngrade || strings.HasPrefix(req.Target, "amp3-stable-"))
}

func handleAMP3UpdateApply(w http.ResponseWriter, r *http.Request) {
	if !amp3UpdateOwner(w, r) {
		return
	}
	var req amp3UpdateConfirmation
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := decode(r, &req); err != nil || !validAMP3UpdateConfirmation(req) {
		jsonErr(w, fmt.Errorf("check for updates and confirm the exact installed and target builds in Settings"), http.StatusBadRequest)
		return
	}
	data, err := json.Marshal(req)
	if err != nil {
		jsonErr(w, fmt.Errorf("invalid update confirmation"), http.StatusBadRequest)
		return
	}
	result, err := amp3UpdateCommandInput(r.Context(), string(data), "queue")
	if err != nil {
		jsonErr(w, err, http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonOK(w, result)
}
