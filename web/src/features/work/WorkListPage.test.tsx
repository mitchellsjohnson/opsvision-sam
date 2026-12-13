import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useLocation } from 'react-router'
import { afterEach, describe, expect, it } from 'vitest'
import { axe } from 'vitest-axe'
import { App } from '../../App'
import { membersHandler } from '../../test/closeFixtures'
import { server, state } from '../../test/server'
import { renderApp } from '../../test/utils'
import { viewHandlers } from '../../test/viewFixtures'
import { workListHandler, workTasks } from '../../test/workFixtures'
import type { WorkTask } from '../../api/queries'

// All data is synthetic.

const ROUTE = '/scorecards/sc-main/tasks?period=2026-M10'

function Probe() {
  const l = useLocation()
  return <p data-testid="location">{l.pathname + l.search}</p>
}
const location = () => screen.getByTestId('location').textContent ?? ''

function renderTasks(route = ROUTE, options: Parameters<typeof workListHandler>[0] = {}) {
  const seen: URLSearchParams[] = []
  server.use(...viewHandlers(), membersHandler, workListHandler({ ...options, seen }))
  const view = renderApp(
    <>
      <App />
      <Probe />
    </>,
    { route },
  )
  const last = () => seen[seen.length - 1]
  return { ...view, seen, last }
}

const table = () => screen.findByRole('table', { name: /Tasks for Oct 2026/ })
const titles = (t: HTMLElement) =>
  within(t)
    .getAllByRole('rowheader')
    .map((h) => h.firstChild?.textContent)
const chips = () => screen.getByRole('group', { name: 'Filter by category' })

afterEach(() => {
  state.role = 'admin'
})

// axe on a full page is slow on a busy machine.
const SLOW = 20_000

