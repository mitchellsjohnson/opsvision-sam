import { ApiError } from '../../../api/errors'
import type { components } from '../../../api/schema'
import { plainNumber } from '../../scorecard/viewHelpers'

type Schemas = components['schemas']
export type EntryImportPreview = Schemas['EntryImportPreview']
export type EntryImportApplied = Schemas['EntryImportApplied']
export type EntryImportChange = Schemas['EntryImportChange']
export type EntryImportSkip = Schemas['EntryImportSkip']
export type EntryImportValue = Schemas['EntryImportValue']

export interface EditableMetric {
  key: string
  name: string
}

export type ImportState =
  | { step: 'choose' }
  | { step: 'uploading'; fileName: string }
  | { step: 'previewing'; fileName: string; importId: string; refreshed?: true }
  | {
      step: 'preview'
      fileName: string
      importId: string
      preview: EntryImportPreview
      refreshed?: true
      error?: string
    }
  | { step: 'applying'; fileName: string; importId: string; preview: EntryImportPreview }
  | { step: 'applied'; fileName: string; applied: EntryImportApplied }
  | { step: 'failed'; fileName?: string; message: string }

export type ImportEvent =
  | { type: 'file'; fileName: string }
  | { type: 'uploaded'; importId: string }
  | { type: 'previewed'; preview: EntryImportPreview }
  | { type: 'apply' }
  | { type: 'applied'; applied: EntryImportApplied }
  | { type: 'stale' }
  | { type: 'applyFailed'; message: string }
  | { type: 'failed'; message: string }
  | { type: 'reset' }

export const initialImportState: ImportState = { step: 'choose' }

export function importReducer(s: ImportState, e: ImportEvent): ImportState {
  if (e.type === 'reset') return initialImportState
  switch (s.step) {
    case 'choose':
    case 'failed':
      return e.type === 'file' ? { step: 'uploading', fileName: e.fileName } : s
    case 'uploading':
      if (e.type === 'uploaded') return { step: 'previewing', fileName: s.fileName, importId: e.importId }
      if (e.type === 'failed') return { step: 'failed', fileName: s.fileName, message: e.message }
      return s
    case 'previewing':
      if (e.type === 'previewed') {
        return {
          step: 'preview',
          fileName: s.fileName,
          importId: s.importId,
          preview: e.preview,
          ...(s.refreshed && { refreshed: true }),
        }
      }
      if (e.type === 'failed') return { step: 'failed', fileName: s.fileName, message: e.message }
      return s
    case 'preview':
      if (e.type === 'apply' && s.preview.counts.changes > 0) {
        return { step: 'applying', fileName: s.fileName, importId: s.importId, preview: s.preview }
      }
      return s
    case 'applying':
      switch (e.type) {
        case 'applied':
          return { step: 'applied', fileName: s.fileName, applied: e.applied }
        case 'stale':
          return { step: 'previewing', fileName: s.fileName, importId: s.importId, refreshed: true }
        case 'applyFailed':
          return { step: 'preview', fileName: s.fileName, importId: s.importId, preview: s.preview, error: e.message }
        case 'failed':
          return { step: 'failed', fileName: s.fileName, message: e.message }
        default:
          return s
      }
    case 'applied':
      return s
  }
}

export function canApply(s: ImportState, unsavedCount: number): boolean {
  return s.step === 'preview' && s.preview.counts.changes > 0 && unsavedCount === 0
}

// The codes ApplyEntryImport refuses with before it writes. A 5xx, a dropped connection or a store conflict (409
// conflict, which can follow a partly written apply) can come after the server wrote data, so only a refusal proves
// nothing changed. A gateway's 5xx can carry any code, so the status is checked too.
const APPLY_REFUSALS = new Set(['invalid', 'unauthorized', 'forbidden', 'not_found'])

export function applyFailureMessage(err: unknown): string {
  if (err instanceof ApiError && err.status < 500 && APPLY_REFUSALS.has(err.code)) {
    return `Nothing was applied. ${err.message}`
  }
  return 'The import may not have been applied. Preview the file again to check.'
}

