import type { LucideIcon } from 'lucide-react'
import { Lock, MessageSquareWarning, MessagesSquare, PenLine, Upload } from 'lucide-react'
import type { WorkList, WorkListQuery, WorkTask, WorkTaskCategory } from '../../api/queries'
import { CELL_PARAM, ownerValue, parseOwner, viewParams, type OwnerChoice } from '../close/closeBoard'

export const CATEGORIES = {
  data: { label: 'Missing data', Icon: PenLine },
  upload: { label: 'Uploads', Icon: Upload },
  explanation: { label: 'Explanations', Icon: MessageSquareWarning },
  thread: { label: 'Comment threads', Icon: MessagesSquare },
  close: { label: 'Close and publish', Icon: Lock },
} as const satisfies Record<WorkTaskCategory, { label: string; Icon: LucideIcon }>

export const CATEGORY_ORDER = Object.keys(CATEGORIES) as WorkTaskCategory[]

export interface WorkFilters {
  owner: OwnerChoice
  categories: WorkTaskCategory[]
  includeUnitCells: boolean
}

const OWNER_PARAM = 'owner'
const CATEGORY_PARAM = 'category'
const UNITS_PARAM = 'units'

export const defaultWorkFilters: WorkFilters = { owner: { kind: 'all' }, categories: [], includeUnitCells: false }

export function readWorkFilters(params: URLSearchParams): WorkFilters {
  const raw = params.get(OWNER_PARAM)
  const wanted = new Set(params.getAll(CATEGORY_PARAM))
  return {
    owner: raw ? parseOwner(raw) : defaultWorkFilters.owner,
    categories: CATEGORY_ORDER.filter((c) => wanted.has(c)),
    includeUnitCells: params.get(UNITS_PARAM) === '1',
  }
}

export function writeWorkFilters(prev: URLSearchParams, next: WorkFilters): URLSearchParams {
  const out = new URLSearchParams(prev)
  out.delete(OWNER_PARAM)
  out.delete(CATEGORY_PARAM)
  out.delete(UNITS_PARAM)
  if (next.owner.kind !== 'all') out.set(OWNER_PARAM, ownerValue(next.owner))
  for (const c of CATEGORY_ORDER) if (next.categories.includes(c)) out.append(CATEGORY_PARAM, c)
  if (next.includeUnitCells) out.set(UNITS_PARAM, '1')
  return out
}

export function isDefaultWork(f: WorkFilters): boolean {
  return f.owner.kind === 'all' && f.categories.length === 0 && !f.includeUnitCells
}

export function workQuery(period: string, f: WorkFilters): WorkListQuery {
  const owner = f.owner.kind === 'all' ? undefined : f.owner.kind === 'mine' ? 'me' : ownerValue(f.owner)
  return {
    period,
    ...(owner ? { owner } : {}),
    ...(f.categories.length > 0 ? { category: f.categories } : {}),
    ...(f.includeUnitCells ? { includeUnitCells: true } : {}),
  }
}

/** The query the tab's badge counts: what the page shows before any filter is chosen. */
export function badgeQuery(period: string): WorkListQuery {
  return workQuery(period, defaultWorkFilters)
}

export type WorkEmpty = 'all-clear' | 'no-match'

export function workEmptyKind(list: WorkList, f: WorkFilters): WorkEmpty | null {
  if (list.tasks.length > 0) return null
  return isDefaultWork(f) ? 'all-clear' : 'no-match'
}

const ACTION_LABELS: Record<WorkTask['action'], string> = {
  enter_data: 'Enter data',
  import: 'Import',
  write_summary: 'Write summary',
  open_thread: 'Open thread',
  lock_month: 'Lock month',
  publish_report: 'Publish',
  republish_report: 'Publish again',
}

export function actionLabel(t: WorkTask): string {
  if (t.action === 'enter_data' && t.canAct === false) return 'View in Enter data'
  if (t.action === 'open_thread' && t.category === 'explanation') return 'Add comment'
  return ACTION_LABELS[t.action]
}

/** Where a task is done. `month` is the month on screen; `search` keeps the view's filters. */
export function taskHref(sc: string, month: string, t: WorkTask, search: string): string {
  const q = viewParams(search)
  q.set('period', month)
  const base = `/scorecards/${encodeURIComponent(sc)}`
  switch (t.action) {
    case 'enter_data': {
      q.set('scorecard', sc)
      q.set(CELL_PARAM, `${t.metricKey ?? ''}:${t.subjectId ?? ''}`)
      return `/entry?${q}`
    }
    case 'import':
      return '/admin/import'
    case 'write_summary':
      q.set('state', t.summaryState === 'stale' ? 'stale' : 'missing')
      q.set('why', t.metricKey ?? '')
      return `${base}/exec-summaries?${q}`
    case 'lock_month':
    case 'publish_report':
    case 'republish_report':
      return `${base}/report?${q}`
    case 'open_thread': {
      const target = t.threadTarget
      if (target?.kind === 'period') return `${base}/close?${q}`
      if (target?.kind === 'report') {
        q.set('period', target.period ?? month)
        return `${base}/report?${q}`
      }
      if (target?.metricKey) q.set('focus', target.metricKey)
      if (target?.kind === 'data_point') {
        q.set('period', target.period ?? month)
        return `${base}/table?${q}`
      }
      return `${base}/overview?${q}`
    }
  }
}

