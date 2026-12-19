"""Apply the detailed map configurations to the matching upstream Vite dist.

AMP 3 embeds upstream's prebuilt frontend (HeroUI Pro is not available in
this build). Keep the exact v0.50.0 map config in sync with constants.ts.
Never silently ship an unpatched or unexpectedly changed upstream bundle.
"""
import hashlib
from pathlib import Path
import re
import subprocess
import sys

HAGGA_CONFIG = (
    b'{key:`HaggaBasin`,label:`Hagga Basin`,image:`hagga-basin.webp`,spawnFile:`hagga`,'
    b'tileId:`survival_1-0c70ddebb3e41cf49915b22e103e94ed`,depthFile:`hagga-depth.webp`,'
    b'hasLiveData:!0,minX:-437871,maxX:350539,minY:-462011,maxY:376267,flipY:!0}'
)
DESERT_CONFIG = (
    b'{key:`DeepDesert`,label:`Deep Desert`,image:`deepdesert.webp`,spawnFile:`deepdesert`,'
    b'tileId:`deepdesert_1-40f176fc4cce018dff08f3cd66b52f08`,depthFile:`deepdesert-depth.webp`,'
    b'hasLiveData:!0,minX:-13e5,maxX:12e5,minY:-13e5,maxY:12e5,flipY:!0}'
)


# Pinned Dune Docker render. See docs/console/live-map.md in that revision.
POLAR_CONFIG = b'{key:`PolarCap_1`,label:`Polar Sink`,image:`https://raw.githubusercontent.com/Red-Blink/dune-awakening-selfhost-docker/f97bf3dd3fc023a7250dc18ca6faac2e8d2dc9a5/console/web/public/images/maps/polar-sink.webp`,hasLiveData:!0,minX:-203200,maxX:203200,minY:-203200,maxY:203200,flipY:!0}'

# The upstream bundle reuses this component across map changes. Use its
# spawn ref as the selected key so late responses cannot paint another map.
# Keep both teleport controls disabled on the new map pending live checks.
MAP_EDITS = (
    (b'n=t(`players:write`),[r,o]=K.useState(`HaggaBasin`)',
     b'[r,o]=K.useState(`HaggaBasin`),n=t(`players:write`)&&r!==`PolarCap_1`&&r!==`HarkoVillage`&&r!==`Arrakeen`'),
    (b'we=K.useRef(``),Y=K.useRef(!1)',
     b'we=K.useRef(r),Y=K.useRef(!1)'),
    (b'we.current=``,o(t),Se([])',
     b'we.current=t,D([]),Ie(!1),re([]),le(``),J(!1),o(t),Se([])'),
    (b'Y.current||(D(e),L(new Date',
     b'Y.current||we.current!==t||(D(e),L(new Date'),
    (b'.catch(t=>{Y.current||(t instanceof ee&&t.status===404?',
     b'.catch(t=>{we.current!==r||Y.current||(t instanceof ee&&t.status===404?'),
    (b'd(e),v(e.length>0?e[0]:null)}).catch(()=>{d([]),v(null)',
     b'we.current===r&&(d(e),v(e.length>0?e[0]:null))}).catch(()=>{we.current===r&&(d([]),v(null))'),
    (b'e?.spawnFile&&we.current!==r&&(we.current=r,fetch',
     b'e?.spawnFile&&(fetch'),
    (b'.then(e=>Se(e.spawns)).catch(()=>Se([]))',
     b'.then(e=>we.current===r&&Se(e.spawns)).catch(()=>we.current===r&&Se([]))'),
    (b'url:ce(`map-data/${Q.image}`)',
     b'url:r===`PolarCap_1`?Q.image:ce(`map-data/${Q.image}`)'),
)


