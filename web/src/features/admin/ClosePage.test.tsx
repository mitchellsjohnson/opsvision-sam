import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { axe } from 'vitest-axe'
import type { components } from '../../api/schema'
import { adminHandlers, member, newAdminFake } from '../../test/adminFixtures'
import { API, server } from '../../test/server'
import { renderApp } from '../../test/utils'
import { ClosePage } from './ClosePage'

type CloseConfig = components['schemas']['CloseConfig']

// All data is synthetic.

const rule = (days: number) => ({ kind: 'business_days_after_month_end' as const, days })

function storedConfig(): CloseConfig {
  return {
    dueRule: rule(8),
    revision: 4,
    metrics: [
      {
        metricKey: 'defect_rate',
        dueRule: rule(10),
        owner: { userId: 'dev|gone', name: '', state: 'former' },
        subjectOwners: [],
      },
      {
        metricKey: 'on_time_pct',
        owner: { userId: 'dev|admin', name: 'Test Admin', state: 'active' },
        subjectOwners: [
          { subjectId: 'prod-1', owner: { userId: 'dev|viewer', name: 'Test Viewer', state: 'active' } },
          { subjectId: 'seg-b', owner: { userId: 'dev|gone', name: '', state: 'former' } },
        ],
      },
    ],
  }
}

interface Harness {
  config: CloseConfig
  puts: unknown[]
  assigns: unknown[]
  raceWith?: CloseConfig
  changed: number
  afterAssign?: (config: CloseConfig) => CloseConfig
  assignFails?: () => Response
  putGate?: Promise<void>
  gets: number
}

let h: Harness

beforeEach(() => {
  const fake = newAdminFake()
  fake.members.push(member('dev|contrib', 'Casey Contributor', 'casey@example.test', 'contributor'))
  h = { config: storedConfig(), puts: [], assigns: [], changed: 3, gets: 0 }
  server.use(
    ...adminHandlers(fake),
    http.get(`${API}/v1/scorecards/sc-main/close-config`, () => {
      h.gets++
      return HttpResponse.json(h.config)
    }),
    http.put(`${API}/v1/scorecards/sc-main/close-config`, async ({ request }) => {
      const body = (await request.json()) as {
        expectedRevision: number
        dueRule?: CloseConfig['dueRule']
        metricDueRules: { metricKey: string; dueRule: NonNullable<CloseConfig['dueRule']> }[]
      }
      h.puts.push(body)
      await h.putGate
      if (body.expectedRevision !== h.config.revision) {
        return HttpResponse.json({ error: { code: 'conflict', message: 'revision mismatch' } }, { status: 409 })
      }
      if (h.raceWith) {
        h.config = h.raceWith
        h.raceWith = undefined
        return HttpResponse.json({ error: { code: 'conflict', message: 'revision mismatch' } }, { status: 409 })
      }
      const rules = new Map(body.metricDueRules.map((r) => [r.metricKey, r.dueRule]))
      const kept = h.config.metrics.map((m) => ({ ...m, dueRule: rules.get(m.metricKey) }))
      const added = [...rules].filter(([k]) => !kept.some((m) => m.metricKey === k))
      h.config = {
        dueRule: body.dueRule,
        metrics: [...kept, ...added.map(([metricKey, dueRule]) => ({ metricKey, dueRule, subjectOwners: [] }))],
        revision: h.config.revision + 1,
      }
      return HttpResponse.json(h.config)
    }),
    http.post(`${API}/v1/scorecards/sc-main/close-config/owners:assign`, async ({ request }) => {
      h.assigns.push(await request.json())
      if (h.assignFails) return h.assignFails()
      if (h.afterAssign) h.config = h.afterAssign(h.config)
      return HttpResponse.json({ config: h.config, changed: h.changed })
    }),
  )
})

