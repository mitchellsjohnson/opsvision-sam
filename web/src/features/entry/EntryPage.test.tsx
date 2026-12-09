import { focusManager } from '@tanstack/react-query'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { useLocation } from 'react-router'
import type { components } from '../../api/schema'
import { afterEach, describe, expect, it } from 'vitest'
import { axe } from 'vitest-axe'
import { deferred, lockHandlers, periodLock, recordDialogTitles, trackInFlight } from '../../test/lockFixtures'
import { API, server, state } from '../../test/server'
import { renderApp } from '../../test/utils'
import { viewHandlers } from '../../test/viewFixtures'
import { PeriodPicker } from '../../shell/PeriodPicker'
import { EntryPage } from './EntryPage'

type PeriodLock = components['schemas']['PeriodLock']

function Search() {
  const { search } = useLocation()
  return <output data-testid="search">{search}</output>
}

function entryRows(period: string, subjectName: string, canEdit = true) {
  return [
    {
      measureKey: 'closed',
      measureName: 'Closed items',
      metricKeys: ['on_time_pct'],
      subjectId: 'unit-a',
      subjectName,
      period,
      value: 40,
      naReason: '',
      revision: 1,
      canEdit,
      owners: [],
    },
  ]
}

/** The entry response for `period`, carrying its lock from `locks`, as the server reads both at once. */
function entryResponse(period: string, subjectName: string, locks: PeriodLock[], canEdit = true, empty = false) {
  return HttpResponse.json({
    period,
    rows: empty ? [] : entryRows(period, subjectName, canEdit),
    lock: locks.find((l) => l.period === period) ?? null,
  })
}

function setup(
  route: string,
  scorecards = [{ id: 'sc-main', name: 'Main scorecard' }],
  { canEdit = true, locks = [], empty = false }: { canEdit?: boolean; locks?: PeriodLock[]; empty?: boolean } = {},
) {
  const requested: string[] = []
  server.use(
    ...viewHandlers(),
    http.get(`${API}/v1/scorecards`, () => HttpResponse.json({ scorecards })),
    http.get(`${API}/v1/scorecards/:sc/entry`, ({ params, request }) => {
      const period = new URL(request.url).searchParams.get('period') ?? ''
      requested.push(`${params.sc}:${period}`)
      return entryResponse(period, params.sc === 'sc-two' ? 'Unit Z' : 'Unit A', locks, canEdit, empty)
    }),
  )
  const view = renderApp(
    <>
      <PeriodPicker monthOnly />
      <EntryPage />
      <Search />
    </>,
    { route },
  )
  return { requested, user: userEvent.setup(), ...view }
}

afterEach(() => {
  focusManager.setFocused(undefined)
})

function refocus() {
  act(() => {
    focusManager.setFocused(false)
    focusManager.setFocused(true)
  })
}

