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
}

let h: Harness

beforeEach(() => {
  const fake = newAdminFake()
  fake.members.push(member('dev|contrib', 'Casey Contributor', 'casey@example.test', 'contributor'))
  h = { config: storedConfig(), puts: [], assigns: [], changed: 3 }
  server.use(
    ...adminHandlers(fake),
    http.get(`${API}/v1/scorecards/sc-main/close-config`, () => HttpResponse.json(h.config)),
    http.put(`${API}/v1/scorecards/sc-main/close-config`, async ({ request }) => {
      const body = (await request.json()) as { expectedRevision: number }
      h.puts.push(body)
      if (body.expectedRevision !== h.config.revision) {
        return HttpResponse.json({ error: { code: 'conflict', message: 'revision mismatch' } }, { status: 409 })
      }
      if (h.raceWith) {
        h.config = h.raceWith
        h.raceWith = undefined
        return HttpResponse.json({ error: { code: 'conflict', message: 'revision mismatch' } }, { status: 409 })
      }
      h.config = { ...h.config, revision: h.config.revision + 1 }
      return HttpResponse.json(h.config)
    }),
    http.post(`${API}/v1/scorecards/sc-main/close-config/owners:assign`, async ({ request }) => {
      h.assigns.push(await request.json())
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
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Saved the due dates.'))
    expect(h.puts).toEqual([
      { dueRule: rule(5), metricDueRules: [{ metricKey: 'on_time_pct', dueRule: rule(3) }], expectedRevision: 4 },
    ])
  })

  it('sends no default and keeps overrides of metrics no longer in force', async () => {
    h.config.dueRule = undefined
    h.config.metrics.push({ metricKey: 'retired_metric', dueRule: rule(2), subjectOwners: [] })
    const { user } = await setup()
    await user.click(screen.getByRole('button', { name: 'Save due dates' }))
    await waitFor(() => expect(h.puts).toHaveLength(1))
    expect(h.puts[0]).toEqual({
      metricDueRules: [
        { metricKey: 'defect_rate', dueRule: rule(10) },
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

})
