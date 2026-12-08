import { describe, expect, it } from 'vitest'
import { ApiError } from '../../../api/errors'
import {
  applyFailureMessage,
  applyLabel,
  canApply,
  importReducer,
  initialImportState,
  previewSections,
  type EntryImportPreview,
  type ImportEvent,
  type ImportState,
} from './entryImportModel'

function preview(overrides: Partial<EntryImportPreview> = {}): EntryImportPreview {
  return {
    importId: 'imp-1',
    planId: 'plan-1',
    period: '2026-M10',
    format: 'metric_sheet',
    counts: { changes: 1, unchanged: 3, skipped: 0, otherMonths: 0, problems: 0 },
    changes: [
      {
        measureKey: 'closed',
        measureName: 'Closed items',
        subjectId: 'unit-a',
        subjectName: 'Unit A',
        period: '2026-M10',
        from: { value: 40 },
        to: { value: 45 },
        origin: 'Sheet1!C4',
      },
    ],
    skipped: [],
    otherMonths: [],
    problems: [],
    ...overrides,
  }
}

const label = (p: string) => (p === '2026-M10' ? 'Oct 2026' : p === '2026-M09' ? 'Sep 2026' : p)

function run(events: ImportEvent[], from: ImportState = initialImportState): ImportState {
  return events.reduce(importReducer, from)
}

const toPreview: ImportEvent[] = [
  { type: 'file', fileName: 'sheet.xlsx' },
  { type: 'uploaded', importId: 'imp-1' },
  { type: 'previewed', preview: preview() },
]

describe('importReducer', () => {
  it('walks a file from upload through preview to applied', () => {
    const applied = run([
      ...toPreview,
      { type: 'apply' },
      { type: 'applied', applied: { importId: 'imp-1', period: '2026-M10', written: 1 } },
    ])
    expect(applied).toEqual({
      step: 'applied',
      fileName: 'sheet.xlsx',
      applied: { importId: 'imp-1', period: '2026-M10', written: 1 },
    })
  })

  it('previews the same import again when the preview went out of date, and says so', () => {
    const s = run([...toPreview, { type: 'apply' }, { type: 'stale' }])
    expect(s).toEqual({ step: 'previewing', fileName: 'sheet.xlsx', importId: 'imp-1', refreshed: true })
    const again = importReducer(s, { type: 'previewed', preview: preview({ planId: 'plan-2' }) })
    expect(again.step === 'preview' && again.refreshed && again.preview.planId).toBe('plan-2')
  })

  it('keeps the preview with the reason when an apply can be retried', () => {
    const s = run([...toPreview, { type: 'apply' }, { type: 'applyFailed', message: 'Offline.' }])
    expect(s.step === 'preview' && s.error).toBe('Offline.')
  })

  it('does not apply a preview with nothing to change', () => {
    const s = run([
      { type: 'file', fileName: 'same.xlsx' },
      { type: 'uploaded', importId: 'imp-1' },
      { type: 'previewed', preview: preview({ counts: { changes: 0, unchanged: 4, skipped: 0, otherMonths: 0, problems: 0 }, changes: [] }) },
      { type: 'apply' },
    ])
    expect(s.step).toBe('preview')
  })

  it('ignores events a step does not take, and reset always starts over', () => {
    const choosing = run([{ type: 'uploaded', importId: 'imp-9' }, { type: 'apply' }])
    expect(choosing).toEqual(initialImportState)
    expect(run([...toPreview, { type: 'reset' }])).toEqual(initialImportState)
  })

  it('lets a failed upload choose a file again', () => {
    const s = run([{ type: 'file', fileName: 'a.xlsx' }, { type: 'failed', message: 'Refused.' }, { type: 'file', fileName: 'b.xlsx' }])
    expect(s).toEqual({ step: 'uploading', fileName: 'b.xlsx' })
  })
})

describe('canApply', () => {
  const ready = run(toPreview)
  it('allows apply only with changes and no unsaved grid edits', () => {
    expect(canApply(ready, 0)).toBe(true)
    expect(canApply(ready, 2)).toBe(false)
    expect(canApply(initialImportState, 0)).toBe(false)
  })
})