describe('EntryPage', () => {
  it('loads the first scorecard and the month from the URL', async () => {
    const { requested } = setup('/entry?period=2026-M10')
    expect(screen.getByRole('heading', { level: 1, name: 'Enter data' })).toBeTruthy()
    await screen.findByRole('table', { name: 'Main scorecard, Oct 2026' })
    expect(screen.getByText(/^Entering/).textContent).toContain('Oct 2026')
    expect(requested).toEqual(['sc-main:2026-M10'])
  })

  it('shows the last month of a quarter in the URL', async () => {
    const { requested } = setup('/entry?period=2026-Q3')
    await screen.findByRole('table', { name: 'Main scorecard, Sep 2026' })
    expect(requested).toEqual(['sc-main:2026-M09'])
  })

  it('switches scorecard and month, keeping the choice in the URL', async () => {
    const { requested, user } = setup('/entry?period=2026-M10', [
      { id: 'sc-main', name: 'Main scorecard' },
      { id: 'sc-two', name: 'Second scorecard' },
    ])
    await screen.findByRole('table', { name: 'Main scorecard, Oct 2026' })
    await user.selectOptions(screen.getByLabelText('Scorecard'), 'sc-two')
    await screen.findByRole('table', { name: 'Second scorecard, Oct 2026' })
    expect(new URLSearchParams(screen.getByTestId('search').textContent ?? '').get('scorecard')).toBe('sc-two')

    await user.selectOptions(screen.getByLabelText('Month'), '3')
    await screen.findByRole('table', { name: 'Second scorecard, Mar 2026' })
    await waitFor(() => expect(requested).toContain('sc-two:2026-M03'))
  })

  it('brings the cell of a close board link into view, and a scorecard change drops it', async () => {
    const { user } = setup('/entry?period=2026-M10&scorecard=sc-main&cell=on_time_pct:unit-a', [
      { id: 'sc-main', name: 'Main scorecard' },
      { id: 'sc-two', name: 'Second scorecard' },
    ])
    const input = await screen.findByRole('textbox', { name: 'Value, Closed items, Unit A' })
    await waitFor(() => expect(document.activeElement).toBe(input))
    expect(screen.getByText('Linked')).toBeTruthy()
    expect(await screen.findByText('Showing On-time delivery for Unit A.')).toBeTruthy()

    await user.selectOptions(screen.getByLabelText('Scorecard'), 'sc-two')
    await screen.findByRole('table', { name: 'Second scorecard, Oct 2026' })
    expect(new URLSearchParams(screen.getByTestId('search').textContent ?? '').get('cell')).toBeNull()
    expect(screen.queryByText('Linked')).toBeNull()
  })

  it('says so when there are no scorecards', async () => {
    setup('/entry?period=2026-M10', [])
    expect(await screen.findByText(/no scorecards to enter data for/i)).toBeTruthy()
  })
})

