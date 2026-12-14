import type { components } from '../../api/schema'
import type { Grain } from '../../lib/period'
import { coarserGrain, FREQUENCY_GRAIN, type CoarseGrain, type Column } from './columns'

type Schemas = components['schemas']
type Cell = Schemas['Cell']
type ViewRow = Schemas['ViewRow']
type ScorecardView = Schemas['ScorecardView']

const NOT_MEASURED_PREFIX = 'Not measured under '

/**
 * Drops metrics that are not part of the methodology version in force for
 * `selectedColumnKey` (marked by the engine with `naReason: "Not measured under …"`
 * on that column), so metrics retired in an earlier version inside a trailing
 * trend window do not appear as empty rows or stale sections on the selected period.
 */
export function filterActiveMetrics(view: ScorecardView, selectedColumnKey: string): ScorecardView {
  if (!selectedColumnKey) return view
  const retired = new Set<string>()
  for (const row of view.rows) {
    const cell = row.cells.find((c) => cellKey(c) === selectedColumnKey)
    if (cell && cell.naReason.startsWith(NOT_MEASURED_PREFIX)) {
      retired.add(row.metricKey)
    }
  }
  if (retired.size === 0) return view
  const rows = view.rows.filter((r) => !retired.has(r.metricKey))
  const usedCategories = new Set(rows.map((r) => r.categoryId))
  return {
    ...view,
    categories: view.categories.filter((c) => usedCategories.has(c.id)),
    rows,
  }
}

export interface MetricGroup {
  key: string
  name: string
  rows: ViewRow[]
}

export interface CategoryGroup {
  id: string
  name: string
  metrics: MetricGroup[]
}

/** Rows grouped by category (in category order), then metric (in the order returned). */
export function groupRows(view: ScorecardView): CategoryGroup[] {
  const byCategory = new Map<string, Map<string, MetricGroup>>()
  for (const row of view.rows) {
    const metrics = byCategory.get(row.categoryId) ?? new Map<string, MetricGroup>()
    byCategory.set(row.categoryId, metrics)
    const group = metrics.get(row.metricKey) ?? { key: row.metricKey, name: row.metricName, rows: [] }
    metrics.set(row.metricKey, group)
    group.rows.push(row)
  }
  const known = [...view.categories].sort((a, b) => a.order - b.order)
  const groups: CategoryGroup[] = []
  for (const c of known) {
    const metrics = byCategory.get(c.id)
    if (metrics) groups.push({ id: c.id, name: c.name, metrics: [...metrics.values()] })
  }
  for (const [id, metrics] of byCategory) {
    if (!known.some((c) => c.id === id)) groups.push({ id, name: 'Other', metrics: [...metrics.values()] })
  }
  return groups
}

export interface MetricScope {
  /** The metric's row at the shallowest org unit shown; null when it has no org-unit row. */
  scope: ViewRow | null
  /** The rows directly below the scope, or every row when there is no scope row. */
  children: ViewRow[]
  /** A row to read the metric's name, format and kind from. */
  head: ViewRow
}

/**
 * The scope row of one metric's rows and its children. A metric reported
 * only for tracked items (uptime per service) has no org-unit row, so no
 * scope value: every item row is a child.
 */
export function metricScope(rows: ViewRow[]): MetricScope {
  const units = rows.filter((r) => r.subjectKind !== 'item')
  if (units.length === 0) return { scope: null, children: rows, head: rows[0]! }
  const scope = units.reduce((best, r) => (r.depth < best.depth ? r : best))
  return { scope, children: rows.filter((r) => r.depth === scope.depth + 1), head: scope }
}

/**
 * The columns a metric is shown over: its own grain's coarse columns when it
 * reports less often than the selected grain and the view has them, else the
 * trend.
 */
export function columnsFor(
  frequency: Schemas['Frequency'],
  selected: Grain,
  trend: Column[],
  coarse: Partial<Record<CoarseGrain, Column[]>>,
): Column[] {
  const own = FREQUENCY_GRAIN[frequency]
  if (own === 'month' || !coarserGrain(own, selected)) return trend
  const columns = coarse[own]
  return columns && columns.length > 0 ? columns : trend
}

/** The key of a cell's column, matching `Column.key`: `2026-M10` or `YTD:2026-M10`. */
export function cellKey(c: Cell): string {
  return c.ytd ? `YTD:${c.period}` : c.period
}

/** `a / b`, optionally scaled like `a / b * 100`: a ratio of two measures. */
const RATIO = /^\s*([A-Za-z0-9_.-]+)\s*\/\s*([A-Za-z0-9_.-]+)\s*(?:\*\s*[0-9.]+\s*)?$/

/**
 * The two measure keys of a ratio metric (numerator, denominator) when the
 * formula is a ratio of exactly the two measures the cell carries; else null.
 */
export function ratioParts(
  formula: string | undefined,
  components: Record<string, number>,
): [string, string] | null {
  const match = formula === undefined ? null : RATIO.exec(formula)
  if (!match || !match[1] || !match[2]) return null
  if (Object.keys(components).length !== 2) return null
  if (!Object.hasOwn(components, match[1]) || !Object.hasOwn(components, match[2])) return null
  return [match[1], match[2]]
}

/**
 * The keys of the derived measures a formula references that records can
 * explain (a `days_in_period` measure counts days, not records).
 */
export function derivedMeasureKeys(formula: string | undefined, measures: readonly Schemas['Measure'][]): string[] {
  if (formula === undefined) return []
  const names = new Set(formula.match(/[A-Za-z_][A-Za-z0-9_]*/g) ?? [])
  return measures
    .filter((m) => names.has(m.key) && m.source === 'derived' && m.derive && m.derive.op !== 'days_in_period')
    .map((m) => m.key)
}

/** A number with thousands separators and up to two decimals. */
export function plainNumber(n: number): string {
  return n.toLocaleString('en-US', { maximumFractionDigits: 2 })
}
