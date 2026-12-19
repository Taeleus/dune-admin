# Session tracking (AMP 3 development)

Session times are measured by Dune Admin, independently of AMP automation.
The tracker samples the canonical player_state records every 15 seconds.
It uses the game's latest login and last-avatar-activity times as bounded
hints, and keeps XP/economy snapshots on their five-minute schedule.

- Confirmed elapsed seconds are persisted in the existing duration_secs
  column, including for open sessions. A graceful stop seals the confirmed
  spans. A later development startup can reconcile a checkpoint after an
  abrupt stop without charging a long outage. Recovery data lives in separate dashboard tables. The game database is unchanged.
- Positive-duration spans, including active checkpoints, contribute to
  total and average. Unknown/zero-duration records remain in history but
  are excluded from measured session counts and averages.
- A gap longer than 25 seconds is not assumed to be playtime. Restarts,
  outages, and ambiguous relogins may create separate measured spans. The
  tracker can miss sessions shorter than a polling interval and cannot
  guarantee exact player connection time from database state alone.
- For an open legacy session without a checkpoint, recover only the
  contiguous prefix of available five-minute stat snapshots (an estimate).
  Completed legacy records are not changed. No automated historical repair.
- The session-history endpoint retains individual spans, with active=true
  and ended_at set to the last confirmed timestamp for active spans.

## Live qualification

Before stable promotion, verify on an AMP 3 development installation:

1. Log in, log out and reconnect between observations; compare the native
   timestamps with the recorded session-history output. Check map changes
   and grace-period transitions. The live game version must confirm the
   semantics of the native timestamps; they are bounded rather than used
   as an authoritative lifetime counter.
2. Compare the total across an ordinary Dune Admin restart with a player
   online, then an AMP-managed server restart. Confirm old completed rows
   remain unchanged and no long unobserved gap is included.
3. Verify a dev-to-stable transition with an active player: graceful dev
   shutdown must preserve the observed duration in a completed row.
4. Compare the Players overview and server-wide totals with the raw
   session history. The packaged upstream frontend may need a manual
   refresh/reselection: this backend release does not change the
   upstream-derived chart bucketing or selected-player auto-refresh.
5. Check journal errors and compare measured durations with an actual
   timed session, not just anonymous AMP user counts.

The original completed history is retained; a separate, backed-up operator
review is required before any repair of old zero or duplicate records.

## Playtime report and reversible recovery

In the AMP preview open Players → Server Overview → Playtime report.
Select 7, 30 or 90 rolling days and use Refresh for a new observation.
GET /api/v1/players/playtime-report?days=7 uses the same server selection
and player-read capability as the dashboard. Compare with one AMP server
over the same window. Anonymous AMP IDs are never mapped to characters.

- Recorded is the union of positive session checkpoints in the window.
  Overlap removed shows time that a simple sum would count twice.
- Extra estimate covers only time outside that union, between adjacent
  online snapshots no more than 330 seconds apart. One snapshot alone
  contributes no time. An unobserved disconnect can still inflate an
  estimate, and missed polls can reduce it. Zero rows earn no time.
- Projected includes Recorded, Recovered and any remaining Extra estimate.
  Server totals sum account seconds before displaying whole minutes.
- Snapshot retention and collection outages limit coverage. Review
  estimates against dated connection records before any manual repair.

### Apply and undo

Opening the report makes no changes. With configuration write access,
review the proposed intervals and select Apply estimates to credit the
displayed window for all affected accounts on the selected server. The
report omits the last minute to allow live checkpoints to settle. Refresh
if the preview is over 15 minutes old or the underlying intervals changed.

The server recomputes the intervals within a write transaction and checks
their digest before saving a batch in playtime_recoveries and its intervals
in playtime_credits. Already credited seconds are excluded. Recovery history
lists all batches, including undone ones. Undo batch removes that batch
from totals across all dates without erasing its audit trail. After source
snapshots expire a new preview may no longer reproduce an undone batch.

Player and server lifetime totals include applied estimates. The player card
counts each continuous stretch of recorded and applied time as one session.
Touching or overlapping intervals merge. Any uncovered gap starts a new
session. Avg divides covered seconds (counted once) by that count.
These boundaries are estimates when snapshots bridge a disconnect.
Undo recalculates both figures on the next read. The history API marks estimates with
recovered=true. The AMP chart splits time at UTC midnight and rounds once
per day. Neither action rewrites play_sessions or changes AMP statistics.
Older builds may be ineligible for downgrade under the existing updater
compatibility policy. Use Undo batch to reverse a recovery on this build.
