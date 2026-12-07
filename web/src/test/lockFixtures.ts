import { http, HttpResponse } from 'msw'
import type { components } from '../api/schema'
import { API } from './server'

type PeriodLock = components['schemas']['PeriodLock']

export interface LockRequest {
  method: 'PUT' | 'DELETE'
  period: string
  body?: unknown
}

export function periodLock(period: string, extra: Partial<PeriodLock> = {}): PeriodLock {
  return {
    scorecardId: 'sc-main',
    period,
    lockedBy: 'u-admin',
    lockedAt: '2026-11-03T09:00:00Z',
    reason: '',
    ...extra,
  }
}

/**
 * The lock operations for `sc-main` over an in-memory list, so a lock or
 * unlock shows in the next read. `requests` records each write sent.
 */
export function lockHandlers(initial: PeriodLock[] = []) {
  const locks = [...initial]
  const requests: LockRequest[] = []
  const base = `${API}/v1/scorecards/sc-main/locks`
  return {
    locks,
    requests,
    handlers: [
      http.get(base, () => HttpResponse.json({ locks })),
      http.put(`${base}/:period`, async ({ params, request }) => {
        const period = String(params.period)
        const text = await request.text()
        const body: unknown = text === '' ? undefined : JSON.parse(text)
        requests.push({ method: 'PUT', period, body })
        const reason = (body as { reason?: string } | undefined)?.reason ?? ''
        const lock = locks.find((l) => l.period === period) ?? periodLock(period, { reason })
        if (!locks.includes(lock)) locks.push(lock)
        return HttpResponse.json(lock)
      }),
      http.delete(`${base}/:period`, ({ params }) => {
        const period = String(params.period)
        requests.push({ method: 'DELETE', period })
        const i = locks.findIndex((l) => l.period === period)
        if (i >= 0) locks.splice(i, 1)
        return new HttpResponse(null, { status: 204 })
      }),
    ],
  }
}

/** A 409 refusal for a write into locked months, as the API sends it. */
export function periodLockedResponse(periods: string[]) {
  return HttpResponse.json(
    {
      error: {
        code: 'period_locked',
        message: `${periods.join(', ')} is locked. Only an admin can change its data.`,
        lockedPeriods: periods,
      },
    },
    { status: 409 },
  )
}
