"""Apply the Hagga Basin and Deep Desert image configurations to the matching upstream Vite dist.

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


def patch(dist: Path) -> None:
    assets = dist / "assets"
    modules = {p: p.read_bytes() for p in sorted(assets.glob("*.js"))}
    for name, config in (("Hagga Basin", HAGGA_CONFIG), ("Deep Desert", DESERT_CONFIG)):
        matches = sum(data.count(config) for data in modules.values())
        if matches != 1:
            raise ValueError(f"expected one upstream {name} configuration, found {matches}")
        target = next(p for p, data in modules.items() if config in data)
        detailed = config[:config.index(b"tileId:")] + config[config.index(b"hasLiveData:"):]
        modules[target] = modules[target].replace(config, detailed, 1)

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
    print(f"Enabled detailed Hagga Basin and Deep Desert images, refreshed {len(outputs)} JS chunk URLs.")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("usage: patch-amp3-basemap.py DIST")
    try:
        patch(Path(sys.argv[1]))
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        sys.exit(f"AMP 3 basemap patch failed: {exc}")
