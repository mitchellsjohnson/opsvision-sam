import { http, HttpResponse } from 'msw'
import type { CloseBoard, CloseBoardRow, CloseState, MetricSummary } from '../api/queries'
import { STATE_ORDER, CLOSE_STATES } from '../features/close/closeBoard'
import { onTimeMissing, spendStale } from './reportFixtures'
import { API, state } from './server'

// All data is synthetic.

const contributor = { userId: 'test|contributor', name: 'Test contributor', state: 'active' as const }
const admin = { userId: 'test|admin', name: 'Test admin', state: 'active' as const }

function row(metricKey: string, metricName: string, subjectId: string, subjectName: string, s: CloseState, extra: Partial<CloseBoardRow> = {}): CloseBoardRow {
  return { metricKey, metricName, subjectId, subjectName, period: '2026-M10', state: s, canEnter: true, dueDate: '2026-11-11', ...extra }
}

export const closeRows: CloseBoardRow[] = [
  row('uptime', 'Service uptime', 'svc-checkout', 'Checkout service', 'late', { owner: contributor }),
  row('uptime', 'Service uptime', 'svc-search', 'Search service', 'received', { owner: contributor }),
  row('on_time', 'On-time delivery', 'unit-a', 'Unit A', 'missing', { owner: admin, canEnter: false }),
  row('on_time', 'On-time delivery', 'unit-b', 'Unit B', 'overridden', { owner: admin }),
  row('roadmap', 'Roadmap evidence', 'unit-a', 'Unit A', 'not_applicable', { period: '2026-Q4', dueDate: undefined }),
]

export const neededSummaries: MetricSummary[] = [onTimeMissing, spendStale]

interface Options {
  rows?: CloseBoardRow[]
  needed?: MetricSummary[]
  summaryCounts?: CloseBoard['execSummaries']['counts']
  seen?: URLSearchParams[]
}

export function closeBoardHandler({ rows = closeRows, needed = neededSummaries, summaryCounts, seen }: Options = {}) {
  return http.get(`${API}/v1/scorecards/sc-main/close-board`, ({ request }) => {
    const q = new URL(request.url).searchParams
    seen?.push(q)
    const owner = q.get('owner')
    const mine = `test|${state.role}`
    const inView = rows.filter((r) =>
      owner === null ? true : owner === 'unassigned' ? !r.owner : r.owner?.userId === (owner === 'me' ? mine : owner),
    )
    const states = q.getAll('state')
    const counts = { total: inView.length, missing: 0, late: 0, received: 0, overridden: 0, notApplicable: 0 }
    for (const s of STATE_ORDER) counts[CLOSE_STATES[s].count] = inView.filter((r) => r.state === s).length
    const board: CloseBoard = {
      period: q.get('period') ?? '2026-M10',
      asOf: '2026-11-14',
      lock: null,
      counts,
      rows: states.length ? inView.filter((r) => states.includes(r.state)) : inView,
      execSummaries: {
        counts: summaryCounts ?? { required: 4, missing: 1, stale: 1, written: 2, optional: 3 },
        needed,
      },
    }
    return HttpResponse.json(board)
  })
}

export const membersHandler = http.get(`${API}/v1/members`, () =>
  HttpResponse.json({
    members: [
      { userId: 'test|admin', email: 'admin@example.test', name: 'Test admin', role: 'admin', scope: { orgUnitIds: [], metricKeys: [] }, createdAt: '2026-01-01T00:00:00Z' },
      { userId: 'test|contributor', email: 'contributor@example.test', name: 'Test contributor', role: 'contributor', scope: { orgUnitIds: [], metricKeys: [] }, createdAt: '2026-01-01T00:00:00Z' },
      { userId: 'pending:new@example.test', email: 'new@example.test', name: '', role: 'viewer', scope: { orgUnitIds: [], metricKeys: [] }, createdAt: '2026-01-01T00:00:00Z' },
    ],
  }),
)
