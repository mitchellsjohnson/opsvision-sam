import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { axe } from 'vitest-axe'
import { lockHandlers, periodLock } from '../../test/lockFixtures'
import { API, server, state } from '../../test/server'
import { renderApp } from '../../test/utils'
import type { PeriodLock } from '../../api/queries'
import { EntryLockStatus, PeriodLockControl, ReportLockStatus } from './PeriodLock'

const MONTH = { scorecardId: 'sc-main', period: '2026-M10', periodLabel: 'Oct 2026' }

function setup(lock: PeriodLock | null = periodLock('2026-M10')) {
  const fake = lockHandlers(lock ? [lock] : [])
  server.use(...fake.handlers)
  const view = renderApp(
    <main>
      <EntryLockStatus {...MONTH} lock={lock} />
      <PeriodLockControl {...MONTH} lock={lock} />
    </main>,
  )
  return { ...fake, ...view, user: userEvent.setup() }
}

describe('PeriodLock', () => {
  it('tells a contributor only an admin can change a locked month, with the reason, and offers no control', async () => {
    state.role = 'contributor'
    const { container } = setup(periodLock('2026-M10', { reason: 'Board pack sent' }))
    await waitFor(() =>
      expect(screen.getByRole('status').textContent).toBe(
        'Oct 2026 is locked. Only an admin can change its values. Reason: Board pack sent',
      ),
    )
    expect(screen.queryByRole('button', { name: /lock month/i })).toBeNull()
    expect((await axe(container)).violations).toEqual([])
  })

  describe('on an open month', () => {
    const OPEN = 'This month is not locked.'

    /** September is locked, so its notice shows once the role has loaded, whatever the role. */
    async function setupOpen(where: 'entry' | 'report') {
      const Status = where === 'entry' ? EntryLockStatus : ReportLockStatus
      renderApp(
        <main>
          <Status {...MONTH} lock={null} />
          <Status scorecardId="sc-main" period="2026-M09" periodLabel="Sep 2026" lock={periodLock('2026-M09')} />
          <PeriodLockControl {...MONTH} lock={null} />
        </main>,
      )
      const sep = (await screen.findByText(/^Sep 2026 is locked\./)).closest('[role="status"]')
      return screen.getAllByRole('status').filter((n) => n !== sep)
    }

    it('tells an admin on the report that the month is not locked', async () => {
      await setupOpen('report')
      expect(screen.getByRole('button', { name: 'Lock month' })).toBeTruthy()
      expect(screen.getByText(OPEN).getAttribute('role')).toBe('status')
    })

    it('shows an admin no notice on Enter data, only the Lock month control', async () => {
      const october = await setupOpen('entry')
      expect(screen.getByRole('button', { name: 'Lock month' })).toBeTruthy()
      expect(october.map((n) => n.textContent)).toEqual([''])
    })

    it('shows a contributor no notice and no control on Enter data', async () => {
      state.role = 'contributor'
      const october = await setupOpen('entry')
      expect(october.map((n) => n.textContent)).toEqual([''])
      expect(screen.queryByRole('button', { name: /lock month/i })).toBeNull()
    })

    it('shows a contributor no notice and no control on the report', async () => {
      state.role = 'contributor'
      await setupOpen('report')
      expect(screen.queryByText(OPEN)).toBeNull()
      expect(screen.queryByRole('button', { name: /lock month/i })).toBeNull()
    })
  })

  it('keeps the dialog open and says why when the lock is refused', async () => {
    const { user } = setup(null)
    server.use(
      http.put(`${API}/v1/scorecards/sc-main/locks/:period`, () =>
        HttpResponse.json({ error: { code: 'forbidden', message: 'Only an admin can lock a month.' } }, { status: 403 }),
      ),
    )
    await user.click(await screen.findByRole('button', { name: 'Lock month' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Lock Oct 2026?' })
    await user.click(within(dialog).getByRole('button', { name: 'Lock month' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain(
      'Nothing was changed. Only an admin can lock a month.',
    )
    expect(screen.getByRole('alertdialog')).toBeTruthy()
  })

  it('Cancel closes the confirmation without sending anything', async () => {
    const { user, requests } = setup()
    await user.click(await screen.findByRole('button', { name: 'Unlock month' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Unlock Oct 2026?' })
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(requests).toEqual([])
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Unlock month' }))
  })
})
