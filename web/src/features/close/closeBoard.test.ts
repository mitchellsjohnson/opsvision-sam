import { describe, expect, it } from 'vitest'
import {
  allDone,
  boardQuery,
  dueText,
  entryHref,
  parseCell,
  readFilters,
  summaryHref,
  writeFilters,
  type BoardFilters,
} from './closeBoard'

const params = (s: string) => new URLSearchParams(s)

describe('readFilters', () => {
  it('defaults a contributor to their own items and everyone else to all items', () => {
    expect(readFilters(params(''), 'contributor')).toEqual({ owner: { kind: 'mine' }, states: [] })
    expect(readFilters(params(''), 'admin')).toEqual({ owner: { kind: 'all' }, states: [] })
    expect(readFilters(params(''), 'viewer')).toEqual({ owner: { kind: 'all' }, states: [] })
  })

  it('reads owner values and repeated states in board order, dropping unknown states', () => {
    expect(readFilters(params('owner=all&state=late&state=bogus&state=missing'), 'contributor')).toEqual({
      owner: { kind: 'all' },
      states: ['missing', 'late'],
    })
    expect(readFilters(params('owner=unassigned'), 'admin').owner).toEqual({ kind: 'unassigned' })
    expect(readFilters(params('owner=dev%7Cpat'), 'admin').owner).toEqual({ kind: 'user', userId: 'dev|pat' })
  })
})

describe('writeFilters', () => {
  const cases: [string, BoardFilters, 'admin' | 'contributor'][] = [
    ['admin, someone, two states', { owner: { kind: 'user', userId: 'dev|pat' }, states: ['late', 'received'] }, 'admin'],
    ['admin, unassigned', { owner: { kind: 'unassigned' }, states: [] }, 'admin'],
    ['contributor, all items', { owner: { kind: 'all' }, states: ['missing'] }, 'contributor'],
    ['contributor, default', { owner: { kind: 'mine' }, states: [] }, 'contributor'],
  ]
  it.each(cases)('round trips %s', (_name, f, role) => {
    expect(readFilters(writeFilters(params(''), f, role), role)).toEqual(f)
  })

  it('leaves out the role default owner and keeps other params', () => {
    const out = writeFilters(params('period=2026-M10&owner=all&state=late'), { owner: { kind: 'mine' }, states: [] }, 'contributor')
    expect(out.toString()).toBe('period=2026-M10')
    expect(writeFilters(params(''), { owner: { kind: 'mine' }, states: [] }, 'admin').get('owner')).toBe('mine')
  })
})

describe('boardQuery', () => {
  it('sends mine as me, all as no owner, and the global scope', () => {
    expect(boardQuery('2026-M10', '', { owner: { kind: 'all' }, states: [] })).toEqual({ period: '2026-M10' })
    expect(boardQuery('2026-M10', 'unit-a', { owner: { kind: 'mine' }, states: ['late'] })).toEqual({
      period: '2026-M10',
      owner: 'me',
      scope: 'unit-a',
      state: ['late'],
    })
    expect(boardQuery('2026-M10', '', { owner: { kind: 'unassigned' }, states: [] }).owner).toBe('unassigned')
    expect(boardQuery('2026-M10', '', { owner: { kind: 'user', userId: 'dev|pat' }, states: [] }).owner).toBe('dev|pat')
  })
})

describe('parseCell', () => {
  it('reads a metric key and a subject id', () => {
    expect(parseCell('uptime:svc-1')).toEqual({ metricKey: 'uptime', subjectId: 'svc-1' })
  })
  it.each([null, '', 'uptime', ':svc-1', 'uptime:', 'Uptime:svc-1', 'uptime:svc 1', 'uptime:a:b'])('rejects %j', (raw) => {
    expect(parseCell(raw)).toBeNull()
  })
})

describe('links', () => {
  const search = '?period=2026-Q4&scope=unit-a&ytd=1&owner=mine&state=late&subject=s1'

  it('entryHref opens Enter data on the row, at the board month, with the view params', () => {
    const url = new URL(entryHref('sc-main', '2026-M10', { metricKey: 'uptime', subjectId: 'svc-1' }, search), 'http://x')
    expect(url.pathname).toBe('/entry')
    expect(Object.fromEntries(url.searchParams)).toEqual({
      period: '2026-M10',
      scorecard: 'sc-main',
      cell: 'uptime:svc-1',
      scope: 'unit-a',
      ytd: '1',
      subject: 's1',
    })
  })

  it('summaryHref opens the metric card in the list that holds it, with the view params', () => {
    const missing = new URL(summaryHref('sc-main', '2026-M10', { metricKey: 'uptime', state: 'missing' }, search), 'http://x')
    expect(missing.pathname).toBe('/scorecards/sc-main/exec-summaries')
    expect(Object.fromEntries(missing.searchParams)).toEqual({
      period: '2026-M10',
      state: 'missing',
      why: 'uptime',
      scope: 'unit-a',
      ytd: '1',
      subject: 's1',
    })
    const stale = new URL(summaryHref('sc-main', '2026-M10', { metricKey: 'uptime', state: 'stale' }, ''), 'http://x')
    expect(stale.searchParams.get('state')).toBe('stale')
  })
})

describe('dueText and allDone', () => {
  it('says how late a late row is, against the board date', () => {
    expect(dueText({ dueDate: '2026-11-11', state: 'late' }, '2026-11-14')).toBe('Due Nov 11 · 3 days late')
    expect(dueText({ dueDate: '2026-11-11', state: 'late' }, '2026-11-12')).toBe('Due Nov 11 · 1 day late')
    expect(dueText({ dueDate: '2026-11-11', state: 'missing' }, '2026-11-11')).toBe('Due Nov 11')
    expect(dueText({ dueDate: '2025-12-30', state: 'received' }, '2026-01-04')).toBe('Due Dec 30, 2025')
    expect(dueText({ state: 'missing' }, '2026-11-11')).toBe('No due date')
  })

  it('is all done only when something is expected and nothing is missing or late', () => {
    const c = { total: 3, missing: 0, late: 0, received: 2, overridden: 0, notApplicable: 1 }
    expect(allDone(c)).toBe(true)
    expect(allDone({ ...c, late: 1 })).toBe(false)
    expect(allDone({ ...c, missing: 1 })).toBe(false)
    expect(allDone({ total: 0, missing: 0, late: 0, received: 0, overridden: 0, notApplicable: 0 })).toBe(false)
  })
})
