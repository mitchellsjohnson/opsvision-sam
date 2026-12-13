import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { axe } from 'vitest-axe'
import { App } from '../../App'
import { API, server } from '../../test/server'
import { renderApp } from '../../test/utils'

const URL_OK = 'https://hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234ijklMNOP5678'

interface Seen {
  puts: unknown[]
  deletes: number
  tests: number
}

function fake(opts: { configured?: boolean; testStatus?: number } = {}) {
  const seen: Seen = { puts: [], deletes: 0, tests: 0 }
  let status: Record<string, unknown> = opts.configured
    ? { configured: true, host: 'hooks.slack.com', last4: '5678', updatedAt: '2026-11-01T09:00:00Z' }
    : { configured: false }
  server.use(
    http.get(`${API}/v1/notifications/slack`, () => HttpResponse.json(status)),
    http.put(`${API}/v1/notifications/slack`, async ({ request }) => {
      const body = (await request.json()) as { webhookUrl: string }
      seen.puts.push(body)
      if (body.webhookUrl.includes('T0BAD')) {
        return HttpResponse.json(
          { error: { code: 'invalid', message: 'invalid', details: [{ path: 'webhookUrl', message: 'must be a Slack incoming webhook URL' }] } },
          { status: 400 },
        )
      }
      status = { configured: true, host: 'hooks.slack.com', last4: body.webhookUrl.slice(-4), updatedAt: '2026-11-15T12:00:00Z' }
      return HttpResponse.json(status)
    }),
    http.delete(`${API}/v1/notifications/slack`, () => {
      seen.deletes += 1
      status = { configured: false }
      return new HttpResponse(null, { status: 204 })
    }),
    http.post(`${API}/v1/notifications/slack/test`, () => {
      seen.tests += 1
      if (opts.testStatus) {
        return HttpResponse.json({ error: { code: 'notifications_unavailable', message: 'Slack could not be reached. Try again later.' } }, { status: opts.testStatus })
      }
      return new HttpResponse(null, { status: 204 })
    }),
  )
  return seen
}

describe('NotificationsAdminPage', () => {
  it('shows that no webhook is saved, with no axe violations', async () => {
    fake()
    const { container } = renderApp(<App />, { route: '/admin/notifications' })
    expect(await screen.findByRole('heading', { name: 'Notifications', level: 1 })).toBeTruthy()
    expect((await screen.findByTestId('slack-status')).textContent).toContain('No webhook is saved. Reminders go by email only.')
    expect(screen.queryByRole('button', { name: 'Remove webhook' })).toBeNull()
    expect((await axe(container)).violations).toEqual([])
  })

  it('saves a webhook and never shows its URL again', async () => {
    const seen = fake()
    renderApp(<App />, { route: '/admin/notifications' })
    const user = userEvent.setup()
    const input = (await screen.findByLabelText('Webhook URL')) as HTMLInputElement
    expect(input.type).toBe('password')
    await user.type(input, `  ${URL_OK}  `)
    await user.click(screen.getByRole('button', { name: 'Save webhook' }))
    await waitFor(() => expect(seen.puts).toEqual([{ webhookUrl: URL_OK }]))
    expect((await screen.findByRole('status')).textContent).toBe('Saved. Close reminders are also posted to Slack.')
    const status = (await screen.findByTestId('slack-status')).textContent ?? ''
    expect(status).toContain('hooks.slack.com/…5678')
    expect(document.body.textContent).not.toContain('abcdEFGH')
    expect(input.value).toBe('')
  })

  it('checks the URL before saving', async () => {
    const seen = fake()
    renderApp(<App />, { route: '/admin/notifications' })
    const user = userEvent.setup()
    await user.type(await screen.findByLabelText('Webhook URL'), 'http://127.0.0.1/hook')
    await user.click(screen.getByRole('button', { name: 'Save webhook' }))
    expect(await screen.findByText(/Enter a Slack incoming webhook URL/)).toBeTruthy()
    expect(seen.puts).toEqual([])
  })

  it('shows the server refusing a URL', async () => {
    fake()
    renderApp(<App />, { route: '/admin/notifications' })
    const user = userEvent.setup()
    await user.type(await screen.findByLabelText('Webhook URL'), 'https://hooks.slack.com/services/T0BAD/B0DEF456/abcdEFGH1234')
    await user.click(screen.getByRole('button', { name: 'Save webhook' }))
    expect(await screen.findByText('must be a Slack incoming webhook URL')).toBeTruthy()
  })

  it('shows a saved webhook by host and last four, tests it and removes it', async () => {
    const seen = fake({ configured: true })
    renderApp(<App />, { route: '/admin/notifications' })
    const user = userEvent.setup()
    expect((await screen.findByTestId('slack-status')).textContent).toContain('hooks.slack.com/…5678')
    await user.click(screen.getByRole('button', { name: 'Send test message' }))
    await waitFor(() => expect(seen.tests).toBe(1))
    expect((await screen.findByRole('status')).textContent).toBe('Test message sent. Check the Slack channel.')

    await user.click(screen.getByRole('button', { name: 'Remove webhook' }))
    await waitFor(() => expect(seen.deletes).toBe(1))
    expect((await screen.findByRole('status')).textContent).toBe('Removed. Close reminders go by email only.')
    await waitFor(() => expect(screen.getByTestId('slack-status').textContent).toContain('No webhook is saved'))
  })

  it('shows why a test message failed', async () => {
    fake({ configured: true, testStatus: 503 })
    renderApp(<App />, { route: '/admin/notifications' })
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Send test message' }))
    expect(await screen.findByText('Slack could not be reached. Try again later.')).toBeTruthy()
  })
})
