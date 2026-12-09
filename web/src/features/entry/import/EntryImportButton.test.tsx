import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { axe } from 'vitest-axe'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../../api/schema'
import { UPLOAD_ORIGIN } from '../../../test/methodologyFixtures'
import { periodLockedResponse } from '../../../test/lockFixtures'
import { API, server, state } from '../../../test/server'
import { renderApp } from '../../../test/utils'
import { viewHandlers } from '../../../test/viewFixtures'
import { MAX_UPLOAD_BYTES } from '../../import/recordsModel'
import { EntryGrid } from '../EntryGrid'

type EntryRow = components['schemas']['EntryRow']
type EntryImportPreview = components['schemas']['EntryImportPreview']

const PERIOD = '2026-M10'

function row(measureKey: string, subjectId: string, extra: Partial<EntryRow> = {}): EntryRow {
  const names: Record<string, string> = { closed: 'Closed items', total: 'Total items', defects: 'Defects' }
  return {
    measureKey,
    measureName: names[measureKey] ?? measureKey,
    metricKeys: measureKey === 'defects' ? ['defect_rate'] : ['on_time_pct'],
    subjectId,
    subjectName: subjectId === 'unit-a' ? 'Unit A' : 'Unit B',
    period: PERIOD,
    naReason: '',
    revision: 1,
    canEdit: true,
    owners: [],
    ...extra,
  }
}

const change = (subjectId: string, from: number | undefined, to: number, period = PERIOD) => ({
  measureKey: 'closed',
  measureName: 'Closed items',
  subjectId,
  subjectName: subjectId === 'unit-a' ? 'Unit A' : 'Unit B',
  period,
  origin: `Sheet1!C${subjectId === 'unit-a' ? 4 : 5}`,
  ...(from === undefined ? {} : { from: { value: from } }),
  to: { value: to },
})

function fullPreview(planId = 'plan-1'): EntryImportPreview {
  return {
    importId: 'imp-1',
    planId,
    period: PERIOD,
    format: 'metric_sheet',
    counts: { changes: 2, unchanged: 3, skipped: 2, otherMonths: 1, problems: 1 },
    changes: [change('unit-a', 40, 45), change('unit-b', undefined, 12)],
    skipped: [
      {
        measureKey: 'closed',
        measureName: 'Closed items',
        subjectId: 'unit-z',
        subjectName: 'Unit Z',
        period: PERIOD,
        origin: 'Sheet1!C9',
        to: { value: 7 },
        reason: 'outside_scope',
      },
      {
        measureKey: 'total',
        measureName: 'Total items',
        subjectId: 'unit-a',
        subjectName: 'Unit A',
        period: PERIOD,
        origin: 'Sheet1!E4',
        to: { value: 50 },
        reason: 'derived',
      },
    ],
    otherMonths: [change('unit-a', 30, 31, '2026-M09')],
    problems: [{ origin: 'Sheet1!D4', message: 'Not a number: "lots"' }],
  }
}

const nothingChanged = (): EntryImportPreview => ({
  ...fullPreview(),
  counts: { changes: 0, unchanged: 5, skipped: 0, otherMonths: 0, problems: 0 },
  changes: [],
  skipped: [],
  otherMonths: [],
  problems: [],
})

interface Harness {
  rows: EntryRow[]
  entryGets: number
  templates: URLSearchParams[]
  creates: unknown[]
  uploads: { url: string; contentType: string | null; authorization: string | null; bytes: number }[]
  previews: { id: string; period: string }[]
  applies: { id: string; planId: string }[]
  previewAnswers: EntryImportPreview[]
  failNextApply?: () => Response
  failNextPreview?: () => Response
  failTemplate?: () => Response
}

