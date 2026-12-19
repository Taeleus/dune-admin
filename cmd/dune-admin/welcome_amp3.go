package main

import (
	"context"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The welcome routes already require capWelcomeManage. Live AMP commands
// additionally require dashboard authentication, just like Players > Give.
func authorizeWelcomeDelivery(w http.ResponseWriter, r *http.Request) bool {
	c, ok := controlFromCtx(r).(*ampControl)
	if !ok || !c.isAMP3() {
		return true
	}
	if !authEnabled(loadedConfig) {
		jsonErr(w, fmt.Errorf("enable dashboard authentication before using AMP 3 welcome kits"), http.StatusForbidden)
		return false
	}
	if _, err := sessionFromRequest(r); err != nil {
		jsonErr(w, fmt.Errorf("authentication required"), http.StatusUnauthorized)
		return false
	}
	return true
}

type welcomeGrantFunc func(context.Context, int64, string, []welcomePackageItem) ([]string, error)

func welcomeDelivery(pool *pgxpool.Pool, control ControlPlane, exec Executor) welcomeGrantFunc {
	c, ok := control.(*ampControl)
	if !ok || !c.isAMP3() {
		return func(ctx context.Context, pawn int64, player string, items []welcomePackageItem) ([]string, error) {
			return welcomeGrantViaGiveItems(ctx, pool, pawn, player, items)
		}
	}
	return func(ctx context.Context, pawn int64, player string, items []welcomePackageItem) ([]string, error) {
		if pool == nil || !authEnabled(loadedConfig) {
			return nil, fmt.Errorf("AMP 3 welcome kits require a connected database and dashboard authentication")
		}
		state := func() (string, error) {
			var status string
			err := pool.QueryRow(ctx, `
				SELECT ps.online_status::text FROM dune.player_state ps
				JOIN dune.actors a ON a.id=ps.player_pawn_id AND a.owner_account_id=ps.account_id
				JOIN dune.accounts ac ON ac.id=ps.account_id
				WHERE ps.player_pawn_id=$1 AND ac."user"=$2`, pawn, player).Scan(&status)
			return status, err
		}
		return nil, deliverAMP3Kit(items, state, func(item welcomePackageItem) error {
			return checkInventoryCapacityPool(ctx, pool, pawn, item.Template, item.Qty)
		}, func(item welcomePackageItem) error {
			return submitAMP3WelcomeItem(c, exec, player, item)
		}, func(item welcomePackageItem) error {
			return cmdGiveItemCtx(ctx, pool, pawn, item.Template, item.Qty, item.Quality)
		})
	}
}

// Pin the delivery path for the entire kit. Never fall back to an inventory
// write after a live submission, even if the player disconnects mid-grant.
func deliverAMP3Kit(items []welcomePackageItem, state func() (string, error), capacity, live, offline func(welcomePackageItem) error) error {
	if err := validateWelcomeItems(items); err != nil {
		return err
	}
	status, err := state()
	if err != nil || (status != "Online" && status != "Offline") {
		return fmt.Errorf("cannot confirm welcome kit recipient and online status, no items sent")
	}
	send := offline
	if status == "Online" {
		send = live
		for _, item := range items {
			if item.Quality != 0 || itemNeedsDBPath(item.Template) {
				return fmt.Errorf("%s requires an offline grant, no items sent", item.Template)
			}
			if item.Qty > 2147483647 {
				return fmt.Errorf("%s exceeds the AMP 3 quantity limit, no items sent", item.Template)
			}
			if err := capacity(item); err != nil {
				return fmt.Errorf("%s: %w (no items sent)", item.Template, err)
			}
		}
	}
	for i, item := range items {
		current, err := state()
		if err != nil || current != status {
			return fmt.Errorf("player state changed or unavailable before %s (%d submitted), verify inventory before retrying", item.Template, i)
		}
		if err := send(item); err != nil {
			return fmt.Errorf("%s: %w (%d earlier items submitted), verify inventory before retrying", item.Template, err, i)
		}
	}
	return nil
}

func submitAMP3WelcomeItem(c *ampControl, exec Executor, player string, item welcomePackageItem) error {
	return submitAMP3GameCommand(c, exec, map[string]any{
		"ServerCommand": "AddItemToInventory",
		"PlayerId":      player,
		"ItemName":      item.Template,
		"Quantity":      item.Qty,
		"Durability":    1.0,
	})
}