# The same picker drives player and landmark calibration.
CITY_EDITS = (
    (b'Z=K.useMemo(()=>E(V),[V])', b'Z=K.useMemo(()=>r===`Arrakeen`||r===`HarkoVillage`?fitCity(V,We):E(V),[V,We,r])', 1),
    (b'flipX:e.flip_x,flipY:e.flip_y', b'flipX:e.flip_x,flipY:e.flip_y,affine:e.affine', 1),
    (b'flip_x:!!Z.flipX,flip_y:!!Z.flipY', b'flip_x:!!Z.flipX,flip_y:!!Z.flipY,affine:Z.affine', 1),
    (b'[s,c]=w(e.x,e.y,r)', b'[s,c]=r.affine?projectCity(e.x,e.y,r.affine):w(e.x,e.y,r)', 1),
    (b'st=ot?`minX:', b'st=ot?.affine?`City alignment fitted`:ot?`minX:', 1),
    (b'V.length>=2&&!Z', b'V.length>=(cityMap?3:2)&&!Z', 1),
    (b'children:e(`liveMap.calibCannotSolve`)', b'children:cityMap?`Spread the landmarks and clicks into a wider triangle.`:e(`liveMap.calibCannotSolve`)', 1),
    (b'$=b.filter(e=>e.type===`player`)',
     b'cityMap=r===`Arrakeen`||r===`HarkoVillage`,$=K.useMemo(()=>cityMap?xe.filter(p=>Number.isFinite(p.x)&&Number.isFinite(p.y)).map((p,id)=>({id,x:p.x,y:p.y,name:`${p.label||p.type} (${Math.round(p.x)}, ${Math.round(p.y)})`})).sort((a,b)=>a.name.localeCompare(b.name)):b.filter(e=>e.type===`player`),[cityMap,xe,b])', 1),
    (b'Math.hypot(e.wx-r,e.wy-i)<5e4',
     b'Math.hypot(e.wx-r,e.wy-i)<(cityMap?2000:5e4)', 1),
    (b'fracYup:t/M}]),J(!0)',
     b'fracYup:t/M}]),cityMap&&le(``),J(!0)', 1),
    (b'rt=()=>{re([]),J(!1),oe(',
     b'rt=()=>{re([]),J(!1),cityMap||oe(', 1),
    (b'e(`liveMap.calibActive`)',
     b'(cityMap?`Choose three landmarks forming a wide triangle. Click each actual location on the image. Check a fourth marker before saving.`:e(`liveMap.calibActive`))', 1),
    (b'e(`liveMap.calibNoPlayer`)',
     b'(cityMap?`Waiting for city landmarks. If none appear, check the map data connection.`:e(`liveMap.calibNoPlayer`))', 2),
    (b'e(`liveMap.calibPickPlayer`)',
     b'(cityMap?`Choose a landmark first.`:e(`liveMap.calibPickPlayer`))', 1),
    (b'e(`liveMap.calibTooClose`)',
     b'(cityMap?`Choose a landmark at least 20 m from each previous point.`:e(`liveMap.calibTooClose`))', 1),
    (b'e(`liveMap.calibAnchorLabel`)',
     b'(cityMap?`Landmark`:e(`liveMap.calibAnchorLabel`))', 2),
    (b'e(`liveMap.calibAnchorSingle`,{name:$[0].name})',
     b'(cityMap?`Landmark`+` `+$[0].name:e(`liveMap.calibAnchorSingle`,{name:$[0].name}))', 1),
)


def patch(dist: Path) -> None:
    assets = dist / "assets"
    modules = {p: p.read_bytes() for p in sorted(assets.glob("*.js"))}
    for name, config in (("Hagga Basin", HAGGA_CONFIG), ("Deep Desert", DESERT_CONFIG)):
        matches = sum(data.count(config) for data in modules.values())
        if matches != 1:
            raise ValueError(f"expected one upstream {name} configuration, found {matches}")
        target = next(p for p, data in modules.items() if config in data)
        detailed = config[:config.index(b"tileId:")] + config[config.index(b"hasLiveData:"):]
        if config == DESERT_CONFIG:
            detailed += b"," + POLAR_CONFIG
        modules[target] = modules[target].replace(config, detailed, 1)

    for before, after, expected in (*((x, y, 1) for x, y in MAP_EDITS), *CITY_EDITS):
        matches = sum(data.count(before) for data in modules.values())
        if matches != expected:
            raise ValueError(f"expected {expected} Live Map fragment {before!r}, found {matches}")
        target = next(p for p, data in modules.items() if before in data)
        modules[target] = modules[target].replace(before, after, expected)

    helper = Path(__file__).resolve().parents[2] / "web/src/tabs/LiveMapTab/cityCalibration.js"
    city_js = helper.read_bytes().replace(b"export function ", b"function ")
    live = next(p for p, data in modules.items() if b"fitCity(V,We)" in data)
    modules[live] += b"\n" + city_js

    # The Go server serves /assets/ with immutable cache headers. Vite's
    # lazy chunks can import the entry module and each other, so namespace
    # ALL JS chunks together and rewrite both imports and preload lists.
    # Keep CSS and all non-JS assets at their original paths.
    digest = hashlib.sha256(b"amp3-basemap-v1\0")
    for path, data in modules.items():
        digest.update(path.name.encode() + b"\0" + data + b"\0")
    suffix = "-amp3-map-" + digest.hexdigest()[:12]
    names = {p.name.encode(): (p.stem + suffix + ".js").encode() for p in modules}
    refs = re.compile(b"|".join(re.escape(name) for name in names))

    index = dist / "index.html"
    html = index.read_bytes()
    if not refs.search(html):
        raise ValueError("upstream HTML has no reference to its JS chunks")
    for path in dist.rglob("*"):
        if (path.is_file() and path not in modules and path != index
                and path.suffix in {".html", ".css", ".js", ".mjs", ".json", ".map"}):
            if refs.search(path.read_bytes()):
                raise ValueError(f"unexpected module reference in {path}")

    def rewrite(data: bytes) -> bytes:
        return refs.sub(lambda m: names[m.group()], data)

    outputs = {
        p.with_name(names[p.name.encode()].decode()): rewrite(data)
        for p, data in modules.items()
    }
    for path, data in outputs.items():
        if path.exists():
            raise ValueError(f"output already exists: {path}")
        subprocess.run(["node", "--input-type=module", "--check"], input=data, check=True)
    # No on-disk modifications until every check above has succeeded.
    for path, data in outputs.items():
        path.write_bytes(data)
    index.write_bytes(rewrite(html))
    for path in modules:
        path.unlink()
    print(f"Enabled detailed Hagga Basin, Deep Desert and Polar Sink images, refreshed {len(outputs)} JS chunk URLs.")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("usage: patch-amp3-basemap.py DIST")
    try:
        patch(Path(sys.argv[1]))
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        sys.exit(f"AMP 3 basemap patch failed: {exc}")
