// Fit image fractions to world positions using centered least squares.
// Both the world anchors and image clicks must span a triangle.
export function fitCity(points, base) {
  if (points.length < 3) return null
  const mean = k => points.reduce((sum, p) => sum + p[k], 0) / points.length
  const x = mean('wx'), y = mean('wy'), u = mean('fracX'), v = mean('fracYup')
  let xx = 0, yy = 0, xy = 0, uu = 0, vv = 0, uv = 0
  let xu = 0, yu = 0, xv = 0, yv = 0
  for (const p of points) {
    const dx = p.wx - x, dy = p.wy - y
    const du = p.fracX - u, dv = p.fracYup - v
    xx += dx * dx
    yy += dy * dy
    xy += dx * dy
    uu += du * du
    vv += dv * dv
    uv += du * dv
    xu += dx * du
    yu += dy * du
    xv += dx * dv
    yv += dy * dv
  }
  const det = xx * yy - xy * xy
  if (det <= 0.0025 * (xx + yy) ** 2 || uu * vv - uv * uv <= 0.0025 * (uu + vv) ** 2) return null
  const a = (yy * xu - xy * yu) / det, b = (xx * yu - xy * xu) / det
  const d = (yy * xv - xy * yv) / det, e = (xx * yv - xy * xv) / det
  const affine = [a, b, u - a * x - b * y, d, e, v - d * x - e * y]
  if (!affine.every(Number.isFinite) || Math.abs(a * e - b * d) < 1e-14) return null
  return { minX: base.minX, maxX: base.maxX, minY: base.minY, maxY: base.maxY, flipY: !!base.flipY, affine }
}

export function projectCity(x, y, [a,b,c,d,e,f]) {
  return [4096 * (d*x + e*y + f), 4096 * (a*x + b*y + c)]
}