describe('EntryPage with a locked month', () => {
  const ROUTE = '/entry?period=2026-M10'
  const valueInput = () => screen.getByRole('textbox', { name: 'Value, Closed items, Unit A' })

  it('a contributor sees why the month is read-only, and cannot import', async () => {
    state.role = 'contributor'
    const { container } = setup(ROUTE, undefined, {
      canEdit: false,
      locks: [periodLock('2026-M10', { reason: 'Board pack sent' })],
    })
    await screen.findByRole('table', { name: 'Main scorecard, Oct 2026' })
    expect((await screen.findByText(/is locked/)).textContent).toBe(
      'Oct 2026 is locked. Only an admin can change its values. Reason: Board pack sent',
    )
    expect(valueInput().getAttribute('aria-readonly')).toBe('true')
    expect(screen.queryByRole('button', { name: /Import from Excel/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /lock month/i })).toBeNull()
    expect(screen.queryByText('You can view these values but not change them.')).toBeNull()
    expect((await axe(container)).violations).toEqual([])
  })

  it('an admin can still edit, is told changes are revisions, and can unlock', async () => {
    const fake = lockHandlers([periodLock('2026-M10')])
    server.use(...fake.handlers)
    const { container, user } = setup(ROUTE, undefined, { locks: fake.locks })
    await screen.findByRole('table', { name: 'Main scorecard, Oct 2026' })
    expect((await screen.findByText(/is locked/)).textContent).toBe(
      'Oct 2026 is locked. Changes you save are recorded as revisions.',
    )
    expect(valueInput().getAttribute('aria-readonly')).toBeNull()
    expect((await axe(container)).violations).toEqual([])

    await user.click(screen.getByRole('button', { name: 'Unlock month' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Unlock Oct 2026?' })
    expect((await axe(document.body)).violations).toEqual([])
    await user.click(within(dialog).getByRole('button', { name: 'Unlock month' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(fake.requests).toEqual([{ method: 'DELETE', period: '2026-M10' }])
    expect(await screen.findByRole('button', { name: 'Lock month' })).toBeTruthy()
    expect(screen.queryByText(/is locked/)).toBeNull()
  })

  it('an admin locks the month with a reason', async () => {
    const fake = lockHandlers()
    server.use(...fake.handlers)
    const { user } = setup(ROUTE, undefined, { locks: fake.locks })
    await user.click(await screen.findByRole('button', { name: 'Lock month' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Lock Oct 2026?' })
    expect(within(dialog).getByRole('textbox', { name: 'Reason (optional)' })).toBeTruthy()
    expect((await axe(document.body)).violations).toEqual([])
    await user.type(within(dialog).getByRole('textbox', { name: 'Reason (optional)' }), 'Board pack sent')
    await user.click(within(dialog).getByRole('button', { name: 'Lock month' }))
    expect((await screen.findByText(/is locked/)).textContent).toBe(
      'Oct 2026 is locked. Changes you save are recorded as revisions. Reason: Board pack sent',
    )
    expect(fake.requests).toEqual([{ method: 'PUT', period: '2026-M10', body: { reason: 'Board pack sent' } }])
  })

  it('keeps the Lock confirmation, its button disabled, until the month has refreshed', async () => {
    const fake = lockHandlers()
    server.use(...fake.handlers)
    const { user } = setup(ROUTE, undefined, { locks: fake.locks })
    await screen.findByRole('table', { name: 'Main scorecard, Oct 2026' })
    const held = deferred()
    let entryHeld = false
    server.use(
      http.get(`${API}/v1/scorecards/:sc/entry`, async () => {
        entryHeld = true
        await held.promise
        return entryResponse('2026-M10', 'Unit A', fake.locks)
      }),
    )

    await user.click(screen.getByRole('button', { name: 'Lock month' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Lock Oct 2026?' })
    const shown = recordDialogTitles()
    const inFlight = trackInFlight()
    await user.click(within(dialog).getByRole('button', { name: 'Lock month' }))
    await waitFor(() => expect(entryHeld && inFlight.count() === 1).toBe(true))
    inFlight.stop()
    const submit = within(dialog).getAllByRole('button').at(-1) as HTMLButtonElement
    expect(submit.textContent).toBe('Locking…')
    expect(submit.disabled).toBe(true)
    expect((await axe(document.body)).violations).toEqual([])
    await user.click(submit)

    held.release()
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    shown.stop()
    expect(shown.titles).toEqual(['Lock Oct 2026?'])
    expect(fake.requests).toEqual([{ method: 'PUT', period: '2026-M10', body: {} }])
  })

  it('a locked month with no rows still shows the lock: Unlock month to an admin, the notice to a contributor', async () => {
    const locks = [periodLock('2026-M10')]
    const admin = setup(ROUTE, undefined, { locks, empty: true })
    expect(await screen.findByText(/nothing to enter/)).toBeTruthy()
    expect((await screen.findByText(/is locked/)).textContent).toBe(
      'Oct 2026 is locked. Changes you save are recorded as revisions.',
    )
    expect(screen.getByRole('button', { name: 'Unlock month' })).toBeTruthy()
    admin.unmount()

    state.role = 'contributor'
    setup(ROUTE, undefined, { locks, empty: true })
    expect(await screen.findByText(/nothing to enter/)).toBeTruthy()
    expect((await screen.findByText(/is locked/)).textContent).toBe(
      'Oct 2026 is locked. Only an admin can change its values.',
    )
    expect(screen.queryByRole('button', { name: /lock month/i })).toBeNull()
  })

  it('keeps the Lock confirmation when a refetch brings another admin\'s lock for the month', async () => {
    const locks: PeriodLock[] = []
    const { requested, user } = setup(ROUTE, undefined, { locks })
    await user.click(await screen.findByRole('button', { name: 'Lock month' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Lock Oct 2026?' })
    const shown = recordDialogTitles()

    locks.push(periodLock('2026-M10'))
    const before = requested.length
    refocus()
    await waitFor(() => expect(requested.length).toBeGreaterThan(before))
    await screen.findByText(/is locked/)
    shown.stop()

    expect(dialog.isConnected).toBe(true)
    expect(screen.getByRole('alertdialog', { name: 'Lock Oct 2026?' })).toBe(dialog)
    expect(shown.titles).toEqual(['Lock Oct 2026?'])
  })

  it('closes the confirmation when the month changes under it', async () => {
    const { user } = setup(ROUTE, undefined, { locks: [periodLock('2026-M03')] })
    await user.click(await screen.findByRole('button', { name: 'Lock month' }))
    const shown = recordDialogTitles()
    expect(screen.getByRole('alertdialog', { name: 'Lock Oct 2026?' })).toBeTruthy()

    // Not a pointer event outside the dialog, which would dismiss it: Back and Forward change the month the same way.
    fireEvent.change(screen.getByLabelText('Month'), { target: { value: '3' } })
    await screen.findByText(/^Mar 2026 is locked\./)
    expect(await screen.findByRole('button', { name: 'Unlock month' })).toBeTruthy()
    shown.stop()
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(shown.titles).toEqual(['Lock Oct 2026?'])
  })

  it('drops the lock reading while the grid shows its load error, and restores it on retry', async () => {
    const { user } = setup(ROUTE, undefined, { locks: [periodLock('2026-M10')] })
    expect((await screen.findByText(/is locked/)).textContent).toContain('Oct 2026 is locked')
    expect(screen.getByRole('button', { name: 'Unlock month' })).toBeTruthy()
    const lockRegion = screen.getByText(/is locked/).closest('[role="status"]') as HTMLElement

    let failing = true
    server.use(
      http.get(`${API}/v1/scorecards/:sc/entry`, ({ request }) => {
        if (failing) return HttpResponse.json({ error: { code: 'internal', message: 'down' } }, { status: 500 })
        return entryResponse(new URL(request.url).searchParams.get('period') ?? '', 'Unit A', [periodLock('2026-M10')])
      }),
    )
    refocus()
    expect(await screen.findByText(/Could not load the entry grid/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /lock month/i })).toBeNull()
    expect(lockRegion.isConnected).toBe(true)
    expect(lockRegion.textContent).toBe('')

    failing = false
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('button', { name: 'Unlock month' })).toBeTruthy()
    expect(lockRegion.textContent).toContain('Oct 2026 is locked')
  })

  it('announces a lock and an unlock in the same status region', async () => {
    const fake = lockHandlers()
    server.use(...fake.handlers)
    const { container, user } = setup(ROUTE, undefined, { locks: fake.locks })
    const lockButton = await screen.findByRole('button', { name: 'Lock month' })
    await screen.findByRole('table', { name: 'Main scorecard, Oct 2026' })
    const emptyBefore = screen.getAllByRole('status').filter((n) => n.textContent === '')
    await user.click(lockButton)
    await user.click(
      within(screen.getByRole('alertdialog', { name: 'Lock Oct 2026?' })).getByRole('button', { name: 'Lock month' }),
    )
    const region = (await screen.findByText(/^Oct 2026 is locked\./)).closest('[role="status"]')
    expect(emptyBefore).toContain(region)
    expect(region?.textContent).toBe('Oct 2026 is locked. Changes you save are recorded as revisions.')

    await user.click(await screen.findByRole('button', { name: 'Unlock month' }))
    await user.click(
      within(screen.getByRole('alertdialog', { name: 'Unlock Oct 2026?' })).getByRole('button', { name: 'Unlock month' }),
    )
    await waitFor(() => expect(region?.textContent).toBe('Oct 2026 is unlocked.'))
    expect(region?.isConnected).toBe(true)
    expect((await axe(container)).violations).toEqual([])
  })

  it('an open month shows no lock notice', async () => {
    const { container } = setup(ROUTE)
    const lockButton = await screen.findByRole('button', { name: 'Lock month' })
    await screen.findByRole('table', { name: 'Main scorecard, Oct 2026' })
    expect((await axe(container)).violations).toEqual([])
    expect(screen.queryByText(/is locked/)).toBeNull()
    const page = screen.getByRole('heading', { level: 1, name: 'Enter data' }).parentElement as HTMLElement
    const lockRegion = within(page)
      .getAllByRole('status')
      .filter((n) => n.compareDocumentPosition(lockButton) & Node.DOCUMENT_POSITION_FOLLOWING)
    expect(lockRegion.map((n) => n.textContent)).toEqual([''])
    expect(valueInput().getAttribute('aria-readonly')).toBeNull()
  })
})
