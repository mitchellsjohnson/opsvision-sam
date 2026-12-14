import { http, HttpResponse } from 'msw'
import type { WorkList, WorkTask, WorkTaskCategory } from '../api/queries'
import { API, state } from './server'

// All data is synthetic.

const contributor = { userId: 'test|contributor', name: 'Test contributor', state: 'active' as const }
const admin = { userId: 'test|admin', name: 'Test admin', state: 'active' as const }

function task(t: Partial<WorkTask> & Pick<WorkTask, 'id' | 'category' | 'action' | 'title'>): WorkTask {
  return { overdue: false, detail: 'Due Nov 28', ...t }
}

export const workTasks: WorkTask[] = [
  task({
    id: 'data:uptime:svc-checkout:2026-M10', category: 'data', action: 'enter_data', overdue: true, canAct: true,
    title: 'Enter Service uptime for Checkout service', detail: 'Due 2026-11-11, 3 days late', owner: contributor, dueDate: '2026-11-11',
    period: '2026-M10', metricKey: 'uptime', metricName: 'Service uptime', subjectId: 'svc-checkout', subjectName: 'Checkout service',
  }),
  task({
    id: 'upload:epics-export:2026-M10', category: 'upload', action: 'import', overdue: true, canAct: true,
    title: 'Upload the Epics export file', detail: 'No upload as of 2026-10-31 or later. Due 2026-11-11, 3 days late', dueDate: '2026-11-11',
    templateId: 'epics-export', templateName: 'Epics export',
  }),
  task({
    id: 'explanation:support_backlog:acme:2026-M10', category: 'explanation', action: 'write_summary', canAct: true, owner: admin,
    title: 'Explain Support backlog', detail: 'Red. Due 2026-11-28', dueDate: '2026-11-28', period: '2026-M10', metricKey: 'support_backlog',
    metricName: 'Support backlog', subjectId: 'acme', subjectName: 'Company', status: 'R', summaryState: 'missing',
    threadTarget: { kind: 'metric', metricKey: 'support_backlog' },
  }),
  task({
    id: 'explanation:on_time:unit-a:2026-M10', category: 'explanation', action: 'open_thread', canAct: true, owner: contributor,
    title: 'Explain On-time delivery for Unit A', detail: 'Yellow with no comment thread. Due 2026-11-28', dueDate: '2026-11-28',
    period: '2026-M10', metricKey: 'on_time', metricName: 'On-time delivery', subjectId: 'unit-a', subjectName: 'Unit A', status: 'Y',
    threadTarget: { kind: 'data_point', metricKey: 'on_time', subjectId: 'unit-a', period: '2026-M10' },
  }),
  task({
    id: 'thread:th-1', category: 'thread', action: 'open_thread', canAct: true, owner: contributor,
    title: 'Follow up on the thread on On-time delivery for Unit A, 2026-M09', detail: '"Can you confirm the count?". Due 2026-11-20',
    dueDate: '2026-11-20', threadId: 'th-1', period: '2026-M09',
    threadTarget: { kind: 'data_point', metricKey: 'on_time', subjectId: 'unit-a', period: '2026-M09' },
  }),
  task({
    id: 'close:lock:2026-M10', category: 'close', action: 'lock_month', canAct: true,
    title: 'Lock 2026-M10', detail: 'All data and explanations are in.', period: '2026-M10',
  }),
]

function counts(ts: WorkTask[]): WorkList['counts'] {
  const c = { total: ts.length, overdue: ts.filter((t) => t.overdue).length, data: 0, upload: 0, explanation: 0, thread: 0, close: 0 }
  for (const t of ts) c[t.category] += 1
  return c
}

interface Options {
  tasks?: WorkTask[]
  /** Called with each request's query. */
  seen?: URLSearchParams[]
}

/**
 * The work list over `tasks`, filtered as the server does: a contributor gets only
 * their own, an admin is narrowed by owner and category; unit cells show on request.
 */
export function workListHandler({ tasks = workTasks, seen }: Options = {}) {
  return http.get(`${API}/v1/scorecards/sc-main/work-list`, ({ request }) => {
    const q = new URL(request.url).searchParams
    seen?.push(q)
    if (state.role === 'viewer') return HttpResponse.json(empty(q.get('period') ?? ''))
    const owner = state.role === 'contributor' ? 'me' : q.get('owner')
    const cats = new Set<WorkTaskCategory>(q.getAll('category') as WorkTaskCategory[])
    const units = q.get('includeUnitCells') === 'true'
    const mine = `test|${state.role}`
    const kept = tasks.filter((t) => {
      if (!units && t.category === 'explanation' && t.summaryState === undefined) return false
      if (cats.size > 0 && !cats.has(t.category)) return false
      if (owner === null) return true
      if (owner === 'unassigned') return !t.owner
      return t.owner?.userId === (owner === 'me' ? mine : owner)
    })
    const list: WorkList = { period: q.get('period') ?? '2026-M10', asOf: '2026-11-14', lock: null, counts: counts(kept), tasks: kept }
    return HttpResponse.json(list)
  })
}

function empty(period: string): WorkList {
  return { period, asOf: '2026-11-14', lock: null, counts: counts([]), tasks: [] }
}

