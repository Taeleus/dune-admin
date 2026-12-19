"""Exercise the AMP preview's patch against representative Vite chunks."""
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

PATCH = Path(__file__).with_name("patch-amp3-basemap.py")
HAGGA = (
    '{key:`HaggaBasin`,label:`Hagga Basin`,image:`hagga-basin.webp`,spawnFile:`hagga`,'
    'tileId:`survival_1-0c70ddebb3e41cf49915b22e103e94ed`,depthFile:`hagga-depth.webp`,'
    'hasLiveData:!0,minX:-437871,maxX:350539,minY:-462011,maxY:376267,flipY:!0}'
)
DESERT = (
    '{key:`DeepDesert`,label:`Deep Desert`,image:`deepdesert.webp`,spawnFile:`deepdesert`,'
    'tileId:`deepdesert_1-40f176fc4cce018dff08f3cd66b52f08`,depthFile:`deepdesert-depth.webp`,'
    'hasLiveData:!0,minX:-13e5,maxX:12e5,minY:-13e5,maxY:12e5,flipY:!0}'
)


class PatchTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.dist = Path(self.temp.name)
        self.assets = self.dist / "assets"
        self.assets.mkdir()
        self.common = self.assets / "common-abc.js"
        self.common.write_text(f"export const maps=[{HAGGA},{DESERT}];")
        self.index = self.assets / "index-def.js"
        self.index.write_text(
            'import {maps} from "./common-abc.js";'
            'export const entry=maps;'
            'export const load=()=>import("./LiveMapTab-ghi.js");'
            'const deps=["assets/LiveMapTab-ghi.js","assets/common-abc.js"];'
        )
        self.lazy = self.assets / "LiveMapTab-ghi.js"
        self.lazy.write_text('import {entry} from "./index-def.js"; export {entry};function render(){let n=t(`players:write`),[r,o]=K.useState(`HaggaBasin`),we=K.useRef(``),Y=K.useRef(!1);we.current=``,o(t),Se([]);let Ge=(t,n)=>W.map.markers(t,n).then(e=>{Y.current||(D(e),L(new Date().toLocaleTimeString()))}).catch(t=>{Y.current||(t instanceof ee&&t.status===404?N(!0):D([]))});Promise.resolve().then(e=>{d(e),v(e.length>0?e[0]:null)}).catch(()=>{d([]),v(null)});e?.spawnFile&&we.current!==r&&(we.current=r,fetch(url).then(e=>e.json()).then(e=>Se(e.spawns)).catch(()=>Se([])));return {url:ce(`map-data/${Q.image}`)}}' + """
function preview(){let Z=K.useMemo(()=>E(V),[V]),st=ot?`minX: 0`:``,[s,c]=w(e.x,e.y,r);return [{flipX:e.flip_x,flipY:e.flip_y},{flip_x:!!Z.flipX,flip_y:!!Z.flipY},V.length>=2&&!Z,{children:e(`liveMap.calibCannotSolve`)}]}
function calibrate(r,xe,b,K){let $=b.filter(e=>e.type===`player`);return $}
function pick(){if(Math.hypot(e.wx-r,e.wy-i)<5e4)return;re(e=>[...e,{fracYup:t/M}]),J(!0);let rt=()=>{re([]),J(!1),oe(e=>e)};return [e(`liveMap.calibActive`),e(`liveMap.calibNoPlayer`),e(`liveMap.calibNoPlayer`),e(`liveMap.calibPickPlayer`),e(`liveMap.calibTooClose`),e(`liveMap.calibAnchorLabel`),e(`liveMap.calibAnchorLabel`),e(`liveMap.calibAnchorSingle`,{name:$[0].name})]}
""")
        self.html = self.dist / "index.html"
        self.html.write_text(
            '<script type="module" src="/assets/index-def.js"></script>'
            '<link rel="modulepreload" href="/assets/common-abc.js">'
            '<link rel="stylesheet" href="/assets/index-z.css">'
        )
        self.css = self.assets / "index-z.css"
        self.css.write_text("body { color: white; }")

    def run_patch(self):
        return subprocess.run(
            [sys.executable, str(PATCH), str(self.dist)], capture_output=True, text=True
        )

    def snapshot(self):
        return {p.relative_to(self.dist): p.read_bytes()
                for p in self.dist.rglob("*") if p.is_file()}

    def test_prefers_both_detailed_images_and_busts_module_cache(self):
        result = self.run_patch()
        self.assertEqual(result.returncode, 0, result.stderr)
        common = next(self.assets.glob("common-abc-amp3-map-*.js"))
        index = next(self.assets.glob("index-def-amp3-map-*.js"))
        lazy = next(self.assets.glob("LiveMapTab-ghi-amp3-map-*.js"))
        expected = HAGGA.replace(
            'tileId:`survival_1-0c70ddebb3e41cf49915b22e103e94ed`,depthFile:`hagga-depth.webp`,',
            ''
        )
        desert = DESERT.replace(
            'tileId:`deepdesert_1-40f176fc4cce018dff08f3cd66b52f08`,depthFile:`deepdesert-depth.webp`,',
            ''
        )
        polar = '{key:`PolarCap_1`,label:`Polar Sink`,image:`https://raw.githubusercontent.com/Red-Blink/dune-awakening-selfhost-docker/f97bf3dd3fc023a7250dc18ca6faac2e8d2dc9a5/console/web/public/images/maps/polar-sink.webp`,hasLiveData:!0,minX:-203200,maxX:203200,minY:-203200,maxY:203200,flipY:!0}'
        self.assertEqual(common.read_text(), f"export const maps=[{expected},{desert},{polar}];")
        self.assertIn('r===`PolarCap_1`?Q.image:', lazy.read_text())
        self.assertIn('&&r!==`PolarCap_1`', lazy.read_text())
        self.assertIn('we.current===r&&Se(e.spawns)', lazy.read_text())
        self.assertIn('cityMap?2000:5e4', lazy.read_text())
        self.assertIn('re([]),le(``),J(!1),o(t)', lazy.read_text())
        helper = lazy.read_text().split("function fitCity(")[1]
        subprocess.run(["node", "-e", "function fitCity(" + helper + """
const assert = require("assert");
const points = [[0,0],[10000,0],[0,5000],[5000,2500]].map(([wx,wy]) => ({
  wx, wy, fracX: .8 - wy/10000, fracYup: .1 + wx/20000 + wy/50000
}));
assert.equal(fitCity(points.slice(0,2),{}),null);
assert.equal(fitCity(points.slice(1),{}),null);
for (const set of [points.slice(0,3),points]) {
  const fit = JSON.parse(JSON.stringify(fitCity(set,{})));
  const [lat,lng] = projectCity(5000,2500,fit.affine);
  assert(Math.abs(lat/4096 - .4)<1e-9 && Math.abs(lng/4096 - .55)<1e-9);
}
"""], check=True)
        script = lazy.read_text().split("function calibrate")[1].split("function pick")[0]
        subprocess.run(["node", "-e", "function calibrate" + script + """
const assert = require("assert");
const hooks = {useMemo: f => f()};
const points = [{x:4,y:5,type:"Guard"}, {x:3,y:1,label:"Bank"}, {x:null,y:1}];
const actors = [{type:"player", id:9}, {type:"base"}];
for (const key of ["HarkoVillage","Arrakeen"]) {
  const list = calibrate(key,points,actors,hooks);
  assert.deepStrictEqual(list.map(x=>x.name),["Bank (3, 1)","Guard (4, 5)"]);
  assert.strictEqual(list[0].id,1);
}
for (const key of ["HaggaBasin","DeepDesert","PolarCap_1"])
  assert.deepStrictEqual(calibrate(key,points,actors,hooks),[actors[0]]);
"""], check=True)
        self.assertIn(f'from "./{common.name}"', index.read_text())
        self.assertIn(f'import("./{lazy.name}")', index.read_text())
        self.assertIn(f'assets/{lazy.name}', index.read_text())
        self.assertIn(f'from "./{index.name}"', lazy.read_text())
        self.assertIn(f'/assets/{index.name}', self.html.read_text())
        self.assertIn(f'/assets/{common.name}', self.html.read_text())
        self.assertIn('/assets/index-z.css', self.html.read_text())
        self.assertEqual(self.css.read_text(), "body { color: white; }")
        for old in (self.common, self.index, self.lazy):
            self.assertFalse(old.exists())

    def test_polar_render_drift_rejected_without_mutation(self):
        self.lazy.write_text(self.lazy.read_text().replace("Q.image", "Q.file"))
        before = self.snapshot()
        self.assertNotEqual(self.run_patch().returncode, 0)
        self.assertEqual(before, self.snapshot())

    def test_desert_drift_or_duplicate_rejected_without_mutation(self):
        original = self.common.read_text()
        for changed in (original.replace("deepdesert.webp", "other.webp"),
                        original + f"const duplicate={DESERT};"):
            self.common.write_text(changed)
            before = self.snapshot()
            self.assertNotEqual(self.run_patch().returncode, 0)
            self.assertEqual(before, self.snapshot())

    def test_unknown_configuration_rejected_without_mutation(self):
        self.common.write_text(self.common.read_text().replace("hagga-basin.webp", "other.webp"))
        before = self.snapshot()
        result = self.run_patch()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(before, self.snapshot())

    def test_duplicate_configuration_rejected_without_mutation(self):
        self.common.write_text(self.common.read_text() + f"const duplicate={HAGGA};")
        before = self.snapshot()
        result = self.run_patch()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(before, self.snapshot())

    def test_unexpected_reference_outside_module_graph_rejected(self):
        self.css.write_text("/* common-abc.js */")
        before = self.snapshot()
        result = self.run_patch()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(before, self.snapshot())

    def test_missing_entry_reference_rejected(self):
        self.html.write_text("<html></html>")
        before = self.snapshot()
        result = self.run_patch()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(before, self.snapshot())


if __name__ == "__main__":
    unittest.main()
