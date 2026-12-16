import type { components } from '../../../api/schema'
import { formatMetricValue } from '../format'

type StatusRule = components['schemas']['StatusRule']

export interface RollupCellLike {
  period: string
  ytd: boolean
  value: number | null
  status: string
  naReason: string
  components?: Record<string, number>
  rule?: StatusRule
}

export interface RollupRowLike {
  itemRollupGroup?: string
  format?: string
  cells: RollupCellLike[]
}

export interface RollupUnitResult {
  name: string
  value: number
  display: string
}

export interface PlatformRollup {
  value: number
  display: string
  status: string
  groupCount: number
  groups: RollupUnitResult[]
}

/** True when at least one row belongs to a platform rollup group. */
export function hasItemRollupGroups(rows: ReadonlyArray<{ itemRollupGroup?: string }>): boolean {
  return rows.some((r) => (r.itemRollupGroup ?? '').trim() !== '')
}

/** Evaluates a bands or scale StatusRule against a numeric value (mirrors engine/status.go). */
export function evaluateStatusRule(value: number, rule: StatusRule | undefined): string {
  if (!rule || !Number.isFinite(value)) return ''
  if (rule.type === 'bands' && rule.bands) {
    for (const b of rule.bands) {
      if (b.op === '') return b.status
      if (b.op === '>=' && value >= b.value) return b.status
      if (b.op === '>' && value > b.value) return b.status
      if (b.op === '<=' && value <= b.value) return b.status
      if (b.op === '<' && value < b.value) return b.status
    }
    return ''
  }
  if (rule.type === 'scale' && rule.scale) {
    const steps = [...rule.scale].sort((a, b) => b.min - a.min)
    for (const s of steps) {
      if (value >= s.min) return s.status
    }
  }
  return ''
}

function findCell(columnKey: string, cells: RollupCellLike[]): RollupCellLike | undefined {
  if (columnKey.startsWith('YTD:')) {
    const period = columnKey.slice(4)
    return cells.find((c) => c.ytd && c.period === period)
  }
  return cells.find((c) => !c.ytd && c.period === columnKey)
}

/**
 * Computes the equally-weighted platform rollup across distinct non-empty
 * `itemRollupGroup` units for `columnKey`.
 *
 * Within each group, items that all report `seconds_down` and `seconds_in_period`
 * combine by summing downtime over total period seconds; otherwise their numeric
 * values are averaged. Each reporting group then carries equal weight (1/N) in
 * the platform average. Items with an empty `itemRollupGroup` are excluded
 * (breakout only).
 */
export function platformRollupAt(
  children: readonly RollupRowLike[],
  columnKey: string,
  rule?: StatusRule,
  format?: string,
): PlatformRollup | null {
  if (!hasItemRollupGroups(children)) return null

  const grouped = new Map<string, RollupCellLike[]>()
  let resolvedRule = rule
  let resolvedFormat = format

  for (const row of children) {
    const group = (row.itemRollupGroup ?? '').trim()
    if (!group) continue
    if (!resolvedFormat && row.format) resolvedFormat = row.format
    const cell = findCell(columnKey, row.cells)
    if (!cell || cell.value == null || cell.naReason !== '') continue
    if (!resolvedRule && cell.rule) resolvedRule = cell.rule
    const list = grouped.get(group)
    if (list) list.push(cell)
    else grouped.set(group, [cell])
  }

  if (grouped.size === 0) return null

  const fmt = resolvedFormat ?? 'percent2'
  const groups: RollupUnitResult[] = []
  let sumUnits = 0

  for (const [name, cells] of grouped) {
    const allHaveSeconds = cells.every(
      (c) =>
        c.components != null &&
        typeof c.components.seconds_down === 'number' &&
        typeof c.components.seconds_in_period === 'number' &&
        c.components.seconds_in_period > 0,
    )
    let unitValue: number
    if (allHaveSeconds) {
      let down = 0
      let total = 0
      for (const c of cells) {
        down += c.components!.seconds_down!
        total += c.components!.seconds_in_period!
      }
      unitValue = (1 - down / total) * 100
    } else {
      unitValue = cells.reduce((acc, c) => acc + (c.value ?? 0), 0) / cells.length
    }
    sumUnits += unitValue
    groups.push({ name, value: unitValue, display: formatMetricValue(fmt, unitValue) })
  }

  const value = sumUnits / groups.length
  const status = evaluateStatusRule(value, resolvedRule)
  return {
    value,
    display: formatMetricValue(fmt, value),
    status,
    groupCount: groups.length,
    groups,
  }
}
