"""Add the report to the licensed v0.50.0 SPA before asset fingerprinting."""
from pathlib import Path
import sys

API = 'summary:()=>X(`GET`,`/players/summary`)'
REPORT = 'playtimeReport:days=>X(`GET`,`/players/playtime-report?days=${days}`)'
TREND = '(0,$.jsxs)(X,{children:[(0,$.jsx)(q,{children:t(`players.dashboard.activityTrend`,{days:n.trend_days})})'
PANEL = '(0,$.jsx)(AmpPlaytimeReport,{react:Q,panel:X,load:Z.players.playtimeReport}),'


def patch(dist):
    assets = dist / "assets"
    common, = assets.glob("common-*.js")
    players, = assets.glob("PlayersTab-*.js")
    api = common.read_text()
    ui = players.read_text()
    component = Path(__file__).with_name("amp3-playtime.js").read_text()
    if (api.count(API) != 1 or ui.count(TREND) != 1 or "Z.players.summary()" not in ui
            or "playtimeReport:" in api or "AmpPlaytimeReport" in ui):
        sys.exit("Unexpected upstream Players dashboard or API client")
    common.write_text(api.replace(API, API + "," + REPORT))
    players.write_text(ui.replace(TREND, PANEL + TREND) + "\n" + component)


if __name__ == "__main__":
    patch(Path(sys.argv[1]))
