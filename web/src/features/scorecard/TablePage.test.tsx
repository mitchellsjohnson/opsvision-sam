import { cleanup, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/schema'
import { API, server } from '../../test/server'
import { renderApp } from '../../test/utils'
import { buildView, viewHandlers } from '../../test/viewFixtures'
import { LEGACY_OVERRIDE_REASON } from './columns'
import { TablePage } from './TablePage'

type Cell = components['schemas']['Cell']

function renderTable(route = '/scorecards/sc-main?period=2026-M10', props: { compact?: boolean } = {}) {
  server.use(...viewHandlers())
  renderApp(
    <TablePage scorecardId="sc-main" scorecardName="Main scorecard" {...props} />,
    { route },
  )
}

function periodHeaders(): string[] {
  const grid = screen.getByRole('grid')
  return within(grid)
    .getAllByRole('columnheader')
    .map((h) => (h.textContent ?? '').trim())
    .filter((t) => t !== '' && !t.startsWith('Metric'))
}

function gridCell(metric: string, subject: string, columnLabel: string): HTMLElement {
  const row = screen.getByRole('row', { name: new RegExp(`${metric}.*${subject}`, 'i') })
  const headers = periodHeaders()
  const idx = headers.findIndex((h) => h.startsWith(columnLabel))
  expect(idx).toBeGreaterThanOrEqual(0)
  const cells = within(row).getAllByRole('gridcell')
  return cells[idx] as HTMLElement
}

describe('TablePage sticky rows', () => {
  it('a category header shares a row group with its metrics, so it can stick while they scroll', async () => {
    renderTable()
    const grid = await screen.findByRole('grid')
    const delivery = within(grid).getByRole('rowheader', { name: 'Delivery' })
    expect(delivery.className).toContain('sticky')
    // Below the control bar's published height, which is 0px on phones where the bar scrolls away.
    expect(delivery.className).toContain('top-[calc(var(--control-bar-h,0px)+var(--table-header-height,2.5rem))]')
    for (const header of within(grid).getAllByRole('columnheader')) expect(header.className).toContain('top-[var(--control-bar-h,0px)]')
    const group = delivery.closest('tbody')!
    expect(within(group).getByRole('row', { name: /On-time delivery, All units/ })).toBeTruthy()
    expect(within(group).queryByRole('row', { name: /Defect rate/ })).toBeNull()
  })
})

describe('TablePage', () => {
  it('at content width 960 shows six period headers and no horizontal scroll container', async () => {
    renderTable()
    await screen.findByRole('grid')
    expect(periodHeaders()).toHaveLength(6)
    expect(periodHeaders()).toEqual(['May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct'])
    const grid = screen.getByRole('grid')
    expect(grid.className).not.toMatch(/overflow-x-auto/)
    expect(grid.closest('[class*="overflow-x-auto"]')).toBeNull()
    expect(grid.className).toMatch(/table-fixed/)
  })

  it('does not focus a grid cell when the table first loads', async () => {
    renderTable()
    await screen.findByRole('grid')
    expect(document.activeElement?.getAttribute('role')).not.toBe('gridcell')
  })

  it('disables Later on the last month in the range', async () => {
    renderTable()
    await screen.findByRole('grid')
    const later = screen.getByRole('button', { name: 'Later' })
    expect(later).toHaveProperty('disabled', true)
  })

  it('exposes the not-applicable reason as the accessible name of the n/a chip', async () => {
    renderTable()
    await screen.findByRole('grid')
    const cell = gridCell('Defect rate', 'All units', 'Oct')
    const na = within(cell).getByRole('img', { name: 'Not measured this month' })
    expect(na.textContent).toMatch(/n\/a/i)
  })

  it('opens the drawer when Enter is pressed on the roving tab stop', async () => {
    renderTable()
    const grid = await screen.findByRole('grid')
    const user = userEvent.setup()
    const tabStop = grid.querySelector('[tabindex="0"]') as HTMLElement
    tabStop.focus()
    expect(document.activeElement).toBe(tabStop)
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('dialog', { name: /On-time delivery.*All units.*May 2026/ })).toBeTruthy()
  })

  it('says in the drawer that owners and due dates could not be loaded, instead of showing none', async () => {
    server.use(
      ...viewHandlers({ respond: (url) => HttpResponse.json({ ...buildView(url.searchParams), closeUnavailable: true }) }),
    )
    renderApp(<TablePage scorecardId="sc-main" scorecardName="Main scorecard" />, {
      route: '/scorecards/sc-main?period=2026-M10',
    })
    const grid = await screen.findByRole('grid')
    const user = userEvent.setup()
    ;(grid.querySelector('[tabindex="0"]') as HTMLElement).focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: /On-time delivery.*All units/ })
    expect(
      within(dialog).getByText('Owners and due dates could not be loaded. Reload the page to try again.').getAttribute('role'),
    ).toBe('status')
    expect(within(dialog).getByText('Coverage')).toBeTruthy()
    expect(within(dialog).queryByText('Owner')).toBeNull()
    expect(within(dialog).queryByText('Due date')).toBeNull()
    expect(within(dialog).queryByText('Unassigned')).toBeNull()
    expect(within(dialog).queryByText('No due date')).toBeNull()
  })

  it('moves DOM focus to the next cell when ArrowRight is pressed', async () => {
    renderTable()
    const grid = await screen.findByRole('grid')
    const user = userEvent.setup()
    const tabStop = grid.querySelector('[tabindex="0"]') as HTMLElement
    tabStop.focus()
    await user.keyboard('{ArrowRight}')
    const next = grid.querySelector('[tabindex="0"]') as HTMLElement
    expect(document.activeElement).toBe(next)
    expect(next).not.toBe(tabStop)
  })

  it('each collapsed parent status mix counts only its own children', async () => {
    renderTable()
    await screen.findByRole('grid')
    const unitA = screen.getByRole('row', { name: /On-time delivery.*Unit A/i })
    expect(within(unitA).getByText(/1 segments · 1G/)).toBeTruthy()
    const unitB = screen.getByRole('row', { name: /On-time delivery.*Unit B/i })
    expect(within(unitB).queryByText(/segments ·/)).toBeNull()
  })

  it('groups twelve identical legacy override reasons into one note', async () => {
    server.use(
      ...viewHandlers({
        respond: (url) => {
          const view = buildView(url.searchParams)
          let count = 0
          for (const row of view.rows) {
            for (const cell of row.cells) {
              if (count >= 12) break
              if (cell.ytd) continue
              const override = {
                metricKey: row.metricKey,
                subjectId: row.subjectId,
                period: cell.period,
                value: null,
                status: 'G',
                reason: LEGACY_OVERRIDE_REASON,
                by: 'admin@example.test',
                at: '2026-10-05T12:00:00Z',
              }
              Object.assign(cell as Cell, {
                value: 1,
                display: '1.0',
                status: 'G',
                override,
              })
              count += 1
            }
          }
          return HttpResponse.json(view)
        },
      }),
    )
    renderApp(<TablePage scorecardId="sc-main" scorecardName="Main scorecard" />, {
      route: '/scorecards/sc-main?period=2026-M10',
    })
    await screen.findByRole('grid')
    expect(screen.getByText('12 values as reported in the legacy workbook')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'show cells' })).toBeTruthy()
  })

  it('with the extra quarter, half and year columns in the response renders the same cells as before', async () => {
    const shown = () => ({
      headers: periodHeaders(),
      onTime: gridCell('On-time delivery', 'All units', 'Oct').textContent,
      unitA: gridCell('On-time delivery', 'Unit A', 'Oct').textContent,
      defect: gridCell('Defect rate', 'All units', 'Oct').textContent,
      rows: screen.getAllByRole('row').length,
    })
    renderTable()
    await screen.findByRole('grid')
    const before = shown()
    cleanup()
    server.use(
      ...viewHandlers({
        respond: (url) => {
          const q = new URLSearchParams(url.searchParams)
          for (const p of ['2025-Q4', '2026-Q1', '2026-Q2', '2026-Q3', '2025-H2', '2026-H1', '2023-FY', '2024-FY', '2025-FY']) {
            q.append('periods', p)
          }
          return HttpResponse.json(buildView(q))
        },
      }),
    )
    renderApp(<TablePage scorecardId="sc-main" scorecardName="Main scorecard" />, { route: '/scorecards/sc-main?period=2026-M10' })
    await screen.findByRole('grid')
    expect(shown()).toEqual(before)
    expect(before.onTime).toMatch(/84\.3%/)
  })

  describe('compact', () => {
    it('renders metric cards with six status letters instead of the grid', async () => {
      renderTable('/scorecards/sc-main?period=2026-M10', { compact: true })
      await screen.findByRole('article', { name: /On-time delivery/ })
      expect(screen.queryByRole('grid')).toBeNull()
      const card = screen.getByRole('article', { name: /On-time delivery/ })
      const letters = within(card)
        .getAllByRole('img')
        .map((el) => el.textContent?.trim())
        .filter(Boolean)
      expect(letters).toHaveLength(6)
    })
  })
})

