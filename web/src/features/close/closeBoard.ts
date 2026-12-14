import type { LucideIcon } from 'lucide-react'
import { CircleCheck, CircleDashed, CircleSlash, Clock, PenLine } from 'lucide-react'
import type { CloseBoard, CloseBoardQuery, CloseBoardRow, CloseState, MetricSummary } from '../../api/queries'
import type { components } from '../../api/schema'
import { VIEW_PARAMS } from '../../shell/usePeriodState'
import { shortDate } from '../scorecard/format'

type Role = components['schemas']['Role']
type CountKey = Exclude<keyof CloseBoard['counts'], 'total'>

interface StateMeta {
  label: string
  Icon: LucideIcon
  tone: string
  count: CountKey
}

export const CLOSE_STATES = {
  missing: { label: 'Missing', Icon: CircleDashed, tone: 'bg-status-y-bg text-ink', count: 'missing' },
  late: { label: 'Late', Icon: Clock, tone: 'bg-status-r-bg text-status-r', count: 'late' },
  received: { label: 'Received', Icon: CircleCheck, tone: 'bg-status-g-bg text-status-g', count: 'received' },
  overridden: { label: 'Overridden', Icon: PenLine, tone: 'bg-cream text-accent-deep', count: 'overridden' },
  not_applicable: { label: 'Not applicable', Icon: CircleSlash, tone: 'bg-status-na-bg text-ink', count: 'notApplicable' },
} as const satisfies Record<CloseState, StateMeta>

export const STATE_ORDER = Object.keys(CLOSE_STATES) as CloseState[]

export type OwnerChoice = { kind: 'all' } | { kind: 'mine' } | { kind: 'unassigned' } | { kind: 'user'; userId: string }

export interface BoardFilters {
  owner: OwnerChoice
  states: CloseState[]
}

const OWNER_PARAM = 'owner'
const STATE_PARAM = 'state'

export function defaultFilters(role: Role): BoardFilters {
  return { owner: { kind: role === 'contributor' ? 'mine' : 'all' }, states: [] }
}

export function ownerValue(o: OwnerChoice): string {
  return o.kind === 'user' ? o.userId : o.kind
}

export function parseOwner(raw: string): OwnerChoice {
  if (raw === 'all' || raw === 'mine' || raw === 'unassigned') return { kind: raw }
  return { kind: 'user', userId: raw }
}

export function readFilters(params: URLSearchParams, role: Role): BoardFilters {
  const raw = params.get(OWNER_PARAM)
  const wanted = new Set(params.getAll(STATE_PARAM))
  return {
    owner: raw ? parseOwner(raw) : defaultFilters(role).owner,
    states: STATE_ORDER.filter((s) => wanted.has(s)),
  }
}

export function writeFilters(prev: URLSearchParams, next: BoardFilters, role: Role): URLSearchParams {
  const out = new URLSearchParams(prev)
  out.delete(OWNER_PARAM)
  out.delete(STATE_PARAM)
  const owner = ownerValue(next.owner)
  if (owner !== ownerValue(defaultFilters(role).owner)) out.set(OWNER_PARAM, owner)
  for (const s of STATE_ORDER) if (next.states.includes(s)) out.append(STATE_PARAM, s)
  return out
}

export function isDefault(f: BoardFilters, role: Role): boolean {
  return f.states.length === 0 && ownerValue(f.owner) === ownerValue(defaultFilters(role).owner)
}

export function boardQuery(period: string, scope: string, f: BoardFilters): CloseBoardQuery {
  const owner = f.owner.kind === 'all' ? undefined : f.owner.kind === 'mine' ? 'me' : ownerValue(f.owner)
  return {
    period,
    ...(owner ? { owner } : {}),
    ...(scope ? { scope } : {}),
    ...(f.states.length > 0 ? { state: f.states } : {}),
  }
}

export function allDone(counts: CloseBoard['counts']): boolean {
  return counts.total > 0 && counts.missing + counts.late === 0
}

export type EmptyKind = 'nothing-expected' | 'owns-nothing' | 'no-match'

export function emptyKind(board: CloseBoard, f: BoardFilters): EmptyKind | null {
  if (board.rows.length > 0) return null
  if (board.counts.total === 0 && f.owner.kind === 'all') return 'nothing-expected'
  if (board.counts.total === 0 && f.owner.kind === 'mine') return 'owns-nothing'
  return 'no-match'
}

export const CELL_PARAM = 'cell'

export interface EntryTarget {
  metricKey: string
  subjectId: string
}

const KEY = /^[a-z][a-z0-9_]*$/
const ID = /^[A-Za-z0-9_-]+$/

export function parseCell(raw: string | null): EntryTarget | null {
  if (!raw) return null
  const at = raw.indexOf(':')
  const metricKey = raw.slice(0, at)
  const subjectId = raw.slice(at + 1)
  return at > 0 && KEY.test(metricKey) && ID.test(subjectId) ? { metricKey, subjectId } : null
}

export function viewParams(search: string): URLSearchParams {
  const from = new URLSearchParams(search)
  const out = new URLSearchParams()
  for (const p of VIEW_PARAMS) for (const v of from.getAll(p)) out.append(p, v)
  return out
}

export function entryHref(sc: string, month: string, row: Pick<CloseBoardRow, 'metricKey' | 'subjectId'>, search: string): string {
  const q = viewParams(search)
  q.set('period', month)
  q.set('scorecard', sc)
  q.set(CELL_PARAM, `${row.metricKey}:${row.subjectId}`)
  return `/entry?${q}`
}

export function summaryHref(sc: string, month: string, s: Pick<MetricSummary, 'metricKey' | 'state'>, search: string): string {
  const q = viewParams(search)
  q.set('period', month)
  q.set('state', s.state === 'stale' ? 'stale' : 'missing')
  q.set('why', s.metricKey)
  return `/scorecards/${encodeURIComponent(sc)}/exec-summaries?${q}`
}

const DAY_MS = 86_400_000

export function dueText(row: Pick<CloseBoardRow, 'dueDate' | 'state'>, asOf: string): string {
  if (!row.dueDate) return 'No due date'
  const due = `Due ${shortDate(row.dueDate, Number(asOf.slice(0, 4)))}`
  if (row.state !== 'late') return due
  const days = Math.round((Date.parse(asOf) - Date.parse(row.dueDate)) / DAY_MS)
  return days > 0 ? `${due} · ${days} ${days === 1 ? 'day' : 'days'} late` : due
}

export function byMetric(rows: CloseBoardRow[]): { metricKey: string; metricName: string; rows: CloseBoardRow[] }[] {
  const out: { metricKey: string; metricName: string; rows: CloseBoardRow[] }[] = []
  for (const r of rows) {
    const last = out[out.length - 1]
    if (last && last.metricKey === r.metricKey) last.rows.push(r)
    else out.push({ metricKey: r.metricKey, metricName: r.metricName, rows: [r] })
  }
  return out
}
