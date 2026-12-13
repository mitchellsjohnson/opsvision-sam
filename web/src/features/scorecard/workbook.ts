import type { components } from '../../api/schema'
import type { Column } from './columns'
import {
  healthParts,
  metricFacts,
  metricValue,
  noteSections,
  SUMMARY_NOT_WRITTEN,
  appendixValue,
  tableCellText,
  type ReportModel,
} from './report/model'
import { cellKey } from './viewHelpers'

type ViewRow = components['schemas']['ViewRow']
type StatusLevel = components['schemas']['StatusLevel']
type WorkbookCell = components['schemas']['WorkbookCell']

/** A cell as the sheet holds it: text, a number, or empty. */
export type SheetValue = string | number | null

export interface SheetData {
  /** Excel's limit is 31 characters and none of []:*?/\. */
  name: string
  rows: SheetValue[][]
}

/** The marker after a status whose value was overridden; the footnotes explain it. */
const OVERRIDE_MARK = '†'

/** A sheet name Excel takes: forbidden characters replaced, at most 31 characters. */
export function sheetName(name: string): string {
  return name.replace(/[[\]:*?/\\]+/g, '-').slice(0, 31) || 'Sheet'
}

/** The API's cell shape for a sheet value. */
export function toApiCell(v: SheetValue): WorkbookCell {
  if (typeof v === 'number') return Number.isFinite(v) ? { number: v } : {}
  return v === null || v === '' ? {} : { text: v.slice(0, 4000) }
}

export function toApiSheets(sheets: SheetData[]): components['schemas']['WorkbookExport']['sheets'] {
  return sheets.map((s) => ({ name: sheetName(s.name), rows: s.rows.map((r) => r.map(toApiCell)) }))
}

/** `Name 2026-M10`, without characters file systems reject; the API adds `.xlsx`. */
export function workbookFileName(base: string, period: string): string {
  return `${base.replace(/[\\/:*?"<>|\r\n]+/g, '-').trim() || 'Scorecard'} ${period}`.slice(0, 120)
}

export interface TableWorkbookInput {
  scorecardName: string
  /** The selected period. */
  period: string
  /** `All of <company>` or the scope's name. */
  scopeLabel: string
  /** The periods shown, in order. */
  columns: Column[]
  /** The rows shown, each with its category heading. */
  rows: { category: string; row: ViewRow }[]
  /** Active filters, such as `Only off track`. */
  filters: string[]
  /** Metrics with no data in the columns shown. */
  emptyMetrics: string[]
  /** Overrides on the cells shown. */
  overrides: { row: ViewRow; column: Column; text: string }[]
  scale: StatusLevel[]
  exportedOn: string
}

/** The Table view as one sheet: a value and a status column per period, then the footnotes. */
export function tableSheets(input: TableWorkbookInput): SheetData[] {
  const label = (key: string) => input.scale.find((s) => s.key === key)?.label ?? key
  const header: SheetValue[] = ['Category', 'Metric', 'Subject']
  for (const c of input.columns) header.push(c.fullLabel, `${c.fullLabel} status`)
  const rows: SheetValue[][] = [
    [`${input.scorecardName} table`],
    ['Selected period', input.period],
    ['Scope', input.scopeLabel],
    ['Filters', input.filters.length > 0 ? input.filters.join(', ') : 'None'],
    ['Exported on', input.exportedOn],
    [],
    header,
  ]
  for (const { category, row } of input.rows) {
    const line: SheetValue[] = [category, row.metricName, row.subjectName]
    for (const c of input.columns) {
      const cell = row.cells.find((x) => cellKey(x) === c.key)
      if (!cell) {
        line.push(null, null)
      } else if (cell.naReason) {
        line.push('n/a', null)
      } else {
        line.push(cell.value ?? (cell.display || null), cell.status ? `${label(cell.status)}${cell.override ? ` ${OVERRIDE_MARK}` : ''}` : cell.override ? OVERRIDE_MARK : null)
      }
    }
    rows.push(line)
  }
  const notes: string[] = []
  if (input.overrides.length > 0) {
    notes.push(`${OVERRIDE_MARK} Overridden value. The status column marks each one; the value shown is the override.`)
    for (const o of input.overrides) notes.push(`${o.row.metricName}, ${o.row.subjectName}, ${o.column.fullLabel}: ${o.text}`)
  }
  for (const m of input.emptyMetrics) notes.push(`${m}: no data in the periods shown`)
  if (notes.length > 0) rows.push([], ['Notes'], ...notes.map((n) => [n]))
  return [{ name: 'Table', rows }]
}

/** The Report as sheets: Summary, Metrics, Table, then Notes and Exec summaries when there are any. */
export function reportSheets(model: ReportModel): SheetData[] {
  const summary: SheetValue[][] = [
    [model.title],
    ['Scope', model.scopeLabel],
    ['Status', model.statusLine],
    ['Generated', model.generatedLabel],
    ['Health', healthParts(model).join(', ') || 'None'],
    ...(model.facts.length > 0 ? [['Facts', model.facts.join(' · ')] as SheetValue[]] : []),
  ]
  if (model.summary) summary.push([], ['Summary'], [model.summary])
  else if (model.summaryFor) summary.push([], ['Summary', model.summaryFor])

  const metrics: SheetValue[][] = [
    ['Category', 'Metric', 'Value', 'Status', 'Details', 'Needs attention'],
  ]
  const attention = new Set(model.needsAttention.map((m) => m.key))
  for (const g of model.categories) {
    for (const m of g.metrics) {
      metrics.push([g.name, m.name, metricValue(m) || null, m.statusLabel || null, metricFacts(m).join(' · ') || null, attention.has(m.key) ? 'Yes' : 'No'])
    }
  }

  const table: SheetValue[][] = [['Category', 'Metric', ...model.columns.map((c) => c.fullLabel)]]
  for (const r of model.table) table.push([r.categoryName, r.name, ...r.cells.map(tableCellText)])

  const sheets: SheetData[] = [
    { name: 'Summary', rows: summary },
    { name: 'Metrics', rows: metrics },
    { name: 'Table', rows: table },
  ]

  const notes: SheetValue[][] = []
  for (const s of noteSections(model)) {
    if (notes.length > 0) notes.push([])
    notes.push([s.heading], ...s.lines.map((l) => [l]))
  }
  if (notes.length > 0) sheets.push({ name: 'Notes', rows: notes })

  if (model.execSummaries.length > 0) {
    const exec: SheetValue[][] = [['Metric', 'Value', 'Exec summary']]
    for (const n of model.execSummaries) exec.push([n.name, appendixValue(n) || null, n.text ?? SUMMARY_NOT_WRITTEN])
    sheets.push({ name: 'Exec summaries', rows: exec })
  }
  return sheets
}