describe('WorkListPage', () => {
  it('lists an admin every task, most urgent first, each with a link to do it', async () => {
    const { container } = renderTasks()
    expect(await screen.findByRole('heading', { name: 'Tasks · Oct 2026', level: 1 })).toBeTruthy()
    const t = await table()
    expect(titles(t)).toEqual([
      'Enter Service uptime for Checkout service',
      'Upload the Epics export file',
      'Explain Support backlog',
      'Follow up on the thread on On-time delivery for Unit A, 2026-M09',
      'Lock 2026-M10',
    ])
    expect(screen.getByText('5 open · 2 overdue')).toBeTruthy()
    const row = screen.getByRole('rowheader', { name: /Enter Service uptime/ }).closest('tr')!
    expect([...row.querySelectorAll('td')].map((td) => td.textContent)).toEqual([
      'Test contributor',
      'Due Nov 11',
      'Overdue',
      'Enter data, Enter Service uptime for Checkout service',
    ])
    const enter = new URL(within(row).getByRole('link', { name: /Enter data/ }).getAttribute('href')!, 'http://x')
    expect(enter.pathname).toBe('/entry')
    expect(enter.searchParams.get('cell')).toBe('uptime:svc-checkout')
    expect(enter.searchParams.get('scorecard')).toBe('sc-main')

    const link = (name: RegExp) => new URL(screen.getByRole('link', { name }).getAttribute('href')!, 'http://x')
    expect(link(/Import, Upload/).pathname).toBe('/admin/import')
    const summary = link(/Write summary, Explain Support backlog/)
    expect(summary.pathname).toBe('/scorecards/sc-main/exec-summaries')
    expect(summary.searchParams.get('why')).toBe('support_backlog')
    expect(summary.searchParams.get('state')).toBe('missing')
    const thread = link(/Open thread, Follow up/)
    expect(thread.pathname).toBe('/scorecards/sc-main/table')
    expect(thread.searchParams.get('focus')).toBe('on_time')
    expect(thread.searchParams.get('period')).toBe('2026-M09')
    expect(link(/Lock month, Lock 2026-M10/).pathname).toBe('/scorecards/sc-main/report')
    expect((await axe(container)).violations).toEqual([])
  }, SLOW)

  it('shows the open count as a badge on the Tasks tab', async () => {
    renderTasks()
    const tab = await screen.findByRole('link', { name: 'Tasks, 5 open' })
    expect(tab.getAttribute('href')).toContain('/scorecards/sc-main/tasks')
  }, SLOW)

  it('filters an admin by owner, category and org unit results', async () => {
    const { last, container } = renderTasks()
    await table()
    const user = userEvent.setup()
    const select = screen.getByRole('combobox', { name: 'Owner' })
    await waitFor(() =>
      expect(within(select).getAllByRole('option').map((o) => o.textContent)).toEqual([
        'Everyone',
        'Assigned to me',
        'Unassigned',
        'Test admin',
        'Test contributor',
      ]),
    )
    await user.selectOptions(select, 'Unassigned')
    await waitFor(() => expect(last()?.get('owner')).toBe('unassigned'))
    await waitFor(async () => expect(titles(await table())).toEqual(['Upload the Epics export file', 'Lock 2026-M10']))
    await user.selectOptions(select, 'Everyone')

    await user.click(within(chips()).getByRole('button', { name: /Explanations/ }))
    await waitFor(() => expect(last()?.getAll('category')).toEqual(['explanation']))
    expect(location()).toContain('category=explanation')
    await waitFor(async () => expect(titles(await table())).toEqual(['Explain Support backlog']))

    await user.click(screen.getByRole('checkbox', { name: 'Include org unit results' }))
    await waitFor(() => expect(last()?.get('includeUnitCells')).toBe('true'))
    await waitFor(async () => expect(titles(await table())).toEqual(['Explain Support backlog', 'Explain On-time delivery for Unit A']))
    const unit = new URL(screen.getByRole('link', { name: /Add comment, Explain On-time delivery for Unit A/ }).getAttribute('href')!, 'http://x')
    expect(unit.pathname).toBe('/scorecards/sc-main/table')
    expect(unit.searchParams.get('focus')).toBe('on_time')
    expect(unit.searchParams.get('period')).toBe('2026-M10')
    expect((await axe(container)).violations).toEqual([])

    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => expect(location()).toBe(ROUTE))
  }, SLOW)

  it("gives a contributor only their own tasks, with a category filter and no owner choice", async () => {
    state.role = 'contributor'
    const { container } = renderTasks()
    const t = await table()
    expect(titles(t)).toEqual([
      'Enter Service uptime for Checkout service',
      'Follow up on the thread on On-time delivery for Unit A, 2026-M09',
    ])
    expect(screen.queryByRole('combobox', { name: 'Owner' })).toBeNull()
    expect(screen.getByText(/assigned to you/)).toBeTruthy()
    await userEvent.setup().click(within(chips()).getByRole('button', { name: /Comment threads/ }))
    await waitFor(async () => expect(titles(await table())).toHaveLength(1))
    expect((await axe(container)).violations).toEqual([])
  }, SLOW)

  it('offers a viewer neither the tab nor any tasks', async () => {
    state.role = 'viewer'
    renderTasks()
    expect(await screen.findByText(/for admins and contributors/)).toBeTruthy()
    expect(screen.queryByRole('link', { name: /^Tasks/ })).toBeNull()
  }, SLOW)

  it('says so when nothing is waiting, and when the filters match nothing', async () => {
    const { container } = renderTasks(ROUTE, { tasks: [] })
    expect(await screen.findByText('Nothing is waiting on you for Oct 2026.')).toBeTruthy()
    expect(screen.queryByRole('table')).toBeNull()
    expect((await axe(container)).violations).toEqual([])
  }, SLOW)

  it('says when the filters match nothing', async () => {
    const only: WorkTask[] = workTasks.filter((t) => t.category === 'data')
    renderTasks(`${ROUTE}&category=close`, { tasks: only })
    expect(await screen.findByText('No tasks match these filters.')).toBeTruthy()
    await userEvent.setup().click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(async () => expect(titles(await table())).toHaveLength(1))
  }, SLOW)

  it('reports a failed load as an alert', async () => {
    const { http, HttpResponse } = await import('msw')
    server.use(
      ...viewHandlers(),
      http.get('http://127.0.0.1:8080/v1/scorecards/sc-main/work-list', () =>
        HttpResponse.json({ error: { code: 'internal', message: 'boom' } }, { status: 500 }),
      ),
    )
    renderApp(<App />, { route: ROUTE })
    expect((await screen.findByRole('alert')).textContent).toContain('Could not load the tasks')
  }, SLOW)

  it('asks for one month at a time', async () => {
    renderTasks('/scorecards/sc-main/tasks?period=2026-FY')
    expect(await screen.findByText('Tasks are listed one month at a time.')).toBeTruthy()
  })
})