async function setup() {
  const user = userEvent.setup()
  const view = renderApp(<ClosePage />, { route: '/admin/close' })
  await screen.findByRole('table', { name: 'Owner per metric' })
  return { user, ...view }
}

async function openAssign(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: 'Assign owners' }))
  const dialog = await screen.findByRole('dialog', { name: 'Assign owners' })
  await within(dialog).findByRole('option', { name: 'Casey Contributor' })
  await within(dialog).findByRole('option', { name: 'Product One (Product)' })
  return dialog
}

async function assignQualityTo(user: ReturnType<typeof userEvent.setup>, owner: string) {
  const dialog = await openAssign(user)
  await user.selectOptions(within(dialog).getByLabelText('Owner'), owner)
  await user.click(within(dialog).getByRole('checkbox', { name: 'Quality' }))
  await user.click(within(dialog).getByRole('button', { name: /^(Assign|Unassign) owners$/ }))
  return dialog
}

describe('ClosePage', () => {
  it('shows the stored due rules and owners of the metrics in force, by category', async () => {
    const { container } = await setup()
    expect(screen.getByRole('heading', { level: 1, name: 'Close & owners' })).toBeTruthy()
    expect((screen.getByLabelText(/^Default due date/) as HTMLSelectElement).value).toBe('8')
    expect((screen.getByLabelText('Due date for Defect rate') as HTMLSelectElement).value).toBe('10')
    expect((screen.getByLabelText('Due date for On-time delivery') as HTMLSelectElement).value).toBe('0')

    const owners = screen.getByRole('table', { name: 'Owner per metric' })
    expect(within(owners).getByRole('columnheader', { name: 'Delivery' })).toBeTruthy()
    const onTime = within(owners).getByRole('row', { name: /On-time delivery/ })
    expect(within(onTime).getByText('Test Admin')).toBeTruthy()
    expect(onTime.textContent).toContain('2')
    expect(onTime.textContent).toContain('(1 former member)')
    const defects = within(owners).getByRole('row', { name: /Defect rate/ })
    expect(within(defects).getByText('Former member')).toBeTruthy()
    expect((await axe(container)).violations).toEqual([])
  })

  it('shows Unassigned and no due date when nothing was ever saved', async () => {
    h.config = { revision: 0, metrics: [] }
    await setup()
    expect((screen.getByLabelText(/^Default due date/) as HTMLSelectElement).value).toBe('0')
    const owners = screen.getByRole('table', { name: 'Owner per metric' })
    expect(within(owners).getAllByText('Unassigned')).toHaveLength(2)
  })

  it('saves the default and per-metric due rules with the loaded revision', async () => {
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText(/^Default due date/), '5')
    await user.selectOptions(screen.getByLabelText('Due date for On-time delivery'), '3')
    await user.selectOptions(screen.getByLabelText('Due date for Defect rate'), '0')
    const gets = h.gets
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Saved the due dates.'))
    expect(h.puts).toEqual([
      { dueRule: rule(5), metricDueRules: [{ metricKey: 'on_time_pct', dueRule: rule(3) }], expectedRevision: 4 },
    ])
    expect(h.gets).toBe(gets)
  })

  it('saves twice in a row against the revision each save returned', async () => {
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText('Due date for On-time delivery'), '3')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Saved the due dates.'))
    await user.selectOptions(screen.getByLabelText('Due date for On-time delivery'), '4')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(h.puts).toHaveLength(2))
    expect(h.puts.map((p) => (p as { expectedRevision: number }).expectedRevision)).toEqual([4, 5])
    await waitFor(() => expect(h.config.revision).toBe(6))
    expect(screen.getByRole('status').textContent).not.toMatch(/Someone else/)
  })

  it('sends nothing and says so when the due dates are unchanged', async () => {
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText('Due date for Defect rate'), '3')
    await user.selectOptions(screen.getByLabelText('Due date for Defect rate'), '10')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() =>
      expect(screen.getByRole('status').textContent).toBe('Nothing changed. The due dates are already saved.'),
    )
    expect(h.puts).toEqual([])
    expect(h.config.revision).toBe(4)
  })

  it('locks the due date selects and Save while a save is in flight', async () => {
    let release = () => {}
    h.putGate = new Promise((resolve) => (release = resolve))
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText('Due date for On-time delivery'), '3')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    const saving = await screen.findByRole('button', { name: 'Saving…' })
    const defects = screen.getByLabelText('Due date for Defect rate') as HTMLSelectElement
    const selects = [
      screen.getByLabelText(/^Default due date/),
      screen.getByLabelText('Due date for On-time delivery'),
      defects,
    ] as HTMLSelectElement[]
    expect((saving as HTMLButtonElement).disabled).toBe(true)
    expect(selects.map((s) => s.disabled)).toEqual([true, true, true])
    await user.selectOptions(defects, '5')
    expect(defects.value).toBe('10')

    release()
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Saved the due dates.'))
    expect(selects.map((s) => s.disabled)).toEqual([false, false, false])
    await user.selectOptions(defects, '5')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(h.puts).toHaveLength(2))
    expect(h.puts.map((p) => (p as { expectedRevision: number }).expectedRevision)).toEqual([4, 5])
    await waitFor(() => expect(h.config.revision).toBe(6))
    expect(screen.getByRole('status').textContent).not.toMatch(/Someone else/)
  })

  it('sends no default and keeps overrides of metrics no longer in force', async () => {
    h.config.dueRule = undefined
    h.config.metrics.push({ metricKey: 'retired_metric', dueRule: rule(2), subjectOwners: [] })
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText('Due date for Defect rate'), '3')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(h.puts).toHaveLength(1))
    expect(h.puts[0]).toEqual({
      metricDueRules: [
        { metricKey: 'defect_rate', dueRule: rule(3) },
        { metricKey: 'retired_metric', dueRule: rule(2) },
      ],
      expectedRevision: 4,
    })
  })

  it('on a conflict, explains it and shows the latest settings to save again', async () => {
    h.raceWith = { ...storedConfig(), dueRule: rule(12), revision: 5 }
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText(/^Default due date/), '5')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toMatch(/Someone else changed the due dates/))
    await waitFor(() => expect((screen.getByLabelText(/^Default due date/) as HTMLSelectElement).value).toBe('12'))
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Due dates' }))

    await user.selectOptions(screen.getByLabelText(/^Default due date/), '6')
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(h.puts).toHaveLength(2))
    expect((h.puts[1] as { expectedRevision: number }).expectedRevision).toBe(5)
  })

  it('assigns a default owner to every metric of a category', async () => {
    const { user } = await setup()
    const trigger = screen.getByRole('button', { name: 'Assign owners' })
    const dialog = await openAssign(user)
    expect(within(dialog).queryByRole('option', { name: /new@example/ })).toBeNull()
    await user.selectOptions(within(dialog).getByLabelText('Owner'), 'dev|contrib')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Quality' }))
    expect(within(dialog).queryByLabelText('Include tracked items')).toBeNull()
    await user.click(within(dialog).getByRole('button', { name: 'Assign owners' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(h.assigns).toEqual([{ ownerUserId: 'dev|contrib', categoryIds: ['quality'], includeItems: true }])
    expect(screen.getByRole('status').textContent).toBe('Updated 3 assignments.')
    expect(document.activeElement).toBe(trigger)
  })

  it('assigns an owner over an org subtree for chosen metrics, without tracked items', async () => {
    const { user } = await setup()
    const dialog = await openAssign(user)
    await user.selectOptions(within(dialog).getByLabelText('Owner'), 'dev|viewer')
    await user.click(within(dialog).getByRole('checkbox', { name: 'On-time delivery' }))
    await user.click(within(dialog).getByRole('checkbox', { name: 'Defect rate' }))
    await user.selectOptions(within(dialog).getByLabelText(/^Org unit/), 'seg-a')
    await user.click(within(dialog).getByLabelText('Include tracked items'))
    await user.click(within(dialog).getByRole('button', { name: 'Assign owners' }))

    await waitFor(() => expect(h.assigns).toHaveLength(1))
    expect(h.assigns[0]).toEqual({
      ownerUserId: 'dev|viewer',
      metricKeys: ['on_time_pct', 'defect_rate'],
      orgUnitId: 'seg-a',
      includeItems: false,
    })
  })

  it('unassigns with a null owner', async () => {
    const { user } = await setup()
    const dialog = await openAssign(user)
    await user.selectOptions(within(dialog).getByLabelText('Owner'), 'Unassign')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Delivery' }))
    await user.selectOptions(within(dialog).getByLabelText(/^Org unit/), 'prod-1')
    await user.click(within(dialog).getByRole('button', { name: 'Unassign owners' }))

    await waitFor(() => expect(h.assigns).toHaveLength(1))
    expect(h.assigns[0]).toEqual({ ownerUserId: null, categoryIds: ['delivery'], orgUnitId: 'prod-1', includeItems: true })
  })

  it('asks for an owner and a selection before sending anything', async () => {
    const { user } = await setup()
    const dialog = await openAssign(user)
    await user.click(within(dialog).getByRole('button', { name: 'Assign owners' }))
    expect(within(dialog).getByText('Choose an owner, or Unassign.')).toBeTruthy()
    expect(within(dialog).getByText('Choose at least one category or metric.')).toBeTruthy()
    expect(document.activeElement).toBe(within(dialog).getByLabelText('Owner'))
    expect(h.assigns).toEqual([])
  })

  it('has no accessibility violations with the dialog open, and returns focus on close', async () => {
    const { user } = await setup()
    const trigger = screen.getByRole('button', { name: 'Assign owners' })
    const dialog = await openAssign(user)
    expect((await axe(document.body)).violations).toEqual([])
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.activeElement).toBe(trigger)
  })
  it('puts Owners before Due dates, so Assign owners comes before the due date selects', async () => {
    await setup()
    expect(screen.getAllByRole('heading', { level: 2 }).map((x) => x.textContent)).toEqual(['Owners', 'Due dates'])
    const assign = screen.getByRole('button', { name: 'Assign owners' })
    const firstDue = screen.getByLabelText('Due date for Defect rate')
    expect(assign.compareDocumentPosition(firstDue) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('says the owner already owns them when an assignment changes nothing', async () => {
    h.changed = 0
    const { user } = await setup()
    await assignQualityTo(user, 'dev|contrib')
    await waitFor(() =>
      expect(screen.getByRole('status').textContent).toBe('Nothing changed. Casey Contributor already owns those assignments.'),
    )
  })

  it('says they already had no owner when an unassign changes nothing', async () => {
    h.changed = 0
    const { user } = await setup()
    await assignQualityTo(user, 'Unassign')
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Nothing changed. Those assignments already had no owner.'))
  })

  it('names the metric default as all org units, not subjects', async () => {
    const { user } = await setup()
    const dialog = await openAssign(user)
    expect(within(dialog).getByRole('option', { name: 'All org units (metric default)' })).toBeTruthy()
    expect(within(dialog).queryByText(/subject/i)).toBeNull()
  })

  it('keeps unsaved due date edits when an owner assignment changes the revision', async () => {
    h.afterAssign = (c) => ({ ...c, revision: c.revision + 1 })
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText('Due date for On-time delivery'), '3')
    await assignQualityTo(user, 'dev|contrib')
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Updated 3 assignments.'))
    await waitFor(() => expect(h.config.revision).toBe(5))
    expect((screen.getByLabelText('Due date for On-time delivery') as HTMLSelectElement).value).toBe('3')

    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Saved the due dates.'))
    expect(h.puts).toEqual([
      {
        dueRule: rule(8),
        metricDueRules: [
          { metricKey: 'on_time_pct', dueRule: rule(3) },
          { metricKey: 'defect_rate', dueRule: rule(10) },
        ],
        expectedRevision: 5,
      },
    ])
  })

  it('keeps unsaved edits but still reports a conflict when someone else changed the due dates meanwhile', async () => {
    h.afterAssign = (c) => ({ ...c, dueRule: rule(12), revision: c.revision + 1 })
    const { user } = await setup()
    await user.selectOptions(screen.getByLabelText('Due date for On-time delivery'), '3')
    await assignQualityTo(user, 'dev|contrib')
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Updated 3 assignments.'))
    expect((screen.getByLabelText('Due date for On-time delivery') as HTMLSelectElement).value).toBe('3')
    expect((screen.getByLabelText(/^Default due date/) as HTMLSelectElement).value).toBe('8')

    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toMatch(/Someone else changed the due dates/))
    expect((h.puts[0] as { expectedRevision: number }).expectedRevision).toBe(4)
    await waitFor(() => expect((screen.getByLabelText(/^Default due date/) as HTMLSelectElement).value).toBe('12'))
  })

  it('shows the latest due dates after an assignment when nothing was edited', async () => {
    h.afterAssign = (c) => ({ ...c, dueRule: rule(12), revision: c.revision + 1 })
    const { user } = await setup()
    await assignQualityTo(user, 'dev|contrib')
    await waitFor(() => expect((screen.getByLabelText(/^Default due date/) as HTMLSelectElement).value).toBe('12'))
  })

  it('shows a refused owner under the Owner field and keeps the dialog open', async () => {
    h.assignFails = () =>
      HttpResponse.json(
        {
          error: {
            code: 'invalid',
            message: 'request validation failed',
            details: [{ path: 'ownerUserId', message: 'not a member of this tenant' }],
          },
        },
        { status: 400 },
      )
    const { user } = await setup()
    const dialog = await assignQualityTo(user, 'dev|contrib')
    expect(await within(dialog).findByText('not a member of this tenant')).toBeTruthy()
    const owner = within(dialog).getByLabelText('Owner')
    expect(owner.getAttribute('aria-invalid')).toBe('true')
    await waitFor(() => expect(document.activeElement).toBe(owner))
    expect(screen.getByRole('dialog', { name: 'Assign owners' })).toBe(dialog)
  })

  it('shows a refused metric under the Metrics list', async () => {
    h.assignFails = () =>
      HttpResponse.json(
        {
          error: {
            code: 'invalid',
            message: 'request validation failed',
            details: [{ path: 'metricKeys[0]', message: 'not a metric of the version in force' }],
          },
        },
        { status: 400 },
      )
    const { user } = await setup()
    const dialog = await openAssign(user)
    await user.selectOptions(within(dialog).getByLabelText('Owner'), 'dev|contrib')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Defect rate' }))
    await user.click(within(dialog).getByRole('button', { name: 'Assign owners' }))
    const message = await within(dialog).findByText('not a metric of the version in force')
    expect(message.closest('fieldset')?.querySelector('legend')?.textContent).toBe('Metrics')
    expect(within(dialog).queryByRole('alert')).toBeNull()
  })

  it('shows a conflict in the dialog, moves focus to it, and keeps the dialog open', async () => {
    h.assignFails = () =>
      HttpResponse.json(
        { error: { code: 'conflict', message: 'The owners changed while saving. Try again.' } },
        { status: 409 },
      )
    const { user } = await setup()
    const dialog = await assignQualityTo(user, 'dev|contrib')
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toContain('The owners changed while saving. Try again.')
    await waitFor(() => expect(document.activeElement).toBe(alert))
    expect(screen.getByRole('dialog', { name: 'Assign owners' })).toBe(dialog)
  })
})
