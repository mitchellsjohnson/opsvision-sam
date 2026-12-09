import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useLocation } from 'react-router'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { axe } from 'vitest-axe'
import { App } from '../../App'
import type { CloseBoardRow } from '../../api/queries'
import { closeBoardHandler, closeRows, membersHandler } from '../../test/closeFixtures'
import { server, state } from '../../test/server'
import { renderApp } from '../../test/utils'
import { viewHandlers } from '../../test/viewFixtures'

// All data is synthetic.

const ROUTE = '/scorecards/sc-main/close?period=2026-M10'

function Probe() {
  const l = useLocation()
  return <p data-testid="location">{l.pathname + l.search}</p>
}
const location = () => screen.getByTestId('location').textContent ?? ''

function renderBoard(route = ROUTE, options: Parameters<typeof closeBoardHandler>[0] = {}) {
  const seen: URLSearchParams[] = []
  server.use(...viewHandlers(), membersHandler, closeBoardHandler({ ...options, seen }))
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

const table = () => screen.findByRole('table', { name: /Close items for Oct 2026/ })
const subjects = (t: HTMLElement) =>
  within(t)
    .getAllByRole('rowheader')
    .filter((h) => h.getAttribute('scope') === 'row')
    .map((h) => h.firstChild?.textContent)
const chips = () => screen.getByRole('group', { name: 'Filter by state' })
const chip = (name: RegExp) => within(chips()).getByRole('button', { name })

afterEach(() => {
  state.role = 'admin'
})

describe('CloseBoardPage', () => {
  it('shows an admin every row, by metric, with owner, due date, state and an Enter data link', async () => {
    const { container, last } = renderBoard()
    expect(await screen.findByRole('heading', { name: 'Close · Oct 2026', level: 1 })).toBeTruthy()
    const t = await table()
    expect(last()?.get('owner')).toBeNull()
    expect([...t.querySelectorAll('th[scope="rowgroup"]')].map((th) => th.textContent)).toEqual([
      'Service uptime',
      'On-time delivery',
      'Roadmap evidence',
    ])
    expect(subjects(t)).toEqual(['Checkout service', 'Search service', 'Unit A', 'Unit B', 'Unit A'])
    const late = screen.getByRole('rowheader', { name: 'Checkout service' }).closest('tr')!
    expect([...late.querySelectorAll('td')].map((td) => td.textContent)).toEqual([
      'Test contributor',
      'Due Nov 11 · 3 days late',
      'Late',
      'Enter data, Service uptime, Checkout service',
    ])
    const enter = within(late).getByRole('link', { name: 'Enter data, Service uptime, Checkout service' })
    const href = new URL(enter.getAttribute('href')!, 'http://x')
    expect(href.pathname).toBe('/entry')
    expect(href.searchParams.get('cell')).toBe('uptime:svc-checkout')
    expect(href.searchParams.get('scorecard')).toBe('sc-main')
    expect(href.searchParams.get('period')).toBe('2026-M10')
    expect(screen.getByRole('link', { name: 'View in Enter data, On-time delivery, Unit A' })).toBeTruthy()
    const coarse = screen.getAllByRole('rowheader', { name: /Unit A/ }).at(-1)!.closest('tr')!
    expect(coarse.textContent).toContain('Q4 FY2026')
    expect(coarse.textContent).toContain('No due date')
    expect(coarse.textContent).toContain('Unassigned')
    expect(screen.getByText('Open for data entry')).toBeTruthy()
    expect(screen.getByText(/3 of 5 in · 1 missing · 1 late/)).toBeTruthy()
    expect((await axe(container)).violations).toEqual([])
  })

  it('sends the ControlBar scope as the board scope and names the unit', async () => {
    const { last } = renderBoard(`${ROUTE}&scope=unit-a`)
    await table()
    expect(last()?.get('scope')).toBe('unit-a')
    expect(screen.getByText(/In Unit A/)).toBeTruthy()
  })

  it('offers an admin an owner select of everyone, me, unassigned and the members', async () => {
    const { last, container } = renderBoard()
    await table()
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
    const user = userEvent.setup()
    await user.selectOptions(select, 'Unassigned')
    await waitFor(() => expect(last()?.get('owner')).toBe('unassigned'))
    expect(location()).toContain('owner=unassigned')
    await waitFor(async () => expect(subjects(await table())).toEqual(['Unit A']))
    await user.selectOptions(select, 'Test contributor')
    await waitFor(() => expect(last()?.get('owner')).toBe('test|contributor'))
    await user.selectOptions(select, 'Assigned to me')
    await waitFor(() => expect(last()?.get('owner')).toBe('me'))
    await user.selectOptions(select, 'Everyone')
    await waitFor(() => expect(location()).toBe(ROUTE))
    expect((await axe(container)).violations).toEqual([])
  })

  it('defaults a contributor to My items, and All items drops the owner', async () => {
    state.role = 'contributor'
    const { seen, last, container } = renderBoard()
    const t = await table()
    expect(seen.every((q) => q.get('owner') === 'me')).toBe(true)
    expect(subjects(t)).toEqual(['Checkout service', 'Search service'])
    expect(screen.queryByRole('combobox', { name: 'Owner' })).toBeNull()
    const mine = screen.getByRole('radio', { name: 'My items' })
    expect((mine as HTMLInputElement).checked).toBe(true)
    expect((await axe(container)).violations).toEqual([])

    await userEvent.setup().click(screen.getByRole('radio', { name: 'All items' }))
    await waitFor(() => expect(last()?.get('owner')).toBeNull())
    expect(location()).toBe(`${ROUTE}&owner=all`)
    await waitFor(async () => expect(subjects(await table())).toHaveLength(5))
  })

  it('narrows by state with pressed chips while the counts stay', async () => {
    const { last, container } = renderBoard()
    await table()
    expect(within(chips()).getAllByRole('button').map((b) => b.textContent)).toEqual([
      'Missing1',
      'Late1',
      'Received1',
      'Overridden1',
      'Not applicable1',
    ])
    const user = userEvent.setup()
    await user.click(chip(/^Late/))
    await waitFor(() => expect(last()?.getAll('state')).toEqual(['late']))
    expect(chip(/^Late/).getAttribute('aria-pressed')).toBe('true')
    expect(chip(/^Missing/).getAttribute('aria-pressed')).toBe('false')
    await user.click(chip(/^Missing/))
    await waitFor(() => expect(last()?.getAll('state')).toEqual(['missing', 'late']))
    await waitFor(async () => expect(subjects(await table())).toEqual(['Checkout service', 'Unit A']))
    expect(within(chips()).getAllByRole('button').map((b) => b.textContent)).toEqual([
      'Missing1',
      'Late1',
      'Received1',
      'Overridden1',
      'Not applicable1',
    ])
    expect(screen.getByText('Showing 2 of 5 items')).toBeTruthy()
    expect((await axe(container)).violations).toEqual([])

    await user.click(chip(/^Late/))
    await waitFor(() => expect(last()?.getAll('state')).toEqual(['missing']))
    expect(chip(/^Late/).getAttribute('aria-pressed')).toBe('false')
  })

  it('says when nothing is expected', async () => {
    const { container } = renderBoard(ROUTE, { rows: [] })
    expect(await screen.findByText('Nothing is expected for Main scorecard in Oct 2026.')).toBeTruthy()
    expect(screen.queryByRole('table')).toBeNull()
    expect((await axe(container)).violations).toEqual([])
  })

  it('offers Clear filters when no row matches', async () => {
    const rows = closeRows.filter((r) => r.state !== 'overridden')
    const { container, last } = renderBoard(`${ROUTE}&state=overridden`, { rows })
    expect(await screen.findByText('No items match these filters.')).toBeTruthy()
    expect((await axe(container)).violations).toEqual([])
    await userEvent.setup().click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => expect(last()?.getAll('state')).toEqual([]))
    expect(location()).toBe(ROUTE)
    expect(await table()).toBeTruthy()
  })

  it('tells a contributor who owns nothing, with Show all items', async () => {
    state.role = 'contributor'
    const rows = closeRows.filter((r) => r.owner?.userId !== 'test|contributor')
    const { container, last } = renderBoard(ROUTE, { rows })
    expect(await screen.findByText('You own nothing in Oct 2026.')).toBeTruthy()
    expect((await axe(container)).violations).toEqual([])
    await userEvent.setup().click(screen.getByRole('button', { name: 'Show all items' }))
    await waitFor(() => expect(last()?.get('owner')).toBeNull())
    expect(subjects(await table())).toEqual(['Unit A', 'Unit B', 'Unit A'])
  })

  it('says all is done once nothing is missing or late', async () => {
    const rows: CloseBoardRow[] = closeRows.filter((r) => r.state !== 'missing' && r.state !== 'late')
    const { container } = renderBoard(ROUTE, { rows })
    const done = await screen.findByText('Everything expected for Oct 2026 is in.')
    expect(done.getAttribute('role')).toBe('status')
    expect(done.querySelector('svg')).toBeTruthy()
    expect((await axe(container)).violations).toEqual([])
  })

  it('does not say all is done while something is late', async () => {
    renderBoard()
    await table()
    expect(screen.queryByText('Everything expected for Oct 2026 is in.')).toBeNull()
  })

  it('asks for a month on a quarter, and goes to its last month', async () => {
    const { seen, container } = renderBoard('/scorecards/sc-main/close?period=2026-Q4')
    expect(await screen.findByText('The close board shows one month at a time.')).toBeTruthy()
    expect(seen).toHaveLength(0)
    expect((await axe(container)).violations).toEqual([])
    await userEvent.setup().click(screen.getByRole('button', { name: 'Show Dec 2026' }))
    await waitFor(() => expect(location()).toBe('/scorecards/sc-main/close?period=2026-M12'))
    await screen.findByRole('heading', { name: 'Close · Dec 2026', level: 1 })
    await waitFor(() => expect(seen.at(-1)?.get('period')).toBe('2026-M12'))
  })

  it('lists the exec summaries still needed, each linking to its card', async () => {
    renderBoard(`${ROUTE}&scope=unit-a`)
    const section = await screen.findByRole('region', { name: 'Exec summaries' })
    expect(within(section).getByText('1 of 4 required exec summaries still needed, 1 to review.')).toBeTruthy()
    const items = within(section).getAllByRole('listitem').map((li) => li.textContent)
    expect(items).toEqual(['On-time deliveryNeeded', 'Spend vs planTo review'])
    const stale = new URL(within(section).getByRole('link', { name: 'Spend vs plan' }).getAttribute('href')!, 'http://x')
    expect(stale.pathname).toBe('/scorecards/sc-main/exec-summaries')
    expect(Object.fromEntries(stale.searchParams)).toEqual({ period: '2026-M10', scope: 'unit-a', state: 'stale', why: 'spend_vs_plan' })
    const missing = new URL(within(section).getByRole('link', { name: 'On-time delivery' }).getAttribute('href')!, 'http://x')
    expect(missing.searchParams.get('state')).toBe('missing')
    expect(missing.searchParams.get('why')).toBe('on_time_pct')
  })

  it('says when every required exec summary is written', async () => {
    renderBoard(ROUTE, { needed: [], summaryCounts: { required: 2, missing: 0, stale: 0, written: 2, optional: 1 } })
    const section = await screen.findByRole('region', { name: 'Exec summaries' })
    expect(within(section).getByText('All 2 required exec summaries are written.')).toBeTruthy()
    expect(within(section).queryByRole('list')).toBeNull()
  })

  describe('on a phone', () => {
    const original = window.matchMedia
    beforeEach(() => {
      window.matchMedia = ((query: string) => ({
        matches: query.includes('max-width'),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      })) as unknown as typeof window.matchMedia
    })
    afterEach(() => {
      window.matchMedia = original
    })

    it('lists cards per metric with full-width links and no table', async () => {
      const { container } = renderBoard()
      const cards = await screen.findByRole('region', { name: /Close items for Oct 2026/ })
      expect(screen.queryByRole('table')).toBeNull()
      const uptime = within(cards).getByRole('region', { name: 'Service uptime' })
      const items = within(uptime).getAllByRole('listitem')
      expect(items.map((li) => li.querySelector('p')?.textContent)).toEqual(['Checkout service', 'Search service'])
      expect(items[0]!.textContent).toContain('Late')
      expect(items[0]!.textContent).toContain('Test contributor · Due Nov 11 · 3 days late')
      const link = within(items[0]!).getByRole('link', { name: 'Enter data, Service uptime, Checkout service' })
      expect(link.className).toContain('w-full')
      expect(link.className).toContain('h-10')
      expect((await axe(container)).violations).toEqual([])
    })
  })
})
