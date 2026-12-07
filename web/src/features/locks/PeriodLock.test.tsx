import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { axe } from 'vitest-axe'
import { lockHandlers, periodLock } from '../../test/lockFixtures'
import { API, server, state } from '../../test/server'
import { renderApp } from '../../test/utils'
import { PeriodLockControl, PeriodLockNotice } from './PeriodLock'

const MONTH = { scorecardId: 'sc-main', period: '2026-M10', periodLabel: 'Oct 2026' }

function setup(locks = [periodLock('2026-M10')]) {
  const fake = lockHandlers(locks)
  server.use(...fake.handlers)
  const view = renderApp(
    <main>
      <PeriodLockNotice {...MONTH} where="entry" />
      <PeriodLockControl {...MONTH} />
    </main>,
  )
  return { ...fake, ...view, user: userEvent.setup() }
}

describe('PeriodLock', () => {
  it('tells a contributor only an admin can change a locked month, with the reason, and offers no control', async () => {
    state.role = 'contributor'
    const { container } = setup([periodLock('2026-M10', { reason: 'Board pack sent' })])
    expect((await screen.findByRole('status')).textContent).toBe(
      'Oct 2026 is locked. Only an admin can change its values. Reason: Board pack sent',
    )
    expect(screen.queryByRole('button', { name: /lock month/i })).toBeNull()
    expect((await axe(container)).violations).toEqual([])
  })

  it('shows nothing for an open month on Enter data', async () => {
    state.role = 'contributor'
    setup([])
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
    expect(screen.queryByText(/is locked/)).toBeNull()
  })

  it('keeps the dialog open and says why when the lock is refused', async () => {
    const { user } = setup([])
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
