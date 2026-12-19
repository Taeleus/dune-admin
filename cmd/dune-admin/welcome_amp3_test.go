package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAMP3WelcomeDelivery(t *testing.T) {
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	exec := &fakeAMPExecutor{out: "Game command submitted\n"}
	items := []welcomePackageItem{{Template: "RepairTool", Qty: 1}}
	status := "Online"
	state := func() (string, error) { return status, nil }
	ok := func(welcomePackageItem) error { return nil }
	var submissions, writes int
	live := func(item welcomePackageItem) error {
		submissions++
		return submitAMP3WelcomeItem(c, exec, amp3TestPlayer, item)
	}
	offline := func(welcomePackageItem) error {
		writes++
		return nil
	}
	if err := deliverAMP3Kit(items, state, ok, live, offline); err != nil || submissions != 1 || writes != 0 || !strings.Contains(exec.cmd, "broker-command") {
		t.Fatalf("online path: %v, %d submissions, %d writes", err, submissions, writes)
	}
	exec.out = "unknown"
	if err := deliverAMP3Kit(items, state, ok, live, offline); err == nil || submissions != 2 || writes != 0 {
		t.Fatalf("ambiguous response: %v", err)
	}
	blocked := func(welcomePackageItem) error { return errors.New("full") }
	if err := deliverAMP3Kit(items, state, blocked, live, offline); err == nil {
		t.Fatal("capacity check ignored")
	}
	mixed := append(items, welcomePackageItem{Template: "Gear", Qty: 1, Quality: 2})
	if err := deliverAMP3Kit(mixed, state, ok, live, offline); err == nil || submissions != 2 || writes != 0 {
		t.Fatal("mixed kit partially sent")
	}
	status = "Offline"
	if err := deliverAMP3Kit(mixed, state, blocked, live, offline); err != nil || writes != 2 || submissions != 2 {
		t.Fatalf("offline path: %v", err)
	}
	status = "Unknown"
	if err := deliverAMP3Kit(items, state, ok, live, offline); err == nil || writes != 2 || submissions != 2 {
		t.Fatal("unknown player status accepted")
	}
	status = "Online"
	disconnect := func(welcomePackageItem) error { status = "Offline"; return nil }
	if err := deliverAMP3Kit(items, state, disconnect, live, offline); err == nil || writes != 2 || submissions != 2 {
		t.Fatal("changed state accepted")
	}
}

func TestWelcomeAMP3AnonymousBlocked(t *testing.T) {
	old := loadedConfig
	t.Cleanup(func() { loadedConfig = old })
	loadedConfig = appConfig{}
	c := &ampControl{ampUser: "amp", container: "amp3-shard-auto", useContainer: true}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/welcome-package/override", nil)
	r = r.WithContext(context.WithValue(r.Context(), serverContextKey, &ServerContext{Control: c}))
	w := httptest.NewRecorder()
	if authorizeWelcomeDelivery(w, r) || w.Code != http.StatusForbidden {
		t.Fatal("anonymous AMP grant accepted")
	}
}

func TestWelcomeOverrideDuringScan(t *testing.T) {
	ctx := context.Background()
	store := openMemWelcomeStore(t)
	acc := welcomeAccount{AccountID: 22, PawnID: 71, FlsID: "test"}
	items := []welcomePackageItem{{Template: "RepairTool", Qty: 1}}
	deps := welcomeScanDeps{store: store}
	calls := 0
	deps.grant = func(context.Context, int64, string, []welcomePackageItem) ([]string, error) {
		calls++
		if calls > 1 || overrideGrantToAccount(ctx, acc, "kit", items, deps) == nil {
			t.Fatal("duplicate grant accepted")
		}
		return nil, nil
	}
	if g, _, _, err := grantItemsToAccount(ctx, acc, "kit", items, deps); err != nil || g != 1 {
		t.Fatalf("scan: %d %v", g, err)
	}
	if _, _, skipped, err := grantItemsToAccount(ctx, acc, "kit", items, deps); err != nil || skipped != 1 || calls != 1 {
		t.Fatal("completed grant replayed")
	}
}
