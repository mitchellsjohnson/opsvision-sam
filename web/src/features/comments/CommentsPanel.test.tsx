import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/schema'
import { API, server } from '../../test/server'
import { renderApp } from '../../test/utils'
import { CommentsPanel } from './CommentsPanel'

type Thread = components['schemas']['CommentThread']

const ana = { userId: 'u-ana', name: 'Ana Reyes' }
const target = { kind: 'report', period: '2026-M10' } as const

function thread(over: Partial<Thread> = {}): Thread {
  return {
    id: 't1',
    scorecardId: 'sc-main',
    target,
    comments: [
      {
        id: 'c1',
        authorId: 'u-bo',
        authorName: 'Bo Lin',
        text: '<img src=x onerror=alert(1)> check this',
        mentions: [],
        createdAt: '2026-10-30T10:00:00Z',
      },
    ],
    resolved: false,
    createdBy: 'u-bo',
    createdAt: '2026-10-30T10:00:00Z',
    updatedAt: '2026-10-30T10:00:00Z',
    revision: 1,
    ...over,
  }
}

describe('CommentsPanel', () => {
  it('renders comment text as plain text', async () => {
    server.use(
      http.get(`${API}/v1/scorecards/sc-main/comment-threads`, () =>
        HttpResponse.json({ threads: [thread()], mentionable: [ana] }),
      ),
    )
    const { container } = renderApp(<CommentsPanel scorecardId="sc-main" target={target} />)
    expect(await screen.findByText(/<img src=x onerror=alert\(1\)> check this/)).toBeTruthy()
    expect(container.querySelector('img')).toBeNull()
  })

  it('starts a thread with the mentioned member', async () => {
    let body: unknown
    server.use(
      http.get(`${API}/v1/scorecards/sc-main/comment-threads`, () =>
        HttpResponse.json({ threads: [], mentionable: [ana] }),
      ),
      http.post(`${API}/v1/scorecards/sc-main/comment-threads`, async ({ request }) => {
        body = await request.json()
        return HttpResponse.json(thread(), { status: 201 })
      }),
    )
    const user = userEvent.setup()
    renderApp(<CommentsPanel scorecardId="sc-main" target={target} />)
    await user.selectOptions(await screen.findByLabelText(/Mention a member \(Start a thread\)/), 'u-ana')
    await user.type(screen.getByLabelText('Start a thread'), 'please review')
    await user.click(screen.getByRole('button', { name: 'Comment' }))
    await waitFor(() =>
      expect(body).toEqual({ target, text: '@Ana Reyes please review', mentions: ['u-ana'] }),
    )
  })

  it('resolves and assigns a thread', async () => {
    const bodies: unknown[] = []
    server.use(
      http.get(`${API}/v1/scorecards/sc-main/comment-threads`, () =>
        HttpResponse.json({ threads: [thread()], mentionable: [ana] }),
      ),
      http.patch(`${API}/v1/scorecards/sc-main/comment-threads/t1`, async ({ request }) => {
        bodies.push(await request.json())
        return HttpResponse.json(thread())
      }),
    )
    const user = userEvent.setup()
    renderApp(<CommentsPanel scorecardId="sc-main" target={target} />)
    const item = (await screen.findByText(/Thread by Bo Lin/)).closest('li') as HTMLElement
    await user.selectOptions(within(item).getByLabelText('Assignee'), 'u-ana')
    await user.type(within(item).getByLabelText('Due date'), '2026-11-05')
    await user.click(within(item).getByRole('button', { name: 'Save assignment' }))
    await user.click(within(item).getByRole('button', { name: 'Resolve' }))
    await waitFor(() => expect(bodies).toHaveLength(2))
    expect(bodies[0]).toEqual({ assign: { assigneeId: 'u-ana', dueDate: '2026-11-05' } })
    expect(bodies[1]).toEqual({ resolved: true })
  })
})
