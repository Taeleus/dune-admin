import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

PATCH = Path(__file__).with_name("patch-amp3-playtime.py")


class ReportPatchTest(unittest.TestCase):
    def test_inject_and_guard(self):
        with tempfile.TemporaryDirectory() as tmp:
            assets = Path(tmp) / "assets"
            assets.mkdir()
            common = assets / "common-a.js"
            players = assets / "PlayersTab-b.js"
            common.write_text('const api={summary:()=>X(`GET`,`/players/summary`)}')
            players.write_text('const graph={children:[(0,$.jsxs)(X,{children:[(0,$.jsx)(q,'
                               '{children:t(`players.dashboard.activityTrend`,{days:n.trend_days})})]})]};'
                               'function vt(){return Z.players.summary()}')
            with players.open("a") as file:
                card = ("fe=We(i.total_playtime_secs);r(`players.detail.sessionCount`);"
                        "r(`players.detail.avgSession`);")
                file.write("const props={onRefresh:d,loading:i};" + card +
                           "let e=n.started_at.slice(0,10);t.set(e,(t.get(e)??0)+Math.round(n.duration_secs/60));"
                           "let bucket={minutes:t.get(a)??0};")
            cmd = [sys.executable, str(PATCH), tmp]
            subprocess.run(cmd, check=True)
            self.assertIn("players/playtime-report?days=", common.read_text())
            self.assertIn("Z.players.playtimeReport", players.read_text())
            self.assertEqual(players.read_text().count("function AmpPlaytimeReport("), 1)
            self.assertIn("Z.players.recoverPlaytime", players.read_text())
            self.assertIn("ampCreditDays(t,n)", players.read_text())
            self.assertIn("fe=We(i.total_playtime_secs);", players.read_text())
            for label in ("sessionCount", "avgSession"):
                self.assertIn(f'r(`players.detail.{label}`)+" (observed)"', players.read_text())
            self.assertIn("'Recovered'", players.read_text())
            before = (common.read_bytes(), players.read_bytes())
            self.assertNotEqual(subprocess.run(cmd, capture_output=True).returncode, 0)
            self.assertEqual(before, (common.read_bytes(), players.read_bytes()))


if __name__ == "__main__":
    unittest.main()