function setup({ rows }: { rows?: EntryRow[] } = {}) {
  const h: Harness = {
    rows: rows ?? [row('closed', 'unit-a', { value: 40 }), row('closed', 'unit-b'), row('defects', 'unit-a', { value: 2 })],
    entryGets: 0,
    templates: [],
    creates: [],
    uploads: [],
    previews: [],
    applies: [],
    previewAnswers: [fullPreview()],
  }
  server.use(
    ...viewHandlers(),
    http.get(`${API}/v1/scorecards/sc-main/entry`, () => {
      h.entryGets += 1
      return HttpResponse.json({ period: PERIOD, rows: h.rows, lock: null })
    }),
    http.post(`${API}/v1/scorecards/sc-main/preview`, () => HttpResponse.json({ cells: [] })),
    http.get(`${API}/v1/scorecards/sc-main/entry/template`, ({ request }) => {
      h.templates.push(new URL(request.url).searchParams)
      if (h.failTemplate) return h.failTemplate()
      return new HttpResponse(new Uint8Array([80, 75, 3, 4]), {
        headers: {
          'Content-Type': 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
          'Content-Disposition': 'attachment; filename="main-defect_rate-FY2026.xlsx"',
        },
      })
    }),
    http.post(`${API}/v1/scorecards/sc-main/entry/imports`, async ({ request }) => {
      h.creates.push(await request.json())
      return HttpResponse.json({ importId: 'imp-1', uploadUrl: `${UPLOAD_ORIGIN}/put/imp-1?sig=abc` }, { status: 201 })
    }),
    http.put(`${UPLOAD_ORIGIN}/put/:id`, async ({ request }) => {
      h.uploads.push({
        url: request.url,
        contentType: request.headers.get('content-type'),
        authorization: request.headers.get('authorization'),
        bytes: (await request.arrayBuffer()).byteLength,
      })
      return new HttpResponse(null, { status: 200 })
    }),
    http.post(`${API}/v1/scorecards/sc-main/entry/imports/:id/preview`, async ({ params, request }) => {
      const body = (await request.json()) as { period: string }
      h.previews.push({ id: String(params.id), period: body.period })
      if (h.failNextPreview) {
        const fail = h.failNextPreview
        h.failNextPreview = undefined
        return fail()
      }
      const answer = h.previewAnswers.length > 1 ? h.previewAnswers.shift() : h.previewAnswers[0]
      return HttpResponse.json(answer)
    }),
    http.post(`${API}/v1/scorecards/sc-main/entry/imports/:id/apply`, async ({ params, request }) => {
      const body = (await request.json()) as { planId: string }
      h.applies.push({ id: String(params.id), planId: body.planId })
      if (h.failNextApply) {
        const fail = h.failNextApply
        h.failNextApply = undefined
        return fail()
      }
      const a = h.rows.find((r) => r.measureKey === 'closed' && r.subjectId === 'unit-a') as EntryRow
      a.value = 45
      a.revision += 1
      return HttpResponse.json({ importId: String(params.id), period: PERIOD, written: 2 })
    }),
  )
  const view = renderApp(
    <EntryGrid scorecardId="sc-main" scorecardName="Main scorecard" period={PERIOD} periodLabel="Oct 2026" />,
    { route: '/entry' },
  )
  return { h, user: userEvent.setup(), ...view }
}

const failure = (status: number, code: string, message: string) => () =>
  HttpResponse.json({ error: { code, message } }, { status })
const conflict = (code: string, message: string) => failure(409, code, message)

async function openDialog(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Import from Excel' }))
  return screen.getByRole('dialog', { name: 'Import from Excel' })
}

const workbook = (name = 'filled.xlsx') => new File([new Uint8Array(2048)], name)

async function uploadFile(user: ReturnType<typeof userEvent.setup>, dialog: HTMLElement, file = workbook()) {
  await user.upload(within(dialog).getByLabelText('Excel file (.xlsx)'), file)
  await within(dialog).findByRole('heading', { name: `Preview of ${file.name}` })
}

const section = (dialog: HTMLElement, name: string) => within(dialog).getByRole('region', { name })

afterEach(() => {
  vi.restoreAllMocks()
})

