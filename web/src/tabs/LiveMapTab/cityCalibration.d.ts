import type { Bounds, CalibPoint } from './types'
export function fitCity(points: CalibPoint[], base: Bounds): Bounds | null
export function projectCity(x: number, y: number, affine: number[]): [number, number]