export function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`
}

export function applyLabel(changes: number, periodLabel: string): string {
  return `Apply ${plural(changes, 'change', 'changes')} to ${periodLabel}`
}

export function valueText(v: EntryImportValue | undefined): string {
  if (v?.value !== undefined) return plainNumber(v.value)
  if (v?.naReason !== undefined) return `not applicable (${v.naReason})`
  return 'empty'
}

export type SectionKey = 'changes' | 'problems' | 'skipped' | 'otherMonths' | 'unchanged'

export interface PreviewLine {
  id: string
  title: string
  when?: string
  detail?: string
  origin?: string
}

export interface PreviewSection {
  key: SectionKey
  heading: string
  summary: string
  lines: PreviewLine[]
  empty?: string
  truncated?: string
}

const SKIP_REASON: Record<EntryImportSkip['reason'], string> = {
  outside_scope: 'Outside the org units and metrics you can enter data for',
  derived: 'Calculated from other measures; only an admin can enter it',
  locked: 'The month is locked; only an admin can change it',
}

function changeLine(c: EntryImportChange, i: number, labelOf: (period: string) => string): PreviewLine {
  return {
    id: `${c.measureKey}|${c.subjectId}|${c.period}|${i}`,
    title: `${c.measureName}, ${c.subjectName}`,
    when: labelOf(c.period),
    detail: `${valueText(c.from)} to ${valueText(c.to)}`,
    origin: c.origin,
  }
}

function truncated(total: number, shown: number): string | undefined {
  return total > shown ? `Showing the first ${shown} of ${total}.` : undefined
}

export function previewSections(
  p: EntryImportPreview,
  periodLabel: string,
  labelOf: (period: string) => string,
): PreviewSection[] {
  const c = p.counts
  const sections: PreviewSection[] = [
    {
      key: 'changes',
      heading: `Changes to ${periodLabel}`,
      summary: c.changes === 0 ? 'Nothing changed' : plural(c.changes, 'change', 'changes'),
      lines: p.changes.map((x, i) => changeLine(x, i, labelOf)),
      empty:
        c.changes === 0
          ? `Nothing changed. No value for ${periodLabel} in this file differs from what is saved.`
          : undefined,
      truncated: truncated(c.changes, p.changes.length),
    },
    {
      key: 'problems',
      heading: 'Problems',
      summary: `${plural(c.problems, 'cell', 'cells')} could not be read`,
      lines: p.problems.map((x, i) => ({ id: `problem|${i}`, title: x.message, origin: x.origin })),
      truncated: truncated(c.problems, p.problems.length),
    },
    {
      key: 'skipped',
      heading: 'Skipped',
      summary: `${plural(c.skipped, 'value', 'values')} not written`,
      lines: p.skipped.map((x, i) => ({
        id: `${x.measureKey}|${x.subjectId}|${x.period}|${i}`,
        title: `${x.measureName}, ${x.subjectName}`,
        when: labelOf(x.period),
        detail: `${SKIP_REASON[x.reason]}. The file has ${valueText(x.to)}.`,
        origin: x.origin,
      })),
      truncated: truncated(c.skipped, p.skipped.length),
    },
    {
      key: 'otherMonths',
      heading: 'Other months (not changed)',
      summary: `${plural(c.otherMonths, 'difference', 'differences')} listed, never written`,
      lines: p.otherMonths.map((x, i) => changeLine(x, i, labelOf)),
      truncated: truncated(c.otherMonths, p.otherMonths.length),
    },
    {
      key: 'unchanged',
      heading: 'Unchanged',
      summary: `${plural(c.unchanged, 'value matches', 'values match')} what is saved`,
      lines: [],
    },
  ]
  return sections.filter((s) => s.key === 'changes' || c[s.key] > 0)
}

export function previewAnnouncement(p: EntryImportPreview): string {
  const parts = [p.counts.changes === 0 ? 'nothing changed' : plural(p.counts.changes, 'change', 'changes')]
  if (p.counts.problems > 0) parts.push(plural(p.counts.problems, 'problem', 'problems'))
  if (p.counts.skipped > 0) parts.push(`${p.counts.skipped} skipped`)
  return `Preview ready: ${parts.join(', ')}.`
}
