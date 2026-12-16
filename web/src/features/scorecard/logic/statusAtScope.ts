import type { components } from '../../../api/schema'
import { countNoun, type NounForms } from './nouns'
import { hasItemRollupGroups, platformRollupAt } from './rollupItems'

type StatusRule = components['schemas']['StatusRule']

export interface StatusScaleEntry {
  key: string
  rank: number
}

export interface ScopeCell {
  value: number | null
  status: string
  naReason: string
  components?: Record<string, number>
  rule?: StatusRule
}

export interface ScopeRow {
  itemRollupGroup?: string
  format?: string
  cells: Array<ScopeCell & { period: string; ytd: boolean }>
}

function findCell(columnKey: string, cells: ScopeRow['cells']): ScopeCell | undefined {
  if (columnKey.startsWith('YTD:')) {
    const period = columnKey.slice(4)
    return cells.find((c) => c.ytd && c.period === period)
  }
  return cells.find((c) => !c.ytd && c.period === columnKey)
}

export function cellReported(
  cell: (ScopeCell & { period?: string; ytd?: boolean }) | undefined,
): boolean {
  if (!cell) return false
  if (cell.value != null) return true
  return cell.status !== '' && cell.naReason === ''
}

export function statusAtScope({
  scope,
  children,
  columnKey,
  scale,
  noun,
  rule,
  format,
}: {
  scope: ScopeRow
  children: ScopeRow[]
  columnKey: string
  scale: StatusScaleEntry[]
  /** The children's noun; the old strings still read as their forms. */
  noun: NounForms | 'segments' | 'services' | 'items'
  rule?: StatusRule
  format?: string
}): { status: string; caption: string; display?: string; value?: number } {
  const scopeCell = findCell(columnKey, scope.cells)
  if (cellReported(scopeCell)) {
    return { status: scopeCell!.status, caption: '' }
  }

  if (hasItemRollupGroups(children)) {
    const rollup = platformRollupAt(children, columnKey, rule, format)
    if (!rollup) return { status: '', caption: '' }
    return {
      status: rollup.status,
      caption: `${rollup.groupCount} platform ${rollup.groupCount === 1 ? 'unit' : 'units'}`,
      display: rollup.display,
      value: rollup.value,
    }
  }

  const reported = children.filter((child) => cellReported(findCell(columnKey, child.cells)))
  if (reported.length === 0) {
    return { status: '', caption: '' }
  }

  const rankByKey = new Map(scale.map((s) => [s.key, s.rank]))
  let worstStatus = ''
  let worstRank = -Infinity
  for (const child of reported) {
    const cell = findCell(columnKey, child.cells)!
    const rank = rankByKey.get(cell.status) ?? 0
    if (rank > worstRank) {
      worstRank = rank
      worstStatus = cell.status
    }
  }

  const silent = children.length - reported.length
  const forms = typeof noun === 'string' ? { one: noun.slice(0, -1), many: noun } : noun
  return {
    status: worstStatus,
    caption: `worst of ${countNoun(reported.length, forms)}${silent > 0 ? ` · ${silent} not reported` : ''}`,
  }
}
