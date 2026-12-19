"""Add the report to the licensed v0.50.0 SPA before asset fingerprinting."""
from pathlib import Path
import sys

API = 'summary:()=>X(`GET`,`/players/summary`)'
REPORT = 'playtimeReport:days=>X(`GET`,`/players/playtime-report?days=${days}`),recoverPlaytime:body=>X(`POST`,`/players/playtime-recovery`,body)'
TREND = '(0,$.jsxs)(X,{children:[(0,$.jsx)(q,{children:t(`players.dashboard.activityTrend`,{days:n.trend_days})})'
PANEL = '(0,$.jsx)(AmpPlaytimeReport,{react:Q,panel:X,load:Z.players.playtimeReport,save:Z.players.recoverPlaytime,refreshSummary:d}),'


CARD = 'fe=We(i.total_playtime_secs)'
CHART = 'let e=n.started_at.slice(0,10);t.set(e,(t.get(e)??0)+Math.round(n.duration_secs/60))'
MINUTES = 'minutes:t.get(a)??0'


def patch(dist):
    assets = dist / "assets"
    common, = assets.glob("common-*.js")
    players, = assets.glob("PlayersTab-*.js")
    api = common.read_text()
    ui = players.read_text()
    component = Path(__file__).with_name("amp3-playtime.js").read_text()
    if (api.count(API) != 1 or ui.count(TREND) != 1 or "Z.players.summary()" not in ui
            or any(ui.count(token) != 1 for token in (CARD, CHART, MINUTES, "onRefresh:d,loading:i"))
            or "playtimeReport:" in api or "AmpPlaytimeReport" in ui):
        sys.exit("Unexpected upstream Players dashboard or API client")
    ui = ui.replace(CARD, 'fe=We(i.total_playtime_secs)+(i.recovered_secs?" (incl. "+We(i.recovered_secs)+" estimated)":"")')
    ui = ui.replace("t[108]===i.total_playtime_secs", "t[108]===i").replace("t[108]=i.total_playtime_secs", "t[108]=i")
    ui = ui.replace("r(`players.detail.sessionCount`)", "r(`players.detail.sessionCount`)+\" (observed)\"")
    ui = ui.replace("r(`players.detail.avgSession`)", "r(`players.detail.avgSession`)+\" (observed)\"")
    ui = ui.replace(CHART, "ampCreditDays(t,n)").replace(MINUTES, "minutes:Math.round((t.get(a)??0)/60)")
    common.write_text(api.replace(API, API + "," + REPORT))
    players.write_text(ui.replace(TREND, PANEL + TREND) + "\n" + component)


if __name__ == "__main__":
    patch(Path(sys.argv[1]))