describe('EntryImportButton', () => {
  it('is offered to a contributor who can edit rows', async () => {
    setup()
    expect(await screen.findByRole('button', { name: 'Import from Excel' })).toBeTruthy()
  })

  it('is not offered to a viewer, who has no editable rows', async () => {
    setup({ rows: [row('closed', 'unit-a', { value: 40, canEdit: false }), row('defects', 'unit-a', { canEdit: false })] })
    await screen.findByRole('table')
    expect(screen.queryByRole('button', { name: 'Import from Excel' })).toBeNull()
  })

  it('downloads the sheet for the chosen metric and the fiscal year of the month', async () => {
    const blobs: Blob[] = []
    const names: string[] = []
    vi.spyOn(URL, 'createObjectURL').mockImplementation((b) => {
      blobs.push(b as Blob)
      return 'blob:sheet'
    })
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      names.push(this.download)
    })
    const { h, user } = setup()
    const dialog = await openDialog(user)
    const metric = within(dialog).getByRole('combobox', { name: 'Metric' })
    expect(within(metric).getAllByRole('option').map((o) => o.textContent)).toEqual(['On-time delivery', 'Defect rate'])
    await user.selectOptions(metric, 'Defect rate')
    await user.click(within(dialog).getByRole('button', { name: 'Download template' }))
    await waitFor(() => expect(names).toEqual(['main-defect_rate-FY2026.xlsx']))
    expect(h.templates.map((q) => [q.get('metric'), q.get('fiscalYear')])).toEqual([['defect_rate', '2026']])
    expect(blobs).toHaveLength(1)
  })

  it('uploads the file and previews it for the selected month', async () => {
    const { h, user } = setup()
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    expect(h.creates).toEqual([{ filename: 'filled.xlsx' }])
    expect(h.uploads).toEqual([
      {
        url: `${UPLOAD_ORIGIN}/put/imp-1?sig=abc`,
        contentType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
        authorization: null,
        bytes: 2048,
      },
    ])
    expect(h.previews).toEqual([{ id: 'imp-1', period: PERIOD }])
    expect(within(dialog).getByRole('status').textContent).toBe('Preview ready: 2 changes, 1 problem, 2 skipped.')
  })

  it('refuses a file that is not an Excel workbook without uploading it', async () => {
    const { h, user } = setup()
    const dialog = await openDialog(user)
    const input = within(dialog).getByLabelText('Excel file (.xlsx)')
    await userEvent.setup({ applyAccept: false }).upload(input, new File(['a,b'], 'values.csv'))
    expect(within(dialog).getByText(/Choose an Excel workbook/)).toBeTruthy()
    expect(input.getAttribute('aria-invalid')).toBe('true')
    expect(h.creates).toEqual([])
  })

  it('shows every preview section with its status and count', async () => {
    const { user } = setup()
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)

    const changes = section(dialog, 'Changes to Oct 2026')
    expect(within(changes).getByText('2 changes')).toBeTruthy()
    expect(within(changes).getByText('40 to 45')).toBeTruthy()
    expect(within(changes).getByText('empty to 12')).toBeTruthy()
    expect(within(changes).getByText('Cell Sheet1!C4')).toBeTruthy()

    const problems = section(dialog, 'Problems')
    expect(within(problems).getByText('1 cell could not be read')).toBeTruthy()
    expect(within(problems).getByText('Not a number: "lots"')).toBeTruthy()
    expect(within(problems).getByText('Cell Sheet1!D4')).toBeTruthy()

    const skipped = section(dialog, 'Skipped')
    expect(within(skipped).getByText('2 values not written')).toBeTruthy()
    expect(within(skipped).getByText('Outside the org units and metrics you can enter data for. The file has 7.')).toBeTruthy()
    expect(within(skipped).getByText('Calculated from other measures; only an admin can enter it. The file has 50.')).toBeTruthy()

    const other = section(dialog, 'Other months (not changed)')
    expect(within(other).getByText('1 difference listed, never written')).toBeTruthy()
    expect(within(other).getByText(', Sep 2026')).toBeTruthy()
    expect(within(other).getByText('30 to 31')).toBeTruthy()

    expect(within(section(dialog, 'Unchanged')).getByText('3 values match what is saved')).toBeTruthy()

    for (const s of within(dialog).getAllByRole('region')) {
      expect(s.querySelector('svg[aria-hidden="true"]')).not.toBeNull()
    }
    expect(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' })).toBeTruthy()
    expect((await axe(document.body)).violations).toEqual([])
  })

  it('says nothing changed and offers no apply when the file matches what is saved', async () => {
    const { h, user } = setup()
    h.previewAnswers = [nothingChanged()]
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    const changes = section(dialog, 'Changes to Oct 2026')
    expect(within(changes).getAllByText(/^Nothing changed/)).toHaveLength(2)
    expect(within(dialog).queryByRole('button', { name: /^Apply/ })).toBeNull()
    expect((await axe(document.body)).violations).toEqual([])
  })

  it('blocks apply while the grid has unsaved edits, and says why', async () => {
    const { user } = setup()
    await screen.findByRole('table')
    const input = screen.getByRole('textbox', { name: 'Value, Closed items, Unit B' })
    await user.type(input, '9')
    await user.tab()
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    const apply = within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }) as HTMLButtonElement
    expect(apply.disabled).toBe(true)
    const why = document.getElementById(apply.getAttribute('aria-describedby') ?? '')
    expect(why?.textContent).toBe('Save or discard your 1 unsaved change on this page before applying.')
    expect(why?.querySelector('svg')).not.toBeNull()
    expect((await axe(document.body)).violations).toEqual([])
  })

  it('applies the previewed plan, shows how many values were written and refreshes the grid', async () => {
    const { h, user } = setup()
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    const gets = h.entryGets
    await user.click(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }))
    const result = await within(dialog).findByRole('heading', { name: 'Applied: 2 values written to Oct 2026' })
    expect(document.activeElement).toBe(result)
    expect(h.applies).toEqual([{ id: 'imp-1', planId: 'plan-1' }])
    expect(within(dialog).getByRole('status').textContent).toBe('Applied: 2 values written to Oct 2026.')
    expect((await axe(document.body)).violations).toEqual([])
    expect(h.entryGets).toBeGreaterThan(gets)

    await user.click(within(dialog).getByRole('button', { name: 'Back to the grid' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect((screen.getByRole('textbox', { name: 'Value, Closed items, Unit A' }) as HTMLInputElement).value).toBe('45')
  })

  it('previews again when the preview went out of date, and applies the new plan', async () => {
    const { h, user } = setup()
    h.previewAnswers = [fullPreview('plan-1'), fullPreview('plan-2')]
    h.failNextApply = conflict('preview_out_of_date', 'The saved values changed.')
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }))
    expect(await within(dialog).findByText(/so the file was previewed again/)).toBeTruthy()
    expect(h.previews).toHaveLength(2)
    await user.click(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }))
    await within(dialog).findByRole('heading', { name: /^Applied/ })
    expect(h.applies.map((a) => a.planId)).toEqual(['plan-1', 'plan-2'])
  })

  it('says clearly when the import was already applied', async () => {
    const { h, user } = setup()
    h.failNextApply = conflict('already_applied', 'Already applied.')
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toMatch(/This file was already applied/)
    expect(document.activeElement).toBe(alert)
    expect(within(dialog).getByLabelText('Excel file (.xlsx)')).toBeTruthy()
  })

  it('names the file and the reason when the server cannot read it, and offers the file input again', async () => {
    const { h, user } = setup()
    h.failNextPreview = failure(
      400,
      'invalid',
      'This file is not an import sheet for this scorecard. Download the Excel sheet from Enter data and fill it in.',
    )
    const dialog = await openDialog(user)
    await user.upload(within(dialog).getByLabelText('Excel file (.xlsx)'), workbook('notes.xlsx'))
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toBe(
      'Error: notes.xlsx could not be imported. This file is not an import sheet for this scorecard. Download the Excel sheet from Enter data and fill it in.',
    )
    await waitFor(() => expect(document.activeElement).toBe(alert))
    expect(within(dialog).getByLabelText('Excel file (.xlsx)')).toBeTruthy()
    expect(within(dialog).queryByRole('heading', { name: /^Preview of/ })).toBeNull()
    expect((await axe(document.body)).violations).toEqual([])
  })

  it('keeps the preview when apply fails without an answer, says it may have been applied, and can apply again', async () => {
    const { h, user } = setup()
    h.failNextApply = () => new HttpResponse(null, { status: 500 })
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toBe('Error: The import may not have been applied. Preview the file again to check.')
    expect(within(dialog).getByRole('heading', { name: 'Preview of filled.xlsx' })).toBeTruthy()
    expect(within(section(dialog, 'Changes to Oct 2026')).getByText('40 to 45')).toBeTruthy()
    expect((await axe(document.body)).violations).toEqual([])

    await user.click(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }))
    await within(dialog).findByRole('heading', { name: 'Applied: 2 values written to Oct 2026' })
    expect(h.applies.map((a) => a.planId)).toEqual(['plan-1', 'plan-1'])
  })

  it('says why the sheet could not be downloaded and saves no file', async () => {
    const createObjectURL = vi.spyOn(URL, 'createObjectURL')
    const { h, user } = setup()
    h.failTemplate = failure(403, 'forbidden', 'You cannot enter data for this metric.')
    const dialog = await openDialog(user)
    await user.click(within(dialog).getByRole('button', { name: 'Download template' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toBe('Error: The sheet could not be downloaded. You cannot enter data for this metric.')
    expect(within(dialog).getByRole('button', { name: 'Download template' })).toBeTruthy()
    expect(createObjectURL).not.toHaveBeenCalled()
    expect((await axe(document.body)).violations).toEqual([])
  })

  it('refuses a file over the size limit without uploading it', async () => {
    const { h, user } = setup()
    const dialog = await openDialog(user)
    const big = workbook('huge.xlsx')
    Object.defineProperty(big, 'size', { value: MAX_UPLOAD_BYTES + 1 })
    const input = within(dialog).getByLabelText('Excel file (.xlsx)')
    await user.upload(input, big)
    expect(within(dialog).getByText('The file is larger than 20 MB.')).toBeTruthy()
    expect(input.getAttribute('aria-invalid')).toBe('true')
    expect(h.creates).toEqual([])
    expect(h.uploads).toEqual([])
    expect((await axe(document.body)).violations).toEqual([])
  })

  it('has no accessibility violations when choosing a file', async () => {
    const { user } = setup()
    await openDialog(user)
    expect((await axe(document.body)).violations).toEqual([])
  })

  it('lists the cells of a locked month as skipped, saying why', async () => {
    state.role = 'contributor'
    const { h, user } = setup()
    h.previewAnswers = [
      {
        ...nothingChanged(),
        counts: { changes: 0, unchanged: 0, skipped: 1, otherMonths: 0, problems: 0 },
        skipped: [{ ...fullPreview().skipped[0]!, subjectId: 'unit-a', subjectName: 'Unit A', reason: 'locked' }],
      },
    ]
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    expect(section(dialog, 'Skipped').textContent).toContain(
      'The month is locked; only an admin can change it. The file has 7.',
    )
    expect(within(dialog).queryByRole('button', { name: /^Apply/ })).toBeNull()
  })

  it('says the month is locked when the apply is refused, and does not preview again', async () => {
    state.role = 'contributor'
    const { h, user } = setup()
    h.failNextApply = () => {
      for (const r of h.rows) r.canEdit = false
      return periodLockedResponse([PERIOD])
    }
    const dialog = await openDialog(user)
    await uploadFile(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Apply 2 changes to Oct 2026' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toContain('filled.xlsx could not be imported. Oct 2026 is locked. Only an admin can change its values.')
    expect(h.previews).toHaveLength(1)
    await waitFor(() =>
      expect(screen.getByRole('textbox', { name: 'Value, Closed items, Unit B', hidden: true }).getAttribute('aria-readonly')).toBe('true'),
    )
    expect(screen.getByRole('dialog', { name: 'Import from Excel' })).toBe(dialog)
  })
})