describe('previewSections', () => {
  it('lists every section with something to say, in a fixed order', () => {
    const p = preview({
      counts: { changes: 1, unchanged: 3, skipped: 2, otherMonths: 1, problems: 1 },
      skipped: [
        {
          measureKey: 'closed',
          measureName: 'Closed items',
          subjectId: 'unit-z',
          subjectName: 'Unit Z',
          period: '2026-M10',
          to: { value: 7 },
          reason: 'outside_scope',
        },
        {
          measureKey: 'total',
          measureName: 'Total items',
          subjectId: 'unit-a',
          subjectName: 'Unit A',
          period: '2026-M10',
          to: { value: 50 },
          reason: 'derived',
        },
      ],
      otherMonths: [
        {
          measureKey: 'closed',
          measureName: 'Closed items',
          subjectId: 'unit-a',
          subjectName: 'Unit A',
          period: '2026-M09',
          to: { naReason: 'no deliveries' },
        },
      ],
      problems: [{ origin: 'Sheet1!D4', message: 'Not a number: "lots"' }],
    })
    const sections = previewSections(p, 'Oct 2026', label)
    expect(sections.map((s) => s.heading)).toEqual([
      'Changes to Oct 2026',
      'Problems',
      'Skipped',
      'Other months (not changed)',
      'Unchanged',
    ])
    const [changes, problems, skipped, other, unchanged] = sections
    expect(changes?.lines[0]).toMatchObject({ title: 'Closed items, Unit A', when: 'Oct 2026', detail: '40 to 45', origin: 'Sheet1!C4' })
    expect(problems?.lines[0]).toMatchObject({ title: 'Not a number: "lots"', origin: 'Sheet1!D4' })
    expect(skipped?.summary).toBe('2 values not written')
    expect(skipped?.lines.map((l) => l.detail)).toEqual([
      'Outside the org units and metrics you can enter data for. The file has 7.',
      'Calculated from other measures; only an admin can enter it. The file has 50.',
    ])
    expect(other?.lines[0]).toMatchObject({ when: 'Sep 2026', detail: 'empty to not applicable (no deliveries)' })
    expect(unchanged?.summary).toBe('3 values match what is saved')
  })

  it('says nothing changed and leaves out empty sections', () => {
    const p = preview({ counts: { changes: 0, unchanged: 4, skipped: 0, otherMonths: 0, problems: 0 }, changes: [] })
    const sections = previewSections(p, 'Oct 2026', label)
    expect(sections.map((s) => s.key)).toEqual(['changes', 'unchanged'])
    expect(sections[0]?.summary).toBe('Nothing changed')
    expect(sections[0]?.empty).toMatch(/^Nothing changed\./)
  })

  it('says when a list is shorter than its count', () => {
    const sections = previewSections(preview({ counts: { changes: 250, unchanged: 0, skipped: 0, otherMonths: 0, problems: 0 } }), 'Oct 2026', label)
    expect(sections[0]?.truncated).toBe('Showing the first 1 of 250.')
  })
})

describe('applyLabel', () => {
  it('names the count and the month', () => {
    expect(applyLabel(4, 'Jul 2026')).toBe('Apply 4 changes to Jul 2026')
    expect(applyLabel(1, 'Jul 2026')).toBe('Apply 1 change to Jul 2026')
  })
})

describe('applyFailureMessage', () => {
  const MAYBE = 'The import may not have been applied. Preview the file again to check.'

  it('says nothing was applied when the server refused the apply', () => {
    const forbidden = new ApiError({ status: 403, code: 'forbidden', message: 'You cannot enter data for Unit A.' })
    expect(applyFailureMessage(forbidden)).toBe('Nothing was applied. You cannot enter data for Unit A.')
  })

  it('does not claim nothing was applied when the write may have committed', () => {
    expect(applyFailureMessage(new ApiError({ status: 500, code: 'error', message: 'Internal Server Error' }))).toBe(MAYBE)
    expect(applyFailureMessage(new ApiError({ status: 502, code: 'invalid', message: 'Bad gateway' }))).toBe(MAYBE)
    expect(applyFailureMessage(new TypeError('Failed to fetch'))).toBe(MAYBE)
    expect(applyFailureMessage(new ApiError({ status: 409, code: 'conflict', message: 'Conflict' }))).toBe(MAYBE)
  })
})