describe('TablePage Excel export', () => {
  it('sends the shown periods, scope, filters and footnotes, then downloads the file', async () => {
    const posted: { fileName: string; sheets: { name: string; rows: { text?: string; number?: number }[][] }[] }[] = []
    server.use(
      http.post(`${API}/v1/exports/workbook`, async ({ request }) => {
        posted.push((await request.json()) as (typeof posted)[number])
        return new HttpResponse(new Uint8Array([80, 75, 3, 4]), {
          headers: { 'Content-Disposition': 'attachment; filename="Main scorecard table 2026-M10.xlsx"' },
        })
      }),
    )
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:table')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    renderTable()
    await screen.findByRole('grid')
    await userEvent.setup().click(screen.getByRole('button', { name: 'Download Excel' }))
    await vi.waitFor(() => expect(click).toHaveBeenCalled())
    expect((click.mock.contexts[0] as HTMLAnchorElement).download).toBe('Main scorecard table 2026-M10.xlsx')
    const sheet = posted[0]!.sheets[0]!
    expect(sheet.name).toBe('Table')
    const text = sheet.rows.map((r) => r.map((c) => c.text ?? c.number ?? '').join('|'))
    expect(text).toContain('Selected period|2026-M10')
    expect(text).toContain('Filters|None')
    expect(text.some((l) => l.includes('On-time delivery'))).toBe(true)
  })
})
